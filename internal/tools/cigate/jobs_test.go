package cigate

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	selfJob = "self"

	// hint ends the message about anything that is held here.
	hint = ": undo that, or change %s in internal/tools/cigate/%s in the same pull request, so that a reviewer sees both"
)

var (
	pinned = regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)

	workflowKeys = []string{"name", "on", "permissions", "concurrency", "defaults", "jobs"}
	jobKeys      = []string{"name", "runs-on", "timeout-minutes", "steps"}
	jobDefaults  = map[string]any{"run": map[string]any{"shell": "bash"}}
	hosted       = []any{"ubuntu-26.04", "macos-26-intel"}
)

// jobShape is what a job of ci.yml has to look like.
type jobShape struct {
	// keys are those that the job may have besides jobKeys.
	keys []string
	// tested is a part of each script that another test here runs. In steps it
	// stands for the whole script.
	tested string
	// steps are without names and without the versions of the actions. One with a
	// tested script stands for any number of them in a row.
	steps []map[string]any
}

var (
	checkout  = uses("actions/checkout", map[string]any{"persist-credentials": false})
	installGo = uses("actions/setup-go", map[string]any{"go-version-file": "go.mod"})
	jobShapes = map[string]jobShape{
		titleJob: {
			keys:   []string{"if", "permissions"},
			tested: "go run ./internal/tools/prtitle",
			steps: []map[string]any{
				checkout,
				uses("actions/setup-go", map[string]any{"go-version-file": "go.mod", "cache": false}),
				{"run": "go run ./internal/tools/prtitle", "env": map[string]any{"GH_TOKEN": "${{ github.token }}", "PR_NUMBER": "${{ github.event.pull_request.number }}"}}, //nolint:gosec // an expression, not a token
			},
		},
		lintJob: {
			steps: []map[string]any{
				checkout,
				installGo,
				{"run": "go mod tidy -diff"},
				{"run": guardStep},
				uses("golangci/golangci-lint-action", map[string]any{"version-file": ".golangci-lint-version"}),
			},
		},
		testJob: {
			keys:   []string{"strategy"},
			tested: "go test",
			steps: []map[string]any{
				checkout,
				installGo,
				{"run": "go build ./..."},
				{"run": "go test"},
				{"run": "go test", "if": unlessCancelled},
			},
		},
		selfJob: {
			steps: []map[string]any{
				checkout,
				installGo,
				uses("golangci/golangci-lint-action", map[string]any{"version-file": ".golangci-lint-version", "install-only": true}),
				{"run": `go build -o "$RUNNER_TEMP/womm" ./cmd/womm`},
				{"run": `exec "$RUNNER_TEMP/womm" --no-mark --base none`},
				{"run": `if [ -e "$RUNNER_TEMP/womm" ]; then "$RUNNER_TEMP/womm" logs; fi`, "if": "${{ failure() || cancelled() }}"},
			},
		},
		gateJob: {
			keys:   []string{"if", "needs", "permissions"},
			tested: "jq --exit-status",
			steps: []map[string]any{
				{"run": "jq --exit-status", "env": map[string]any{"EVENT": "${{ github.event_name }}", "NEEDS": "${{ toJSON(needs) }}"}},
			},
		},
	}
)

func uses(action string, with map[string]any) map[string]any {
	return map[string]any{"uses": action, "with": with}
}

func TestJobsAreHeld(t *testing.T) {
	t.Parallel()

	for _, problem := range checkJobs(readWorkflows(t)) {
		t.Error(problem)
	}
}

func TestCheckJobsFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const (
		steps    = "step %d of the %s job"
		logs     = `if [ -e "$RUNNER_TEMP/womm" ]; then "$RUNNER_TEMP/womm" logs; fi`
		runs     = `"$RUNNER_TEMP/womm" --no-mark --base none`
		unpinned = "is not pinned to a full commit hash"
		another  = "cccccccccccccccccccccccccccccccccccccccc"
	)

	at := func(number int, job string) string { return fmt.Sprintf(steps, number, job) }
	script := func(run string) added { return added{"run": run} }

	tests := []weakness{
		{"variable for every job", "env", map[string]any{"GOTOOLCHAIN": "go1.1"}, "the workflow sets env"},
		{"variable for every job in capitals", "Env", map[string]any{"GOTOOLCHAIN": "go1.1"}, "the workflow sets Env"},
		{"defaults in capitals", "Defaults", map[string]any{"run": map[string]any{"working-directory": "docs"}}, "the workflow sets Defaults"},
		{"another folder for every job", "defaults.run.working-directory", "docs", "sets the defaults"},
		{"unknown job", "jobs.more", map[string]any{"runs-on": "ubuntu-26.04"}, "has a job called more"},

		{"another folder", "jobs.self.steps.0.with.path", "elsewhere", at(1, selfJob)},
		{"checkout by another action", "jobs.self.steps.0.uses", "someone/checkout@" + another, at(1, selfJob)},
		{"another Go", "jobs.self.steps.1.with", map[string]any{"go-version": "stable"}, at(2, selfJob)},
		{"another golangci-lint", "jobs.self.steps.2.with.version", "latest", at(3, selfJob)},
		{"another program built", "jobs.self.steps.3.run", `go build -o "$RUNNER_TEMP/womm" ./cmd/other`, at(4, selfJob)},
		{"another program in its place", "jobs.self.steps.4", script(`cp /bin/true "$RUNNER_TEMP/womm"`), at(5, selfJob)},
		{"another PATH", "jobs.self.steps.3", script("echo $PWD >> $GITHUB_PATH"), at(4, selfJob)},
		{"failure hidden", "jobs.self.steps.4.run", "exec " + runs + " || true", at(5, selfJob)},
		{"early exit", "jobs.self.steps.4.run", "exit 0; exec " + runs, at(5, selfJob)},
		{"another thing run", "jobs.self.steps.4.run", `exec "$RUNNER_TEMP/womm" --version`, at(5, selfJob)},
		{"womm that no cancel reaches", "jobs.self.steps.4.run", runs, at(5, selfJob)},
		{"run that is skipped", "jobs.self.steps.4.if", false, at(5, selfJob)},
		{"variable for the run", "jobs.self.steps.4.env", map[string]any{"RUNNER_TEMP": "/x"}, at(5, selfJob)},
		{"run in another folder", "jobs.self.steps.4.working-directory", "docs", at(5, selfJob)},
		{"run whose failure does not count", "jobs.self.steps.4.continue-on-error", true, at(5, selfJob)},
		{"run in another shell", "jobs.self.steps.4.shell", "sh", at(5, selfJob)},
		{"run with an id", "jobs.self.steps.4.id", "womm", at(5, selfJob)},
		{"run with a limit", "jobs.self.steps.4.timeout-minutes", 1, at(5, selfJob)},
		{"no logs after a cancel", "jobs.self.steps.5.if", "failure()", at(6, selfJob)},
		{"logs that fail without womm", "jobs.self.steps.5.run", `"$RUNNER_TEMP/womm" logs`, at(6, selfJob)},
		{"step after the last", "jobs.self.steps.6", script(logs), at(7, selfJob)},
		{"last step gone", "jobs.self.steps.5", removed{}, at(6, selfJob)},

		{"tidy gone", "jobs.lint.steps.2", removed{}, at(3, lintJob)},
		{"tidy twice", "jobs.lint.steps.3", script("go mod tidy -diff"), at(4, lintJob)},
		{"linter on a runner of no matrix", "jobs.lint.runs-on", eachRunner, "the lint job runs on"},
		{"linter that only installs", "jobs.lint.steps.4.with.install-only", true, at(5, lintJob)},
		{"linter that is skipped", "jobs.lint.steps.4.if", false, at(5, lintJob)},
		{"linter with fewer rules", "jobs.lint.steps.4.with.args", "--issues-exit-code=0", at(5, lintJob)},
		{"title that is not checked", "jobs.title.steps.2.if", false, at(3, titleJob)},
		{"title of another pull request", "jobs.title.steps.2.env.PR_NUMBER", 1, at(3, titleJob)},
		{"tests in another folder", "jobs.test.steps.3.working-directory", "docs", at(4, testJob)},
		{"required without its script", "jobs.required.steps.0.If", false, at(1, gateJob)},

		{"linter by a branch", "jobs.lint.steps.4.uses", "golangci/golangci-lint-action@main", unpinned},
		{"installed linter by a branch", "jobs.self.steps.2.uses", "golangci/golangci-lint-action@main", unpinned},
		{"action without a version", "jobs.self.steps.0.uses", "actions/checkout", unpinned},
		{"action by a short hash", "jobs.self.steps.0.uses", "actions/checkout@3d3c42e", unpinned},
		{"action by a longer hash", "jobs.self.steps.0.uses", "actions/checkout@" + another + "0", unpinned},
		{"action by a pull request", "jobs.self.steps.0.uses", "actions/checkout@refs/pull/9/head", unpinned},
		{"two versions of an action", "jobs.self.steps.0.uses", "actions/checkout@" + another, "different versions"},
	}

	// A second checkout has the known version, so that it is refused for being there.
	known := regexp.MustCompile(`actions/checkout@\w+`).FindString(string(readWorkflows(t)[gateFile]))

	for _, name := range slices.Sorted(maps.Keys(jobShapes)) {
		job := "jobs." + name

		for key, value := range map[string]any{
			"container": "someone/image", "services": map[string]any{"other": map[string]any{"image": "someone/image"}},
			"env": map[string]any{"GOTOOLCHAIN": "go1.1"}, "defaults": map[string]any{"run": map[string]any{"working-directory": "docs"}},
			"uses": "someone/womm/.github/workflows/ci.yml@" + another, "concurrency": "one", "continue-on-error": true, "environment": "release", "outputs": map[string]any{"a": "b"}, "Runs-On": "self-hosted",
			"if": "github.actor != 'someone'", "needs": []any{"title"}, "permissions": "write-all",
			"strategy": map[string]any{"matrix": map[string]any{"part": []any{1, 2}}},
		} {
			if !slices.Contains(jobShapes[name].keys, key) {
				tests = append(tests, weakness{name + " with " + key, job + "." + key, value, fmt.Sprintf("the %s job sets %s,", name, key)})
			}
		}

		tests = append(tests,
			weakness{name + " on another runner", job + ".runs-on", "self-hosted", fmt.Sprintf("the %s job runs on", name)},
			weakness{"no " + name, job, removed{}, "has no job called " + name},
		)

		if name == gateJob {
			continue
		}

		branch := "actions/checkout@main"
		second := map[string]any{"ref": "main"}
		tests = append(tests,
			weakness{name + " of another branch", job + ".steps.0.with.ref", "main", at(1, name)},
			weakness{name + " of another repository", job + ".steps.0.with.repository", "someone/womm", at(1, name)},
			weakness{name + " with a second checkout", job + ".steps.2", added{"uses": known, "with": second}, at(3, name)},
			weakness{name + " with a branch checked out by git", job + ".steps.2", script("git checkout main"), at(3, name)},
			weakness{name + " with a checkout by a branch", job + ".steps.0.uses", branch, unpinned},
			weakness{name + " with Go by a branch", job + ".steps.1.uses", "actions/setup-go@main", unpinned},
		)
	}

	tests = append(tests,
		weakness{"test on one more runner", "jobs.test.strategy.matrix.os.2", "self-hosted", "the test job runs on"},
		weakness{"test on another runner of the same name", "jobs.test.strategy.matrix.os.0", "ubuntu-mine", "the test job runs on"},
	)

	checkEach(t, tests, gateFile, readWorkflows, checkJobs)

	t.Run("not a workflow", func(t *testing.T) {
		t.Parallel()

		if problems := checkJobs(map[string][]byte{gateFile: []byte("jobs: [\n")}); len(problems) != 1 || !strings.Contains(problems[0], "cannot be read") {
			t.Errorf("problems %q, want one about a file that cannot be read", problems)
		}
	})

	for _, action := range []string{"someone/more@v1", "docker://someone/image@" + another, "./.github/actions/more"} {
		for _, job := range []string{"{uses: '" + action + "'}", "{steps: [{uses: '" + action + "'}]}"} {
			t.Run("another workflow with "+job, func(t *testing.T) {
				t.Parallel()

				files := readWorkflows(t)
				files["other.yml"] = []byte("jobs: {more: " + job + "}\n")

				if problems := checkJobs(files); len(problems) != 1 || !strings.Contains(problems[0], "other.yml: the more job uses "+action+", which "+unpinned) {
					t.Errorf("problems %q, want one about other.yml", problems)
				}
			})
		}
	}
}

// What is not held may change without an edit to this package.
func TestCheckJobsAcceptsHarmlessEdits(t *testing.T) {
	t.Parallel()

	acceptEach(t, map[string]map[string]any{
		"steps renamed":            {"jobs.self.steps.3.name": "Compile", "jobs.lint.steps.4.name": "Lint", "jobs.test.steps.3.name": "First"},
		"job renamed":              {"jobs.self.name": "womm in womm"},
		"other limits":             {"jobs.self.timeout-minutes": 30, "jobs.lint.timeout-minutes": 15},
		"one more step with tests": {"jobs.test.steps.4": added{"run": "go test ./more", "if": unlessCancelled}},
	}, gateFile, readWorkflows, checkJobs)

	t.Run("update of every action", func(t *testing.T) {
		t.Parallel()

		files := readWorkflows(t)
		for name, content := range files {
			files[name] = regexp.MustCompile(`@[0-9a-f]{40}\b`).ReplaceAll(content, []byte("@"+strings.Repeat("d", 40)))
		}

		if problems := checkJobs(files); len(problems) > 0 {
			t.Errorf("problems %q, want none", problems)
		}
	})
}

// looseWorkflow keeps every key of a job, so that a new one is noticed.
type looseWorkflow struct {
	Defaults map[string]any            `yaml:"defaults"`
	Jobs     map[string]map[string]any `yaml:"jobs"`
	Others   map[string]any            `yaml:",inline"`
}

// checkJobs checks that each job of ci.yml is what it was when it was last
// reviewed. Names, time limits and versions of actions may change alone.
func checkJobs(files map[string][]byte) []string {
	var problems []string

	versions := map[string]string{}

	for _, file := range slices.Sorted(maps.Keys(files)) {
		var flow looseWorkflow
		if err := readDocument(files[file], &flow); err != nil {
			problems = append(problems, unreadable(file, err))

			continue
		}

		problems = append(problems, checkVersions(file, &flow, versions)...)

		if file == gateFile {
			problems = append(problems, checkShapes(&flow)...)
		}
	}

	return problems
}

// checkVersions checks the version of every action. Dependabot changes one in all
// files at once, so an action that has two was changed by somebody else.
func checkVersions(file string, flow *looseWorkflow, versions map[string]string) []string {
	var problems []string

	for _, name := range slices.Sorted(maps.Keys(flow.Jobs)) {
		used := []any{flow.Jobs[name]["uses"]}
		for _, current := range stepsOf(flow.Jobs[name]) {
			used = append(used, current["uses"])
		}

		for _, value := range used {
			if value == nil {
				continue
			}

			whole := fmt.Sprint(value)
			if !pinned.MatchString(whole) {
				problems = append(problems, fmt.Sprintf("%s: the %s job uses %s, which is not pinned to a full commit hash, so what it does could change at any time: write owner/action@ and the 40 digits of the commit", file, name, whole))

				continue
			}

			action, version, _ := strings.Cut(whole, "@")
			if known, found := versions[action]; found && known != version {
				problems = append(problems, fmt.Sprintf("%s: the %s job uses %s at %s and an earlier one at %s: do not use different versions of an action, so that a review of one holds for every job", file, name, action, version, known))

				continue
			}

			versions[action] = version
		}
	}

	return problems
}

func checkShapes(flow *looseWorkflow) []string {
	var problems []string

	add := func(held, format string, arguments ...any) {
		problems = append(problems, gateFile+": "+fmt.Sprintf(format, arguments...)+fmt.Sprintf(hint, held, "jobs_test.go"))
	}

	for _, key := range slices.Sorted(maps.Keys(flow.Others)) {
		if !slices.Contains(workflowKeys, key) {
			add("workflowKeys", "the workflow sets %s, which can change what every job does", key)
		}
	}

	if !reflect.DeepEqual(flow.Defaults, jobDefaults) {
		add("jobDefaults", "it sets the defaults %v, want %v", flow.Defaults, jobDefaults)
	}

	for _, name := range slices.Sorted(maps.Keys(flow.Jobs)) {
		if _, known := jobShapes[name]; !known {
			add("jobShapes", "it has a job called %s, which is not known here", name)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(jobShapes)) {
		current, found := flow.Jobs[name]
		if !found {
			add("jobShapes", "it has no job called %s", name)

			continue
		}

		shape := jobShapes[name]

		for _, key := range slices.Sorted(maps.Keys(current)) {
			if !slices.Contains(jobKeys, key) && !slices.Contains(shape.keys, key) {
				add("jobShapes", "the %s job sets %s, which can change what it tests or whether it counts", name, key)
			}
		}

		for _, runner := range runnersOf(current) {
			if !slices.Contains(hosted, runner) {
				add("hosted", "the %s job runs on %v, want one of %v", name, runner, hosted)
			}
		}

		if number, got, want := shape.firstDifference(stepsOf(current)); number > 0 {
			add("jobShapes", "step %d of the %s job is %s, want %s", number, name, shown(got), shown(want))
		}
	}

	return problems
}

// firstDifference returns the number of the first step that is not as it should be,
// counted from 1, or 0. One of the two steps is nil when there is none.
func (s *jobShape) firstDifference(steps []map[string]any) (number int, got, want map[string]any) {
	next := 0

	for i, current := range steps {
		found := s.plain(current)

		repeated := next > 0 && found["run"] == s.tested && reflect.DeepEqual(found, s.steps[next-1])

		switch {
		case next < len(s.steps) && reflect.DeepEqual(found, s.steps[next]):
			next++
		case repeated:
		case next < len(s.steps):
			return i + 1, current, s.steps[next]
		default:
			return i + 1, current, nil
		}
	}

	if next < len(s.steps) {
		return len(steps) + 1, nil, s.steps[next]
	}

	return 0, nil, nil
}

// plain returns a step in the form that jobShape has it.
func (s *jobShape) plain(current map[string]any) map[string]any {
	current = maps.Clone(current)
	delete(current, "name")

	if action, ok := current["uses"].(string); ok {
		current["uses"], _, _ = strings.Cut(action, "@")
	}

	if script, ok := current["run"].(string); ok && s.tested != "" && strings.Contains(script, s.tested) {
		current["run"] = s.tested
	}

	return current
}

func shown(current map[string]any) string {
	if current == nil {
		return "missing"
	}

	return fmt.Sprint(current)
}

func stepsOf(job map[string]any) []map[string]any {
	items, _ := job["steps"].([]any)
	steps := make([]map[string]any, len(items))

	for i, item := range items {
		steps[i], _ = item.(map[string]any)
	}

	return steps
}

func runnersOf(job map[string]any) []any {
	strategy, _ := job["strategy"].(map[string]any)
	matrix, _ := strategy["matrix"].(map[string]any)

	if runners, _ := matrix["os"].([]any); job["runs-on"] == eachRunner && len(runners) > 0 {
		return runners
	}

	return []any{job["runs-on"]}
}
