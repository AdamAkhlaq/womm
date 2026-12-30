// Package clean is to make the output of checks fit to be posted on GitHub, by
// removing secrets, private paths and everything that a terminal would act on.
//
// It is not complete, and nothing may call it yet. It does not find secrets that
// are encoded, or of which output holds only a part, and leaves paths as they are.
package clean

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Private is what must not be seen in cleaned output.
type Private struct {
	// CopyFiles holds the contents of the copy files by name.
	CopyFiles map[string][]byte
	// Variables holds the values of the inherited variables by name.
	Variables map[string]string
}

// ErrTooHard means that output may still hold secrets, so it must not be shown.
var ErrTooHard = errors.New("the output cannot be searched for secrets, because it is longer than a million characters or holds too many colour codes and other characters that are not shown")

// longestText is how many characters are searched at most.
const longestText = 1 << 20

// Cleaner cleans output. It may be used from several goroutines.
type Cleaner struct {
	secrets []secret
	// starting holds the places in secrets by first character.
	starting map[rune][]int
	// names holds the names of the secrets by their marks.
	names map[rune]string
}

// Format keeps the secrets out of every message that a cleaner is printed in.
func (Cleaner) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "clean.Cleaner")
}

// New returns a cleaner, and the sorted names of the copy files that are not
// KEY=value lines. The cleaner cannot know every secret in those.
func New(private Private) (cleaner *Cleaner, unreadable []string) {
	var found secrets

	files := slices.Sorted(maps.Keys(private.CopyFiles))
	for _, name := range files {
		if !found.addFile(string(private.CopyFiles[name])) {
			unreadable = append(unreadable, name)
		}
	}

	for name, value := range private.Variables {
		found.add(name, value)
	}

	// Of two names for one value, the first in the alphabet is kept. The name of a
	// file is kept only if there is no other.
	found.sort()

	for _, name := range unreadable {
		found.addLines(name, string(private.CopyFiles[name]))
	}

	cleaner = &Cleaner{secrets: found.unique(), starting: map[rune][]int{}, names: map[rune]string{}}
	mark := rune(-1)

	for i, secret := range cleaner.secrets {
		cleaner.starting[secret.want[0]] = append(cleaner.starting[secret.want[0]], i)
		cleaner.secrets[i].mark = mark
		// A file may have any name.
		cleaner.names[mark] = string(slices.DeleteFunc([]rune(secret.name), func(char rune) bool {
			return invisible(char) || char == '\n' || char == '\t'
		}))
		mark--
	}

	return cleaner, unreadable
}

// Clean replaces every secret in output by its name in brackets, and removes what
// a terminal does not show. The only error is ErrTooHard.
func (c Cleaner) Clean(output string) (string, error) {
	if utf8.RuneCountInString(output) > longestText {
		return "", ErrTooHard
	}

	hidden := text(output)

	// The first search looks past everything that is then taken out. The second one
	// is there in case it missed a way.
	for range 2 {
		var err error

		hidden, err = c.hide(hidden)
		if err != nil {
			return "", err
		}
	}

	var cleaned strings.Builder

	for _, char := range hidden {
		if char < 0 {
			cleaned.WriteString("[" + c.names[char] + "]")
		} else {
			cleaned.WriteRune(char)
		}
	}

	return cleaned.String(), nil
}

// hide replaces every secret by its mark,
// and removes what a terminal does not show.
func (c Cleaner) hide(output text) (text, error) {
	search := newSearch(output)
	secrets := search.regions(&c)

	if search.gaveUp() {
		return nil, ErrTooHard
	}

	hidden := make(text, 0, len(output))
	line, returned := 0, false

	for i := 0; i < len(output); {
		char, next := output[i], i+1

		switch {
		case len(secrets) > 0 && i == secrets[0].start:
			char, next = c.secrets[secrets[0].secret].mark, secrets[0].end
			secrets = secrets[1:]
		case invisible(char):
			next = output.sequenceEnd(i)
			if len(secrets) > 0 {
				next = min(next, secrets[0].start)
			}

			returned = returned || char == '\r'
			i = next

			continue
		}

		// What follows a carriage return is written over the line.
		if returned && char != '\n' {
			hidden = hidden[:line]
		}

		hidden = append(hidden, char)
		returned = false
		i = next

		if char == '\n' {
			line = len(hidden)
		}
	}

	return hidden, nil
}

// invisible reports whether a character is left out of cleaned output: control
// characters, and those that only change how others are shown, such as their
// direction.
func invisible(char rune) bool {
	if char == '\n' || char == '\t' {
		return false
	}

	return unicode.IsControl(char) || char > '~' && unicode.In(char, unicode.Cf, unicode.Zl, unicode.Zp)
}
