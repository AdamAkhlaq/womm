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

	"go.yaml.in/yaml/v4"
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

// readers holds how each setting whose messages offer values reads one value.
var readers = map[string]func(*parser, *yaml.Node){
	"files":       func(p *parser, node *yaml.Node) { p.patterns(p.pattern)("it", listWith(node)) },
	"setup.files": func(p *parser, node *yaml.Node) { p.onlyPathPattern("it", node) },
	"copy":        func(p *parser, node *yaml.Node) { p.copyFiles("it", listWith(node)) },
	"dir":         func(p *parser, node *yaml.Node) { p.folder("it", node) },
	"base":        func(p *parser, node *yaml.Node) { p.base("it", node) },
	"repo":        func(p *parser, node *yaml.Node) { p.repo("it", node) },
	"ports":       func(p *parser, node *yaml.Node) { p.ports("it", listWith(node)) },
	"inherit":     func(p *parser, node *yaml.Node) { p.isVariable(node) },
	"name":        func(p *parser, node *yaml.Node) { p.checkName("it", node) },
	"requires":    func(p *parser, node *yaml.Node) { p.requires("it", node) },
}

func listWith(node *yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.SequenceNode, Tag: typeList, Content: []*yaml.Node{node}}
}

// Every value that a message offers must be accepted when it is copied into the
// file as it stands, and mean what the user meant.
func TestSuggestionsWork(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("l", 60)
	inPaths := []string{"a", "/", ".", "!", `\`, "*", "**/", "[", "]", " ", "~", ".git", `"`, "\u0301", "\u00a0", "\t", "./", " #", ", ", ": ", "null", long}

	for _, tt := range []struct {
		settings  []string
		fragments []string
		extra     []string
	}{
		{
			[]string{"setup.files", "copy"},
			inPaths,
			[]string{"", "/", "!", " "},
		},
		{
			[]string{"files", "dir"},
			inPaths,
			[]string{"", "**/"},
		},
		{
			[]string{"base", "repo", "ports", "inherit", "name", "requires"},
			[]string{
				"a", "B", "1", "0", ".", "/", "-", "_", " ", "$", "=", ">=", "^", "@", "é", "\u00a0", "none", "None", "setup", "WOMM", "PATH",
				"refs/heads/", "https://github.com/", "octo/app", ".git", "true", " #", long,
			},
			[]string{""},
		},
	} {
		for _, setting := range tt.settings {
			t.Run(setting, func(t *testing.T) {
				t.Parallel()

				offered := 0

				for _, first := range append([]string{""}, tt.fragments...) {
					var texts []string

					for _, second := range tt.fragments {
						for _, third := range tt.extra {
							texts = append(texts, first+second+third)
						}
					}

					offered += assertSuggestionsWork(t, setting, texts)
				}

				if offered == 0 {
					t.Error("no message offers a value, so this test shows nothing")
				}
			})
		}
	}
}

// assertSuggestionsWork returns how many values the messages about the texts
// offer. All texts are in one file, because reading a file for each is slow.
func assertSuggestionsWork(t *testing.T, setting string, texts []string) int {
	t.Helper()

	quoted := make([]string, len(texts))
	for i, text := range texts {
		quoted[i] = strconv.Quote(text)
	}

	var offered, bare, wantBare []string

	root, _ := loadList(t, "- "+strings.Join(quoted, "\n- "), len(texts))
	for i, text := range texts {
		for _, message := range problemsWith(setting, root.Content[i]) {
			if strings.TrimSpace(message) != message {
				t.Errorf("%q: got %q, which starts or ends with white space", text, message)
			}

			for _, match := range offeredPattern.FindAllStringSubmatch(message, -1) {
				offered = append(offered, match[1])

				if strings.Contains(message, "Write it as") {
					assertSamePath(t, setting, text, match[1])
				}

				if !strings.Contains(message, "Copy the double quotes too") {
					bare = append(bare, match[1][1:len(match[1])-1])
					wantBare = append(wantBare, match[1])
				}
			}
		}
	}

	if len(offered) > 0 {
		followed := assertListReads(t, "- "+strings.Join(offered, "\n- "), offered)
		for i, item := range followed.Content {
			if messages := problemsWith(setting, item); len(messages) > 0 {
				t.Errorf("%s was offered for %s and is refused: %q", offered[i], setting, messages)
			}
		}
	}

	if len(bare) > 0 {
		assertListReads(t, "- "+strings.Join(bare, "\n- "), wantBare)
		assertListReads(t, "["+strings.Join(bare, ", ")+"]", wantBare)
	}

	return len(offered)
}

func problemsWith(setting string, item *yaml.Node) []string {
	var (
		p        parser
		messages []string
	)

	readers[setting](&p, item)

	for _, problem := range p.problems {
		messages = append(messages, problem.Message)
	}

	return messages
}

func loadList(t *testing.T, list string, length int) (*yaml.Node, source) {
	t.Helper()

	root, src, problems := readDocument([]byte(list))
	if len(problems) > 0 || len(root.Content) != length {
		t.Fatalf("got the problems %v, want a list of %d items from:\n%s", problems, length, list)
	}

	return root, src
}

// assertListReads checks that YAML reads each item as the text that is wanted,
// which is given in double quotes.
func assertListReads(t *testing.T, list string, want []string) *yaml.Node {
	t.Helper()

	root, src := loadList(t, list, len(want))
	for i, item := range root.Content {
		p := parser{source: src}
		if got := strconv.Quote(p.text("", item)); got != want[i] || len(p.problems) > 0 {
			t.Errorf("got %s and the problems %v, want %s", got, p.problems, want[i])
		}
	}

	return root
}

// assertSamePath compares the names in two spellings of a path, and for a
// pattern also whether it excludes and whether it can only be a folder.
func assertSamePath(t *testing.T, setting, text, quoted string) {
	t.Helper()

	want, err := strconv.Unquote(quoted)
	if err != nil {
		t.Fatal(err)
	}

	got, isFolder := want, strings.HasSuffix(text, "/") || strings.HasSuffix(text, "/.")

	inPattern := setting == "files" || setting == "setup.files"
	if inPattern {
		if strings.HasPrefix(got, "!") != strings.HasPrefix(text, "!") || strings.HasSuffix(got, "/") != isFolder {
			t.Errorf("%q: the message offers %q, which is an exclusion or a folder and the entry is not, or the other way round", text, got)
		}

		got, text = strings.TrimPrefix(got, "!"), strings.TrimPrefix(text, "!")
	}

	names := slices.DeleteFunc(strings.Split(text, "/"), func(name string) bool { return name == "" || name == "." })
	if inPattern && strings.HasPrefix(names[0], "!") {
		names[0] = `\` + names[0]
	}

	if got = strings.TrimSuffix(got, "/"); got != strings.Join(names, "/") {
		t.Errorf("%q: the message offers %q, which is another path", text, got)
	}
}

// longestMessage is the length of the longest message there can be, about long
// needs that form a cycle. The decision note on patterns gives it too.
const longestMessage = 3381

// widest is a character that takes ten to show.
const widest = "\U000e0001"

// Every message about a value of any length must stay short.
func TestLongValuesAreBounded(t *testing.T) {
	t.Parallel()

	inputs := map[string]string{
		"needs":          "version: 1\nchecks: [{name: a, run: x, needs: [%s]}]\n",
		"setting":        "%s: x" + restOfFile,
		"check":          "version: 1\nchecks: [{name: a, run: x, %s: x}]\n",
		"set":            "env: {set: {%s: x}}" + restOfFile,
		"timeout":        "setup: {run: x, timeout: %s}" + restOfFile,
		"excerpts":       "comment: {excerpts: %s}" + restOfFile,
		"parallel":       "parallel: %s" + restOfFile,
		"advisory":       "version: 1\nchecks: [{name: a, run: x, advisory: %s}]\n",
		"copied twice":   "copy: [%[1]s, %[1]s]" + restOfFile,
		"no space":       "%s:x\nbase: a\n",
		"variable twice": "env: {inherit: [%[1]s, %[1]s]}" + restOfFile,
		"in two lists":   "env: {set: {%[1]s: x}, inherit: [%[1]s]}" + restOfFile,
		"max_age":        "max_age: %s" + restOfFile,
		"files":          checkFilesInput, "setup.files": setupFilesInput, "setup.cache": setupCacheInput, "copy": copyInput, "dir": dirInput,
		"base": baseInput, "repo": repoInput, "ports": portInput, "inherit": variableInput, "name": nameInput, "requires": requiresInput,
	}

	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Each is long enough to break the bound if it is shown whole once.
			letters, digits := strings.Repeat("a", longestMessage), strings.Repeat("9", longestMessage)
			folders, wide := strings.Repeat("a/", longestMessage/2), strings.Repeat(widest, longestMessage/10)

			for _, written := range []string{letters, digits, strings.Repeat("0", longestMessage)} {
				assertMessagesAreShort(t, input, written)
			}

			for _, text := range []string{
				letters, "$" + letters, "WOMM_" + letters, "refs/heads/" + letters, "https://github.com/octo/" + letters,
				"^" + digits + ".1", ">=" + digits + ".0.0",
				"./" + folders, "./!" + folders, folders + "/b", folders + "**/",
				wide, "./" + wide, "refs/heads/" + wide,
				// These are as long as an offered value can be.
				strings.Repeat(widest, 94) + "/**/", "./" + strings.Repeat(widest, 100), "refs/heads/" + strings.Repeat(widest, 100),
			} {
				assertMessagesAreShort(t, input, strconv.Quote(text))
			}
		})
	}

	t.Run("longest", func(t *testing.T) {
		t.Parallel()

		name := func(i int) string { return strconv.Quote(strings.Repeat(widest, longestQuoted+1+i)) }

		var checks strings.Builder
		for i := range longestCycle {
			fmt.Fprintf(&checks, "  - {name: %s, run: x, needs: [%s]}\n", name(i), name((i+1)%longestCycle))
		}

		if got := assertMessagesAreShort(t, "version: 1\nchecks:\n%s", checks.String()); got != longestMessage {
			t.Errorf("got a longest message of %d characters, want %d", got, longestMessage)
		}
	})
}

// assertMessagesAreShort returns the length of the longest message.
func assertMessagesAreShort(t *testing.T, input, written string) int {
	t.Helper()

	_, err := Parse(fmt.Appendf(nil, input, written), runningVersion)

	parseError, ok := errors.AsType[*ParseError](err)
	if !ok {
		return 0
	}

	longest := 0
	for _, problem := range parseError.Problems {
		longest = max(longest, utf8.RuneCountInString(problem.Message))
	}

	if longest > longestMessage {
		t.Errorf("%.20s...: got a message of %d characters, want at most %d", written, longest, longestMessage)
	}

	return longest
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
