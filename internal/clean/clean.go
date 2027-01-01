// Package clean makes the output of checks fit to be posted on GitHub. It removes
// secrets, private paths and everything that a terminal would act on.
package clean

import (
	"cmp"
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
	// CleanCopy and Home are the paths of the two folders. Each folder needs
	// every path it is known by, so also the one without symbolic links.
	CleanCopy []string
	Home      []string
}

// ErrTooHard means that output may still hold secrets, so it must not be shown.
var ErrTooHard = errors.New("the output cannot be searched for secrets, because it is longer than a million characters, too much of it looks like the start of one or is not shown, or the inherited variables are too large. The log on this machine still has it, and `womm logs` shows it. If this happens again, unset the largest of these variables, or take large files out of `copy` in womm.yml")

// longestText is how many characters are searched at most.
const longestText = 1 << 20

// Cleaner cleans output. It may be used from several goroutines. Only New makes
// one that works.
type Cleaner struct {
	// known is a function, so that nothing that prints a struct with a cleaner in it
	// shows a secret.
	known func() *known
	// left is how many steps are left for all outputs together, or nil without a limit.
	left *int
}

// known is what a cleaner knows.
type known struct {
	secrets []secret
	// starting holds the starts of the secrets by character, and inside the places
	// from which on there is still enough of one to hide it.
	starting map[rune][]place
	inside   map[rune][]place
	// names holds the names of the secrets by their marks.
	names   map[rune]string
	folders []folder
	// incomplete says that there are more secrets, which no file can be named for.
	incomplete bool
}

type folder struct {
	path  []rune
	short rune
}

// Format keeps the secrets out of every message that a cleaner is printed in.
func (Cleaner) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "clean.Cleaner")
}

// New returns a cleaner, and the sorted names of the copy files that are not
// KEY=value lines or are too large. The cleaner cannot know every secret in those. If
// the variables alone are too large, it refuses every output.
func New(private Private) (cleaner *Cleaner, unreadable []string) {
	return newCleaner(private, mostCharacters)
}

func newCleaner(private Private, characters int) (cleaner *Cleaner, unreadable []string) {
	found := newSecrets(characters)

	// No name of a variable is returned, so these come first. In another order, a value
	// with two names would count twice.
	for _, name := range slices.Sorted(maps.Keys(private.Variables)) {
		found.add(name, private.Variables[name])
	}

	if found.left < 0 {
		return &Cleaner{known: func() *known { return &known{incomplete: true} }}, slices.Sorted(maps.Keys(private.CopyFiles))
	}

	// The smallest files come first, so that a large one is not the reason why an
	// ordinary one is not read.
	files := slices.SortedFunc(maps.Keys(private.CopyFiles), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(private.CopyFiles[a]), len(private.CopyFiles[b])), cmp.Compare(a, b))
	})
	room := largestFiles

	var lines []string

	for _, name := range files {
		content := private.CopyFiles[name]
		if room -= len(content); room < 0 {
			unreadable = append(unreadable, name)
		} else if !found.addFile(string(content)) || found.left < 0 {
			unreadable = append(unreadable, name)
			lines = append(lines, name)
		}
	}

	slices.Sort(unreadable)
	slices.Sort(lines)

	// Of two names for one value, the first in the alphabet is kept. The name of a
	// file is kept only if there is no other.
	found.sort()

	for _, name := range lines {
		found.addLines(name, string(private.CopyFiles[name]))
	}

	all := &known{secrets: found.unique(), names: map[rune]string{}}
	all.starting = index(all.secrets, func([]rune) (first, end int) { return 0, 1 })
	all.inside = index(all.secrets, func(want []rune) (first, end int) { return 1, len(want) - enough(want) + 1 })

	mark := rune(-1)

	for i, secret := range all.secrets {
		all.secrets[i].mark = mark
		// A file may have any name.
		all.names[mark] = shownName(secret.name)
		mark--
	}

	all.addFolders(private.CleanCopy, '.')
	all.addFolders(private.Home, '~')
	// The clean copy may be in the home folder.
	slices.SortStableFunc(all.folders, func(a, b folder) int {
		return cmp.Compare(len(b.path), len(a.path))
	})

	return &Cleaner{known: func() *known { return all }}, unreadable
}

// index lists some places of each secret by their characters. It counts them first,
// because lists that grow would take a multiple of the memory.
func index(secrets []secret, part func(want []rune) (first, end int)) map[rune][]place {
	counts := map[rune]int{}

	for _, secret := range secrets {
		first, end := part(secret.want)
		for _, char := range secret.want[first:end] {
			counts[char]++
		}
	}

	places := make(map[rune][]place, len(counts))
	for char, count := range counts {
		places[char] = make([]place, 0, count)
	}

	for i, secret := range secrets {
		first, end := part(secret.want)
		for j, char := range secret.want[first:end] {
			places[char] = append(places[char], place{int32(i), int32(first + j)}) //nolint:gosec // New limits both.
		}
	}

	return places
}

func (k *known) addFolders(paths []string, short rune) {
	for _, path := range paths {
		path = strings.TrimRight(path, "/")
		if strings.HasPrefix(path, "/") {
			k.folders = append(k.folders, folder{pattern(path), short})
		}
	}
}

// shownName returns the name of a secret on one line and without brackets, so that
// it ends where it seems to.
func shownName(name string) string {
	return strings.Map(func(char rune) rune {
		switch {
		case invisible(char) || char == '\n' || char == '\t':
			return -1
		case char == '[':
			return '('
		case char == ']':
			return ')'
		default:
			return char
		}
	}, name)
}

// Within returns a cleaner that also takes no more than so many steps for all its
// outputs together. It is not for use from several goroutines.
func (c Cleaner) Within(steps int) *Cleaner {
	return &Cleaner{c.known, &steps}
}

// Clean replaces every secret in output by its name in brackets, shortens the paths
// of the folders, and removes what a terminal does not show. The only error is
// ErrTooHard.
func (c Cleaner) Clean(output string) (Output, error) {
	return c.clean(output, leastSteps)
}

func (c Cleaner) clean(output string, leastSteps int) (Output, error) {
	known := c.known()
	if known.incomplete || utf8.RuneCountInString(output) > longestText {
		return Output{}, ErrTooHard
	}

	all := []rune(output)
	steps := newBudget(leastSteps, len(all))

	if c.left != nil {
		steps.left = min(steps.left, *c.left)
		before := steps.left

		defer func() { *c.left -= before - steps.left }()
	}

	hidden, apart, err := known.hide(all, nil, steps)
	if err != nil {
		return Output{}, err
	}

	// The first search does not find a code such as %2F that had a colour in it. It
	// has to be found before a path in the same secret is shorter.
	hidden, apart, err = known.hide(hidden, apart, steps)
	if err != nil {
		return Output{}, err
	}

	hidden, changed, err := known.shorten(hidden, apart, steps)
	if err != nil {
		return Output{}, err
	}

	// A shorter path can be a part of a secret.
	if changed {
		hidden, _, err = known.hide(hidden, nil, steps)
		if err != nil {
			return Output{}, err
		}
	}

	var cleaned strings.Builder

	for _, char := range hidden {
		if char < 0 {
			cleaned.WriteString("[" + known.names[char] + "]")
		} else {
			cleaned.WriteRune(char)
		}
	}

	return Output{text: cleaned.String()}, nil
}

// hide replaces every secret by its mark,
// and removes what a terminal does not show. It also returns before which places
// something was removed, now or already earlier. The end counts as one.
func (k *known) hide(output text, earlier []bool, steps *budget) (hidden text, apart []bool, err error) {
	search := steps.search(output)
	secrets := search.regions(k)

	if !steps.take(search) {
		return nil, nil, ErrTooHard
	}

	hidden, apart = make(text, 0, len(output)), make([]bool, 0, len(output)+1)
	line, returned, removed := 0, false, false

	for i := 0; i < len(output); {
		char, next := output[i], i+1

		switch {
		case len(secrets) > 0 && i == secrets[0].start:
			char, next = k.secrets[secrets[0].secret].mark, secrets[0].end
			secrets = secrets[1:]
		case invisible(char):
			next = output.sequenceEnd(i)
			if len(secrets) > 0 {
				next = min(next, secrets[0].start)
			}

			returned = returned || char == '\r'
			removed = true
			i = next

			continue
		}

		// What follows a carriage return is written over the line.
		if returned && char != '\n' {
			hidden, apart = hidden[:line], apart[:line]
		}

		hidden = append(hidden, char)
		apart = append(apart, removed || i < len(earlier) && earlier[i])
		returned, removed = false, false
		i = next

		if char == '\n' {
			line = len(hidden)
		}
	}

	return hidden, append(apart, true), nil
}

// shorten replaces the paths of the folders, and reports whether there were any.
func (k *known) shorten(output text, apart []bool, steps *budget) (short text, changed bool, err error) {
	search := steps.search(output)
	short = make(text, 0, len(output))

	for i := 0; i < len(output); {
		char, next := output[i], i+1

		if output.isSlash(i) {
			for _, folder := range k.folders {
				// A path is never found in part.
				end, ok := search.match(i, folder.path, 0, len(folder.path))
				if ok && output.isNameEnd(end, apart) {
					char, next, changed = folder.short, end, true

					break
				}
			}
		}

		short = append(short, char)
		i = next
	}

	if !steps.take(search) {
		return nil, false, ErrTooHard
	}

	return short, changed, nil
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
