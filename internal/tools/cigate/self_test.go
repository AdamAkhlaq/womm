package cigate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
)

const (
	selfJob    = "self"
	configFile = "womm.yml"
)

// selfSteps are the scripts of the job that runs womm on this repository. Each is
// one command, so nothing can hide its exit code.
var selfSteps = []step{
	{Run: `go build -o "$RUNNER_TEMP/womm" ./cmd/womm`},
	{Run: `"$RUNNER_TEMP/womm" --no-mark --base none`},
	{Run: `"$RUNNER_TEMP/womm" logs`, If: "${{ failure() }}"},
}

// selfChecks are the commands that womm.yml has to run, by the names of the checks.
var selfChecks = map[string]string{
	"tidy":  "go mod tidy -diff",
	"build": "go build ./...",
	"lint":  "golangci-lint run",
	"test":  "go test " + testFlags + " ./...",
}

func TestWommRunsOnItself(t *testing.T) {
	t.Parallel()

	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), configFile))
	if err != nil {
		t.Fatalf("read the config that womm uses for this repository: %v", err)
	}

	for _, problem := range append(checkSelfJob(parse(t, readWorkflows(t)[gateFile])), checkSelfConfig(content)...) {
		t.Error(problem)
	}
}

func TestCheckSelfJobFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const sound = `
jobs:
  self:
    steps:
      - uses: actions/checkout@v1
      - name: build
        run: go build -o "$RUNNER_TEMP/womm" ./cmd/womm
      - name: run
        run: '"$RUNNER_TEMP/womm" --no-mark --base none'
      - if: ${{ failure() }}
        run: '"$RUNNER_TEMP/womm" logs'
`

	if problems := checkSelfJob(parse(t, []byte(sound))); len(problems) > 0 {
		t.Fatalf("the sound job was rejected: %q", problems)
	}

	const run = `run: '"$RUNNER_TEMP/womm" --no-mark --base none'`

	tests := []struct {
		name, old, replacement, want string
	}{
		{"no job", "  self:", "  other:", "has no job called self"},
		{"early exit", run, "run: |\n          exit 0\n          \"$RUNNER_TEMP/womm\" --no-mark --base none", "scripts"},
		{"failure hidden", "--base none'", "--base none || true'", "scripts"},
		{"womm not run", run, "run: '\"$RUNNER_TEMP/womm\" --version'", "scripts"},
		{"step gone", "      - name: run\n        " + run + "\n", "", "scripts"},
		{"other womm", "./cmd/womm", "./cmd/other", "scripts"},
		{"another womm put in its place", "      - name: run\n", "      - run: cp /bin/true \"$RUNNER_TEMP/womm\"\n      - name: run\n", "scripts"},
		{"another PATH", "      - name: run\n", "      - run: echo $PWD >> $GITHUB_PATH\n      - name: run\n", "scripts"},
		{"run that is skipped", "      - name: run\n", "      - name: run\n        if: false\n", "has the if \"false\""},
		{"build that is skipped", "      - name: build\n", "      - name: build\n        if: false\n", "has the if \"false\""},
		{"job that may not run", "  self:\n", "  self:\n    if: github.actor != 'someone'\n", "the self job has the if"},
		{"step in another folder", "      - name: run\n", "      - name: run\n        working-directory: docs\n", "sets a working-directory"},
		{"job in another folder", "  self:\n", "  self:\n    defaults:\n      run:\n        working-directory: docs\n", "sets a working-directory"},
		{"workflow in another folder", "\njobs:\n", "\ndefaults:\n  run:\n    working-directory: docs\njobs:\n", "sets a working-directory"},
		{"another folder for the program", "      - name: run\n", "      - name: run\n        env:\n          RUNNER_TEMP: /x\n", "sets RUNNER_TEMP"},
		{"variable for the job", "  self:\n", "  self:\n    env:\n      GOTOOLCHAIN: go1.1\n", "sets GOTOOLCHAIN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if strings.Count(sound, tt.old) != 1 {
				t.Fatalf("%q must appear exactly once in the sound job", tt.old)
			}

			problems := checkSelfJob(parse(t, []byte(strings.Replace(sound, tt.old, tt.replacement, 1))))
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems %q, want one containing %q", problems, tt.want)
			}
		})
	}
}

func TestCheckSelfConfigFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const sound = `
version: 1
versions: [go version]
setup:
  run: go mod download
checks:
  - {name: tidy, run: go mod tidy -diff, files: [go.mod]}
  - {name: build, run: go build ./...}
  - {name: lint, run: golangci-lint run, needs: [build]}
  - {name: test, run: go test -race -shuffle=on -timeout 7m ./...}
  - {name: more, run: ./more, advisory: true}
`

	if problems := checkSelfConfig([]byte(sound)); len(problems) > 0 {
		t.Fatalf("the sound config was rejected: %q", problems)
	}

	tests := []struct {
		name, old, replacement, want string
	}{
		{"not a config", "version: 1", "version: one", "cannot be used"},
		{"check gone", "  - {name: tidy, run: go mod tidy -diff, files: [go.mod]}\n", "", `has no check called "tidy"`},
		{"failure hidden", "go build ./...", "go build ./... || true", `the check "build" runs`},
		{"fewer tests", "7m ./...", "7m ./cmd/...", `the check "test" runs`},
		{"no race detector", "-race ", "", `the check "test" runs`},
		{"lint that does not count", "needs: [build]", "advisory: true", `the check "lint" is advisory`},
		{"build in another folder", "go build ./...", "go build ./..., dir: docs", `the check "build" has the dir "docs"`},
		{"tests that depend on some files", "7m ./...", "7m ./..., files: [go.mod]", `the check "test" has files`},
		{"variable for every command", "version: 1\n", "version: 1\nenv: {set: {GOFLAGS: -run=X}}\n", "sets or passes on variables"},
		{"variable from the shell", "version: 1\n", "version: 1\nenv: {inherit: [GOFLAGS]}\n", "sets or passes on variables"},
		{"variable from the shell that is not counted", "version: 1\n", "version: 1\nenv: {inherit_untracked: [GOFLAGS]}\n", "sets or passes on variables"},
		{"setting written by versions", "[go version]", "[go env -w GOFLAGS=-run=X]", `"go env -w GOFLAGS=-run=X" uses go env`},
		{"setting written by setup", "go mod download", "go env -w $MORE", "uses go env"},
		{"setting written by before", "version: 1\n", "version: 1\nbefore: [go env -w $MORE]\n", "uses go env"},
		{"setting written by after", "version: 1\n", "version: 1\nafter: [go env -w $MORE]\n", "uses go env"},
		{"setting written by a check", "./more", "go env -w $MORE", "uses go env"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if strings.Count(sound, tt.old) != 1 {
				t.Fatalf("%q must appear exactly once in the sound config", tt.old)
			}

			problems := checkSelfConfig([]byte(strings.Replace(sound, tt.old, tt.replacement, 1)))
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems %q, want one containing %q", problems, tt.want)
			}
		})
	}
}

// checkSelfJob checks that the job builds womm, runs it and fails with it.
func checkSelfJob(flow *workflow) []string {
	self, found := flow.Jobs[selfJob]
	if !found {
		return []string{fmt.Sprintf("%s has no job called %s: restore it, because it is the only one that runs womm on a real project", gateFile, selfJob)}
	}

	var problems []string

	add := func(format string, arguments ...any) {
		problems = append(problems, gateFile+": "+fmt.Sprintf(format, arguments...))
	}

	if self.If != "" {
		add("the %s job has the if %q: remove it, so that it always runs", selfJob, self.If)
	}

	if flow.Defaults.Run.WorkingDirectory != "" || self.Defaults.Run.WorkingDirectory != "" {
		add("the workflow or the %s job sets a working-directory, and womm could then test something else: remove it", selfJob)
	}

	checkEnv := func(where string, env map[string]string) {
		for name := range env {
			add("%s sets %s: remove it, so that nothing changes which womm runs or what it finds", where, name)
		}
	}

	checkEnv(fmt.Sprintf("the %s job", selfJob), self.Env)

	var scripts, want []string
	for i := range selfSteps {
		want = append(want, selfSteps[i].Run)
	}

	for i := range self.Steps {
		current := &self.Steps[i]
		where := fmt.Sprintf("step %d (%q) of the %s job", i+1, current.Name, selfJob)

		checkEnv(where, current.Env)

		if current.WorkingDirectory != "" {
			add("%s sets a working-directory: remove it, so that womm tests this repository", where)
		}

		condition := ""

		if current.Run != "" {
			scripts = append(scripts, current.Run)

			if place := slices.Index(want, current.Run); place >= 0 {
				condition = selfSteps[place].If
			}
		}

		if current.If != condition {
			add("%s has the if %q, want %q: correct it, so that no step is left out", where, current.If, condition)
		}
	}

	if !slices.Equal(scripts, want) {
		add("the %s job has the scripts %q, want %q: restore them. Anything else could hide a failure or change which womm runs, so put it in a job of its own", selfJob, scripts, want)
	}

	return problems
}

// checkSelfConfig checks that womm.yml makes womm run what the other jobs run, and
// that nothing in it turns a check into less than it looks.
func checkSelfConfig(content []byte) []string {
	settings, err := config.Parse(content, "")
	if err != nil {
		return []string{fmt.Sprintf("%s cannot be used, correct it: %v", configFile, err)}
	}

	var problems []string

	add := func(format string, arguments ...any) {
		problems = append(problems, configFile+": "+fmt.Sprintf(format, arguments...))
	}

	if len(settings.Env.Set)+len(settings.Env.Inherit)+len(settings.Env.InheritUntracked) > 0 {
		add("it sets or passes on variables, which can change what every check does: remove env. If a check really needs one, change this test to allow that name")
	}

	commands := slices.Concat(settings.Versions, settings.Before, settings.After)
	if settings.Setup != nil {
		commands = append(commands, settings.Setup.Run)
	}

	missing := make(map[string]bool, len(selfChecks))
	for name := range selfChecks {
		missing[name] = true
	}

	for i := range settings.Checks {
		check := &settings.Checks[i]
		commands = append(commands, check.Run)

		want, known := selfChecks[check.Name]
		if !known {
			continue
		}

		delete(missing, check.Name)

		if check.Run != want {
			add("the check %q runs %q, want %q: restore it, or change it here too", check.Name, check.Run, want)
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

	for name := range missing {
		add("it has no check called %q: restore it, with the command %q", name, selfChecks[name])
	}

	for _, command := range commands {
		if found := goSettings.FindString(command); found != "" {
			add("the command %q uses %s, which can change what the go commands of other checks do: remove it", command, found)
		}
	}

	return problems
}
