// Package clean is to make the output of checks fit to be posted on GitHub, by
// removing secrets, private paths and everything that a terminal would act on.
//
// It is not complete, and nothing may call it yet. So far it only knows what the
// secrets are. It cannot remove them from any output.
package clean

import (
	"maps"
	"slices"
	"unicode"
)

// Private is what must not be seen in cleaned output.
type Private struct {
	// CopyFiles holds the contents of the copy files by name.
	CopyFiles map[string][]byte
	// Variables holds the values of the inherited variables by name.
	Variables map[string]string
}

// Cleaner knows what to remove from output.
type Cleaner struct {
	secrets []secret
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

	return &Cleaner{found.unique()}, unreadable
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
