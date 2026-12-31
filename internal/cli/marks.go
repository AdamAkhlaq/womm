package cli

import "strings"

// mark stands at the start of a line and says how something went.
type mark int

const (
	markPassed mark = iota
	markFailed
	// markNote is for what the user should know and what decides nothing.
	markNote
	// markNone is for what was not looked at.
	markNone
)

// text returns a symbol, or a word of the same meaning for where symbols cannot be
// shown. Words are filled up to one width, so that what follows them lines up.
func (m mark) text(inWords bool) string {
	symbol, word := "-", "-   "

	switch m {
	case markPassed:
		symbol, word = "✓", "ok  "
	case markFailed:
		symbol, word = "✗", "FAIL"
	case markNote:
		symbol, word = "~", "note"
	case markNone:
	}

	if inWords {
		return word
	}

	return symbol
}

// needsWords reports whether womm has to do without symbols. The locale says which
// characters can be shown, and without one that is only ASCII. The console of Linux takes
// UTF-8, but its font mostly has no such symbols.
func needsWords(environ []string) bool {
	if lastValue(environ, "TERM") == "linux" {
		return true
	}

	locale := ""

	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if locale = lastValue(environ, name); locale != "" {
			break
		}
	}

	locale = strings.ToLower(locale)

	return !strings.Contains(locale, "utf-8") && !strings.Contains(locale, "utf8")
}

// lastValue returns a variable, or nothing. If it is there more than once, the last one
// counts.
func lastValue(environ []string, name string) string {
	value := ""

	for _, variable := range environ {
		if text, found := strings.CutPrefix(variable, name+"="); found {
			value = text
		}
	}

	return value
}
