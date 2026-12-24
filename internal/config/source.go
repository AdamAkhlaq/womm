package config

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Real files are a few kilobytes. The limit keeps a file that is not a config
// at all from tying up the YAML library.
const maxFileSize = 256 << 10

// source is the text of the file, by line and character, so that it can be
// looked up by the positions the YAML library reports.
type source [][]rune

func newSource(data []byte) source {
	lines := strings.Split(string(data), "\n")

	src := make(source, len(lines))
	for i, line := range lines {
		src[i] = []rune(line)
	}

	return src
}

// split returns the text of a line before and from the given column. Both are
// empty for a position outside the file.
func (s source) split(line, column int) (before, after []rune) {
	if line < 1 || line > len(s) || column < 1 || column > len(s[line-1]) {
		return nil, nil
	}

	return s[line-1][:column-1], s[line-1][column-1:]
}

func (s source) charAt(line, column int) rune {
	if _, after := s.split(line, column); len(after) > 0 {
		return after[0]
	}

	return 0
}

// holds reports whether text appears, all on one line, at the position.
func (s source) holds(line, column int, text string) bool {
	_, after := s.split(line, column)
	length := utf8.RuneCountInString(text)

	return length <= len(after) && string(after[:length]) == text
}

// firstSetting returns the number of the first line that is not blank, a comment
// or a document marker.
func (s source) firstSetting() int {
	for i, line := range s {
		text := strings.TrimSpace(string(line))
		if text != "" && text[0] != '#' && text != "---" {
			return i + 1
		}
	}

	return len(s)
}

// isOutdented reports whether a line is indented less than the first setting
// and belongs to the same document.
func (s source) isOutdented(line, first int) bool {
	if line <= first || s.indent(line) >= s.indent(first) {
		return false
	}

	return !slices.ContainsFunc(s[first:line], func(between []rune) bool {
		text := string(between)

		return strings.HasPrefix(text, "---") || strings.HasPrefix(text, "...")
	})
}

// indent counts the spaces a line starts with.
func (s source) indent(line int) int {
	if line < 1 || line > len(s) {
		return 0
	}

	text := string(s[line-1])

	return len(text) - len(strings.TrimLeft(text, " "))
}

// findUnreadable looks for text to refuse before the YAML library sees it. The
// library gives no position for some of these characters. Others it takes as
// line breaks where an editor shows none, so a setting could hide in a comment.
func findUnreadable(data []byte) (Problem, bool) {
	line, column := 1, 1

	for rest := data; len(rest) > 0; {
		char, size := utf8.DecodeRune(rest)
		rest = rest[size:]

		switch {
		case char == utf8.RuneError && size == 1:
			return Problem{line, column, "the file is not valid UTF-8 text here. Save it with the UTF-8 encoding"}, true
		case char == '\r' && (len(rest) == 0 || rest[0] != '\n'):
			return Problem{line, column, "there is a carriage return here with no line feed after it. Save the file with ordinary line endings"}, true
		case char == '\u0085', char == '\u2028', char == '\u2029':
			return Problem{line, column, fmt.Sprintf("the character %U is not allowed, because it breaks a line without showing it. Remove it", char)}, true
		case char == '\ufeff':
			return Problem{line, column, "there is a byte order mark (U+FEFF) here, which is accepted only once, at the very start of the file. Remove it"}, true
		case char < ' ' && char != '\t' && char != '\n' && char != '\r', char == '\ufffe', char == '\uffff':
			return Problem{line, column, fmt.Sprintf("the character %U is not allowed in YAML. Remove it", char)}, true
		case char == '%' && column == 1:
			return Problem{line, column, `this line starts with "%", which YAML reads as a directive, and womm does not accept directives. Remove the line, or indent it if it is part of a value`}, true
		case char == '\n':
			line, column = line+1, 1
		default:
			column++
		}
	}

	return Problem{}, false
}
