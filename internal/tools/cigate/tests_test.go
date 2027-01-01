package cigate

import (
	"fmt"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	testJob   = "test"
	testFlags = "-race -shuffle=on -timeout 7m"
)

// condition is every if that a step with tests may have besides none. It finds the
// part of the matrix that the step is not in.
var condition = regexp.MustCompile(`^\$\{\{ (?:!cancelled\(\)|(?:!cancelled\(\) && )?matrix\.part != '(\w+)') \}\}$`)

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

	for _, problem := range checkTests(t, jobsOf(t)[testJob], module, packages) {
		t.Error(problem)
	}
}

func TestCheckTestsFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const sound = `
strategy:
  matrix:
    include:
    - {os: linux, part: all}
    - {os: mac, part: alone}
    - {os: mac, part: others}
steps:
- run: go build ./...
- name: one
  if: ${{ matrix.part != 'others' }}
  run: go test FLAGS ./internal/a
- name: two
  if: ${{ !cancelled() && matrix.part != 'others' }}
  run: go test FLAGS ./internal/b ./internal/c
- name: rest
  if: ${{ !cancelled() && matrix.part != 'alone' }}
  run: |
    all=$(go list ./...)
    others=$(grep -vxE 'host/m/internal/(a|b|c)' <<< "$all" || true)
    go test FLAGS ${others:?none}
`

	packages := []string{"host/m/cmd", "host/m/internal/a", "host/m/internal/a/deep", "host/m/internal/b", "host/m/internal/c", "host/m/internal/x/internal/a", "host/m/other"}

	check := func(t *testing.T, content string) []string {
		t.Helper()

		var current job
		if err := readDocument([]byte(strings.ReplaceAll(content, "FLAGS", testFlags)), &current); err != nil {
			t.Fatal(err)
		}

		return checkTests(t, current, "host/m", packages)
	}

	if problems := check(t, sound); len(problems) > 0 {
		t.Fatalf("the sound steps were rejected: %q", problems)
	}

	if problems := check(t, "strategy: {matrix: {include: [{os: linux}]}}\nsteps: [{run: go test FLAGS ./...}]\n"); len(problems) > 0 {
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
		{"half without its tests", "{os: mac, part: alone}", "{os: mac, part: OTHERS}", `test "host/m/internal/a" 0 times on mac`},
		{"half left out", "    - {os: mac, part: others}\n", "", `test "host/m/other" 0 times on mac`},
		{"half twice", "    - {os: mac, part: others}\n", "    - {os: mac, part: others}\n    - {os: mac, part: others}\n", `test "host/m/other" 2 times on mac`},
		{"unknown half", "{os: mac, part: alone}", "{os: mac, part: alnoe}", `test "host/m/other" 2 times on mac`},
		{"only a half on the other system", "{os: linux, part: all}", "{os: linux, part: others}", `test "host/m/internal/c" 0 times on linux`},
		{"step in both halves", "  if: ${{ matrix.part != 'others' }}\n", "", `test "host/m/internal/a" 2 times on mac`},
		{"step in the other half too", "&& matrix.part != 'alone' ", "", `test "host/m/other" 2 times on mac`},
		{"step for one system", "{{ matrix.part != 'others' }}", "{{ matrix.os != 'mac' }}", `step 2 ("one") of the test job runs if "${{ matrix.os != 'mac' }}"`},
		{"step after a failure only", "{{ matrix.part != 'others' }}", "{{ failure() && matrix.part != 'others' }}", `step 2 ("one") of the test job runs if`},
		{"no matrix", "    include:", "    exclude:", "has no matrix"},
		{"package that does not exist", " ./internal/a\n", " ./internal/a ./internal/gone\n", `"host/m/internal/gone", which is no package`},
		{"rest written out", "${others:?none}", "./other ./internal/a/deep", `test "host/m/cmd" 0 times`},
		{"no race detector", "FLAGS ./internal/a", "-shuffle=on -timeout 7m ./internal/a", `step 2 ("one")`},
		{"fixed order", "FLAGS ./internal/b", "-race -timeout 7m ./internal/b", `step 3 ("two")`},
		{"no limit", "FLAGS ${others:?none}", "-race -shuffle=on ${others:?none}", `step 4 ("rest")`},
		{"another limit", "FLAGS ${others:?none}", "-race -shuffle=on -timeout 70m ${others:?none}", `step 4 ("rest")`},
		{"limit that starts like the right one", "FLAGS ./internal/a", "FLAGS9s ./internal/a", `step 2 ("one")`},
		{"only some tests", "FLAGS ./internal/a", "FLAGS -short ./internal/a", `step 2 ("one")`},
		{"one test by its path", "FLAGS ./internal/a", "FLAGS -run=Test/part ./internal/a", `step 2 ("one")`},
		{"flag after the packages", "${others:?none}", "${others:?none} -short", `step 4 ("rest")`},
		{"no package named", "FLAGS ./internal/a", "FLAGS", "names no package"},
		{"script that always fails", " ./internal/a\n", " ./internal/a && false\n", "fails although every test passed"},
		{"failure hidden", " ./internal/a\n", " ./internal/a || true\n", "passes when go test fails"},
		{"failure hidden by a trap", "  run: go test FLAGS ./internal/a\n", "  run: |\n    trap 'exit 0' ERR\n    go test FLAGS ./internal/a\n", "passes when go test fails"},
		{"tests tried three times", "run: go test FLAGS ./internal/a\n", "run: for i in 1 2 3; do go test FLAGS ./internal/a && break; done\n", "runs go test again after it failed"},
		{"tests tried twice", " ./internal/a\n", " ./internal/a || go test FLAGS ./internal/a\n", "runs go test again after it failed"},
		{"failed list hidden", "all=$(go list ./...)", "all=$(go list ./... || true)", "passes when go list fails"},
		{"nothing left to test", "${others:?none}", "$others", "passes when go list leaves it no package"},
		{"nothing left and nothing said", " || true)", ")", "says nothing when go list leaves it no package"},
		{"empty list", "${others:?none}", "$others", "passes when go list finds no package"},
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
// that on each system together they would test each package of a module exactly once.
func checkTests(t *testing.T, tests job, module string, packages []string) []string {
	t.Helper()

	var problems []string

	entries := tests.Strategy.Matrix.Include
	if len(entries) == 0 {
		problems = append(problems, fmt.Sprintf("%s: the %s job has no matrix with an include, so nothing says where its tests run: add one", gateFile, testJob))
	}

	// tested holds how often each package is tested on each system.
	tested := map[string]map[string]int{}
	for _, one := range entries {
		tested[one.OS] = map[string]int{}
	}

	for i := range tests.Steps {
		current := &tests.Steps[i]
		if !strings.Contains(current.Run, "go test") {
			continue
		}

		where := fmt.Sprintf("%s: step %d (%q) of the %s job", gateFile, i+1, current.Name, testJob)

		run := runTestStep(t, current.Run, packages, "")
		names := run.packages(module, packages)

		found := condition.FindStringSubmatch(current.If)
		if found == nil && current.If != "" {
			problems = append(problems, fmt.Sprintf("%s runs if %q, which this test cannot read: name the part of the matrix that the step is not in, as the other steps do, or change condition in tests_test.go", where, current.If))
		}

		for _, one := range entries {
			// GitHub ignores case when it compares text.
			if len(found) > 1 && found[1] != "" && strings.EqualFold(found[1], one.Part) {
				continue
			}

			for _, name := range names {
				tested[one.OS][name]++
			}
		}

		problems = append(problems, run.problems(where)...)
		problems = append(problems, checkTestFailures(t, where, current.Run, packages, names, &run)...)

		for _, name := range names {
			if !slices.Contains(packages, name) {
				problems = append(problems, fmt.Sprintf("%s tests %q, which is no package of this repository: correct the name", where, name))
			}
		}
	}

	for _, system := range slices.Sorted(maps.Keys(tested)) {
		for _, name := range packages {
			if times := tested[system][name]; times != 1 {
				problems = append(problems, fmt.Sprintf("%s: the steps of the %s job test %q %d times on %s, want once: correct the groups of packages or the parts of the matrix", gateFile, testJob, name, times, system))
			}
		}
	}

	return problems
}

// checkTestFailures checks that a step fails with go test, without a second try, and
// with go list, and when what it tests is gone from the list. sound is what the step
// did when nothing failed.
func checkTestFailures(t *testing.T, where, script string, packages, tested []string, sound *testRun) []string {
	t.Helper()

	var problems []string

	failed := runTestStep(t, script, packages, "test")
	if failed.passed {
		problems = append(problems, where+" passes when go test fails: let the script end with its exit code")
	}

	if len(failed.tests) > len(sound.tests) {
		problems = append(problems, where+" runs go test again after it failed, which would hide a test that fails now and then: run it once")
	}

	if !sound.lists {
		return problems
	}

	if runTestStep(t, script, packages, "list").passed {
		problems = append(problems, where+" passes when go list fails: give its output to a variable first, so that the script stops")
	}

	others := slices.DeleteFunc(slices.Clone(packages), func(name string) bool { return slices.Contains(tested, name) })

	for when, left := range map[string][]string{"finds no package": nil, "leaves it no package": others} {
		run := runTestStep(t, script, left, "")

		switch {
		case run.passed:
			problems = append(problems, fmt.Sprintf("%s passes when go list %s: make the script fail then, because go test would test only the current folder", where, when))
		case !run.speaks:
			problems = append(problems, fmt.Sprintf("%s says nothing when go list %s: let the script say why it fails", where, when))
		}
	}

	return problems
}

// testRun is what a script did with the stand-in for go.
type testRun struct {
	passed, lists bool
	// speaks is set when the script itself printed something.
	speaks bool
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
	[ "$1" != "$FAILS" ] || return 1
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
		run.speaks = run.speaks || !strings.HasPrefix(call, "called go ")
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
			problems = append(problems, fmt.Sprintf("%s runs go test %s: give it the flags %s before the packages and no others, or change testFlags in tests_test.go", where, arguments, testFlags))
		case strings.TrimSpace(rest) == "":
			problems = append(problems, where+" names no package, so go test would test only the current folder: name the packages")
		}
	}

	return problems
}
