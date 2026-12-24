// Package cigate holds only tests. They fail when an edit to the workflows
// would let a pull request merge although one of its checks did not pass.
package cigate

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

const (
	gateFile = "ci.yml"
	gateJob  = "required"
	titleJob = "title"
)

type workflow struct {
	On          any            `yaml:"on"`
	Concurrency concurrency    `yaml:"concurrency"`
	Defaults    defaults       `yaml:"defaults"`
	Jobs        map[string]job `yaml:"jobs"`
}

type concurrency struct {
	Group            string `yaml:"group"`
	CancelInProgress string `yaml:"cancel-in-progress"`
}

type defaults struct {
	Run struct {
		Shell string `yaml:"shell"`
	} `yaml:"run"`
}

type job struct {
	Name            string   `yaml:"name"`
	If              string   `yaml:"if"`
	Needs           names    `yaml:"needs"`
	ContinueOnError any      `yaml:"continue-on-error"`
	Defaults        defaults `yaml:"defaults"`
	Steps           []step   `yaml:"steps"`
}

type step struct {
	Name            string            `yaml:"name"`
	If              string            `yaml:"if"`
	ContinueOnError any               `yaml:"continue-on-error"`
	Shell           string            `yaml:"shell"`
	Env             map[string]string `yaml:"env"`
	Run             string            `yaml:"run"`
}

// names is a list that GitHub also accepts as a single string.
type names []string

func (n *names) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*n = names{node.Value}

		return nil
	}

	return node.Decode((*[]string)(n))
}

func TestWorkflowsKeepTheGateClosed(t *testing.T) {
	t.Parallel()

	for _, problem := range checkWorkflows(readWorkflows(t)) {
		t.Error(problem)
	}
}

// TestRequiredScript runs the script itself, because the ways to weaken it
// cannot be listed by looking at its text.
func TestRequiredScript(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("jq"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("jq is not installed on this runner, so the script of the required job was not tested: install jq in the test job")
		}

		t.Skip("jq is not installed, so the script of the required job is not tested here: install jq to run this test")
	}

	gate := parse(t, readWorkflows(t)[gateFile]).Jobs[gateJob]
	if len(gate.Steps) != 1 {
		t.Fatalf("the %s job has %d steps, want 1", gateJob, len(gate.Steps))
	}

	script := gate.Steps[0].Run

	expect := func(name, event, needs string, want bool) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := runScript(t, script, event, needs); got != want {
				t.Errorf("the script of the %s job passed: %t, want %t, for a %s event with needs %s", gateJob, got, want, event, needs)
			}
		})
	}

	expect("all succeeded on a pull request", "pull_request", needsJSON(gate.Needs, "", ""), true)
	expect("all succeeded on a push", "push", needsJSON(gate.Needs, "", ""), true)
	expect("no jobs", "pull_request", "{}", false)
	expect("no value", "pull_request", "", false)

	for _, name := range gate.Needs {
		for _, result := range []string{"failure", "cancelled", "skipped"} {
			for _, event := range []string{"pull_request", "push"} {
				allowed := name == titleJob && result == "skipped" && event == "push"
				expect(name+" "+result+" on "+event, event, needsJSON(gate.Needs, name, result), allowed)
			}
		}
	}
}

func TestCheckWorkflowsFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const sound = `
on:
  pull_request:
    types: [opened, synchronize, reopened, edited]
  push:
    branches: [main]
concurrency:
  group: ci-${{ github.event.pull_request.number || github.sha }}
  cancel-in-progress: ${{ github.event_name == 'pull_request' }}
defaults:
  run:
    shell: bash
jobs:
  title:
    steps:
      - run: check-title
  test:
    steps:
      - name: Test
        run: run-tests
  required:
    if: always()
    needs: [title, test]
    steps:
      - env:
          EVENT: ${{ github.event_name }}
          NEEDS: ${{ toJSON(needs) }}
        run: check-needs
`

	if problems := checkWorkflows(map[string][]byte{gateFile: []byte(sound)}); len(problems) > 0 {
		t.Fatalf("the sound workflow was rejected: %q", problems)
	}

	tests := []struct {
		name, old, replacement, want string
	}{
		{"job not needed", "needs: [title, test]", "needs: [title]", `add "test" to the needs list`},
		{"single need", "needs: [title, test]", "needs: title", `add "test" to the needs list`},
		{"no needs", "    needs: [title, test]\n", "", `add "title" to the needs list`},
		{"no gate", "  required:\n", "  gate:\n", "has no job called required"},
		{"gate renamed", "    if: always()\n", "    if: always()\n    name: gate\n", "is shown as"},
		{"gate without if", "    if: always()\n", "", "if: always()"},
		{"gate with another if", "always()", "success()", "if: always()"},
		{"gate with a second step", "        run: check-needs\n", "        run: check-needs\n      - run: other\n", "exactly one step"},
		{"gate step with if", "        run: check-needs\n", "        run: check-needs\n        if: github.actor != 'someone'\n", "must not have an if"},
		{"gate reads other needs", "toJSON(needs)", "toJSON(needs.test)", "env"},
		{"gate reads another event", "EVENT: ${{ github.event_name }}", "EVENT: push", "env"},
		{"second job shown as required", "  test:\n", "  test:\n    name: required\n", "give it another name"},
		{"job allowed to fail", "  test:\n", "  test:\n    continue-on-error: true\n", "the test job sets continue-on-error"},
		{"job allowed to fail by expression", "  test:\n", "  test:\n    continue-on-error: ${{ matrix.new }}\n", "the test job sets continue-on-error"},
		{"gate allowed to fail", "    if: always()\n", "    if: always()\n    continue-on-error: true\n", "the required job sets continue-on-error"},
		{"step allowed to fail", "        run: run-tests\n", "        run: run-tests\n        continue-on-error: true\n", `step 1 ("Test") of the test job sets continue-on-error`},
		{"no default shell", "defaults:\n  run:\n    shell: bash\n", "", "defaults.run.shell"},
		{"job with another shell", "  test:\n", "  test:\n    defaults:\n      run:\n        shell: sh\n", `the test job sets shell "sh"`},
		{"step with another shell", "        run: run-tests\n", "        run: run-tests\n        shell: bash {0}\n", `sets shell "bash {0}"`},
		{"not run on pull requests", "  pull_request:\n    types: [opened, synchronize, reopened, edited]\n", "", "on is"},
		{"not run on a title edit", ", edited]", "]", "on is"},
		{"path filter", "    types:", "    paths: ['**.go']\n    types:", "on is"},
		{"not run on main", "  push:\n    branches: [main]\n", "", "on is"},
		{"run on every push", "    branches: [main]\n", "", "on is"},
		{"another event", "  push:\n", "  workflow_dispatch:\n  push:\n", "on is"},
		{"no concurrency", "cancel-in-progress: ${{ github.event_name == 'pull_request' }}", "cancel-in-progress: false", "concurrency"},
		{"title from the event", "check-title", "PR_TITLE='${{ github.event.pull_request.title }}' check-title", "github.event.pull_request.title"},
		{"not a workflow", "jobs:\n", "jobs: none\nother:\n", "cannot be read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if strings.Count(sound, tt.old) != 1 {
				t.Fatalf("%q must appear exactly once in the sound workflow", tt.old)
			}

			broken := strings.Replace(sound, tt.old, tt.replacement, 1)

			problems := checkWorkflows(map[string][]byte{gateFile: []byte(broken)})
			if len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems %q, want one containing %q", problems, tt.want)
			}
		})
	}

	t.Run("required job in another workflow", func(t *testing.T) {
		t.Parallel()

		problems := checkWorkflows(map[string][]byte{
			gateFile:    []byte(sound),
			"other.yml": []byte("on: [push]\njobs:\n  required:\n    steps:\n      - run: other\n"),
		})
		if len(problems) != 1 || !strings.Contains(problems[0], "other.yml") {
			t.Errorf("problems %q, want one about other.yml", problems)
		}
	})
}

// checkWorkflows takes the content of each workflow by file name.
func checkWorkflows(files map[string][]byte) []string {
	var problems []string

	for _, file := range slices.Sorted(maps.Keys(files)) {
		var flow workflow
		if err := yaml.Unmarshal(files[file], &flow); err != nil {
			problems = append(problems, fmt.Sprintf("%s cannot be read as a workflow, correct it: %v", file, err))

			continue
		}

		for _, name := range slices.Sorted(maps.Keys(flow.Jobs)) {
			if shownName(name, flow.Jobs[name].Name) == gateJob && (file != gateFile || name != gateJob) {
				problems = append(problems, fmt.Sprintf(
					"%s: the %s job is shown as %q, which is the check the ruleset on main requires, so it could stand in for the real one: give it another name",
					file, name, gateJob))
			}
		}

		if file == gateFile {
			problems = append(problems, checkGate(&flow)...)

			if bytes.Contains(files[file], []byte("github.event.pull_request.title")) {
				problems = append(problems, gateFile+" uses github.event.pull_request.title, which is out of date when an old run is re-run: read the title from the GitHub API")
			}
		}
	}

	if _, ok := files[gateFile]; !ok {
		problems = append(problems, gateFile+" is missing: restore it, because its required job is what the ruleset on main requires")
	}

	return problems
}

func checkGate(flow *workflow) []string {
	problems := checkRuns(flow)

	gate, ok := flow.Jobs[gateJob]
	if !ok {
		return append(problems, fmt.Sprintf("%s has no job called %s: restore it, because the ruleset on main requires it", gateFile, gateJob))
	}

	problems = append(problems, checkGateJob(&gate)...)

	for _, name := range slices.Sorted(maps.Keys(flow.Jobs)) {
		if name != gateJob && !slices.Contains(gate.Needs, name) {
			problems = append(problems, fmt.Sprintf(
				"%s: the %s job does not need the %s job, so a pull request could merge while %s fails: add %q to the needs list of %s",
				gateFile, gateJob, name, name, name, gateJob))
		}

		current := flow.Jobs[name]
		problems = append(problems, checkFailuresCount(name, &current)...)
	}

	return problems
}

// checkRuns checks when the workflow runs and what a new run cancels.
func checkRuns(flow *workflow) []string {
	var problems []string

	wantOn := map[string]any{
		"pull_request": map[string]any{"types": []any{"opened", "synchronize", "reopened", "edited"}},
		"push":         map[string]any{"branches": []any{"main"}},
	}
	if !reflect.DeepEqual(flow.On, wantOn) {
		problems = append(problems, fmt.Sprintf(
			"%s: on is %v, want %v: restore it. A title edit must start a new run, a path filter would leave the required check unreported, "+
				"and a push run accepts a skipped title check, so it must never cover a work branch. If another event is really needed, check what the %s job accepts for it, then change this test",
			gateFile, flow.On, wantOn, gateJob))
	}

	wantConcurrency := concurrency{
		Group:            "ci-${{ github.event.pull_request.number || github.sha }}",
		CancelInProgress: "${{ github.event_name == 'pull_request' }}",
	}
	if flow.Concurrency != wantConcurrency {
		problems = append(problems, fmt.Sprintf(
			"%s: concurrency is %+v, want %+v: restore it, so that a run started by a title edit cancels the run that read the old title",
			gateFile, flow.Concurrency, wantConcurrency))
	}

	if flow.Defaults.Run.Shell != "bash" {
		problems = append(problems, gateFile+": defaults.run.shell must be bash: without it GitHub does not set pipefail, and a failure inside a pipe passes")
	}

	return problems
}

func checkGateJob(gate *job) []string {
	var problems []string

	if shown := shownName(gateJob, gate.Name); shown != gateJob {
		problems = append(problems, fmt.Sprintf("%s: the %s job is shown as %q, but the ruleset on main looks for %q: remove its name", gateFile, gateJob, shown, gateJob))
	}

	if gate.If != "always()" {
		problems = append(problems, fmt.Sprintf(
			"%s: the %s job must have `if: always()`: otherwise it is skipped when another job fails, and GitHub counts a skipped check as passed", gateFile, gateJob))
	}

	if len(gate.Steps) != 1 {
		return append(problems, fmt.Sprintf("%s: the %s job must have exactly one step, the script that this package tests: put any other work in a job that it needs", gateFile, gateJob))
	}

	check := gate.Steps[0]

	if check.If != "" {
		problems = append(problems, fmt.Sprintf("%s: the step of the %s job must not have an if: the job passes when the step is skipped, so remove it", gateFile, gateJob))
	}

	wantEnv := map[string]string{"EVENT": "${{ github.event_name }}", "NEEDS": "${{ toJSON(needs) }}"}
	if !maps.Equal(check.Env, wantEnv) {
		problems = append(problems, fmt.Sprintf("%s: the env of the %s job's step is %v, want %v: restore it, so that the script judges the real results", gateFile, gateJob, check.Env, wantEnv))
	}

	return problems
}

// checkFailuresCount checks that a failed command in a job fails the job.
func checkFailuresCount(name string, current *job) []string {
	problems := checkSettings(fmt.Sprintf("the %s job", name), current.ContinueOnError, current.Defaults.Run.Shell)

	for i := range current.Steps {
		where := fmt.Sprintf("step %d (%q) of the %s job", i+1, current.Steps[i].Name, name)
		problems = append(problems, checkSettings(where, current.Steps[i].ContinueOnError, current.Steps[i].Shell)...)
	}

	return problems
}

func checkSettings(where string, continueOnError any, shell string) []string {
	var problems []string

	if continueOnError != nil {
		problems = append(problems, fmt.Sprintf("%s: %s sets continue-on-error, so its failure would count as a success: remove it", gateFile, where))
	}

	if shell != "" && shell != "bash" {
		problems = append(problems, fmt.Sprintf("%s: %s sets shell %q, which may not stop at a failed command: remove it, so that the default bash is used", gateFile, where, shell))
	}

	return problems
}

// shownName is the name of the check that GitHub reports for a job.
func shownName(key, name string) string {
	if name == "" {
		return key
	}

	return name
}

func needsJSON(jobs []string, changed, result string) string {
	entries := make([]string, 0, len(jobs))

	for _, name := range jobs {
		current := "success"
		if name == changed {
			current = result
		}

		entries = append(entries, fmt.Sprintf(`%q: {"result": %q, "outputs": {}}`, name, current))
	}

	return "{" + strings.Join(entries, ", ") + "}"
}

func runScript(t *testing.T, script, event, needs string) bool {
	t.Helper()

	// These are the options GitHub gives bash when a workflow names it as the shell.
	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script) //nolint:gosec // the script comes from this repository's own workflow
	cmd.Env = append(os.Environ(), "EVENT="+event, "NEEDS="+needs)

	output, err := cmd.CombinedOutput()
	t.Logf("output: %s", output)

	if _, failed := errors.AsType[*exec.ExitError](err); err != nil && !failed {
		t.Fatalf("run the script: %v", err)
	}

	return err == nil
}

func parse(t *testing.T, content []byte) workflow {
	t.Helper()

	var flow workflow
	if err := yaml.Unmarshal(content, &flow); err != nil {
		t.Fatalf("read %s: %v", gateFile, err)
	}

	return flow
}

func readWorkflows(t *testing.T) map[string][]byte {
	t.Helper()

	folder := os.DirFS(filepath.Join(repositoryRoot(t), ".github", "workflows"))

	entries, err := fs.ReadDir(folder, ".")
	if err != nil {
		t.Fatal(err)
	}

	files := map[string][]byte{}

	for _, entry := range entries {
		if extension := filepath.Ext(entry.Name()); extension != ".yml" && extension != ".yaml" {
			continue
		}

		content, err := fs.ReadFile(folder, entry.Name())
		if err != nil {
			t.Fatal(err)
		}

		files[entry.Name()] = content
	}

	return files
}

// repositoryRoot walks up from the package's folder, which is where go test
// runs a test, to the folder that holds go.mod.
func repositoryRoot(t *testing.T) string {
	t.Helper()

	start, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	for folder := start; ; folder = filepath.Dir(folder) {
		if _, err := os.Stat(filepath.Join(folder, "go.mod")); err == nil {
			return folder
		}

		if folder == filepath.Dir(folder) {
			t.Fatalf("no go.mod in %s or any folder above it: run this test from a checkout of the repository", start)
		}
	}
}
