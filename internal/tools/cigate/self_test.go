package cigate

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
)

const (
	selfJob    = "self"
	selfRunner = "ubuntu-26.04"
	configFile = "womm.yml"
)

// selfSteps are the steps of the job that runs womm on this repository, without
// their names and without the versions of the actions.
var selfSteps = []map[string]any{
	{"uses": "actions/checkout", "with": map[string]any{"persist-credentials": false}},
	{"uses": "actions/setup-go", "with": map[string]any{"go-version-file": "go.mod"}},
	{"uses": "golangci/golangci-lint-action", "with": map[string]any{"version-file": ".golangci-lint-version", "install-only": true}},
	{"run": `go build -o "$RUNNER_TEMP/womm" ./cmd/womm`},
	{"run": `exec "$RUNNER_TEMP/womm" --no-mark --base none`},
	{"run": `"$RUNNER_TEMP/womm" logs`, "if": "${{ failure() || cancelled() }}"},
}

// These are the commands and the environment that womm.yml has to have.
var (
	selfEnvironment = map[string]string{"GOENV": "off"}
	selfVersions    = []string{"go version", "golangci-lint version", "git --version"}
	selfSetup       = "go mod download"
	selfChecks      = map[string]string{
		"tidy":  "go mod tidy -diff",
		"build": "go build ./...",
		"lint":  "golangci-lint run",
		"test":  "go test " + testFlags + " ./...",
	}
)

// looseWorkflow keeps every key of a job, so that a new one is noticed.
type looseWorkflow struct {
	Env      map[string]any            `yaml:"env"`
	Defaults map[string]any            `yaml:"defaults"`
	Jobs     map[string]map[string]any `yaml:"jobs"`
}

func TestWommRunsOnItself(t *testing.T) {
	t.Parallel()

	for _, problem := range checkSelf(selfFiles(t)) {
		t.Error(problem)
	}
}

// TestCheckSelfFindsEachWeakness changes the real files, so that it also shows
// that these are what the checks look at.
func TestCheckSelfFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const (
		job      = "  self:\n"
		checkout = "          persist-credentials: false\n"
		build    = "      - name: Build womm\n"
		run      = "      - name: Run womm\n"
		runs     = "exec \"$RUNNER_TEMP/womm\" --no-mark --base none\n"
		logs     = "      - name: Show the whole logs\n"
		version  = "version: 1\n"
		last     = "    needs: [build]\n    timeout: 15m\n"

		steps    = "has the steps"
		variable = "sets variables for every job"
		passing  = "other checks"
	)

	tests := []struct {
		name, file, old, replacement, want string
	}{
		{"not a workflow", gateFile, "\njobs:\n", "\njobs: [\n", "cannot be read"},
		{"no job", gateFile, job, "  other:\n", "has no job called self"},
		{"another branch", gateFile, checkout, checkout + "          ref: main\n", steps},
		{"another repository", gateFile, checkout, checkout + "          repository: someone/womm\n", steps},
		{"another folder", gateFile, checkout, checkout + "          path: elsewhere\n", steps},
		{"second checkout", gateFile, run, "      - uses: actions/checkout@v1\n        with: {ref: main}\n" + run, steps},
		{"checkout by another action", gateFile, "uses: actions/checkout@", "uses: someone/checkout@", steps},
		{"checkout at another commit", gateFile, "uses: actions/checkout@", "uses: actions/checkout@0", "that the lint job uses"},
		{"another Go", gateFile, "go-version-file: go.mod", "go-version: stable", steps},
		{"another golangci-lint", gateFile, "version-file: .golangci-lint-version", "version: latest", steps},
		{"another runner", gateFile, "runs-on: ubuntu-26.04", "runs-on: self-hosted", "runs on self-hosted"},
		{"container", gateFile, job, job + "    container: someone/image\n", "sets container"},
		{"service", gateFile, job, job + "    services: {other: {image: someone/image}}\n", "sets services"},
		{"strategy", gateFile, job, job + "    strategy: {matrix: {part: [1, 2]}}\n", "sets strategy"},
		{"job that may not run", gateFile, job, job + "    if: github.actor != 'someone'\n", "sets if"},
		{"variable for the job", gateFile, job, job + "    env: {GOTOOLCHAIN: go1.1}\n", "sets env"},
		{"job in another folder", gateFile, job, job + "    defaults: {run: {working-directory: docs}}\n", "sets defaults"},
		{"failure hidden", gateFile, runs, "exec \"$RUNNER_TEMP/womm\" --no-mark --base none || true\n", steps},
		{"early exit", gateFile, runs, "exit 0; " + runs, steps},
		{"another thing run", gateFile, runs, "exec \"$RUNNER_TEMP/womm\" --version\n", steps},
		{"womm that no cancel reaches", gateFile, runs, "time \"$RUNNER_TEMP/womm\" --no-mark --base none\n", steps},
		{"another program built", gateFile, "./cmd/womm", "./cmd/other", steps},
		{"another program in its place", gateFile, run, "      - run: cp /bin/true \"$RUNNER_TEMP/womm\"\n" + run, steps},
		{"another PATH", gateFile, build, "      - run: echo $PWD >> $GITHUB_PATH\n" + build, steps},
		{"run that is skipped", gateFile, run, run + "        if: false\n", steps},
		{"variable for the run", gateFile, run, run + "        env: {RUNNER_TEMP: /x}\n", steps},
		{"run in another folder", gateFile, run, run + "        working-directory: docs\n", steps},
		{"run whose failure does not count", gateFile, run, run + "        continue-on-error: true\n", steps},
		{"run in another shell", gateFile, run, run + "        shell: sh\n", steps},
		{"no logs after a cancel", gateFile, "failure() || cancelled()", "failure()", steps},
		{"step after the last", gateFile, logs, logs + "        run: 'true'\n      - name: more\n", steps},

		{"toolchain for every job", gateFile, "\njobs:\n", "\nenv: {GOTOOLCHAIN: go1.1}\njobs:\n", variable},
		{"folder for every job", gateFile, "\njobs:\n", "\nenv: {RUNNER_TEMP: /x}\njobs:\n", variable},
		{"another folder for every job", gateFile, "    shell: bash\n", "    shell: bash\n    working-directory: docs\n", "sets the defaults"},

		{"not a config", configFile, version, "version: one\n", "cannot be used"},
		{"no Go settings of its own", configFile, "    GOENV: \"off\"\n", "    OTHER: \"off\"\n", "the environment"},
		{"Go settings from a file", configFile, "GOENV: \"off\"", "GOENV: docs/env", "the environment"},
		{"another variable", configFile, "    GOENV: \"off\"\n", "    GOENV: \"off\"\n    GOFLAGS: -run=X\n", "the environment"},
		{"variable from the shell", configFile, "env:\n", "env:\n  inherit: [GOFLAGS]\n", "from the shell"},
		{"variable from the shell that is not counted", configFile, "env:\n", "env:\n  inherit_untracked: [GOFLAGS]\n", "from the shell"},
		{"files that are not in the commit", configFile, version, version + "copy: [main_test.go]\n", "copy"},
		{"setting written by versions", configFile, "  - go version\n", "  - go env -w GOFLAGS=-run=X\n", "the versions"},
		{"failure of versions hidden", configFile, "  - go version\n", "  - go version || true\n", "the versions"},
		{"one more under versions", configFile, "  - go version\n", "  - go version\n  - touch more\n", "the versions"},
		{"no versions", configFile, "versions:\n  - go version\n  - golangci-lint version\n  - git --version\n", "", "the versions"},
		{"file written by setup", configFile, "go mod download\n", "go mod download; echo package main > main_test.go\n", "the setup"},
		{"failure of setup hidden", configFile, "go mod download\n", "go mod download || true\n", "the setup"},
		{"no setup", configFile, "setup:\n  run: go mod download\n  files: [go.mod, go.sum]\n  timeout: 5m\n", "", "the setup"},
		{"before", configFile, version, version + "before: [touch more]\n", "before or after"},
		{"after", configFile, version, version + "after: [touch more]\n", "before or after"},
		{"check gone", configFile, "  - name: tidy\n    run: go mod tidy -diff\n    files: [go.mod, go.sum, \"**/*.go\"]\n    timeout: 5m\n", "", `has no check called "tidy"`},
		{"one more check", configFile, last, last + "  - {name: more, run: touch more}\n", passing},
		{"failure of a check hidden", configFile, "go build ./...\n", "go build ./... || true\n", `the check "build" runs`},
		{"fewer tests", configFile, "7m ./...\n", "7m ./cmd/...\n", `the check "test" runs`},
		{"check that does not count", configFile, last, last + "    advisory: true\n", `the check "test" is advisory`},
		{"check in another folder", configFile, last, last + "    dir: docs\n", `the check "test" has the dir "docs"`},
		{"tests that depend on some files", configFile, last, last + "    files: [go.mod]\n", `the check "test" has files`},
	}

	if len(checkSelf(selfFiles(t))) > 0 {
		t.Fatal("the files have a problem already, which TestWommRunsOnItself names: correct that first")
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			files := selfFiles(t)
			content := string(files[tt.file])

			// Other jobs have some of the same lines.
			before, own := "", content
			if start := strings.Index(content, job); tt.file == gateFile && strings.Count(content, tt.old) != 1 && start >= 0 {
				before, own = content[:start], content[start:]
			}

			if !strings.Contains(own, tt.old) {
				t.Fatalf("%s does not contain %q", tt.file, tt.old)
			}

			files[tt.file] = []byte(before + strings.Replace(own, tt.old, tt.replacement, 1))

			problems := checkSelf(files)
			if len(problems) != 1 || !strings.Contains(problems[0], tt.want) {
				t.Errorf("problems %q, want one containing %q", problems, tt.want)
			}
		})
	}
}

// selfFiles returns the two real files that decide what the job does.
func selfFiles(t *testing.T) map[string][]byte {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), configFile))
	if err != nil {
		t.Fatalf("read the config that womm uses for this repository: %v", err)
	}

	return map[string][]byte{gateFile: readWorkflows(t)[gateFile], configFile: content}
}

func checkSelf(files map[string][]byte) []string {
	return append(checkSelfJob(files[gateFile]), checkSelfConfig(files[configFile])...)
}

// checkSelfJob checks that the job is what it was when it was last reviewed. Only
// its name, its time limit and the versions of the actions may change alone.
func checkSelfJob(content []byte) []string {
	var flow looseWorkflow
	if err := readDocument(content, &flow); err != nil {
		return []string{unreadable(gateFile, err)}
	}

	self, found := flow.Jobs[selfJob]
	if !found {
		return []string{fmt.Sprintf("%s has no job called %s: restore it, because it is the only one that runs womm on a real project", gateFile, selfJob)}
	}

	var problems []string

	add := func(format string, arguments ...any) {
		problems = append(problems, gateFile+": "+fmt.Sprintf(format, arguments...))
	}

	if len(flow.Env) > 0 {
		add("it sets variables for every job, %v, which can change which womm the %s job runs or what it finds: set them for the job or step that needs them", flow.Env, selfJob)
	}

	if want := map[string]any{"run": map[string]any{"shell": "bash"}}; !reflect.DeepEqual(flow.Defaults, want) {
		add("it sets the defaults %v, want %v: restore them, so that womm tests this repository", flow.Defaults, want)
	}

	for _, key := range slices.Sorted(maps.Keys(self)) {
		if !slices.Contains([]string{"name", "runs-on", "timeout-minutes", "steps"}, key) {
			add("the %s job sets %s, which can change what womm tests or whether it runs: remove it", selfJob, key)
		}
	}

	if self["runs-on"] != selfRunner {
		add("the %s job runs on %v, want %s: restore it, or change it here too", selfJob, self["runs-on"], selfRunner)
	}

	steps, versions := withoutVersions(self["steps"])
	if !reflect.DeepEqual(steps, selfSteps) {
		add("the %s job has the steps %v, want %v: restore them, or change them here too, so that a reviewer sees it", selfJob, steps, selfSteps)

		return problems
	}

	// Dependabot changes a version in every job at once.
	_, known := withoutVersions(flow.Jobs[lintJob]["steps"])
	for _, version := range versions {
		if !slices.Contains(known, version) {
			add("the %s job uses %s, which is not the version that the %s job uses: use the same one in both", selfJob, version, lintJob)
		}
	}

	return problems
}

// withoutVersions returns the steps of a job without their names and without the
// versions of the actions, and the actions with their versions.
func withoutVersions(list any) (steps []map[string]any, versions []string) {
	items, _ := list.([]any)
	for _, item := range items {
		current, _ := item.(map[string]any)
		current = maps.Clone(current)
		delete(current, "name")

		if action, ok := current["uses"].(string); ok {
			versions = append(versions, action)
			current["uses"], _, _ = strings.Cut(action, "@")
		}

		steps = append(steps, current)
	}

	return steps, versions
}

// checkSelfConfig checks that womm.yml makes womm run what the other jobs run, and
// nothing else. A command of any other kind could change the files or the settings
// that a check uses, and womm does not notice a new file in the clean copy.
func checkSelfConfig(content []byte) []string {
	settings, err := config.Parse(content, "")
	if err != nil {
		return []string{fmt.Sprintf("%s cannot be used, correct it: %v", configFile, err)}
	}

	var problems []string

	add := func(format string, arguments ...any) {
		problems = append(problems, configFile+": "+fmt.Sprintf(format, arguments...)+". If it is needed, change this test in the same pull request")
	}

	if !maps.Equal(settings.Env.Set, selfEnvironment) {
		add("the environment is %v, want %v: restore env.set", settings.Env.Set, selfEnvironment)
	}

	if len(settings.Env.Inherit)+len(settings.Env.InheritUntracked) > 0 {
		add("it passes on variables from the shell: remove env.inherit and env.inherit_untracked")
	}

	if len(settings.Copy) > 0 {
		add("copy brings files into the clean copy that are not in the commit: remove it")
	}

	if !slices.Equal(settings.Versions, selfVersions) {
		add("the versions are %q, want %q: restore them", settings.Versions, selfVersions)
	}

	if settings.Setup == nil || settings.Setup.Run != selfSetup {
		add("the setup is not %q: restore it", selfSetup)
	}

	if len(settings.Before)+len(settings.After) > 0 {
		add("it has commands under before or after: remove them")
	}

	missing := maps.Clone(selfChecks)

	for i := range settings.Checks {
		check := &settings.Checks[i]

		want, known := selfChecks[check.Name]
		if !known {
			add("it has other checks than those of the lint and test jobs: remove %q", check.Name)

			continue
		}

		delete(missing, check.Name)

		if check.Run != want {
			add("the check %q runs %q, want %q: restore it", check.Name, check.Run, want)
		}

		if check.Advisory {
			add("the check %q is advisory, so its failure would not count: remove that", check.Name)
		}

		if check.Dir != "" {
			add("the check %q has the dir %q, and would look only at what is in it: remove it", check.Name, check.Dir)
		}

		if check.Name == "test" && check.Files != nil {
			add("the check %q has files, but tests read files of every kind: remove files, so that a pass is not used again after a change to one of them", check.Name)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(missing)) {
		add("it has no check called %q: restore it, with the command %q", name, selfChecks[name])
	}

	return problems
}
