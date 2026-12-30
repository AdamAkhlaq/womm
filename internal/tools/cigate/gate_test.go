// Package cigate holds only tests. They fail when an edit to the workflows
// would let a pull request merge although one of its checks did not pass.
package cigate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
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

var (
	expression = regexp.MustCompile(`(?s)\$\{\{.*\}\}`)
	eventTitle = regexp.MustCompile(`(?i)pull_request\s*(\.\s*title|\[\s*['"]title)|github_event_path|github\s*\.\s*event_path`)
)

// jobNames is all that is read of a workflow other than ci.yml, so that such a
// workflow may use any form GitHub accepts for the rest.
type jobNames struct {
	Jobs map[string]struct {
		Name string `yaml:"name"`
	} `yaml:"jobs"`
}

type workflow struct {
	On          any               `yaml:"on"`
	Concurrency concurrency       `yaml:"concurrency"`
	Env         map[string]string `yaml:"env"`
	Defaults    defaults          `yaml:"defaults"`
	Jobs        map[string]job    `yaml:"jobs"`
}

type concurrency struct {
	Group            string `yaml:"group"`
	CancelInProgress string `yaml:"cancel-in-progress"`
}

// UnmarshalYAML accepts the short form, a group alone, so that checkRuns can say
// what to write in its place.
func (c *concurrency) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*c = concurrency{Group: node.Value}

		return nil
	}

	type plain concurrency

	return node.Decode((*plain)(c))
}

type defaults struct {
	Run struct {
		Shell            string `yaml:"shell"`
		WorkingDirectory string `yaml:"working-directory"`
	} `yaml:"run"`
}

type job struct {
	Name            string            `yaml:"name"`
	If              string            `yaml:"if"`
	Needs           names             `yaml:"needs"`
	ContinueOnError yaml.Node         `yaml:"continue-on-error"`
	Strategy        strategy          `yaml:"strategy"`
	RunsOn          any               `yaml:"runs-on"`
	Env             map[string]string `yaml:"env"`
	Defaults        defaults          `yaml:"defaults"`
	Steps           []step            `yaml:"steps"`
}

type strategy struct {
	ContinueOnError yaml.Node `yaml:"continue-on-error"`
	Matrix          any       `yaml:"matrix"`
}

// UnmarshalYAML accepts an expression in place of the whole strategy. GitHub
// has no continue-on-error there, so the expression cannot hide a failure.
func (s *strategy) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return nil
	}

	type plain strategy

	return node.Decode((*plain)(s))
}

type step struct {
	Name             string            `yaml:"name"`
	If               string            `yaml:"if"`
	ContinueOnError  yaml.Node         `yaml:"continue-on-error"`
	Shell            string            `yaml:"shell"`
	WorkingDirectory string            `yaml:"working-directory"`
	Env              map[string]string `yaml:"env"`
	Run              string            `yaml:"run"`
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
		t.Fatalf("the %s job has %d steps, want 1, the script this test runs: put any other work in a job that it needs", gateJob, len(gate.Steps))
	}

	script := gate.Steps[0].Run

	expect := func(name, event, needs string, want bool) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got, _ := runScript(t, script, "EVENT="+event, "NEEDS="+needs); got != want {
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

// TestTitleScript runs the script of the title job with stand-ins for gh and
// go, so it needs neither the network nor a token.
func TestTitleScript(t *testing.T) {
	t.Parallel()

	var scripts []string

	for _, current := range parse(t, readWorkflows(t)[gateFile]).Jobs[titleJob].Steps {
		if current.Run != "" {
			scripts = append(scripts, current.Run)
		}
	}

	if len(scripts) != 1 {
		t.Fatalf("the %s job has %d steps with a script, want 1, the one this test runs: put the title check in one step and any other work in a job of its own that %s needs", titleJob, len(scripts), gateJob)
	}

	const (
		title   = "feat: x ##[debug]the"
		readsIt = `gh() { [ "$*" = "api repos/o/r/pulls/7 --jq .title" ] && printf '%s\n' "$TITLE"; }` + "\n"
		fails   = "gh() { echo '{}'; return 1; }\n"
		accepts = `go() { [ "$*" = "run ./internal/tools/prtitle" ] && [ "$PR_TITLE" = "$TITLE" ]; }` + "\n"
		rejects = "go() { return 1; }\n"
	)

	tests := []struct {
		name, gh, prtitle string
		want              bool
	}{
		{"valid title", readsIt, accepts, true},
		{"invalid title", readsIt, rejects, false},
		{"title not read", fails, "go() { :; }\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			passed, output := runScript(t, tt.gh+tt.prtitle+scripts[0], "GITHUB_REPOSITORY=o/r", "PR_NUMBER=7", "TITLE="+title)
			if passed != tt.want {
				t.Errorf("the script of the %s job passed: %t, want %t", titleJob, passed, tt.want)
			}

			if strings.Contains(output, "##[") {
				t.Errorf("the script of the %s job prints the raw title, and the runner would obey a command in it: leave printing to prtitle", titleJob)
			}
		})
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
    name: test (${{ matrix.os }})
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
		{"second job shown as required", "    name: test (${{ matrix.os }})\n", "    name: required\n", "give it another name"},
		{"job shown as required by an expression", "    name: test (${{ matrix.os }})\n", "    name: ${{ 'required' }}\n", "give it another name"},
		{"job shown as required by a matrix", "    name: test (${{ matrix.os }})\n", "    name: ${{ matrix.n }}\n    strategy:\n      matrix:\n        n: [required]\n", "give it another name"},
		{"job shown as required in part by an expression", "    name: test (${{ matrix.os }})\n", "    name: re${{ matrix.n }}red\n", "give it another name"},
		{"job shown as required in capitals", "    name: test (${{ matrix.os }})\n", "    name: REQUIRED\n", "give it another name"},
		{"job key in another case", "  title:\n", "  Required: {}\n  title:\n", "give it another name"},
		{"job shown in part as required in capitals", "    name: test (${{ matrix.os }})\n", "    name: Re${{ matrix.n }}\n", "give it another name"},
		{"job shown as required and a space", "    name: test (${{ matrix.os }})\n", "    name: 'required '\n", "give it another name"},
		{"empty continue-on-error on a job", "  test:\n", "  test:\n    continue-on-error:\n", "the test job sets continue-on-error"},
		{"null continue-on-error on a step", "        run: run-tests\n", "        run: run-tests\n        continue-on-error: ~\n", "of the test job sets continue-on-error"},
		{"continue-on-error in strategy", "  test:\n", "  test:\n    strategy:\n      continue-on-error: true\n", "the strategy of the test job sets continue-on-error"},
		{"start-up file for every job", "defaults:\n", "env:\n  BASH_ENV: other.sh\ndefaults:\n", "the workflow sets BASH_ENV"},
		{"start-up file for a job", "  test:\n", "  test:\n    env:\n      BASH_ENV: other.sh\n", "the test job sets BASH_ENV"},
		{"shell options for a step", "        run: run-tests\n", "        run: run-tests\n        env:\n          SHELLOPTS: noexec\n", "of the test job sets SHELLOPTS"},
		{"flags for go for every job", "defaults:\n", "env:\n  GOFLAGS: -short\ndefaults:\n", "the workflow sets GOFLAGS"},
		{"flags for go for a job", "  test:\n", "  test:\n    env:\n      GOFLAGS: -short\n", "the test job sets GOFLAGS"},
		{"flags for go for a step", "        run: run-tests\n", "        run: run-tests\n        env:\n          GOFLAGS: -short\n", "of the test job sets GOFLAGS"},
		{"settings file for go", "  test:\n", "  test:\n    env:\n      GOENV: other\n", "the test job sets GOENV"},
		{"workspace for go", "  test:\n", "  test:\n    env:\n      GOWORK: other\n", "the test job sets GOWORK"},
		{"settings for the race detector", "  test:\n", "  test:\n    env:\n      GORACE: exitcode=0\n", "the test job sets GORACE"},
		{"home with a settings file for go", "defaults:\n", "env:\n  HOME: other\ndefaults:\n", "the workflow sets HOME"},
		{"folder with a settings file for go", "  test:\n", "  test:\n    env:\n      XDG_CONFIG_HOME: other\n", "the test job sets XDG_CONFIG_HOME"},
		{"go's own folder with a settings file", "  test:\n", "  test:\n    env:\n      GOROOT: other\n", "the test job sets GOROOT"},
		{"function in place of go", "  test:\n", "  test:\n    env:\n      BASH_FUNC_go%%: '() { :; }'\n", "the test job sets BASH_FUNC_go%%"},
		{"another go", "  test:\n", "  test:\n    env:\n      PATH: other\n", "the test job sets PATH"},
		{"second document", "        run: check-needs\n", "        run: check-needs\n---\njobs: {}\n", "more than one YAML document"},
		{"title from the event by index", "check-title", "PR_TITLE=\"${{ github.event.pull_request['title'] }}\" check-title", "read the title from the GitHub API"},
		{"title from the event file", "check-title", "PR_TITLE=$(jq -r .pull_request.title $GITHUB_EVENT_PATH) check-title", "read the title from the GitHub API"},
		{"title from the event file by context", "check-title", "check-title ${{ github.event_path }}", "read the title from the GitHub API"},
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
		{"short concurrency", "concurrency:\n  group: ci-${{ github.event.pull_request.number || github.sha }}\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n", "concurrency: ci\n", `has the group "ci" and cancel-in-progress "": write it as`},
		{"no concurrency", "cancel-in-progress: ${{ github.event_name == 'pull_request' }}", "cancel-in-progress: false", "concurrency"},
		{"title from the event", "check-title", "PR_TITLE='${{ github.event.pull_request.title }}' check-title", "read the title from the GitHub API"},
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

	for _, other := range []string{"required: {}", "other: {name: \"${{ 'required' }}\"}", "other: {name: 'required '}", "Required: {}", "other: {name: REQUIRED}"} {
		t.Run("another workflow with "+other, func(t *testing.T) {
			t.Parallel()

			problems := checkWorkflows(map[string][]byte{
				gateFile:    []byte(sound),
				"other.yml": []byte("on: [push]\njobs:\n  " + other + "\n"),
			})
			if len(problems) != 1 || !strings.Contains(problems[0], "other.yml") {
				t.Errorf("problems %q, want one about other.yml", problems)
			}
		})
	}

	for name, other := range map[string]string{
		"short concurrency":           "on: push\nconcurrency: release\njobs:\n  build: {}\n",
		"short concurrency on a job":  "on: push\njobs:\n  build:\n    concurrency: release\n",
		"strategy from an expression": "on: push\njobs:\n  build:\n    strategy: ${{ fromJSON(needs.plan.outputs.strategy) }}\n",
	} {
		t.Run("another workflow with "+name, func(t *testing.T) {
			t.Parallel()

			if problems := checkWorkflows(map[string][]byte{gateFile: []byte(sound), "other.yml": []byte(other)}); len(problems) > 0 {
				t.Errorf("a valid workflow was rejected: %q", problems)
			}
		})
	}

	t.Run("strategy from an expression", func(t *testing.T) {
		t.Parallel()

		valid := strings.Replace(sound, "  test:\n", "  test:\n    strategy: ${{ fromJSON(needs.title.outputs.strategy) }}\n", 1)
		if problems := checkWorkflows(map[string][]byte{gateFile: []byte(valid)}); len(problems) > 0 {
			t.Errorf("a valid workflow was rejected: %q", problems)
		}
	})
}

// checkWorkflows takes the content of each workflow by file name.
func checkWorkflows(files map[string][]byte) []string {
	var problems []string

	for _, file := range slices.Sorted(maps.Keys(files)) {
		var flow jobNames
		if err := readDocument(files[file], &flow); err != nil {
			problems = append(problems, unreadable(file, err))

			continue
		}

		for _, name := range slices.Sorted(maps.Keys(flow.Jobs)) {
			if (file != gateFile || name != gateJob) && mayShowAsGate(name, flow.Jobs[name].Name) {
				problems = append(problems, fmt.Sprintf(
					"%s: the %s job is or could be shown as %q, which is the check the ruleset on main requires, so it could stand in for the real one: give it another name",
					file, name, gateJob))
			}
		}
	}

	content, ok := files[gateFile]
	if !ok {
		return append(problems, gateFile+" is missing: restore it, because its required job is what the ruleset on main requires")
	}

	return append(problems, checkGate(content)...)
}

func unreadable(file string, err error) string {
	return fmt.Sprintf("%s cannot be read as a workflow, correct it: %v", file, err)
}

func checkGate(content []byte) []string {
	var flow workflow
	if err := readDocument(content, &flow); err != nil {
		return []string{unreadable(gateFile, err)}
	}

	problems := checkRuns(&flow)

	if eventTitle.Match(content) {
		problems = append(problems, gateFile+" reads the pull request title from the event, which is out of date when an old run is re-run: read the title from the GitHub API")
	}

	gate, ok := flow.Jobs[gateJob]
	if !ok {
		return append(problems, fmt.Sprintf("%s has no job called %s: restore it, because the ruleset on main requires it", gateFile, gateJob))
	}

	problems = append(problems, checkGateJob(&gate)...)
	problems = append(problems, checkSettings("the workflow", nil, "", flow.Env)...)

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
			"%s: concurrency has the group %q and cancel-in-progress %q: write it as a group of %q and a cancel-in-progress of %q, so that a run started by a title edit cancels the run that read the old title",
			gateFile, flow.Concurrency.Group, flow.Concurrency.CancelInProgress, wantConcurrency.Group, wantConcurrency.CancelInProgress))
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
	problems := checkSettings(fmt.Sprintf("the %s job", name), &current.ContinueOnError, current.Defaults.Run.Shell, current.Env)
	problems = append(problems, checkSettings(fmt.Sprintf("the strategy of the %s job", name), &current.Strategy.ContinueOnError, "", nil)...)

	for i := range current.Steps {
		where := fmt.Sprintf("step %d (%q) of the %s job", i+1, current.Steps[i].Name, name)
		problems = append(problems, checkSettings(where, &current.Steps[i].ContinueOnError, current.Steps[i].Shell, current.Steps[i].Env)...)
	}

	return problems
}

func checkSettings(where string, continueOnError *yaml.Node, shell string, env map[string]string) []string {
	var problems []string

	// A node tells an empty value, which is refused, from a missing one.
	if continueOnError != nil && !continueOnError.IsZero() {
		problems = append(problems, fmt.Sprintf("%s: %s sets continue-on-error, so its failure would count as a success: remove it", gateFile, where))
	}

	if shell != "" && shell != "bash" {
		problems = append(problems, fmt.Sprintf("%s: %s sets shell %q, which may not stop at a failed command: remove it, so that the default bash is used", gateFile, where, shell))
	}

	for _, variable := range slices.Sorted(maps.Keys(env)) {
		if variable == "BASH_ENV" || variable == "SHELLOPTS" || strings.HasPrefix(variable, "BASH_FUNC_") {
			problems = append(problems, fmt.Sprintf("%s: %s sets %s, which changes how bash runs every script and can hide a failure: remove it", gateFile, where, variable))
		}
	}

	// Go reads settings from files below HOME, XDG_CONFIG_HOME and GOROOT too.
	for _, variable := range []string{"GOFLAGS", "GOENV", "GOWORK", "GORACE", "GOROOT", "HOME", "XDG_CONFIG_HOME", "PATH"} {
		if _, set := env[variable]; set {
			problems = append(problems, fmt.Sprintf("%s: %s sets %s, which can change what every go command does, such as which tests it runs or whether a race fails them: remove it", gateFile, where, variable))
		}
	}

	return problems
}

// mayShowAsGate treats an expression in a job's name as any text at all, and
// ignores case so that nothing rests on how GitHub compares names.
func mayShowAsGate(key, name string) bool {
	shown := strings.ToLower(strings.TrimSpace(shownName(key, name)))

	span := expression.FindStringIndex(shown)
	if span == nil {
		return shown == gateJob
	}

	before, after := strings.TrimSpace(shown[:span[0]]), strings.TrimSpace(shown[span[1]:])

	return len(before)+len(after) <= len(gateJob) && strings.HasPrefix(gateJob, before) && strings.HasSuffix(gateJob, after)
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

func runScript(t *testing.T, script string, env ...string) (passed bool, output string) {
	t.Helper()

	// These are the options GitHub gives bash when a workflow names it as the shell.
	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script) //nolint:gosec // the script comes from this repository's own workflow
	cmd.Env = append(os.Environ(), env...)

	combined, err := cmd.CombinedOutput()
	t.Logf("output: %q", combined)

	if _, failed := errors.AsType[*exec.ExitError](err); err != nil && !failed {
		t.Fatalf("run the script: %v", err)
	}

	return err == nil, string(combined)
}

// readDocument refuses a second document, which nothing here would check.
func readDocument(content []byte, into any) error {
	loader, err := yaml.NewLoader(bytes.NewReader(content))
	if err != nil {
		return err
	}

	if err := loader.Load(into); err != nil {
		return err
	}

	var second yaml.Node
	if err := loader.Load(&second); !errors.Is(err, io.EOF) {
		return errors.New("it holds more than one YAML document")
	}

	return nil
}

func parse(t *testing.T, content []byte) *workflow {
	t.Helper()

	var flow workflow
	if err := readDocument(content, &flow); err != nil {
		t.Fatal(unreadable(gateFile, err))
	}

	return &flow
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
