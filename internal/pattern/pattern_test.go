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
		{"**/", faultFoldersOnly},
		{"a/**/", faultFoldersOnly},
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

	_, err := Compile([]string{"/a", "src/**", "b//c"})
	if err == nil {
		t.Fatal("Compile succeeded, want an error")
	}

	want := `pattern 1, "/a": patterns always start at the repository root. Remove the "/" at the start
pattern 3, "b//c": there is nothing between two slashes. Write a single "/"`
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
	}{
		{"keeps the given order", []string{"b", "a"}, Options{}, []string{"a", "c", "b"}, []string{"a", "b"}, nil},
		{"last match wins", []string{"src", "!src/gen", "src/gen/keep"}, Options{}, []string{"src/a", "src/gen/b", "src/gen/keep"}, []string{"src/a", "src/gen/keep"}, nil},
		{"order matters", []string{"!src/gen", "src"}, Options{}, []string{"src/gen/b"}, []string{"src/gen/b"}, nil},
		{"overlapping patterns all count as matched", []string{"src/a", "src/**", "**/a"}, Options{}, []string{"src/a"}, []string{"src/a"}, nil},
		{"typo", []string{"scr/**", "a", "!nothing", "b"}, Options{}, []string{"a", "src/b"}, []string{"a"}, []int{0, 3}},
		{"everything excluded again", []string{"a", "!a"}, Options{}, []string{"a", "b"}, nil, nil},
		{"one pattern excluded again", []string{"a", "!a", "b"}, Options{}, []string{"a", "b"}, []string{"b"}, nil},
		{"only exclusions", []string{"!a"}, Options{}, []string{"a", "b"}, nil, nil},
		{"empty list", nil, Options{}, []string{"a"}, nil, nil},
		{"no paths", []string{"**"}, Options{}, nil, nil, []int{0}},
		{"config file without the option", []string{"**"}, Options{}, []string{"a", "womm.yml"}, []string{"a", "womm.yml"}, nil},
		{"config file left out", []string{"**"}, byName, []string{"a", "womm.yml", "b/womm.yml"}, []string{"a", "b/womm.yml"}, nil},
		{"config file by name", []string{"a", "womm.yml"}, byName, []string{"a", "womm.yml"}, []string{"a", "womm.yml"}, nil},
		{"config file by name, then excluded", []string{"**", "womm.yml", "!*.yml"}, byName, []string{"a", "womm.yml"}, []string{"a"}, nil},
		{"config file by name only in an exclusion", []string{"!womm.yml", "**"}, byName, []string{"a", "womm.yml"}, []string{"a"}, nil},
		{"config file by wildcard only", []string{"a", "*.yml"}, byName, []string{"a", "womm.yml"}, []string{"a"}, []int{1}},
		{"config file by an escaped name", []string{`womm\.yml`}, byName, []string{"womm.yml"}, nil, []int{0}},
		{"config file by name but missing", []string{"womm.yml"}, byName, []string{"a"}, nil, []int{0}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := compile(t, test.patterns...).Select(test.paths, test.options)

			if !slices.Equal(got.Paths, test.want) {
				t.Errorf("Paths = %q, want %q", got.Paths, test.want)
			}

			if !slices.Equal(got.Unmatched, test.unmatched) {
				t.Errorf("Unmatched = %v, want %v", got.Unmatched, test.unmatched)
			}
		})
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
		list.Select(paths, Options{OnlyByName: "womm.yml"})
	}
}
