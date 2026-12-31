package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestValidateFile(t *testing.T) {
	t.Parallel()

	const checks = "checks: [{name: a, run: x}]\n"

	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"no version", checks, []string{`1:1: womm.yml must have a "version" setting. Add "version: 1"`}},
		{"no version below a comment", "# note\n\n" + checks, []string{`3:1: womm.yml must have a "version" setting`}},
		{"no version is reported with other problems", "bse: main\n" + checks, []string{`1:1: unknown setting "bse"`, `1:1: womm.yml must have a "version" setting`}},
		{"version zero", "version: 0\n" + checks, []string{`1:10: "version" cannot be 0. Write 1, the version of the format that this womm reads`}},
		{"no checks setting", "version: 1\n", []string{`1:1: womm.yml must have a "checks" setting. Add it`}},
		{"empty list of checks", "version: 1\nchecks: []\n", []string{`2:9: "checks" is empty, so there is nothing to run. Add at least one check`}},
		{"only an advisory check", "version: 1\nchecks:\n  - {name: a, run: x, advisory: true}\n", []string{`3:3: every check is advisory, so nothing could stop a tick. Remove "advisory: true" from at least one check`}},
		{"only advisory checks", "version: 1\nchecks: [{name: a, run: x, advisory: true}, {name: b, run: x, advisory: true}]\n", []string{"2:9: every check is advisory"}},
		{"unreadable advisory setting", "version: 1\nchecks: [{name: a, run: x, advisory: yes}]\n", []string{`2:38: "advisory" must be true or false`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, tt.input, tt.want)
		})
	}
}

func TestValidateRunningVersion(t *testing.T) {
	t.Parallel()

	const (
		// A file for a newer womm may hold settings this one does not know.
		newer      = "colour: red\nversion: %d\nrequires: %q\nchecks: [{name: A}]\n---\n"
		newFormat  = "2:10: this file uses version 2 of the womm.yml format, and this womm (%s) reads only version 1. Update womm to a release that reads version 2"
		tooOld     = "3:11: this file needs womm %s or newer, and this is womm %s. Update womm and try again"
		hugeNumber = "99999999999999999999999"
	)

	tests := []struct {
		name     string
		version  int
		requires string
		running  string
		want     []string
	}{
		{"unknown version", 2, ">=0.1.0", "v0.5.0", []string{fmt.Sprintf(newFormat, "0.5.0")}},
		{"unknown version and a development build", 2, ">=9.0.0", "", []string{fmt.Sprintf(newFormat, "development build")}},
		{"unknown version and an older womm", 2, ">=0.6.0", "v0.5.0", []string{fmt.Sprintf(newFormat, "0.5.0"), fmt.Sprintf(tooOld, "0.6.0", "0.5.0")}},
		{"older major", 1, ">=2.0.0", "v1.9.9", []string{fmt.Sprintf(tooOld, "2.0.0", "1.9.9")}},
		{"older minor", 1, ">=0.10.0", "0.9.0", []string{fmt.Sprintf(tooOld, "0.10.0", "0.9.0")}},
		{"older patch", 1, ">=0.5.1", "v0.5.0", []string{fmt.Sprintf(tooOld, "0.5.1", "0.5.0")}},
		{"huge number", 1, ">=" + hugeNumber + ".0.0", "v1.0.0", []string{fmt.Sprintf(tooOld, hugeNumber+".0.0", "1.0.0")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertProblemsWith(t, tt.running, fmt.Sprintf(newer, tt.version, tt.requires), tt.want)
		})
	}
}

func TestRequiresSatisfied(t *testing.T) {
	t.Parallel()

	tests := []struct {
		requires  string
		running   string
		unchecked bool
	}{
		{">=0.5.0", "v0.5.0", false},
		{">=0.5.0", "0.5.0", false},
		{">=0.5.9", "v0.6.0", false},
		{">=0.9.0", "v0.10.0", false},
		{">=1.9.9", "v2.0.0", false},
		{">=9.0.0", "", true},
		{">=9.0.0", "(development build)", true},
		{">=9.0.0", "v0.0.0-20261224095404-e6f3fd1e267b", true},
		{">=9.0.0", "v0.5.0+dirty", true},
		{">=9.0.0", "v0.5.0-rc.1", true},
		{">=9.0.0", "v0.5", true},
		{">=9.0.0", "v0.05.0", true},
		{"", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.requires+" with "+tt.running, func(t *testing.T) {
			t.Parallel()

			input := restOfFile
			if tt.requires != "" {
				input = fmt.Sprintf("requires: %q", tt.requires) + restOfFile
			}

			config, err := Parse([]byte(input), tt.running)
			if err != nil {
				t.Fatal(err)
			}

			if config.Requires != tt.requires || config.RequiresUnchecked != tt.unchecked {
				t.Errorf("got requires %q and unchecked %t, want %q and %t", config.Requires, config.RequiresUnchecked, tt.requires, tt.unchecked)
			}
		})
	}
}

func TestRequiresUncheckedWithOtherErrors(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		input   string
		running string
		want    bool
	}{
		{"development build", "requires: '>=0.6.0'\ncolour: red", "", true},
		{"development build and an unknown version", "requires: '>=0.6.0'\nversion: 2", "", true},
		{"release", "requires: '>=0.1.0'\ncolour: red", runningVersion, false},
		{"release that is too old", "requires: '>=0.6.0'\ncolour: red", runningVersion, false},
		{"no requires", "colour: red", "", false},
		{"malformed requires", "requires: 'x'", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := Parse([]byte(tt.input), tt.running)

			parseError, ok := errors.AsType[*ParseError](err)
			if !ok {
				t.Fatalf("got error %v, want a *ParseError", err)
			}

			if parseError.RequiresUnchecked != tt.want {
				t.Errorf("got %t, want %t", parseError.RequiresUnchecked, tt.want)
			}
		})
	}
}

func TestProblemsAreCapped(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ count, shown, omitted int }{{50, 50, 0}, {51, 50, 1}, {3000, 50, 2950}} {
		t.Run(strconv.Itoa(tt.count), func(t *testing.T) {
			t.Parallel()

			_, err := Parse([]byte("copy: ["+strings.Repeat("/a, ", tt.count)+"]"+restOfFile), runningVersion)

			parseError, ok := errors.AsType[*ParseError](err)
			if !ok {
				t.Fatalf("got error %v, want a *ParseError", err)
			}

			if len(parseError.Problems) != tt.shown || parseError.Omitted != tt.omitted {
				t.Errorf("got %d problems and %d omitted, want %d and %d", len(parseError.Problems), parseError.Omitted, tt.shown, tt.omitted)
			}

			const last = "womm.yml: more problems were found and are not shown: "
			if got := strings.Contains(err.Error(), "\n"+last+strconv.Itoa(tt.omitted)+". Correct the ones above and try again"); got != (tt.omitted > 0) {
				t.Errorf("the line about omitted problems is there: %t, with %d omitted", got, tt.omitted)
			}
		})
	}
}

// Only the problems that can be shown get a suggestion, because finding one
// means comparing the name with that of every check.
func TestSuggestionsAreCapped(t *testing.T) {
	t.Parallel()

	var needs strings.Builder
	for i := range 200 {
		fmt.Fprintf(&needs, "build%d, ", i)
	}

	root, src, _ := readDocument([]byte("version: 1\nchecks: [{name: build, run: x}, {name: a, run: x, needs: [" + needs.String() + "]}]"))
	p := parser{source: src}
	p.config(root)

	suggested := 0

	for _, problem := range p.problems {
		if strings.Contains(problem.Message, "Did you mean") {
			suggested++
		}
	}

	if len(p.problems) != 200 || suggested != maxProblems {
		t.Errorf("got %d problems and %d suggestions, want 200 and %d", len(p.problems), suggested, maxProblems)
	}
}

// A large file can hold many long cycles, so describing one must not take work
// for each check in it.
//
//nolint:paralleltest // testing.AllocsPerRun cannot be used in a parallel test.
func TestDescribingLongCycleIsBounded(t *testing.T) {
	const length = 5000

	graph := needGraph{entries: make([]checkEntry, length), nodes: make([]graphNode, length), path: make([]int, length)}
	for i := range length {
		graph.entries[i].Name = strconv.Itoa(i)
		graph.nodes[i].depth = i
		graph.path[i] = i
	}

	if allocations := testing.AllocsPerRun(10, func() { graph.describeCycle(0) }); allocations > 100 {
		t.Errorf("got %v allocations for a cycle of %d checks, want no more than 100", allocations, length)
	}
}

func TestValidateRequiresForm(t *testing.T) {
	t.Parallel()

	for input, advice := range map[string]string{
		"0.1.0":           `Did you mean ">=0.1.0"?`,
		"v0.1.0":          `Did you mean ">=0.1.0"?`,
		">=v0.1.0":        `Did you mean ">=0.1.0"?`,
		">= 0.1.0":        `Did you mean ">=0.1.0"?`,
		"^1.2":            `Did you mean ">=1.2.0"?`,
		"~1":              `Did you mean ">=1.0.0"?`,
		">0.1.0":          "Write the oldest womm that may use this file",
		"<2.0.0":          "Write the oldest womm that may use this file",
		">=0.1.0 <2.0.0":  "Write the oldest womm that may use this file",
		">=0.1.0-rc.1":    "Write the oldest womm that may use this file",
		">=0.01.0":        "Write the oldest womm that may use this file",
		"the newest womm": "Write the oldest womm that may use this file",
	} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()

			// A development build must refuse a malformed value too.
			for _, running := range []string{runningVersion, ""} {
				assertProblemsWith(t, running, fmt.Sprintf("requires: %q", input)+restOfFile, []string{
					fmt.Sprintf(`1:11: "requires" must be ">=" and a full version, such as ">=0.1.0", not %q. %s`, input, advice),
				})
			}
		})
	}
}

func TestValidateChecks(t *testing.T) {
	t.Parallel()

	const (
		badName = `"name" must use only lowercase letters, digits and dashes, and start and end with a letter or digit, not `
		cycle   = "these checks wait for each other, so none could start: "
	)

	check := func(name, settings string) string {
		return "  - {name: " + name + ", run: x" + settings + "}\n"
	}

	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"capital letters", check("Lint", ""), []string{`2:12: ` + badName + `"Lint". Did you mean "lint"?`}},
		{"underscore", check("unit_tests", ""), []string{`2:12: ` + badName + `"unit_tests". Did you mean "unit-tests"?`}},
		{"space", check("unit tests", ""), []string{`2:12: ` + badName + `"unit tests". Did you mean "unit-tests"?`}},
		{"dash at the start", check("-a", ""), []string{`2:12: ` + badName + `"-a". Did you mean "a"?`}},
		{"slash", check("Unit/One", ""), []string{`2:12: ` + badName + `"Unit/One". Did you mean "unit-one"?`}},
		{"dash at the end", check("a-", ""), []string{`2:12: ` + badName + `"a-". Did you mean "a"?`}},
		{"only a dash", check(`"-"`, ""), []string{`2:12: ` + badName + `"-". Choose another name`}},
		{"other alphabet", check("é", ""), []string{`2:12: ` + badName + `"é". Choose another name`}},
		{"line break at the end", check(`"a\n"`, ""), []string{`2:12: ` + badName + `"a\n". Did you mean "a"?`}},
		{"no suggestion of a reserved name", check("Setup", ""), []string{`2:12: ` + badName + `"Setup". Choose another name`}},
		{"name too long", check(strings.Repeat("a", 65), ""), []string{`2:12: "name" is longer than 64 characters. Choose a shorter name`}},
		{
			"reserved names", check("setup", "") + check("before", "") + check("after", ""),
			[]string{`2:12: "name" cannot be "setup", because womm uses that name`, `3:12: "name" cannot be "before"`, `4:12: "name" cannot be "after"`},
		},
		{
			"repeated name", check("a", "") + check("b", "") + check("a", "") + check("a", ""),
			[]string{`4:12: a check on line 2 is already named "a". Give each check its own name`, `5:12: a check on line 2 is already named "a"`},
		},

		{"misspelt need", check("build", "") + check("e2e", ", needs: [buld]"), []string{`3:33: there is no check named "buld". Did you mean "build"?`}},
		{"misspelt need of a name that YAML does not read as text", check("'true'", "") + check("e2e", ", needs: ['tru']"), []string{`3:33: there is no check named "tru". Did you mean "true"? Copy the double quotes too, because YAML would not read the same text without them`}},
		{"unknown need", check("build", "") + check("e2e", ", needs: [lint]"), []string{`3:33: there is no check named "lint". Add that check, or remove the name from this list`}},
		{"very long unknown need", check("a", ", needs: ["+strings.Repeat("b", 100)+"]"), []string{`2:31: there is no check named "` + strings.Repeat("b", 40) + `..."`}},
		{"need of itself", check("a", ", needs: [a]"), []string{`2:31: a check cannot need itself. Remove "a" from this list`}},
		{"repeated need", check("a", "") + check("b", ", needs: [a, a]"), []string{`3:34: "a" is already in this list, on line 3. Keep only one of them`}},
		{"need of a check with an invalid name", check("A", "") + check("b", ", needs: [A]"), []string{`2:12: ` + badName}},
		{"blank need", check("a", ", needs: ['']"), []string{`2:31: an item in "needs" is blank`}},

		{
			"blocking check needs an advisory one", check("a", ", advisory: true") + check("b", ", needs: [a]"),
			[]string{`3:31: "a" is advisory and this check is not, so this check cannot need it. Remove it from this list, or give both checks the same "advisory" setting`},
		},
		{
			"blocking check reaches an advisory one through another", check("a", ", advisory: true") + check("b", ", advisory: true, needs: [a]") + check("c", ", needs: [b]"),
			[]string{`4:31: "b" is advisory and this check is not`},
		},

		{"cycle of two", check("a", ", needs: [b]") + check("b", ", needs: [a]"), []string{"3:31: " + cycle + `"a" needs "b" needs "a". Remove one of these needs`}},
		{
			"cycle away from the first check", check("a", ", needs: [b]") + check("b", ", needs: [c]") + check("c", ", needs: [d]") + check("d", ", needs: [b]"),
			[]string{"5:31: " + cycle + `"b" needs "c" needs "d" needs "b". Remove`},
		},
		{
			"cycle after a need outside it", check("a", ", needs: [b, c]") + check("b", "") + check("c", ", needs: [a]"),
			[]string{"4:31: " + cycle + `"a" needs "c" needs "a". Remove`},
		},
		{
			"two cycles", check("a", ", needs: [b]") + check("b", ", needs: [a]") + check("c", ", needs: [d]") + check("d", ", needs: [c]"),
			[]string{"3:31: " + cycle + `"a" needs "b" needs "a"`, "5:31: " + cycle + `"c" needs "d" needs "c"`},
		},
		{
			"long cycle is shortened",
			check("a", ", needs: [b]") + check("b", ", needs: [c]") + check("c", ", needs: [d]") + check("d", ", needs: [e]") +
				check("e", ", needs: [f]") + check("f", ", needs: [g]") + check("g", ", needs: [h]") + check("h", ", needs: [a]"),
			[]string{"9:31: " + cycle + `"a" needs "b" needs "c" needs "d" needs ... needs "f" needs "g" needs "h" needs "a". Remove`},
		},

		{
			"longest cycle shown in full",
			check("a", ", needs: [b]") + check("b", ", needs: [c]") + check("c", ", needs: [d]") + check("d", ", needs: [e]") +
				check("e", ", needs: [f]") + check("f", ", needs: [g]") + check("g", ", needs: [a]"),
			[]string{"8:31: " + cycle + `"a" needs "b" needs "c" needs "d" needs "e" needs "f" needs "g" needs "a". Remove`},
		},
		{
			"repeated need in a cycle", check("a", ", needs: [b]") + check("b", ", needs: [a, a]"),
			[]string{"3:31: " + cycle + `"a" needs "b" needs "a"`, `3:34: "a" is already in this list`},
		},

		{"checks with no name", "  - {run: x}\n  - {run: x}\n", []string{`2:5: a check must have a "name" setting`, `3:5: a check must have a "name" setting`}},
		{"need of a check whose name cannot be read", "  - {name: 1, run: x}\n" + check("b", ", needs: ['1']"), []string{`2:12: "name" must be text`}},
		{"no suggestion of a name that is too long", check(strings.Repeat("A", 65), ""), []string{`2:12: ` + badName + `"` + strings.Repeat("A", 40) + `...". Choose another name`}},
		{"long name in a suggestion", check(strings.Repeat("A", 64), ""), []string{`2:12: ` + badName + `"` + strings.Repeat("A", 40) + `...". Did you mean "` + strings.Repeat("a", 64) + `"?`}},
		{"long need in a suggestion", check(strings.Repeat("a", 60), "") + check("b", ", needs: ["+strings.Repeat("a", 59)+"]"), []string{`3:31: there is no check named "` + strings.Repeat("a", 40) + `...". Did you mean "` + strings.Repeat("a", 60) + `"?`}},
		{"no suggestion of an invalid need", check("Builder", "") + check("b", ", needs: [Buildr]"), []string{`2:12: ` + badName, `3:31: there is no check named "Buildr". Add that check`}},
		{"need of the suggested name of a misnamed check", check("Lint", "") + check("b", ", needs: [lint]"), []string{`2:12: ` + badName + `"Lint". Did you mean "lint"?`}},
		{"no suggestion of the check itself", check("lint", ", needs: [lin]"), []string{`2:34: there is no check named "lin". Add that check`}},
		{"suggestion of an advisory need to an advisory check", check("a", "") + check("lint", ", advisory: true") + check("b", ", advisory: true, needs: [lin]"), []string{`4:47: there is no check named "lin". Did you mean "lint"?`}},
		{"no suggestion of an advisory need", check("lint", ", advisory: true") + check("b", ", needs: [lnt]"), []string{`3:31: there is no check named "lnt". Add that check`}},

		{"files of the wrong type", check("a", ", files: b"), []string{`2:30: "files" must be a list`}},
		{"dir in the git folder", check("a", ", dir: .git/hooks"), []string{`2:28: "dir" is inside the .git folder`}},
		{"dir with a colon and a slash at the end", check("a", ", dir: 'a:b/'"), []string{`2:28: "dir" has a "." or an extra "/" that is not needed. Write it as "a:b"`}},
		{"dir with a slash at the end", check("a", ", dir: packages/api/"), []string{`2:28: "dir" has a "." or an extra "/" that is not needed. Write it as "packages/api"`}},
		{"empty files", check("a", ", files: []"), []string{`2:30: "files" is empty, so this check's pass would fit every commit. List the files the check depends on, or remove "files" to depend on every file`}},
		{"files that only exclude", check("a", ", files: ['!docs/**', '!*.md']"), []string{`2:30: "files" only excludes files, so this check's pass would fit every commit. To depend on every other file, put "**" first in the list`}},
		{"absolute dir", check("a", ", dir: /srv"), []string{`2:28: "dir" is an absolute path`}},
		{"dir outside the repository", check("a", ", dir: ../b"), []string{`2:28: "dir" contains ".."`}},
		{"blank dir", check("a", ", dir: ''"), []string{`2:28: "dir" is blank`}},
		{"dir is the root", check("a", ", dir: ."), []string{`2:28: "dir" is the repository root itself. Name something inside it, or remove it`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, "checks:\n"+tt.input+"version: 1\n", tt.want)
		})
	}
}

func TestValidateSettings(t *testing.T) {
	t.Parallel()

	const (
		absolute = `is an absolute path. Write it relative to the repository root, without a "/" at the start`
		outside  = `contains "..", which could lead outside the repository`
		root     = "is the repository root itself"
		one      = `A variable may be in only one of "set", "inherit" and "inherit_untracked"`
		badName  = "is not a valid variable name. Use only letters, digits and underscores, and do not start with a digit. "
		always   = "may not be named here, because womm always passes it from your shell. Remove it"
		token    = "may not be named here, because womm never passes a GitHub token to commands. Remove it"
		own      = `may not be named here, because womm keeps WOMM and names that start with "WOMM_" for itself`
		badPort  = `an item in "ports" must start with a lowercase letter and use only lowercase letters, digits and underscores, because it becomes part of a variable name such as WOMM_PORT_APP. `
		git      = "is inside the .git folder, which womm manages itself in the clean copy. Remove it"
		stale    = "so womm could not tell when the cache is out of date"
	)

	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"variable in two lists", "env:\n  set: {A: x}\n  inherit: [A]\n", []string{`3:13: "A" is already in "set", on line 2. ` + one + ". Keep only one of them"}},
		{"variable in the other two lists", "env:\n  inherit_untracked: [A]\n  inherit: [B, A]\n", []string{`3:16: "A" is already in "inherit_untracked", on line 2. ` + one}},
		{"variable in set last", "env:\n  inherit: [A]\n  set:\n    A: x\n", []string{`4:5: "A" is already in "inherit", on line 2. ` + one}},
		{"variable in all three lists", "env: {set: {A: x}, inherit: [A], inherit_untracked: [A]}\n", []string{`1:30: "A" is already in "set"`, `1:54: "A" is already in "set"`}},
		{"variable twice in a list", "env: {inherit: [A, B, A]}\n", []string{`1:23: "A" is already in this list, on line 1. Keep only one of them`}},
		{"variables always passed", "env: {set: {PATH: x}, inherit: [HOME, USER, SHELL, TERM, TMPDIR, LANG, LC_ALL]}\n", []string{
			`1:13: "PATH" ` + always, `1:33: "HOME" ` + always, `1:39: "USER" ` + always, `1:45: "SHELL" ` + always,
			`1:52: "TERM" ` + always, `1:58: "TMPDIR" ` + always, `1:66: "LANG" ` + always, `1:72: "LC_ALL" ` + always,
		}},
		{"token variables", "env: {set: {GH_TOKEN: x}, inherit: [GITHUB_TOKEN], inherit_untracked: [WOMM_GITHUB_TOKEN]}\n", []string{
			`1:13: "GH_TOKEN" ` + token, `1:37: "GITHUB_TOKEN" ` + token, `1:72: "WOMM_GITHUB_TOKEN" ` + token,
		}},
		{"womm's own variables", "env: {inherit: [WOMM, WOMM_X]}\n", []string{`1:17: "WOMM" ` + own, `1:23: "WOMM_X" ` + own}},
		{"invalid variable names", "env: {set: {A-B: x, 1A: x}, inherit: [$C, D=1, 'E F', \"G\\n\"]}\n", []string{
			`1:13: "A-B" ` + badName + `Did you mean "A_B"?`, `1:21: "1A" ` + badName + "Choose another name", `1:39: "$C" ` + badName + `Did you mean "C"?`,
			`1:43: "D=1" ` + badName + `Did you mean "D"?`, `1:48: "E F" ` + badName + "Choose another name", `1:55: "G\n" ` + badName,
		}},
		{"zero byte in a value", "env: {set: {A: \"x\\0\"}}\n", []string{`1:16: "A" contains the character U+0000, which cannot be passed to a command`}},
		{"zero byte in a command", "before: [\"x\\0\"]\n", []string{`1:10: an item in "before" contains the character U+0000`}},

		{"absolute paths", "copy: [/a]\nsetup: {run: x, files: [/b], cache: [/]}\n", []string{`1:8: an item in "copy" ` + absolute, `2:25: an item in "files" ` + absolute, `2:38: an item in "cache" ` + absolute}},
		{"paths that go up", "copy: [../a]\nsetup: {run: x, files: [b/../c], cache: [d/..]}\n", []string{`1:8: an item in "copy" ` + outside, `2:25: an item in "files" ` + outside, `2:42: an item in "cache" ` + outside}},
		{"home folder", "copy: [~/.npmrc]\n", []string{`1:8: an item in "copy" starts with "~", which womm does not expand`}},
		{"paths to the root", "copy: [.]\nsetup: {run: x, files: [./], cache: [.]}\n", []string{`1:8: an item in "copy" ` + root, `2:25: an item in "files" ` + root, `2:38: an item in "cache" ` + root}},
		{"other spellings of a path", "copy: [./a, b//c, d/./e]\n", []string{
			`1:8: an item in "copy" has a "." or an extra "/" that is not needed. Write it as "a"`, `1:13: an item in "copy" has a "." or an extra "/" that is not needed. Write it as "b/c"`,
			`1:19: an item in "copy" has a "." or an extra "/" that is not needed. Write it as "d/e"`,
		}},
		{"copied name that starts with a mark", "copy: [./!a]\n", []string{`1:8: an item in "copy" has a "." or an extra "/" that is not needed. Write it as "!a"`}},
		{"no suggestion of a blank name", "copy: ['./ ']\n", []string{`1:8: an item in "copy" has a "." or an extra "/" that is not needed. Remove it`}},
		{"copied name with a comment sign", "copy: ['./a #b']\n", []string{`1:8: an item in "copy" has a "." or an extra "/" that is not needed. Write it as "a #b". Copy the double quotes too, because YAML would not read the same text without them`}},
		{"copied file twice", "copy:\n  - a\n  - b\n  - a\n  - 'a'\n", []string{`4:5: "a" is already in this list, on line 2. Keep only one of them`, `5:5: "a" is already in this list, on line 2`}},
		{"copied file in another spelling", "copy:\n  - a/b\n  - ./a//b\n", []string{`3:5: "./a//b" names a file that is already in this list, on line 2. Keep only one of them`}},
		{"copied file misspelt first", "copy:\n  - ./a\n  - a\n", []string{`2:5: an item in "copy" has a "." or an extra "/" that is not needed. Write it as "a"`, `3:5: "a" is already in this list, on line 2`}},
		{"copied folder and file", "copy: [a/, a]\n", []string{`1:8: an item in "copy" must be a file, and a "/" at the end`}},
		{"exclusions outside the repository", "setup: {run: x, files: ['!../x', a], cache: ['!/x', '!~/x', a]}\n", []string{
			`1:25: an item in "files" ` + outside, `1:46: an item in "cache" ` + absolute, `1:53: an item in "cache" starts with "~"`,
		}},
		{"other spelling of an exclusion", "setup: {run: x, files: [a], cache: ['build/**', '!./build/gen']}\n", []string{`1:49: an item in "cache" has a "." or an extra "/" that is not needed. Write it as "!build/gen"`}},
		{"exclusion of nothing", "setup: {run: x, files: [a, '!']}\n", []string{`1:28: an item in "files" is only a "!", which excludes nothing. Write the pattern to exclude after it, or remove it`}},
		{"exclusion of the root", "setup: {run: x, files: [a, '!.']}\n", []string{`1:28: an item in "files" ` + root}},
		{"path that would become an exclusion", "setup: {run: x, files: [./!a]}\n", []string{`1:25: an item in "files" has a "." or an extra "/" that is not needed. Write it as "\\!a"`}},
		{"git folder", "copy: [.git/config, ./.git]\nsetup: {run: x, files: [.git/HEAD, '!.git'], cache: [.GIT, .git/]}\n", []string{
			`1:8: an item in "copy" ` + git, `1:21: an item in "copy" ` + git, `2:25: an item in "files" ` + git, `2:36: an item in "files" ` + git,
			`2:54: an item in "cache" ` + git, `2:60: an item in "cache" ` + git,
		}},
		{"control character in a path", "copy: [\"a\\nb\"]\nsetup: {run: x, files: [\"!\\ta\"]}\n", []string{`1:8: an item in "copy" contains a line break or another control character. Remove it`, `2:24: "files" only excludes files`, `2:25: an item in "files" contains a line break`}},
		{"long path in a suggestion", "copy: [./" + strings.Repeat("a", 60) + "]\n", []string{`1:8: an item in "copy" has a "." or an extra "/" that is not needed. Write it as "` + strings.Repeat("a", 60) + `"`}},
		{"copy of a folder", "copy: [certs/]\n", []string{`1:8: an item in "copy" must be a file, and a "/" at the end means a folder. Name each file in the folder that is needed`}},
		{"copy of a folder by its dot", "copy: [a/.]\n", []string{`1:8: an item in "copy" must be a file, and a "/." at the end means a folder. Name each file in the folder that is needed`}},

		{"cache without files", "setup:\n  run: x\n  cache: [a]\n", []string{`3:10: "cache" is set and "files" is not, ` + stale + `. Add "files" to "setup", listing everything the install reads, such as the lockfile`}},
		{"cache with empty files", "setup: {run: x, files: [], cache: [a]}\n", []string{`1:24: "files" includes no files, ` + stale + `. List everything the install reads`}},
		{"cache with files that only exclude", "setup: {run: x, cache: [a], files: ['!b']}\n", []string{`1:36: "files" includes no files, ` + stale}},
		{"setup files that only exclude, without a cache", "setup: {run: x, files: ['!b', '!c']}\n", []string{`1:24: "files" only excludes files, so womm could not tell when a check has to run again. List everything that setup reads, such as the lockfile. To depend on every other file, put "**" first in the list`}},
		{"cache that only excludes", "setup: {run: x, files: [a], cache: ['!x']}\n", []string{`1:36: "cache" only excludes files, so womm would save an empty cache and later skip the install. List the folders that the install creates`}},
		{"no suggestion of a refused variable", "env: {inherit: [$PATH, WOMM-X, $LC_ALL]}\n", []string{
			`1:17: "$PATH" ` + badName + "Choose another name", `1:24: "WOMM-X" ` + badName + "Choose another name", `1:32: "$LC_ALL" ` + badName + "Choose another name",
		}},
		{"cache with unreadable files", "setup: {run: x, cache: [a], files: b}\n", []string{`1:36: "files" must be a list`}},

		{"parallel zero", "parallel: 0\n", []string{`1:11: "parallel" must be at least 1. Write how many checks may run at once, or remove it to use half the machine's cores`}},
		{"tag on parallel zero", "parallel: !!int 0\n", []string{`1:11: this starts with "!"`}},
		{"port names", "ports: [App, my-db, 1st, _a, '80']\n", []string{
			"1:9: " + badPort + `Did you mean "app"?`, "1:14: " + badPort + `Did you mean "my_db"?`, "1:21: " + badPort + "Choose another name",
			"1:26: " + badPort + `Did you mean "a"?`, "1:30: " + badPort + "Choose another name",
		}},
		{"repeated port", "ports:\n  - app\n  - app\n", []string{`3:5: "app" is already in this list, on line 2`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, tt.input+restOfFile, tt.want)
		})
	}
}

func TestValidateRepo(t *testing.T) {
	t.Parallel()

	const (
		problem = `1:7: "repo" must be the owner and name of a GitHub repository, such as "octo/app", not `
		meant   = `. Did you mean "octo/app"?`
	)

	for input, advice := range map[string]string{
		"app":                              ".",
		"octo/app/x":                       ".",
		"octo/":                            ".",
		"/app":                             ".",
		"octo/..":                          ".",
		"octo/.":                           ".",
		"-octo/app":                        ".",
		"octo/a b":                         ".",
		"https://example.com/octo/app":     ".",
		"octo/app.git":                     meant,
		"github.com/octo/app":              meant,
		"https://github.com/octo/app":      meant,
		"https://github.com/octo/app.git/": meant,
		"git@github.com:octo/app.git":      meant,
		"ssh://git@github.com/octo/app":    meant,
	} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, fmt.Sprintf("repo: %q", input)+restOfFile, []string{problem + fmt.Sprintf("%q", input) + advice})
		})
	}
}

func TestValidateBase(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		"HEAD", "@", "-a", "a b", "a..b", "a.", "/a", "a/", "a//b", ".a", "a/.b", "a.lock", "a.lock/b",
		"a~1", "a^", "a:b", "a?", "a*", "a[b", `a\b`, "a@{1}", "a\n", "a\x7f",
	} {
		t.Run("rejects "+input, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, fmt.Sprintf("base: %q", input)+restOfFile, []string{
				fmt.Sprintf(`1:7: "base" must be a branch name or none, and git does not accept %q as a branch name`, input),
			})
		})
	}

	for input, advice := range map[string]string{
		"refs/heads/release/1":     `Did you mean "release/1"?`,
		"refs/remotes/origin/main": "Write only the name, such as main",
		"refs/heads/HEAD":          "Write only the name, such as main",
		"refs/heads/-x":            "Write only the name, such as main",
		"refs/heads/refs/heads/a":  "Write only the name, such as main",
		"refs/heads/none":          "Write only the name, such as main",
		`"refs/heads/\u00a0"`:      "Write only the name, such as main",
		`"refs/heads/a\u00a0b"`:    `Did you mean "a\u00a0b"? Copy the double quotes too, because YAML would not read the same text without them`,
	} {
		t.Run("rejects "+input, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, "base: "+input+restOfFile, []string{`1:7: "base" must be only the name of a branch, without "refs/". ` + advice})
		})
	}

	for _, input := range []string{"None", "NONE"} {
		t.Run("rejects "+input, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, "base: "+input+restOfFile, []string{`1:7: "base" must be a branch name, or none in lowercase, not "` + input + `". Did you mean "none"?`})
		})
	}

	for _, input := range []string{"none", "main", "release/1.x", "feat/a-b_c", "a@b", "a.b", "é", "headless"} {
		t.Run("accepts "+input, func(t *testing.T) {
			t.Parallel()

			config, err := Parse([]byte("base: "+input+restOfFile), runningVersion)
			if err != nil {
				t.Fatal(err)
			}

			if config.Base != input {
				t.Errorf("got %q, want %q", config.Base, input)
			}
		})
	}
}

func TestValidateAccepts(t *testing.T) {
	t.Parallel()

	for name, input := range map[string]string{
		"check names":                 "version: 1\nchecks: [{name: 2e, run: x}, {name: a--b, run: x}, {name: " + strings.Repeat("a", 64) + ", run: x}]",
		"advisory needs blocking":     "version: 1\nchecks: [{name: a, run: x}, {name: b, run: x, advisory: true, needs: [a]}]",
		"advisory needs advisory":     "version: 1\nchecks: [{name: a, run: x}, {name: b, run: x, advisory: true}, {name: c, run: x, advisory: true, needs: [b]}]",
		"needs a later check":         "version: 1\nchecks: [{name: a, run: x, needs: [b]}, {name: b, run: x}]",
		"needs in a diamond":          "version: 1\nchecks: [{name: a, run: x, needs: [b, c]}, {name: b, run: x, needs: [d]}, {name: c, run: x, needs: [d]}, {name: d, run: x}]",
		"exclusion after a pattern":   "version: 1\nchecks: [{name: a, run: x, files: ['**', '!docs/**']}]",
		"port names":                  "ports: [db2, test_db, a_]" + restOfFile,
		"variables like minimal":      "env: {set: {Path: x, LANGUAGE: x, LC: x, _A1: x}, inherit: [WOMMAT, a]}" + restOfFile,
		"dots in names":               "copy: [a..b, .env, ...c, a~, .gitignore, a/.git, '!a']" + restOfFile,
		"copies that a disk may join": "copy: [a, A, \"\\u00e9\", \"e\\u0301\"]" + restOfFile,
		"patterns in cache":           "setup: {run: x, files: [a], cache: ['**/node_modules', dist/, '!dist/x', '\\!a']}" + restOfFile,
		"empty cache":                 "setup: {run: x, cache: []}" + restOfFile,
		"empty files with no cache":   "setup: {run: x, files: []}" + restOfFile,
		"repository after a dash":     "repo: octo/-app" + restOfFile,
		"repository with dots":        "repo: octo-org/app.github.io" + restOfFile,
		"repository that ends in it":  "repo: octo/digit" + restOfFile,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := Parse([]byte(input), runningVersion); err != nil {
				t.Error(err)
			}
		})
	}
}

// A wrong "repo" is often a whole address, and that can hold a password.
func TestRepoHidesPassword(t *testing.T) {
	t.Parallel()

	const (
		problem = `1:7: "repo" must be the owner and name of a GitHub repository, such as "octo/app", not `
		secret  = "made-up-secret"
		hidden  = "a text that womm does not show, because it can hold a password."
	)

	for input, shown := range map[string]string{
		"https://x:" + secret + "@github.com/octo/app":          `"https://***@github.com/octo/app".`,
		"https://" + secret + "@github.com/octo/app":            `"https://***@github.com/octo/app".`,
		"https://x:" + secret + "/@" + secret + "@host/a":       `"https://***@host/a".`,
		"git@" + secret + "@github.com:octo/app":                `"***@github.com:octo/app".`,
		"x:" + secret + "@github.com/octo/app":                  `"***@github.com/octo/app".`,
		"https://x:a\n" + secret + "@github.com/octo/app":       `"https://***@github.com/octo/app".`,
		"https://github.com/octo/app?token=" + secret:           hidden,
		"https://github.com/octo/app#" + secret:                 hidden,
		"octo/app?x":                                            hidden,
		"ext::" + secret:                                        hidden,
		secret + " https://github.com/octo/app":                 hidden,
		"https://a@host/ https://x:" + secret + "/rest":         hidden,
		"https://x:" + secret:                                   hidden,
		"https://x:" + secret + "/octo/app":                     hidden,
		"https://x:12" + secret + "/octo/app":                   hidden,
		"https://example.com:8080/octo/app":                     `"https://example.com:8080/octo/app".`,
		"https://example.com/octo:app":                          `"https://example.com/octo:app".`,
		"work:octo/app":                                         `"work:octo/app".`,
		"git@example.com:octo/app":                              `"git@example.com:octo/app".`,
		"ssh://git@example.com/octo/" + strings.Repeat("a", 20): `"ssh://git@example.com/octo/aaaaaaaaaaaaa...".`,
	} {
		t.Run(shown, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, fmt.Sprintf("repo: %q", input)+restOfFile, []string{problem + shown})
		})
	}
}

// An address can stand in any other place by mistake.
func TestAddressInTheWrongPlaceHidesPassword(t *testing.T) {
	t.Parallel()

	const (
		secret = "made-up-secret"
		noText = "a text that womm does not show, because it can hold a password"
	)

	for input, want := range map[string]string{
		"base: %q":             `"base" must be a branch name or none, and git does not accept %s as`,
		"requires: %q":         `not %s. Write the oldest`,
		"parallel: %q":         `not the text %s`,
		"comment: %q":          `not the text %s`,
		"comment: {%q: 1}":     `unknown setting %s in "comment"`,
		"%q: 1":                `unknown setting %s in womm.yml`,
		"%q: 1\n%[1]q: 2":      `%s is already set on line 1`,
		"copy: [%q]":           `an extra "/" that is not needed. Remove it`,
		"copy: [%q, %[1]q]":    `%s names a file that is already in this list`,
		"env: {set: {%q: x}}":  `%s is not a valid variable name`,
		"env: {set: {%q: 1}}":  `%s must be text`,
		"env: {inherit: [%q]}": `%s is not a valid variable name`,
		"ports: [%q]":          `Choose another name`,
		"setup: {run: x, files: [a], cache: [%q]}":            `an extra "/" that is not needed. Remove it`,
		"checks: [{name: %q, run: x}]":                        `with a letter or digit, not %s. Choose another name`,
		"checks: [{name: %q, run: x}, {name: %[1]q, run: x}]": `is already named %s`,
		"checks: [{name: a, run: x, needs: [%q]}]":            `there is no check named %s`,
		"checks: [{name: a, run: x, dir: %q}]":                `an extra "/" that is not needed. Remove it`,
		"checks: [{name: a, run: x, files: [%q]}]":            `nothing between two slashes`,
		"checks: [{name: a, run: x, timeout: %q}]":            `not the text %s`,
	} {
		for address, shown := range map[string]string{
			"https://x:" + secret + "@host/a": `"https://***@host/a"`,
			"https://x:" + secret:             noText,
			"ssh://x:" + secret + "@host/a":   `"ssh://***@host/a"`,
		} {
			_, err := Parse(fmt.Appendf(nil, input+"\n", address), runningVersion)
			if err == nil {
				t.Errorf("%s: no error", input)

				continue
			}

			got := strings.ReplaceAll(err.Error(), "the text "+noText, "WRONG")

			want := want
			if shown == noText {
				want = strings.Replace(want, "the text ", "", 1)
			}

			if strings.Contains(want, "%s") {
				want = fmt.Sprintf(want, shown)
			}

			if !strings.Contains(got, want) || strings.Contains(got, secret) {
				t.Errorf("%s: %v, want %s", input, err, want)
			}
		}
	}
}

func TestShowLine(t *testing.T) {
	t.Parallel()

	const line = "https://github.com/octo/app"

	for _, tt := range []struct {
		others []string
		want   string
	}{
		{nil, `"` + line + `"`},
		{[]string{"git@github.com:octo/app", "ssh://git@github.com/octo/app", "a"}, `"` + line + `"`},
		{[]string{"a", "x@host"}, notShown},
		{[]string{"https://x@host", "a"}, notShown},
		{[]string{"@host"}, notShown},
	} {
		if got := ShowLine(line, append(tt.others, line)); got != tt.want {
			t.Errorf("beside %q: %s, want %s", tt.others, got, tt.want)
		}
	}

	if got := ShowLine("https://x@host", []string{"https://x@host"}); got != `"https://***@host"` {
		t.Errorf("a line alone: %s", got)
	}

	if got, want := ShowAddress(strings.Repeat("a", 300)), `"`+strings.Repeat("a", 200)+`"`; got != want {
		t.Errorf("a long text: %s", got)
	}
}
