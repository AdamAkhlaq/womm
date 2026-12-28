package snapshot

import (
	"cmp"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	// Replacing anything shorter would only garble the text.
	shortestSecret = 4
	shortestWord   = 8

	// cutMark is what internal/git puts where it left out the start of a text.
	cutMark = "..."
)

// escapePattern matches the sequences of a terminal as ECMA-48 defines them.
var escapePattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[\x20-\x2f]*[\x40-\x7e]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[\x20-\x2f]*[\x30-\x7e])?`)

// secret is a text that must not be shown, and what is shown for it.
type secret struct {
	text, name string
}

// explain returns why a command failed, in words that can be printed. They hold
// no control characters, and names in place of settings that can hold a secret.
func explain(err error, settings []setting) error {
	hidden := secretsIn(settings)

	failure, ok := errors.AsType[*git.CommandError](err)

	switch {
	case !ok:
		return errors.New(hide(printable(err.Error()), hidden))
	case failure.Stderr == "":
		return errors.New("git stopped without saying why. Run `git fetch origin` in the project to see whether it works there")
	}

	text := printable(failure.Stderr)

	// The cut can have gone through a secret and left its end.
	if rest, cut := strings.CutPrefix(text, cutMark); cut {
		text = cutMark + hideEnd(rest, hidden)
	}

	return errors.New("git printed: " + hide(text, hidden))
}

func printable(text string) string {
	return strings.Map(func(char rune) rune {
		switch {
		case char == '\n':
			return char
		case char == '\t', char == '\r':
			return ' '
		case unicode.IsControl(char):
			return -1
		}

		return char
	}, escapePattern.ReplaceAllString(text, ""))
}

func hide(text string, hidden []secret) string {
	for _, one := range hidden {
		text = strings.ReplaceAll(text, one.text, one.name)
	}

	return text
}

func hideEnd(text string, hidden []secret) string {
	for _, one := range hidden {
		for start := 1; start <= len(one.text)-shortestSecret; start++ {
			if rest, found := strings.CutPrefix(text, one.text[start:]); found {
				return one.name + rest
			}
		}
	}

	return text
}

// secretsIn returns what to hide of the settings, the longest first. A program
// can print part of a setting, so its lines and longer words are hidden too.
func secretsIn(settings []setting) []secret {
	var hidden []secret

	for _, entry := range settings {
		section, rest, _ := strings.Cut(entry.name, ".")
		last := entry.name[strings.LastIndex(entry.name, ".")+1:]

		// Between the two there can be an address with a password.
		shown := "[" + section + "." + last + "]"
		if section == "remote" {
			shown = "[" + entry.name + "]"
		}

		add := func(text string, shortest int) {
			text = strings.TrimSpace(printable(text))
			if len(text) >= shortest && text != "true" && text != "false" {
				hidden = append(hidden, secret{text: text, name: shown})
			}
		}

		switch {
		case section == "url" || last == "url":
			// The user name and password are gone from what git printed.
			for _, address := range []string{rest, entry.value} {
				_, query, _ := strings.Cut(address, "?")
				add(strings.TrimSuffix(strings.TrimSuffix(query, ".insteadof"), ".pushinsteadof"), shortestSecret)
			}
		case section == "credential", section == "core", last == "extraheader", last == "proxy", last == "uploadpack", last == "serveroption":
			add(entry.value, shortestSecret)
			// Git takes the mark away before it runs a helper.
			add(strings.TrimPrefix(entry.value, "!"), shortestSecret)

			for line := range strings.Lines(entry.value) {
				add(line, shortestSecret)
			}

			for _, word := range strings.FieldsFunc(entry.value, func(char rune) bool { return unicode.IsSpace(char) || strings.ContainsRune(`"';=`, char) }) {
				add(word, shortestWord)
			}

			if last == "extraheader" {
				_, value, _ := strings.Cut(entry.value, ":")
				add(value, shortestSecret)
				add(value[strings.LastIndex(value, " ")+1:], shortestSecret)
			}
		}
	}

	slices.SortStableFunc(hidden, func(a, b secret) int { return cmp.Compare(len(b.text), len(a.text)) })

	return hidden
}
