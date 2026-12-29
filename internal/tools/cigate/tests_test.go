package cigate

import (
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	testJob         = "test"
	testFlags       = "-race -shuffle=on -timeout 7m"
	unlessCancelled = "${{ !cancelled() }}"
	eachRunner      = "${{ matrix.os }}"
)

// goSettings finds what a script can use to change what the go commands after it
// do. Such a change does not show in the stand-in for go.
var goSettings = regexp.MustCompile(`GITHUB_ENV|GITHUB_PATH|GOFLAGS|GOENV|GOWORK|\bgo\s+env\b`)

func TestEveryPackageIsTested(t *testing.T) {
	t.Parallel()

	cmd := exec.CommandContext(t.Context(), "go", "list", "-f", "{{.Module.Path}} {{.ImportPath}}", "./...")
	cmd.Dir = repositoryRoot(t)

	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("list the packages of the repository: %v", err)
	}

	var (
		module   string
		packages []string
	)

	for line := range strings.Lines(string(output)) {
		root, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		module, packages = root, append(packages, name)
	}

	for _, problem := range checkTests(t, parse(t, readWorkflows(t)[gateFile]), module, packages) {
		t.Error(problem)
	}
}

func TestCheckTestsFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const sound = `
defaults:
  run:
    shell: bash
jobs:
  test:
    strategy:
      matrix:
        os: [ubuntu-1, macos-2]
    runs-on: ${{ matrix.os }}
    steps:
      - run: go build ./...
      - name: one
        run: go test -race -shuffle=on -timeout 7m ./internal/a
      - name: two
        if: ${{ !cancelled() }}
        run: go test -race -shuffle=on -timeout 7m ./internal/b ./internal/c
      - name: rest
        if: ${{ !cancelled() }}
        run: |
          all=$(go list ./...)
          others=$(grep -vxE 'host/m/internal/(a|b|c)' <<< "$all")
          go test -race -shuffle=on -timeout 7m ${others:?none}
`

	packages := []string{"host/m/cmd", "host/m/internal/a", "host/m/internal/a/deep", "host/m/internal/b", "host/m/internal/c", "host/m/internal/x/internal/a", "host/m/other"}

	check := func(t *testing.T, content string) []string {
		t.Helper()

		return checkTests(t, parse(t, []byte(content)), "host/m", packages)
	}

	if problems := check(t, sound); len(problems) > 0 {
		t.Fatalf("the sound steps were rejected: %q", problems)
	}

	start, _, _ := strings.Cut(sound, "      - run:")
	if problems := check(t, start+"      - run: go test -race -shuffle=on -timeout 7m ./...\n"); len(problems) > 0 {
		t.Fatalf("a single step for every package was rejected: %q", problems)
	}

	tests := []struct {
		name, old, replacement, want string
	}{
		{"package in no step", " ./internal/b ./internal/c", " ./internal/b", `test "host/m/internal/c" 0 times`},
		{"package left out of the rest", "(a|b|c)", "(a|b|c|a/deep)", `test "host/m/internal/a/deep" 0 times`},
		{"every package below a group left out", "(a|b|c)'", "(a|b|c).*'", `test "host/m/internal/a/deep" 0 times`},
		{"package with the name of a group", "'host/m/", "'.*/", `test "host/m/internal/x/internal/a" 0 times`},
		{"package in two steps", "(a|b|c)", "(a|b)", `test "host/m/internal/c" 2 times`},
		{"package that does not exist", " ./internal/a\n", " ./internal/a ./internal/gone\n", `"host/m/internal/gone", which is no package`},
		{"rest written out", "${others:?none}", "./other ./internal/a/deep", `test "host/m/cmd" 0 times`},
		{"no race detector", "-race -shuffle=on -timeout 7m ./internal/a", "-shuffle=on -timeout 7m ./internal/a", `step 2 ("one")`},
		{"fixed order", "-race -shuffle=on -timeout 7m ./internal/b", "-race -timeout 7m ./internal/b", `step 3 ("two")`},
		{"no limit", "-timeout 7m ${others:?none}", "${others:?none}", `step 4 ("rest")`},
		{"another limit", "-timeout 7m ${others:?none}", "-timeout 70m ${others:?none}", `step 4 ("rest")`},
		{"limit that starts like the right one", "-timeout 7m ./internal/a", "-timeout 7m59s ./internal/a", "runs go test -race -shuffle=on -timeout 7m59s"},
		{"only some tests", "7m ./internal/a", "7m -short ./internal/a", `step 2 ("one")`},
		{"one test by its path", "7m ./internal/a", "7m -run=Test/part ./internal/a", `step 2 ("one")`},
		{"flag after the packages", "${others:?none}", "${others:?none} -short", `step 4 ("rest")`},
		{"no package named", "7m ./internal/a", "7m", "names no package"},
		{"step that never runs", "      - name: one\n", "      - name: one\n        if: false\n", "has the if \"false\""},
		{"step hidden by an earlier failure", "      - name: rest\n        if: ${{ !cancelled() }}\n", "      - name: rest\n", "has the if \"\""},
		{"script that always fails", " ./internal/a\n", " ./internal/a && false\n", "fails although every test passed"},
		{"failure hidden", " ./internal/a\n", " ./internal/a || true\n", "passes when go test fails"},
		{"failed list hidden", "all=$(go list ./...)", "all=$(go list ./... || true)", "passes when go list fails"},
		{"nothing left to test", "<<< \"$all\")\n          go test -race -shuffle=on -timeout 7m ${others:?none}", "<<< \"$all\" || true)\n          go test -race -shuffle=on -timeout 7m $others", "passes when go list leaves it no package"},
		{"empty list", "${others:?none}", "$others", "passes when go list finds no package"},
		{"step in another folder", "      - name: one\n", "      - name: one\n        working-directory: internal\n", `step 2 ("one") of the test job sets a working-directory`},
		{"job in another folder", "    steps:\n", "    defaults:\n      run:\n        working-directory: internal\n    steps:\n", "the test job sets a working-directory"},
		{"workflow in another folder", "    shell: bash\n", "    shell: bash\n    working-directory: internal\n", "the workflow sets a working-directory"},
		{"flags for later steps", "go build ./...", "echo GOFLAGS=-short >> $GITHUB_ENV", `step 1 ("") of the test job uses GOFLAGS`},
		{"file of variables", "go build ./...", "cat more >> $GITHUB_ENV", "uses GITHUB_ENV"},
		{"file of paths", "go build ./...", "cat more >> $GITHUB_PATH", "uses GITHUB_PATH"},
		{"another settings file", "go build ./...", "export GOENV=more", "uses GOENV"},
		{"another workspace", "go build ./...", "export GOWORK=more", "uses GOWORK"},
		{"settings that stay", "go build ./...", "go  env -w $MORE", "uses go  env"},
		{"no macOS", "[ubuntu-1, macos-2]", "[ubuntu-1]", "no runner whose name starts with macos-"},
		{"no Linux", "[ubuntu-1, macos-2]", "[macos-2]", "no runner whose name starts with ubuntu-"},
		{"runner excluded", "        os: [ubuntu-1, macos-2]\n", "        os: [ubuntu-1, macos-2]\n        exclude: [{os: macos-2}]\n", "write it as a list called os and nothing else"},
		{"matrix from an expression", "\n        os: [ubuntu-1, macos-2]\n", " ${{ fromJSON(vars.MATRIX) }}\n", "write it as a list called os and nothing else"},
		{"no matrix", "    strategy:\n      matrix:\n        os: [ubuntu-1, macos-2]\n", "", "write it as a list called os and nothing else"},
		{"same runner for both", "runs-on: ${{ matrix.os }}", "runs-on: ubuntu-1", "write `runs-on: ${{ matrix.os }}`"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if strings.Count(sound, tt.old) != 1 {
				t.Fatalf("%q must appear exactly once in the sound steps", tt.old)
			}

			problems := check(t, strings.Replace(sound, tt.old, tt.replacement, 1))
			if len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems %q, want one containing %q", problems, tt.want)
			}

			// A flag or its value is not a package with a wrong name.
			const misnamed = "which is no package"
			if strings.Contains(strings.Join(problems, "\n"), misnamed) && !strings.Contains(tt.want, misnamed) {
				t.Errorf("problems %q, want none about a name", problems)
			}
		})
	}
}

// checkTests runs the steps of the test job with a stand-in for go, and checks
// that together they would test each package of a module exactly once, on both
// systems.
func checkTests(t *testing.T, flow *workflow, module string, packages []string) []string {
	t.Helper()

	tests := flow.Jobs[testJob]
	steps := tests.Steps
	problems := append(checkRunners(&tests), checkSurroundings(flow, &tests)...)

	var tested []string

	seen := 0

	for i := range steps {
		current := &steps[i]
		if !strings.Contains(current.Run, "go test") {
			continue
		}

		where := fmt.Sprintf("%s: step %d (%q) of the %s job", gateFile, i+1, current.Name, testJob)

		seen++
		if current.If != unlessCancelled && (current.If != "" || seen > 1) {
			problems = append(problems, fmt.Sprintf("%s has the if %q: write `if: %s`, so that it runs even when an earlier step failed", where, current.If, unlessCancelled))
		}

		run := runTestStep(t, current.Run, packages, "")
		names := run.packages(module, packages)
		tested = append(tested, names...)

		problems = append(problems, run.problems(where)...)
		problems = append(problems, checkTestFailures(t, where, current.Run, packages, names)...)

		for _, name := range names {
			if !slices.Contains(packages, name) {
				problems = append(problems, fmt.Sprintf("%s tests %q, which is no package of this repository: correct the name", where, name))
			}
		}
	}

	for _, name := range packages {
		times := 0

		for _, other := range tested {
			if other == name {
				times++
			}
		}

		if times != 1 {
			problems = append(problems, fmt.Sprintf("%s: the steps of the %s job test %q %d times, want once: correct the groups of packages", gateFile, testJob, name, times))
		}
	}

	return problems
}

func checkRunners(tests *job) []string {
	var problems []string

	where := fmt.Sprintf("%s: the %s job", gateFile, testJob)

	matrix, _ := tests.Strategy.Matrix.(map[string]any)
	runners, isList := matrix["os"].([]any)

	if !isList || len(matrix) != 1 {
		return []string{fmt.Sprintf("%s has the matrix %v: write it as a list called os and nothing else, so that this test sees every runner", where, tests.Strategy.Matrix)}
	}

	for _, system := range []string{"ubuntu-", "macos-"} {
		if !slices.ContainsFunc(runners, func(runner any) bool { return strings.HasPrefix(fmt.Sprint(runner), system) }) {
			problems = append(problems, fmt.Sprintf("%s has no runner whose name starts with %s: add one, because womm has to work on both systems", where, system))
		}
	}

	if tests.RunsOn != eachRunner {
		problems = append(problems, fmt.Sprintf("%s runs on %v: write `runs-on: %s`, so that it runs on each runner of its matrix", where, tests.RunsOn, eachRunner))
	}

	return problems
}

// checkSurroundings looks for what changes the effect of a go command without
// being part of it.
func checkSurroundings(flow *workflow, tests *job) []string {
	var problems []string

	checkFolder := func(where, folder string) {
		if folder != "" {
			problems = append(problems, fmt.Sprintf("%s: %s sets a working-directory, and go would list and test only what is in it: remove it", gateFile, where))
		}
	}

	checkFolder("the workflow", flow.Defaults.Run.WorkingDirectory)
	checkFolder(fmt.Sprintf("the %s job", testJob), tests.Defaults.Run.WorkingDirectory)

	for i := range tests.Steps {
		current := &tests.Steps[i]
		where := fmt.Sprintf("step %d (%q) of the %s job", i+1, current.Name, testJob)

		checkFolder(where, current.WorkingDirectory)

		if found := goSettings.FindString(current.Run); found != "" {
			problems = append(problems, fmt.Sprintf("%s: %s uses %s, which can change what later go commands do, such as which tests they run: remove it", gateFile, where, found))
		}
	}

	return problems
}

// checkTestFailures checks that a step fails with go test and with go list, and
// when what it tests is gone from the list.
func checkTestFailures(t *testing.T, where, script string, packages, tested []string) []string {
	t.Helper()

	var problems []string

	if runTestStep(t, script, packages, "test").passed {
		problems = append(problems, where+" passes when go test fails: let the script end with its exit code")
	}

	if run := runTestStep(t, script, packages, "list"); run.lists && run.passed {
		problems = append(problems, where+" passes when go list fails: give its output to a variable first, so that the script stops")
	}

	if run := runTestStep(t, script, nil, ""); run.lists && run.passed {
		problems = append(problems, where+" passes when go list finds no package: make the script fail then, because go test would test only the current folder")
	}

	others := slices.DeleteFunc(slices.Clone(packages), func(name string) bool { return slices.Contains(tested, name) })
	if run := runTestStep(t, script, others, ""); run.lists && run.passed {
		problems = append(problems, where+" passes when go list leaves it no package: make the script fail then, because go test would test only the current folder")
	}

	return problems
}

// testRun is what a script did with the stand-in for go.
type testRun struct {
	passed, lists bool
	// tests holds the arguments of each go test.
	tests []string
}

// runTestStep runs a script with a stand-in for go that knows only the given
// packages. The command named in fails does its work and then fails.
func runTestStep(t *testing.T, script string, packages []string, fails string) testRun {
	t.Helper()

	const standIn = `go() {
	printf 'called go %s\n' "$*" >&2
	[ "$*" != "list ./..." ] || printf '%s\n' "$PACKAGES"
	[ "$1" != "$FAILS" ]
}
`

	passed, output := runScript(t, standIn+script, "PACKAGES="+strings.Join(packages, "\n"), "FAILS="+fails)
	run := testRun{passed: passed}

	for line := range strings.Lines(output) {
		call := strings.TrimSpace(line)
		if arguments, ok := strings.CutPrefix(call, "called go test"); ok {
			run.tests = append(run.tests, strings.TrimSpace(arguments))
		}

		run.lists = run.lists || call == "called go list ./..."
	}

	return run
}

// packages returns the full names of what a script tested. Every name of a package
// here has a slash, and no value of the flags has one.
func (r *testRun) packages(module string, all []string) []string {
	var tested []string

	for _, arguments := range r.tests {
		for argument := range strings.FieldsSeq(arguments) {
			folder, isFolder := strings.CutPrefix(argument, "./")

			switch {
			case argument == "./...":
				tested = append(tested, all...)
			case isFolder:
				tested = append(tested, module+"/"+folder)
			case strings.Contains(argument, "/") && !strings.HasPrefix(argument, "-"):
				tested = append(tested, argument)
			}
		}
	}

	return tested
}

func (r *testRun) problems(where string) []string {
	var problems []string

	if !r.passed {
		problems = append(problems, where+" fails although every test passed: correct its script")
	}

	for _, arguments := range r.tests {
		rest, ok := strings.CutPrefix(arguments+" ", testFlags+" ")

		switch {
		case !ok || strings.Contains(" "+rest, " -"):
			problems = append(problems, fmt.Sprintf("%s runs go test %s: give it the flags %s before the packages and no others", where, arguments, testFlags))
		case strings.TrimSpace(rest) == "":
			problems = append(problems, where+" names no package, so go test would test only the current folder: name the packages")
		}
	}

	return problems
}
