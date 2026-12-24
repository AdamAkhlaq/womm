package pattern

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// invalidByte is where the reference puts bytes that are not valid UTF-8,
// because a Go regular expression cannot tell them apart.
const invalidByte = 0x10FF00

// characters splits text for the reference. It reports false for text that
// already uses the characters set aside for invalid bytes.
func characters(text string) ([]rune, bool) {
	var chars []rune

	for text != "" {
		char, size := utf8.DecodeRuneInString(text)
		if char >= invalidByte {
			return nil, false
		}

		if char == utf8.RuneError && size == 1 {
			char = invalidByte + rune(text[0])
		}

		chars = append(chars, char)
		text = text[size:]
	}

	return chars, true
}

// referenceExpression translates a pattern that Compile accepts into a regular
// expression, one construct at a time.
func referenceExpression(chars []rune) *regexp.Regexp {
	var out strings.Builder

	quote := func(char rune) { out.WriteString(regexp.QuoteMeta(string(char))) }

	out.WriteString(`(?s)\A`)

	for i := 0; i < len(chars); i++ {
		rest := string(chars[i:])
		starts := i == 0 || chars[i-1] == '/'

		switch {
		case starts && strings.HasPrefix(rest, "**/"):
			out.WriteString(`(?:[^/]+/)*`)

			i += 2
		case starts && rest == "**":
			out.WriteString(`.+`)

			i++
		case rest == "/":
			out.WriteString(`/.+`)
		case chars[i] == '*':
			out.WriteString(`[^/]*`)
		case chars[i] == '?':
			out.WriteString(`[^/]`)
		case chars[i] == '[':
			i = referenceClass(&out, chars, i+1)
		case chars[i] == '\\':
			i++
			quote(chars[i])
		default:
			quote(chars[i])
		}
	}

	out.WriteString(`(?:/.*)?\z`)

	return regexp.MustCompile(out.String())
}

// referenceClass translates the class whose content starts at i, and returns
// the position of its closing bracket.
func referenceClass(out *strings.Builder, chars []rune, i int) int {
	negate := chars[i] == '!' || chars[i] == '^'
	if negate {
		i++
	}

	take := func() rune {
		if chars[i] == '\\' {
			i++
		}

		i++

		return chars[i-1]
	}

	var alternatives []string

	for first := true; first || chars[i] != ']'; first = false {
		low := take()
		high := low

		if chars[i] == '-' && chars[i+1] != ']' {
			i++
			high = take()
		}

		// A range never reaches across the slash, so split it there.
		if low < '/' && high > '/' {
			alternatives = append(alternatives, classRange(low, '/'-1), classRange('/'+1, high))
		} else {
			alternatives = append(alternatives, classRange(low, high))
		}
	}

	if negate {
		out.WriteString("[^/" + strings.Join(alternatives, "") + "]")
	} else {
		out.WriteString("[" + strings.Join(alternatives, "") + "]")
	}

	return i
}

func classRange(low, high rune) string {
	escape := func(char rune) string {
		if char < utf8.RuneSelf && regexp.MustCompile(`\W`).MatchString(string(char)) {
			return `\` + string(char)
		}

		return string(char)
	}

	return escape(low) + "-" + escape(high)
}

// storable reports whether git could store a file under this path.
func storable(path string) bool {
	return !strings.Contains(path, "\x00") && !slices.ContainsFunc(strings.Split(path, "/"), func(name string) bool {
		return name == "" || name == "." || name == ".."
	})
}

func FuzzMatchAgreesWithReference(f *testing.F) {
	f.Add("src/**", "src/a/b")
	f.Add("!a/**/b/*.go", "a/x/b/c.go")
	f.Add("**/[!a-c]?\\*", "x/dé*")
	f.Add("[]-a]*[+-9]", "^x5")
	f.Add("*a*a*b", "aaaaaab/c")
	f.Add("caf\xe9/", "caf\xe9/x")
	f.Add("[a", "a")
	f.Add("*[!é]", "é")

	f.Fuzz(func(t *testing.T, text, path string) {
		list, err := Compile([]string{text})
		if err != nil {
			return
		}

		selected := list.Match(path)

		body, exclude := strings.CutPrefix(text, "!")
		if exclude {
			if selected {
				t.Fatalf("%q alone selects %q", text, path)
			}

			list = compile(t, body)
			selected = list.Match(path)
		}

		patternChars, patternOK := characters(body)
		pathChars, pathOK := characters(path)

		if !patternOK || !pathOK || !storable(path) {
			return
		}

		if want := referenceExpression(patternChars).MatchString(string(pathChars)); selected != want {
			t.Errorf("%q against %q = %t, the reference says %t", body, path, selected, want)
		}
	})
}

// faults takes apart the error that Select returns.
func faults(err error) (unmatched []int, nothing bool) {
	selectError, ok := errors.AsType[*SelectError](err)
	if !ok {
		return nil, false
	}

	for _, problem := range selectError.Unmatched {
		unmatched = append(unmatched, problem.Index)
	}

	return unmatched, selectError.Nothing
}

func FuzzSelectAgreesWithMatch(f *testing.F) {
	f.Add("src\n!src/gen\nwomm.yml", "src/a\nsrc/gen/b\nwomm.yml", true)
	f.Add("**\n!*.md\nscr", "a.md\nwomm.yml", true)

	f.Fuzz(func(t *testing.T, patternLines, pathLines string, byName bool) {
		patterns := strings.Split(patternLines, "\n")

		list, err := Compile(patterns)
		if err != nil {
			return
		}

		var options Options
		if byName {
			options.OnlyByName = "womm.yml"
		}

		var wantPaths, seen []string

		for path := range strings.SplitSeq(pathLines, "\n") {
			if byName && path == "womm.yml" && !slices.Contains(patterns, path) {
				continue
			}

			seen = append(seen, path)

			if list.Match(path) {
				wantPaths = append(wantPaths, path)
			}
		}

		var wantUnmatched []int

		for i, text := range patterns {
			if !strings.HasPrefix(text, "!") && !slices.ContainsFunc(seen, compile(t, text).Match) {
				wantUnmatched = append(wantUnmatched, i)
			}
		}

		wantNothing := wantPaths == nil
		if wantUnmatched != nil {
			wantPaths = nil
		}

		got, err := list.Select(strings.Split(pathLines, "\n"), options)
		if !slices.Equal(got, wantPaths) {
			t.Errorf("got %q, want %q", got, wantPaths)
		}

		unmatched, nothing := faults(err)
		if !slices.Equal(unmatched, wantUnmatched) || nothing != wantNothing {
			t.Errorf("got unmatched %v and nothing %t, want %v and %t", unmatched, nothing, wantUnmatched, wantNothing)
		}
	})
}
