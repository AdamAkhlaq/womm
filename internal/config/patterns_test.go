package config

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/AdamAkhlaq/womm/internal/pattern"
)

// Each file has room for one entry, written in place of the %s.
const (
	checkFilesInput = "version: 1\nchecks:\n  - name: a\n    run: x\n    files:\n      - é\n      - %s\n"
	setupFilesInput = "version: 1\nsetup:\n  run: x\n  files:\n    - é\n    - %s\nchecks: [{name: a, run: x}]\n"
	setupCacheInput = "version: 1\nsetup:\n  run: x\n  files: [a]\n  cache: [é, %s]\nchecks: [{name: a, run: x}]\n"
)

func TestMalformedPatterns(t *testing.T) {
	t.Parallel()

	const (
		invalid  = "is not a valid pattern: "
		twice    = `. In double quotes, YAML reads "\\" as one "\", so write each "\" in this advice twice`
		trailing = invalid + `this ends in white space. Remove it, or put a "\" before the last character if the name really ends that way` + twice
		control  = "contains a line break or another control character. Remove it"
		slash    = invalid + `patterns always start at the repository root. Remove the "/" at the start`
		absolute = `is an absolute path. Write it relative to the repository root, without a "/" at the start`
		between  = invalid + `there is nothing between two slashes. Write a single "/"`
		remove   = `has a "." or an extra "/" that is not needed. Remove it`
		needless = `has a "." or an extra "/" that is not needed. Write it as `
		// Following this makes a name that starts with "!", not an exclusion.
		removeMark = remove + `, and write "\!" for the "!" that the name starts with` + twice
		copyQuotes = `. Copy the double quotes too, because YAML would not read the same text without them`
		dot        = invalid + `"." is not supported. Write the path from the repository root, as in "src/**", or "**" for every file`
		root       = "is the repository root itself. Name something inside it, or remove it"
		up         = invalid + `".." is not supported. Write the path from the repository root`
		outside    = `contains "..", which could lead outside the repository. Write the path from the repository root, without ".."`
		stars      = invalid + `"**" must stand alone between slashes, as in "src/**/*.go". Write a single "*" to match within a name`
		escape     = invalid + `a "\" cannot come before a "/". Remove the "\", or write "\\" for a backslash in a name` + twice
		unclosed   = invalid + `this "[" has no closing "]". Add it, or write "\[" for a bracket in a name` + twice
		lone       = `is only a "!", which excludes nothing. Write the pattern to exclude after it, or remove it`
		blank      = "is blank. Give it a value, or remove it"
		zero       = `contains the character U+0000, which cannot be passed to a command. Remove the "\0" or other escape that stands for it`
	)

	tests := []struct {
		pattern string
		// inCheck is what follows the place in a check's files, and inSetup in
		// setup.files and setup.cache. An empty inSetup is the same as inCheck.
		inCheck string
		inSetup string
	}{
		{"", blank, ""},
		{" ", blank, ""},
		{"!", lone, ""},
		{"a\x00b", zero, ""},
		{"!!a", invalid + `a pattern can start with only one "!". Remove one, or write "\!" for a name that starts with "!"` + twice, ""},
		{"a ", trailing, ""},
		{"! ", trailing, ""},
		{"a\n", control, ""},
		{"!\ta", control, ""},
		{"a\x7f", control, ""},
		{"a\u0085**", control, ""},
		{"/a", slash, absolute},
		{"!/a", slash, absolute},
		{"a//b", between, needless + `"a/b"`},
		{"!a//b", between, needless + `"!a/b"` + copyQuotes},
		{"./a", dot, needless + `"a"`},
		{"./a/", dot, needless + `"a/"`},
		{"a//", between, needless + `"a/"`},
		{"a/.", dot, needless + `"a/"`},
		{"./!a", dot, needless + `"\\!a"` + copyQuotes},
		{"!./!a", dot, needless + `"!\\!a"` + copyQuotes},
		{`./\!a`, dot, needless + `"\\!a"` + copyQuotes},
		{"./!a ", trailing, removeMark},
		{"./!" + strings.Repeat("a", 100), dot, removeMark},
		{"./" + strings.Repeat("a", 100), dot, needless + `"` + strings.Repeat("a", 100) + `"`},
		{"./" + strings.Repeat("a", 101), dot, remove},
		{"a//b**", between, remove},
		{"./a\"b", dot, needless + `"a\"b"` + copyQuotes},
		{"./\u200b", dot, needless + `"\u200b"` + copyQuotes},
		{"!!//a", invalid + `a pattern can start with only one "!". Remove one, or write "\!" for a name that starts with "!"` + twice, remove},
		{".", dot, root},
		{`a/\./b`, dot, ""},
		{"../a", up, outside},
		{`a/\../b`, up, ""},
		{"a**b", stars, ""},
		{"!a**b", stars, ""},
		{"a/**/", invalid + `"**/" at the end leaves out the files directly in the folder. Write "a/**" to match every file, or "a/**/*/" to match only files in folders below`, ""},
		{"a%d/**/", invalid + `"**/" at the end leaves out the files directly in the folder. Write "a%d/**" to match every file, or "a%d/**/*/" to match only files in folders below`, ""},
		{
			strings.Repeat("é", 94) + "/**/",
			invalid + `"**/" at the end leaves out the files directly in the folder. Write "` + strings.Repeat("é", 94) + `/**" to match every file, or "` +
				strings.Repeat("é", 94) + `/**/*/" to match only files in folders below`, "",
		},
		{
			strings.Repeat("é", 95) + "/**/",
			invalid + `"**/" at the end leaves out the files directly in the folder. Remove the "/" at the end to match every file, or put "*/" after it to match only files in folders below`, "",
		},
		{
			strings.Repeat("\u00a0", 95) + "/**/",
			invalid + `"**/" at the end leaves out the files directly in the folder. Remove the "/" at the end to match every file, or put "*/" after it to match only files in folders below`, "",
		},
		{
			`!a"b/**/`,
			invalid + `"**/" at the end leaves out the files directly in the folder. Write "!a\"b/**" to match every file, or "!a\"b/**/*/" to match only files in folders below` + copyQuotes, "",
		},
		{
			"\u00a0\"/**/",
			invalid + `"**/" at the end leaves out the files directly in the folder. Write "\u00a0\"/**" to match every file, or "\u00a0\"/**/*/" to match only files in folders below` + copyQuotes, "",
		},
		{"[/**/", unclosed, ""},
		{
			`\*/**/`,
			invalid + `"**/" at the end leaves out the files directly in the folder. Write "\\*/**" to match every file, or "\\*/**/*/" to match only files in folders below` + copyQuotes, "",
		},
		{`a\`, invalid + `there is nothing after the "\" at the end. Remove it, or write "\\" for a backslash in a name` + twice, ""},
		{`a\/b`, escape, ""},
		{"a[b", unclosed, ""},
		{"[a/b]", invalid + `a "/" cannot be inside "[...]". Remove it, or write "\[" for a bracket in a name` + twice, ""},
		{"[[:alpha:]]", invalid + `named classes such as "[[:alpha:]]" are not supported. Write a range such as "[a-zA-Z]", or "\[" for a bracket` + twice, ""},
		{"[z-a]", invalid + `this "[...]" has a range that runs backwards. Write the lower character first, as in "[a-z]", or "\-" for a dash` + twice, ""},
	}

	for _, tt := range tests {
		t.Run(tt.pattern, func(t *testing.T) {
			t.Parallel()

			inSetup := tt.inSetup
			if inSetup == "" {
				inSetup = tt.inCheck
			}

			for _, place := range []struct{ input, want string }{
				{checkFilesInput, `7:9: an item in "files" ` + tt.inCheck},
				{setupFilesInput, `6:7: an item in "files" ` + inSetup},
				{setupCacheInput, `5:14: an item in "cache" ` + inSetup},
			} {
				_, err := Parse(fmt.Appendf(nil, place.input, fmt.Sprintf("%q", tt.pattern)), runningVersion)
				if want := "womm.yml:" + place.want; err == nil || err.Error() != want {
					t.Errorf("got:\n%v\nwant:\n%s", err, want)
				}
			}
		})
	}
}

// The advice about a backslash must work as it is written, in every form that
// YAML has for the entry.
func TestAdviceAboutBackslashesWorks(t *testing.T) {
	t.Parallel()

	const inDoubleQuotes = `In double quotes, YAML reads "\\" as one "\", so write each "\" in this advice twice`

	tests := []struct {
		pattern string
		advice  string
		// followed is the pattern with the advice followed.
		followed string
	}{
		{"!!a", `write "\!" for`, `\!!a`},
		{"a ", `put a "\" before the last character`, `a\ `},
		{"it's ", `put a "\" before the last character`, `it's\ `},
		{`a\`, `write "\\" for`, `a\\`},
		{`a\/b`, `write "\\" for`, `a\\/b`},
		{"a[b", `write "\[" for`, `a\[b`},
		{"[a/b]", `write "\[" for`, `\[a/b]`},
		{"[[:alpha:]]", `"\[" for`, `\[[:alpha:]]`},
		{"[z-a]", `"\-" for`, `[z\-a]`},
	}

	// A plain entry cannot start with "!" or "[", or end in a space.
	plain := func(text string) string {
		if strings.HasPrefix(text, "!") || strings.ContainsAny(text, "[] ") {
			return ""
		}

		return text
	}
	single := func(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }
	double := func(text string) string { return `"` + strings.ReplaceAll(text, `\`, `\\`) + `"` }

	block := func(text string) string { return "|-\n          " + text }
	styles := map[string]func(string) string{"plain": plain, "single quotes": single, "double quotes": double, "block": block}

	for _, tt := range tests {
		t.Run(tt.pattern, func(t *testing.T) {
			t.Parallel()

			for _, input := range []string{checkFilesInput, setupFilesInput, setupCacheInput} {
				for style, write := range styles {
					if write(tt.pattern) == "" || style == "block" && input == setupCacheInput {
						continue
					}

					_, err := Parse(fmt.Appendf(nil, input, write(tt.pattern)), runningVersion)
					if err == nil || !strings.Contains(err.Error(), tt.advice) || strings.Contains(err.Error(), inDoubleQuotes) != (style == "double quotes") {
						t.Errorf("%s: got error %v, want the advice %s, and the one on double quotes only there", style, err, tt.advice)
					}

					assertReads(t, input, write(tt.followed), tt.followed)
				}
			}
		})
	}
}

func assertReads(t *testing.T, input, written, want string) {
	t.Helper()

	config, err := Parse(fmt.Appendf(nil, input, written), runningVersion)
	if err != nil {
		t.Fatalf("%s: %v", written, err)
	}

	if !slices.ContainsFunc(slices.Collect(maps.Values(patternsIn(config))), func(list []string) bool { return slices.Contains(list, want) }) {
		t.Errorf("%s: %q is not in %q", written, want, patternsIn(config))
	}
}

// FuzzPatterns varies only the text of one entry. FuzzParse varies the whole
// file, and hardly ever makes one that is accepted but for a malformed pattern.
func FuzzPatterns(f *testing.F) {
	for _, seed := range []string{"src/**", "!a", "**/*.go", "[!a-z]", `a\ `, "é/"} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		for _, input := range []string{checkFilesInput, setupFilesInput, setupCacheInput} {
			if config, err := Parse(fmt.Appendf(nil, input, fmt.Sprintf("%q", text)), runningVersion); err == nil {
				assertPatternsCompile(t, config)
			}
		}

		// Text that is not UTF-8 is not written into the file as it is.
		if utf8.ValidString(text) {
			assertSuggestionsWork(t, "files", []string{text})
			assertSuggestionsWork(t, "setup.files", []string{text})
		}
	})
}

func TestMalformedPatternsAmongOtherProblems(t *testing.T) {
	t.Parallel()

	const (
		mark     = ` is only a "!"`
		stars    = " is not a valid pattern: \"**\" must stand alone"
		unclosed = ` is not a valid pattern: this "[" has no closing "]"`
		twice    = ` is not a valid pattern: a pattern can start with only one "!"`
		onlyNots = `"files" only excludes files, so this check's pass would fit every commit`
	)

	inFiles := func(files string) string {
		return "version: 1\nchecks: [{name: a, run: x, files: [" + files + "]}]\n"
	}

	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{
			"every place, in file order",
			"base: ''\nchecks:\n  - {name: a, run: x, files: ['a[', b, 'c**']}\n  - {name: b, run: x, needs: [c], files: ['!!d']}\n" +
				"setup: {run: x, cache: ['a[', '**/b'], files: ['c**', '/d']}\nversion: 1\nports: [A]\n",
			[]string{
				`1:7: "base" is blank`,
				`3:31: an item in "files"` + unclosed, `3:40: an item in "files"` + stars,
				`4:31: there is no check named "c"`, `4:43: an item in "files"` + twice,
				`5:25: an item in "cache"` + unclosed, `5:48: an item in "files"` + stars, `5:55: an item in "files" is an absolute path`,
				`7:9: an item in "ports" must start with`,
			},
		},
		{"beside entries that cannot be read", inFiles("1, 'a[', '', 'c**', [d]"), []string{
			`2:36: an item in "files" must be text`, `2:39: an item in "files"` + unclosed, `2:45: an item in "files" is blank`,
			`2:49: an item in "files"` + stars, `2:56: an item in "files" must be text`,
		}},
		{"malformed exclusion in a list that only excludes", inFiles("'!a**'"), []string{"2:35: " + onlyNots, `2:36: an item in "files"` + stars}},
		{"no complaint about the list when an entry may be a name", inFiles("'!!a'"), []string{`2:36: an item in "files"` + twice}},
		{"no complaint about the list when a name may start with two marks", inFiles("'!a', '!!!b'"), []string{`2:42: an item in "files"` + twice}},
		{
			"refused exclusion in a list that only excludes", inFiles(`"!a\tb"`),
			[]string{"2:35: " + onlyNots, `2:36: an item in "files" contains a line break or another control character`},
		},
		{"no complaint about the list when a refused entry may include", inFiles(`"a\tb"`), []string{`2:36: an item in "files" contains a line break`}},
		{
			"misspelt exclusion in a list that only excludes", "setup: {run: x, files: [a], cache: ['!./b']}" + restOfFile,
			[]string{`1:36: "cache" only excludes files`, `1:37: an item in "cache" has a "." or an extra "/"`},
		},
		{"exclusion with two marks inside its name", inFiles("'!a!!b'"), []string{"2:35: " + onlyNots}},
		{"lone mark in a list that only excludes", inFiles("'!docs/**', '!'"), []string{"2:35: " + onlyNots, `2:48: an item in "files"` + mark}},
		{
			"refused exclusions in lists that only exclude", "setup: {run: x, files: ['!/a'], cache: ['!', '!../b']}" + restOfFile,
			[]string{
				`1:25: an item in "files" is an absolute path`, `1:40: "cache" only excludes files`,
				`1:41: an item in "cache"` + mark, `1:46: an item in "cache" contains ".."`,
			},
		},
		{
			"refused exclusion in the files of a cache", "setup: {run: x, files: ['!/a'], cache: [b]}" + restOfFile,
			[]string{`1:24: "files" includes no files`, `1:25: an item in "files" is an absolute path`},
		},
		{
			"no complaint about the cache when a refused entry may be a name", "setup: {run: x, files: [a], cache: ['!!b/../c']}" + restOfFile,
			[]string{`1:37: an item in "cache" contains ".."`},
		},
		{
			"no complaint about the cache when an entry may be a name", "setup: {run: x, files: ['!!a'], cache: ['!!b']}" + restOfFile,
			[]string{`1:25: an item in "files"` + twice, `1:41: an item in "cache"` + twice},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, tt.input, tt.want)
		})
	}
}

// What a pattern matches is not known here, so none of these may be refused.
func TestPatternsAreKeptAsWritten(t *testing.T) {
	t.Parallel()

	want := []string{"src/", `\!a`, "**/*.go", `[!a-z]\*`, "!src/gen/", "a", "a", "!a", "a", "womm.yml", `b\ `}
	list := "['" + strings.Join(want, "', '") + "']"

	config, err := Parse([]byte("version: 1\nsetup: {run: x, files: "+list+", cache: "+list+"}\nchecks: [{name: a, run: x, files: "+list+"}]\n"), runningVersion)
	if err != nil {
		t.Fatal(err)
	}

	for place, got := range patternsIn(config) {
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", place, got, want)
		}
	}
}

// patternsIn returns every list of patterns in a config, by its place.
// TestEveryListOfPatternsIsCompiled says when a new one is missing.
func patternsIn(config *Config) map[string][]string {
	lists := map[string][]string{}

	if config.Setup != nil {
		lists["setup.files"], lists["setup.cache"] = config.Setup.Files, config.Setup.Cache
	}

	for i := range config.Checks {
		lists["files of "+config.Checks[i].Name] = config.Checks[i].Files
	}

	return lists
}

func assertPatternsCompile(t *testing.T, config *Config) {
	t.Helper()

	for place, patterns := range patternsIn(config) {
		if _, err := pattern.Compile(patterns); err != nil {
			t.Errorf("accepted malformed patterns in %s: %v", place, err)
		}
	}
}

// A new list of text in Config fails this test until it is added here, either
// as patterns, which must then be compiled, or as something else.
func TestEveryListOfPatternsIsCompiled(t *testing.T) {
	t.Parallel()

	patterns := map[string]string{
		"Checks.Files": checkFilesInput,
		"Setup.Files":  setupFilesInput,
		"Setup.Cache":  setupCacheInput,
	}
	others := []string{"After", "Before", "Checks.Needs", "Copy", "Env.Inherit", "Env.InheritUntracked", "Ports", "Versions"}

	known := slices.Sorted(slices.Values(slices.AppendSeq(others, maps.Keys(patterns))))
	if found := slices.Sorted(slices.Values(textLists(reflect.TypeFor[Config](), ""))); !slices.Equal(found, known) {
		t.Errorf("Config has the lists %q, and this test knows %q. Say here whether each new one holds patterns, and read it with parser.patterns if it does", found, known)
	}

	for field, input := range patterns {
		if _, err := Parse(fmt.Appendf(nil, input, "a**b"), runningVersion); err == nil || !strings.Contains(err.Error(), "is not a valid pattern") {
			t.Errorf("%s: got error %v, want one that says the pattern is not valid", field, err)
		}
	}
}

// textLists returns the path of every field that holds a list of text.
func textLists(in reflect.Type, path string) []string {
	switch in.Kind() {
	case reflect.Slice, reflect.Array:
		if in.Elem().Kind() == reflect.String {
			return []string{path}
		}

		return textLists(in.Elem(), path)
	case reflect.Pointer, reflect.Map:
		return textLists(in.Elem(), path)
	case reflect.Struct:
		var lists []string

		for field := range in.Fields() {
			lists = append(lists, textLists(field.Type, strings.TrimPrefix(path+"."+field.Name, "."))...)
		}

		return lists
	default:
		return nil
	}
}
