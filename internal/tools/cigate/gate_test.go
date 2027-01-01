// Package cigate holds only tests. They fail when an edit to the workflows
// would let a pull request merge although one of its checks did not pass.
package cigate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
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

var expression = regexp.MustCompile(`(?s)\$\{\{.*\}\}`)

// job is what the tests that run scripts read of a job.
type job struct {
	Needs    []string `yaml:"needs"`
	Strategy struct {
		Matrix struct {
			Include []entry `yaml:"include"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
	Steps []step `yaml:"steps"`
}

// entry is one of the jobs that the matrix of the test job makes.
type entry struct {
	OS   string `yaml:"os"`
	Part string `yaml:"part"`
}

type step struct {
	Name string `yaml:"name"`
	If   string `yaml:"if"`
	Run  string `yaml:"run"`
}

func TestGateSeesEveryJob(t *testing.T) {
	t.Parallel()

	documents := readDocuments(t)
	for _, problem := range checkGate(documents) {
		t.Error(problem)
	}

	if t.Failed() {
		return
	}

	jobs, _ := documents[gateFile]["jobs"].(map[string]any)
	gate, _ := jobs[gateJob].(map[string]any)

	gate["name"] = "gate"
	if problems := checkGate(documents); len(problems) != 1 || !strings.Contains(problems[0], "remove its name") {
		t.Errorf("problems %q, want one about the name of the %s job", problems, gateJob)
	}

	delete(gate, "name")

	jobs["more"] = map[string]any{}
	if problems := checkGate(documents); len(problems) != 1 || !strings.Contains(problems[0], `add "more" to its needs`) {
		t.Errorf("problems %q, want one about a job that is not needed", problems)
	}

	delete(jobs, "more")

	for _, other := range []string{
		"required: {}", "Required: {}", "a: {name: required}", "a: {name: REQUIRED}", "a: {name: 'required '}", "a: {name: \"${{ 'required' }}\"}",
		"a: {name: '${{ matrix.n }}'}", "a: {name: 're${{ matrix.n }}red'}", "a: {name: 'Re${{ matrix.n }}'}",
	} {
		var document map[string]any
		if err := readDocument([]byte("jobs: {"+other+"}"), &document); err != nil {
			t.Fatal(err)
		}

		documents["other.yml"] = document
		if problems := checkGate(documents); len(problems) != 1 || !strings.Contains(problems[0], "other.yml") {
			t.Errorf("%s: problems %q, want one about other.yml", other, problems)
		}
	}
}

// checkGate checks that the required job needs every other job, and that nothing
// else can be taken for it.
func checkGate(documents map[string]map[string]any) []string {
	var problems []string

	for _, file := range slices.Sorted(maps.Keys(documents)) {
		jobs, _ := documents[file]["jobs"].(map[string]any)
		gate, _ := jobs[gateJob].(map[string]any)
		needs, _ := gate["needs"].([]any)

		for _, key := range slices.Sorted(maps.Keys(jobs)) {
			current, _ := jobs[key].(map[string]any)
			name, _ := current["name"].(string)

			switch isGate := file == gateFile && key == gateJob; {
			case isGate && shownName(key, name) != gateJob:
				problems = append(problems, fmt.Sprintf("%s: the %s job is shown as %q, but the ruleset on main looks for %q: remove its name", file, key, name, gateJob))
			case !isGate && mayShowAsGate(key, name):
				problems = append(problems, fmt.Sprintf(
					"%s: the %s job is or could be shown as %q, which is the check the ruleset on main requires, so it could stand in for the real one: give it another name", file, key, gateJob))
			case !isGate && file == gateFile && !slices.Contains(needs, any(key)):
				problems = append(problems, fmt.Sprintf("%s: a pull request could merge while the %s job fails, because the %s job does not need it: add %q to its needs", file, key, gateJob, key))
			}
		}
	}

	return problems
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

	gate := jobsOf(t)[gateJob]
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

	for _, current := range jobsOf(t)[titleJob].Steps {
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

// jobsOf returns the jobs of ci.yml.
func jobsOf(t *testing.T) map[string]job {
	t.Helper()

	var flow struct {
		Jobs map[string]job `yaml:"jobs"`
	}

	if err := readDocument(readFile(t, ".github", "workflows", gateFile), &flow); err != nil {
		t.Fatalf("%s cannot be read as a workflow, correct it: %v", gateFile, err)
	}

	return flow.Jobs
}

// readDocuments returns every workflow and womm.yml by file name.
func readDocuments(t *testing.T) map[string]map[string]any {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(repositoryRoot(t), ".github", "workflows", "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}

	documents := map[string]map[string]any{configFile: document(t, configFile)}
	for _, path := range paths {
		documents[filepath.Base(path)] = document(t, ".github", "workflows", filepath.Base(path))
	}

	return documents
}

func document(t *testing.T, path ...string) map[string]any {
	t.Helper()

	var found map[string]any
	if err := readDocument(readFile(t, path...), &found); err != nil {
		t.Fatalf("%s cannot be read, correct it: %v", filepath.Join(path...), err)
	}

	return found
}

// readFile reads a file by its path from the top of the repository.
func readFile(t *testing.T, path ...string) []byte {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), filepath.Join(path...)))
	if err != nil {
		t.Fatalf("read a file that these tests check: %v", err)
	}

	return content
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
