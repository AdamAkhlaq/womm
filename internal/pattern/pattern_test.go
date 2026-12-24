package pattern

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func compile(tb testing.TB, patterns ...string) *List {
	tb.Helper()

	list, err := Compile(patterns)
	if err != nil {
		tb.Fatal(err)
	}

	return list
}

func TestMatchOnePattern(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pattern string
		match   []string
		differ  []string
	}{
		{"package.json", []string{"package.json", "package.json/x"}, []string{"a/package.json", "Package.json", "package.json5", "package_json"}},
		{"**/package.json", []string{"package.json", "a/package.json", "a/b/package.json"}, []string{"a/xpackage.json"}},
		{"src", []string{"src", "src/a", "src/a/b"}, []string{"a/src", "srcs", "sr"}},
		{"src/", []string{"src/a", "src/a/b"}, []string{"src", "a/src/b"}},
		{"src/**", []string{"src/a", "src/a/b", "src/.env"}, []string{"src", "srcs/a"}},
		{"src/**/**", []string{"src/a", "src/a/b"}, []string{"src"}},
		{"src/*", []string{"src/a", "src/a/b", "src/.env"}, []string{"src", "a/src/b"}},
		{"**", []string{"a", "a/b", ".env", "a/.b/c", "womm.yml"}, nil},
		{"**/*/", []string{"a/b", "a/b/c"}, []string{"a"}},
		{"**/node_modules", []string{"node_modules/a", "a/node_modules/b", "node_modules"}, []string{"a/node_module"}},
		{"**/b/", []string{"b/x", "a/b/x", "b/b"}, []string{"a/b", "b"}},
		{"a/**/b", []string{"a/b", "a/x/b", "a/x/y/b", "a/x/b/y"}, []string{"a", "ab", "a/xb", "x/a/b"}},
		{"a/**/b/**/c", []string{"a/b/c", "a/x/b/b/y/c"}, []string{"a/c/b", "a/b"}},
		{"*", []string{"a", ".a", "a/b"}, nil},
		{"*.go", []string{"a.go", ".go", "a.go/b"}, []string{"a/b.go", "a.goo", "a.GO"}},
		{"a*b*c", []string{"abc", "axbxbxc"}, []string{"ab", "acb", "a/b/c", "abcd"}},
		{"a?c", []string{"abc", "a c", "a\nc", "aéc", "a\xffc"}, []string{"ac", "abbc", "a/c"}},
		{"[abc]", []string{"a", "b", "c"}, []string{"d", "A", "ab"}},
		{"[a-c]x", []string{"ax", "cx"}, []string{"dx", "-x"}},
		{"[!a-c]", []string{"d", "é", "\xff", "!"}, []string{"a", "c"}},
		{"[^a-c]", []string{"d", "^"}, []string{"b"}},
		{"x[!a]y", []string{"xby"}, []string{"x/y", "xay", "xy"}},
		{"[]a]", []string{"]", "a"}, []string{"b"}},
		{"[!]a]", []string{"b"}, []string{"]", "a"}},
		{"[a-]", []string{"a", "-"}, []string{"b"}},
		{"[-a]", []string{"a", "-"}, []string{"b"}},
		{`[a\-c]`, []string{"a", "-", "c"}, []string{"b"}},
		{`[\]\\]`, []string{"]", `\`}, []string{"["}},
		{`[\!a]`, []string{"!", "a"}, []string{"b"}},
		{"a[+-9]b", []string{"a.b", "a5b"}, []string{"a/b"}},
		{"[а-я]", []string{"ж"}, []string{"a", "\xd0"}},
		{"*[!é]", []string{"éa", "a"}, []string{"é", "aé"}},
		{`\!a`, []string{"!a"}, []string{"a", `\!a`}},
		{`\*\?\[a]`, []string{"*?[a]"}, []string{"xya", `\*\?\[a]`}},
		{`*\*`, []string{"*", "a*"}, []string{"a"}},
		{`a\\b`, []string{`a\b`}, []string{"ab", `a\\b`}},
		{`\a`, []string{"a"}, []string{`\a`}},
		{"#a", []string{"#a"}, nil},
		{"{a,b}", []string{"{a,b}"}, []string{"a", "b"}},
		{"a]", []string{"a]"}, []string{"a"}},
		{" a b", []string{" a b"}, []string{"a b"}},
		{`a\ `, []string{"a "}, []string{"a", `a\ `}},
		{"a\nb", []string{"a\nb"}, []string{"a"}},
		{"caf\xe9", []string{"caf\xe9"}, []string{"café", "caf\xe8"}},
		{"caf\xe9*", []string{"caf\xe9", "caf\xe9s"}, []string{"café", "caf\xe8"}},
		{"...", []string{"..."}, []string{".."}},
	}

	for _, test := range tests {
		t.Run(test.pattern, func(t *testing.T) {
			t.Parallel()

			list := compile(t, test.pattern)

			for _, path := range test.match {
				if !list.Match(path) {
					t.Errorf("%q does not match %q, want a match", test.pattern, path)
				}
			}

			for _, path := range test.differ {
				if list.Match(path) {
					t.Errorf("%q matches %q, want no match", test.pattern, path)
				}
			}
		})
	}
}

func TestCompileRefusesMalformedPatterns(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pattern string
		want    string
	}{
		{"", faultEmpty},
		{"!", faultBareExclude},
		{"!!a", faultDoubleNegate},
		{"a\x00b", faultNUL},
		{"/", faultLeadingSlash},
		{"/a", faultLeadingSlash},
		{"!/a", faultLeadingSlash},
		{" ", faultTrailing},
		{"a ", faultTrailing},
		{"a\t", faultTrailing},
		{"a\n", faultTrailing},
		{"a\r", faultTrailing},
		{`a\  `, faultTrailing},
		{`a\\ `, faultTrailing},
		{"a//b", faultEmptySegment},
		{"a//", faultEmptySegment},
		{"**//a", faultEmptySegment},
		{".", faultDot},
		{"./a", faultDot},
		{"a/.", faultDot},
		{`a/\./b`, faultDot},
		{"..", faultDotDot},
		{"!a/../b", faultDotDot},
		{"a**b", faultDoubleStar},
		{"**a", faultDoubleStar},
		{"a**", faultDoubleStar},
		{"***", faultDoubleStar},
		{"a/**.go", faultDoubleStar},
		{"**/", `"**/" at the end leaves out the files directly in the folder. Write "**" to match every file, or "**/*/" to match only files in folders below`},
		{"!a/**/", `"**/" at the end leaves out the files directly in the folder. Write "!a/**" to match every file, or "!a/**/*/" to match only files in folders below`},
		{`a\`, faultEndEscape},
		{`a\\\`, faultEndEscape},
		{`a\/b`, faultSlashEscape},
		{"[", faultUnclosed},
		{"[]", faultUnclosed},
		{"[!]", faultUnclosed},
		{"a[bc", faultUnclosed},
		{"[a/b", faultUnclosed},
		{`[a\`, faultUnclosed},
		{`[a\]`, faultUnclosed},
		{"[a-", faultUnclosed},
		{`[a-\`, faultUnclosed},
		{"[a/b]", faultClassSlash},
		{`[a\/b]`, faultClassSlash},
		{"[/-9]", faultClassSlash},
		{"[+-/]", faultClassSlash},
		{"[[:alpha:]]", faultClassName},
		{"[z-a]", faultClassRange},
	}

	for _, test := range tests {
		t.Run(test.pattern, func(t *testing.T) {
			t.Parallel()

			_, err := Compile([]string{"ok", test.pattern})

			compileError, ok := errors.AsType[*CompileError](err)
			if !ok {
				t.Fatalf("Compile(%q) returned %v, want a *CompileError", test.pattern, err)
			}

			want := []Problem{{Index: 1, Pattern: test.pattern, Message: test.want}}
			if !slices.Equal(compileError.Problems, want) {
				t.Errorf("got %q, want %q", compileError.Problems, want)
			}
		})
	}
}

func TestCompileReportsEveryProblem(t *testing.T) {
	t.Parallel()

	_, err := Compile([]string{"/a", "src/**", `b\/c`, "d\x1b\n", "caf\xe9//"})
	if err == nil {
		t.Fatal("Compile succeeded, want an error")
	}

	want := `pattern 1, "/a": patterns always start at the repository root. Remove the "/" at the start
pattern 3, "b\/c": a "\" cannot come before a "/". Remove the "\", or write "\\" for a backslash in a name
pattern 4, "d\x1b\n": this ends in white space. Remove it, or put a "\" before the last character if the name really ends that way
pattern 5, "caf\xe9//": there is nothing between two slashes. Write a single "/"`
	if err.Error() != want {
		t.Errorf("got:\n%s\nwant:\n%s", err, want)
	}
}

func TestSelect(t *testing.T) {
	t.Parallel()

	byName := Options{OnlyByName: "womm.yml"}

	tests := []struct {
		name      string
		patterns  []string
		options   Options
		paths     []string
		want      []string
		unmatched []int
		nothing   bool
	}{
		{"keeps the given order", []string{"b", "a"}, Options{}, []string{"a", "c", "b"}, []string{"a", "b"}, nil, false},
		{"last match wins", []string{"src", "!src/gen", "src/gen/keep"}, Options{}, []string{"src/a", "src/gen/b", "src/gen/keep"}, []string{"src/a", "src/gen/keep"}, nil, false},
		{"order matters", []string{"!src/gen", "src"}, Options{}, []string{"src/gen/b"}, []string{"src/gen/b"}, nil, false},
		{"overlapping patterns all count as matched", []string{"src/a", "src/**", "**/a"}, Options{}, []string{"src/a"}, []string{"src/a"}, nil, false},
		{"typo", []string{"scr/**", "a", "!nothing", "b"}, Options{}, []string{"a", "src/b"}, nil, []int{0, 3}, false},
		{"everything excluded again", []string{"a", "!a"}, Options{}, []string{"a", "b"}, nil, nil, true},
		{"one pattern excluded again", []string{"a", "!a", "b"}, Options{}, []string{"a", "b"}, []string{"b"}, nil, false},
		{"only exclusions", []string{"!a"}, Options{}, []string{"a", "b"}, nil, nil, true},
		{"everything excluded again by a wildcard", []string{"**", "!**"}, Options{}, []string{"a", "b"}, nil, nil, true},
		{"config file excluded again", []string{"womm.yml", "!womm.yml"}, byName, []string{"a", "womm.yml"}, nil, nil, true},
		{"typo, and the rest excluded again", []string{"a", "!a", "typo"}, Options{}, []string{"a", "b"}, nil, []int{2}, true},
		{"excluding pattern with the text of the file left out", []string{"**", "!a"}, Options{OnlyByName: "!a"}, []string{"!a", "b"}, []string{"b"}, nil, false},
		{"empty list", nil, Options{}, []string{"a"}, nil, nil, true},
		{"no paths", []string{"**"}, Options{}, nil, nil, []int{0}, true},
		{"config file without the option", []string{"**"}, Options{}, []string{"a", "womm.yml"}, []string{"a", "womm.yml"}, nil, false},
		{"config file left out", []string{"**"}, byName, []string{"a", "womm.yml", "b/womm.yml"}, []string{"a", "b/womm.yml"}, nil, false},
		{"config file by name", []string{"a", "womm.yml"}, byName, []string{"a", "womm.yml"}, []string{"a", "womm.yml"}, nil, false},
		{"config file by name, then excluded", []string{"**", "womm.yml", "!*.yml"}, byName, []string{"a", "womm.yml"}, []string{"a"}, nil, false},
		{"config file by name only in an exclusion", []string{"!womm.yml", "**"}, byName, []string{"a", "womm.yml"}, []string{"a"}, nil, false},
		{"config file by wildcard only", []string{"a", "*.yml"}, byName, []string{"a", "womm.yml"}, nil, []int{1}, false},
		{"config file by an escaped name", []string{`womm\.yml`}, byName, []string{"womm.yml"}, nil, []int{0}, true},
		{"config file by name but missing", []string{"womm.yml"}, byName, []string{"a"}, nil, []int{0}, true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := compile(t, test.patterns...).Select(test.paths, test.options)
			if !slices.Equal(got, test.want) {
				t.Errorf("Select returned %q, want %q", got, test.want)
			}

			if test.unmatched == nil && !test.nothing {
				if err != nil {
					t.Errorf("Select returned the error %q, want none", err)
				}

				return
			}

			selectError, ok := errors.AsType[*SelectError](err)
			if !ok {
				t.Fatalf("Select returned the error %v, want a *SelectError", err)
			}

			var unmatched []int
			for _, problem := range selectError.Unmatched {
				unmatched = append(unmatched, problem.Index)

				if problem.Pattern != test.patterns[problem.Index] {
					t.Errorf("pattern %d is reported as %q, want %q", problem.Index, problem.Pattern, test.patterns[problem.Index])
				}
			}

			if !slices.Equal(unmatched, test.unmatched) || selectError.Nothing != test.nothing {
				t.Errorf("got unmatched %v and nothing %t, want %v and %t", unmatched, selectError.Nothing, test.unmatched, test.nothing)
			}
		})
	}
}

func TestSelectErrorText(t *testing.T) {
	t.Parallel()

	const (
		typo      = `pattern 1, "scr/**": this matches no file, so it may be misspelt. Correct it, or remove it`
		noPattern = `there is no pattern, so no file is selected. Add "**" to select every file`
		onlyNots  = `every pattern starts with "!", so no file is selected. Start the list with "**" to select every file that they do not exclude`
		cancelled = `the "!" patterns exclude every file that the others match, so no file is selected. Remove or narrow the ones that exclude too much`
		byName    = `this matches only the file "womm.yml", which is left out unless a pattern is exactly its name. Write "womm.yml" instead to select that file, or remove this pattern`
	)

	files := []string{"a", "docs/b"}
	withConfig := []string{"a", "docs/b", "womm.yml"}

	tests := []struct {
		name     string
		patterns []string
		paths    []string
		want     string
	}{
		{"one typo among others", []string{"scr/**", "a"}, files, typo},
		{"only a typo", []string{"scr/**"}, files, typo},
		{"a typo and an exclusion", []string{"scr/**", "!docs/**"}, files, typo},
		{"a typo, and the rest excluded again", []string{"scr/**", "a", "!a"}, files, typo + "\n" + cancelled},
		{"everything excluded again", []string{"**", "!**"}, files, cancelled},
		{"only exclusions", []string{"!docs/**"}, files, onlyNots},
		{"empty list", nil, files, noPattern},
		{"only the file left out, by a wildcard", []string{"*.yml", "a"}, withConfig, `pattern 1, "*.yml": ` + byName},
		{"only the file left out, at any depth", []string{"**/womm.yml"}, withConfig, `pattern 1, "**/womm.yml": ` + byName},
		{"only the file left out, by an escaped name", []string{`womm\.yml`}, withConfig, `pattern 1, "womm\.yml": ` + byName},
		{"the file left out is missing", []string{"*.yml"}, files, `pattern 1, "*.yml": this matches no file, so it may be misspelt. Correct it, or remove it`},
		{"a typo beside the file left out", []string{"scr/**"}, withConfig, typo},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := compile(t, test.patterns...).Select(test.paths, Options{OnlyByName: "womm.yml"})
			if err == nil {
				t.Fatal("Select succeeded, want an error")
			}

			if err.Error() != test.want {
				t.Errorf("got:\n%s\nwant:\n%s", err, test.want)
			}
		})
	}
}

func TestSelectErrorNamesTheFileLeftOut(t *testing.T) {
	t.Parallel()

	_, err := compile(t, "conf/*").Select([]string{"conf/other.yml"}, Options{OnlyByName: "conf/other.yml"})
	if err == nil {
		t.Fatal("Select succeeded, want an error")
	}

	want := `pattern 1, "conf/*": this matches only the file "conf/other.yml", which is left out unless a pattern is exactly its name. Write "conf/other.yml" instead to select that file, or remove this pattern`
	if err.Error() != want {
		t.Errorf("got:\n%s\nwant:\n%s", err, want)
	}
}

// A matcher that backtracks exponentially would never finish these.
func TestMatchDoesNotBacktrackExponentially(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pattern string
		path    string
	}{
		{strings.Repeat("*a", 40) + "b", strings.Repeat("a", 4000)},
		{strings.Repeat("**/", 40) + "x", strings.Repeat("a/", 2000) + "y"},
		{strings.Repeat("**/a/", 40) + "x", strings.Repeat("a/", 2000) + "y"},
		{strings.Repeat("**/*a*a*/", 20) + "x", strings.Repeat("aaaaaaaa/", 400) + "y"},
	}

	for _, test := range tests {
		if compile(t, test.pattern).Match(test.path) {
			t.Errorf("%.20q matches, want no match", test.pattern)
		}
	}
}

func BenchmarkSelect(b *testing.B) {
	patterns := []string{"**", "!docs/**", "!**/*.md", "**/package.json", "src/**/*.ts", "!**/*.test.ts"}
	for len(patterns) < 36 {
		patterns = append(patterns, "packages/*/src/**/[a-m]*.ts")
	}

	paths := make([]string, 100_000)
	for i := range paths {
		paths[i] = "packages/app/src/components/button/" + strings.Repeat("x", i%20) + ".ts"
	}

	list := compile(b, patterns...)

	for b.Loop() {
		if _, err := list.Select(paths, Options{OnlyByName: "womm.yml"}); err == nil {
			b.Fatal("Select succeeded, want an error for the patterns that match nothing")
		}
	}
}
