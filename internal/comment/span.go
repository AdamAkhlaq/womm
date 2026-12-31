package comment

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AdamAkhlaq/womm/internal/clean"
)

// span returns a text from outside as a code span, in which GitHub shows every
// character as it is. Nothing from outside may get into the comment in another way.
// The text gets no longer than most bytes, apart from the sign that it was cut.
func span(text string, most int) string {
	text = strings.Map(func(char rune) rune {
		switch {
		case unicode.IsSpace(char):
			return ' '
		case unicode.IsControl(char) || unicode.Is(unicode.Cf, char):
			return -1
		case char == '`', char == '\u1fef', char == '\uff40':
			// It would end the span. A program that normalises text makes a backtick of
			// the other two.
			return '\''
		case char == '|', char == '\uff5c':
			// It would end the cell of a table, also inside a span.
			return '¦'
		default:
			return char
		}
	}, text)

	// GitHub takes a blank off both ends, and shows several as one.
	text = strings.Join(strings.Fields(text), " ")

	if len(text) > most {
		for !utf8.RuneStart(text[most]) {
			most--
		}

		text = text[:most] + "…"
	}

	if text == "" {
		text = "(none)"
	}

	return "`" + text + "`"
}

// cleanSpan is like span for a text that may hold secrets or private paths.
func cleanSpan(text string, cleaner *clean.Cleaner) string {
	cleaned, err := cleaner.Clean(text)
	if err != nil {
		return "(left out, because it cannot be searched for secrets)"
	}

	return span(cleaned.String(), longestText)
}
