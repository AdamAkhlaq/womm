package clean

import (
	"cmp"
	"slices"
	"unicode"
)

// text is output. A negative character is the mark of a secret that was replaced.
type text []rune

// region is a part of a text that is replaced by the name of a secret.
type region struct {
	start, end, secret int
}

// place is a character of a text, and the one of a secret that has to be there.
type place struct {
	text, want int
}

// search finds secrets in one text. It counts its steps, because a text can be
// made so that every place in it has to be tried in very many ways.
type search struct {
	text        text
	steps, most int
}

// Limits on the steps of a search. An ordinary log takes a few for a character.
const (
	leastSteps       = 100_000
	stepsByCharacter = 50
)

func newSearch(output text) *search {
	return &search{text: output, most: leastSteps + stepsByCharacter*len(output)}
}

// gaveUp reports whether the search took too long, so that secrets may be left.
func (s *search) gaveUp() bool {
	return s.steps > s.most
}

// regions returns the regions of all secrets, in order and apart from each other.
func (s *search) regions(cleaner *Cleaner) []region {
	var found []region

	for i, char := range s.text {
		s.steps++
		if s.gaveUp() {
			return nil
		}

		for _, secret := range cleaner.starting[char] {
			if end, ok := s.match(i, cleaner.secrets[secret].want); ok {
				found = append(found, region{i, end, secret})
			}
		}
	}

	return merge(found)
}

// merge puts regions that overlap together, so that no end of either is left. The
// longest gives its name.
func merge(found []region) []region {
	slices.SortFunc(found, func(a, b region) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.secret, b.secret))
	})

	var merged []region

	longest := 0

	for _, next := range found {
		size := next.end - next.start
		if len(merged) == 0 || next.start >= merged[len(merged)-1].end {
			merged = append(merged, next)
			longest = size

			continue
		}

		last := &merged[len(merged)-1]
		last.end = max(last.end, next.end)

		if size > longest {
			last.secret, longest = next.secret, size
		}
	}

	return merged
}

// match looks for want at i, and returns where it ends. It tries every way to skip
// what may be skipped, because it cannot know which one is right: a sequence that
// is broken off takes the first characters of what follows with it.
func (s *search) match(i int, want []rune) (end int, ok bool) {
	var seen map[place]bool

	for left := []place{{i, 0}}; len(left) > 0 && !s.gaveUp(); {
		at := left[len(left)-1]
		left = left[:len(left)-1]

		for ; ; at = (place{at.text + 1, at.want + 1}) {
			if at.want == len(want) {
				return at.text, true
			}

			s.steps++
			if at.text == len(s.text) || s.gaveUp() || seen[at] {
				break
			}

			if ends := s.text.skips(at.text); len(ends) > 0 {
				if seen == nil {
					seen = map[place]bool{}
				}

				seen[at] = true
				// This takes about as long as ten comparisons.
				s.steps += 10 + len(ends)

				for _, end := range ends {
					left = append(left, place{end, at.want})
				}
			}

			if s.text[at.text] != want[at.want] {
				break
			}
		}
	}

	return 0, false
}

// skips returns up to where the text at i can be skipped inside a secret.
func (t text) skips(i int) []int {
	end := i

	switch {
	case t[i] == '\n':
		// A long line may be wrapped, with an indent.
		for end++; end < len(t) && (t[end] == ' ' || t[end] == '\t'); {
			end++
		}

		// This was the end of a paragraph.
		if end < len(t) && (t[end] == '\n' || t[end] == '\r') {
			return nil
		}
	case invisible(t[i]):
		end = t.sequenceEnd(i)
	}

	ends := make([]int, 0, end-i)
	for i++; i <= end; i++ {
		ends = append(ends, i)
	}

	return ends
}

// sequenceEnd returns where the escape sequence at i ends, as ECMA-48 defines
// them. Any other character ends after itself.
func (t text) sequenceEnd(i int) int {
	kind := t[i]
	i++

	// The characters from U+0080 on stand for the escape character and another.
	if kind == '\x1b' && i < len(t) && t[i] >= '@' && t[i] <= '_' {
		kind = t[i] + '@'
		i++
	}

	skip := func(low, high rune) {
		for i < len(t) && t[i] >= low && t[i] <= high {
			i++
		}
	}

	switch kind {
	case '\x1b':
		skip(' ', '/')
	case '\u009b':
		skip(' ', '?')
	// A string for the terminal, such as a window title or a link.
	case '\u0090', '\u0098', '\u009d', '\u009e', '\u009f':
		for i < len(t) && !unicode.IsControl(t[i]) {
			i++
		}

		return i
	default:
		return i
	}

	if i < len(t) && t[i] >= '0' && t[i] <= '~' {
		i++
	}

	return i
}
