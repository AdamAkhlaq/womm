package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	copyInput     = "copy: [%s]" + restOfFile
	dirInput      = "version: 1\nchecks: [{name: a, run: x, dir: %s}]\n"
	baseInput     = "base: %s" + restOfFile
	repoInput     = "repo: %s" + restOfFile
	portInput     = "ports: [%s]" + restOfFile
	variableInput = "env: {inherit: [%s]}" + restOfFile
	nameInput     = "version: 1\nchecks: [{name: %s, run: x}]\n"
	requiresInput = "requires: %s" + restOfFile
)

// offeredPattern finds each value that a message says to write, in its quotes.
var offeredPattern = regexp.MustCompile(`(?:Did you mean|Write it as|Write|to match every file, or) ("(?:[^"\\]|\\.)*")`)

// Every value that a message offers must be accepted when it is copied into the
// file as it stands, and mean what the user meant.
func TestSuggestionsWork(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("l", 60)

	for _, tt := range []struct {
		inputs    []string
		fragments []string
		// extra is added as the third fragment. More of them take long.
		extra []string
	}{
		{
			[]string{checkFilesInput, setupFilesInput, copyInput, dirInput},
			[]string{"a", "/", ".", "!", `\`, "*", "**/", "[", "]", " ", "~", ".git", `"`, "\u0301", "\u00a0", "\t", "./", long},
			[]string{"", "/", "!", " "},
		},
		{
			[]string{baseInput, repoInput, portInput, variableInput, nameInput, requiresInput},
			[]string{
				"a", "B", "1", "0", ".", "/", "-", "_", " ", "$", "=", ">=", "^", "@", "é", "\u00a0", "none", "None", "setup", "WOMM", "PATH",
				"refs/heads/", "https://github.com/", "octo/app", ".git", long,
			},
			[]string{""},
		},
	} {
		for _, input := range tt.inputs {
			t.Run(input, func(t *testing.T) {
				t.Parallel()

				offered := 0

				for _, first := range append([]string{""}, tt.fragments...) {
					for _, second := range tt.fragments {
						for _, third := range tt.extra {
							offered += assertSuggestionsWork(t, input, first+second+third)
						}
					}
				}

				if offered == 0 {
					t.Error("no message offers a value, so this test shows nothing")
				}
			})
		}
	}
}

// assertSuggestionsWork returns how many values the messages about the text
// offer.
func assertSuggestionsWork(t *testing.T, input, text string) int {
	t.Helper()

	// A development build does not refuse a version for being newer than itself.
	_, err := Parse(fmt.Appendf(nil, input, strconv.Quote(text)), "")

	parseError, ok := errors.AsType[*ParseError](err)
	if !ok {
		return 0
	}

	offered := 0

	for _, problem := range parseError.Problems {
		if strings.TrimSpace(problem.Message) != problem.Message {
			t.Errorf("%q: got %q, which starts or ends with white space", text, problem.Message)
		}

		for _, match := range offeredPattern.FindAllStringSubmatch(problem.Message, -1) {
			offered++

			if _, err := Parse(fmt.Appendf(nil, input, match[1]), ""); err != nil {
				t.Errorf("%q: following %q gives %v", text, problem.Message, err)
			}

			if strings.Contains(match[1], `\`) != strings.Contains(problem.Message, "Copy the double quotes too") {
				t.Errorf("%q: got %q, want advice to copy the double quotes only for a value with an escape", text, problem.Message)
			}

			if strings.Contains(problem.Message, "Write it as") {
				assertSamePath(t, input, text, match[1])
			}
		}
	}

	return offered
}

// assertSamePath compares the names in two spellings of a path, and for a
// pattern also whether it excludes and whether it can only be a folder.
func assertSamePath(t *testing.T, input, text, quoted string) {
	t.Helper()

	want, err := strconv.Unquote(quoted)
	if err != nil {
		t.Fatal(err)
	}

	got, isFolder := want, strings.HasSuffix(text, "/") || strings.HasSuffix(text, "/.")

	if input != copyInput && input != dirInput {
		if strings.HasPrefix(got, "!") != strings.HasPrefix(text, "!") || strings.HasSuffix(got, "/") != isFolder {
			t.Errorf("%q: the message offers %q, which is an exclusion or a folder and the entry is not, or the other way round", text, got)
		}

		got, text = strings.TrimPrefix(got, "!"), strings.TrimPrefix(text, "!")
	}

	names := slices.DeleteFunc(strings.Split(text, "/"), func(name string) bool { return name == "" || name == "." })
	if input != copyInput && input != dirInput && strings.HasPrefix(names[0], "!") {
		names[0] = `\` + names[0]
	}

	if got = strings.TrimSuffix(got, "/"); got != strings.Join(names, "/") {
		t.Errorf("%q: the message offers %q, which is another path", text, got)
	}
}

// Every message about a value of any length must stay short.
func TestLongValuesAreBounded(t *testing.T) {
	t.Parallel()

	inputs := map[string]string{
		"needs":        "version: 1\nchecks: [{name: a, run: x, needs: [%s]}]\n",
		"setting":      "%s: x" + restOfFile,
		"check":        "version: 1\nchecks: [{name: a, run: x, %s: x}]\n",
		"set":          "env: {set: {%s: x}}" + restOfFile,
		"timeout":      "setup: {run: x, timeout: %s}" + restOfFile,
		"excerpts":     "comment: {excerpts: %s}" + restOfFile,
		"parallel":     "parallel: %s" + restOfFile,
		"advisory":     "version: 1\nchecks: [{name: a, run: x, advisory: %s}]\n",
		"copied twice": "copy: [%[1]s, %[1]s]" + restOfFile,
		"no space":     "%s:x\nbase: a\n",
		"files":        checkFilesInput, "setup.files": setupFilesInput, "setup.cache": setupCacheInput, "copy": copyInput, "dir": dirInput,
		"base": baseInput, "repo": repoInput, "ports": portInput, "inherit": variableInput, "name": nameInput, "requires": requiresInput,
	}

	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, piece := range []string{"a", "9", "\u00a0", `\`, "a/"} {
				long := strings.Repeat(piece, 1000)

				for _, text := range []string{
					long, "./" + long, long + "//b", "./!" + long, long + "/**/", "refs/heads/" + long, "https://github.com/octo/" + long,
					"$" + long, "^" + long + ".1", ">=" + long + ".0.0",
				} {
					assertMessagesAreShort(t, input, text)
					assertMessagesAreShort(t, input, strconv.Quote(text))
				}
			}
		})
	}
}

func assertMessagesAreShort(t *testing.T, input, written string) {
	t.Helper()

	const longest = 800

	_, err := Parse(fmt.Appendf(nil, input, written), runningVersion)

	parseError, ok := errors.AsType[*ParseError](err)
	if !ok {
		return
	}

	for _, problem := range parseError.Problems {
		if length := utf8.RuneCountInString(problem.Message); length > longest {
			t.Errorf("%.20s...: got a message of %d characters, want at most %d: %.200s", written, length, longest, problem.Message)
		}
	}
}

func TestShorten(t *testing.T) {
	t.Parallel()

	of := func(count int) string { return strings.Repeat("a", count) }

	for name, tt := range map[string]struct{ text, want string }{
		"whole":                          {of(40), of(40)},
		"cut":                            {of(41), of(40) + "..."},
		"after an escape":                {of(39) + `\*b`, of(39) + "..."},
		"after an escaped backslash":     {of(38) + `\\*b`, of(38) + `\\...`},
		"after an escape of a backslash": {of(37) + `\\\*b`, of(37) + `\\...`},
		"whole escape":                   {of(38) + `\*bc`, of(38) + `\*...`},
		"before a mark":                  {of(39) + "e\u0301b", of(39) + "..."},
		"after a mark":                   {of(38) + "e\u0301b", of(38) + "e\u0301..."},
		"before the second mark":         {of(38) + "e\u0301\u0302b", of(38) + "..."},
		"escaped character with a mark":  {of(38) + "\\e\u0301b", of(38) + "..."},
		"only marks":                     {strings.Repeat("\u0301", 41), "..."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := shorten(tt.text); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
