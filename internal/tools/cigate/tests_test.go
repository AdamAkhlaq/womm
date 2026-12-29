package cigate

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	testJob         = "test"
	testFlags       = "-race -shuffle=on -timeout 7m"
	unlessCancelled = "${{ !cancelled() }}"
)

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

	tests := parse(t, readWorkflows(t)[gateFile]).Jobs[testJob]
	for _, problem := range checkTests(t, tests.Steps, module, packages) {
		t.Error(problem)
	}
}

func TestCheckTestsFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const sound = `
jobs:
  test:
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
          others=$(grep -vxE '.*/internal/(a|b|c)' <<< "$all")
          go test -race -shuffle=on -timeout 7m $others
`

	packages := []string{"host/m/cmd", "host/m/internal/a", "host/m/internal/a/deep", "host/m/internal/b", "host/m/internal/c", "host/m/other/internal"}

	check := func(t *testing.T, content string) []string {
		t.Helper()

		return checkTests(t, parse(t, []byte(content)).Jobs[testJob].Steps, "host/m", packages)
	}

	if problems := check(t, sound); len(problems) > 0 {
		t.Fatalf("the sound steps were rejected: %q", problems)
	}

	if problems := check(t, "jobs:\n  test:\n    steps:\n      - run: go test -race -shuffle=on -timeout 7m ./...\n"); len(problems) > 0 {
		t.Fatalf("a single step for every package was rejected: %q", problems)
	}

	tests := []struct {
		name, old, replacement, want string
	}{
		{"package in no step", " ./internal/b ./internal/c", " ./internal/b", `test "host/m/internal/c" 0 times`},
		{"package left out of the rest", "(a|b|c)", "(a|b|c|a/deep)", `test "host/m/internal/a/deep" 0 times`},
		{"every package below a group left out", "(a|b|c)'", "(a|b|c).*'", `test "host/m/internal/a/deep" 0 times`},
		{"package in two steps", "(a|b|c)", "(a|b)", `test "host/m/internal/c" 2 times`},
		{"package that does not exist", " ./internal/a\n", " ./internal/a ./internal/gone\n", `"host/m/internal/gone", which is no package`},
		{"rest written out", "$others", "./other/internal ./internal/a/deep", `test "host/m/cmd" 0 times`},
		{"no race detector", "-race -shuffle=on -timeout 7m ./internal/a", "-shuffle=on -timeout 7m ./internal/a", `step 2 ("one")`},
		{"fixed order", "-race -shuffle=on -timeout 7m ./internal/b", "-race -timeout 7m ./internal/b", `step 3 ("two")`},
		{"no limit", "-timeout 7m $others", "$others", `step 4 ("rest")`},
		{"another limit", "-timeout 7m $others", "-timeout 70m $others", `step 4 ("rest")`},
		{"only some tests", "7m ./internal/a", "7m -short ./internal/a", `step 2 ("one")`},
		{"flag after the packages", "$others", "$others -short", `step 4 ("rest")`},
		{"no package named", "7m ./internal/a", "7m", "names no package"},
		{"step that never runs", "      - name: one\n", "      - name: one\n        if: false\n", "has the if \"false\""},
		{"step hidden by an earlier failure", "      - name: rest\n        if: ${{ !cancelled() }}\n", "      - name: rest\n", "has the if \"\""},
		{"failure hidden", " ./internal/a\n", " ./internal/a || true\n", "passes when go test fails"},
		{"failed list hidden", "all=$(go list ./...)", "all=$(go list ./... || true)", "passes when go list fails"},
		{"nothing left to test", "others=$(grep -vxE '.*/internal/(a|b|c)' <<< \"$all\")", "others=$(grep -vxE '.*/internal/(a|b|c)' <<< \"$all\" || true)", "passes when go list leaves it no package"},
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
		})
	}
}

// checkTests runs the steps of the test job with a stand-in for go, and checks
// that together they would test each package of a module exactly once.
func checkTests(t *testing.T, steps []step, module string, packages []string) []string {
	t.Helper()

	var problems, tested []string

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

// packages returns the full names of what a script tested.
func (r *testRun) packages(module string, all []string) []string {
	var tested []string

	for _, arguments := range r.tests {
		for argument := range strings.FieldsSeq(strings.TrimPrefix(arguments, testFlags)) {
			folder, isFolder := strings.CutPrefix(argument, "./")

			switch {
			case argument == "./...":
				tested = append(tested, all...)
			case isFolder:
				tested = append(tested, module+"/"+folder)
			case !strings.HasPrefix(argument, "-"):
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
