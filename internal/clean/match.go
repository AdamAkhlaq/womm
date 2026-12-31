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
	// next holds where a secret may go on after the blanks from first to last, which
	// are the last that were looked at. The line break counts as one.
	first, last int
	next        []int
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

			if next := s.skip(at, want); len(next) > 0 {
				if seen == nil {
					seen = map[place]bool{}
				}

				seen[at] = true
				left = append(left, next...)
			}

			if s.text[at.text] != want[at.want] {
				break
			}
		}
	}

	return 0, false
}

// skip returns from where to go on if the text at a place is no part of the secret.
func (s *search) skip(at place, want []rune) []place {
	ends := s.skips(at.text)
	next := make([]place, 0, len(ends))

	for ; len(ends) > 0; at.want++ {
		// This takes about as long as ten comparisons.
		s.steps += 10 + len(ends)

		for _, end := range ends {
			next = append(next, place{end, at.want})
		}

		// A line is wrapped at a blank, which is then gone, a secret of several lines
		// may be indented, and a sequence can move over a blank instead of printing it.
		if !unicode.IsSpace(want[at.want]) || at.want+1 == len(want) {
			break
		}
	}

	return next
}

// skips returns where a secret may go on after the text at i.
func (s *search) skips(i int) []int {
	switch char := s.text[i]; {
	case invisible(char):
		end := s.text.sequenceEnd(i)
		ends := make([]int, 0, end-i)

		for i++; i <= end; i++ {
			ends = append(ends, i)
		}

		return ends
	// A terminal writes over this character, or over the one before it with this
	// blank. A spinner does so again and again, and is not skipped as a whole.
	case char != '\n' && i+1 < len(s.text) && s.text[i+1] == '\b' && (i == 0 || s.text[i-1] != '\b' || isBlank(char)):
		return []int{i + 2}
	// A line may have blanks at its end. The first of them stands for all.
	case char == '\n', isBlank(char) && i > 0 && s.text[i-1] != '\n' && !isBlank(s.text[i-1]):
		if i < s.first || i >= s.last {
			s.next = s.afterLine(i)
		}

		return s.next
	default:
		return nil
	}
}

// afterLine returns where a secret may go on if the line ends at i, apart from
// blanks and escape sequences, because a long line may be wrapped. That is after
// the indent of the next line, and also after each carriage return on it, since
// what is before that is written over. If nothing is on the next line, this was the
// end of a paragraph.
func (s *search) afterLine(i int) []int {
	s.first = i
	for i < len(s.text) && (isBlank(s.text[i]) || invisible(s.text[i])) {
		i = s.text.sequenceEnd(i)
	}

	s.last = i
	s.steps += s.last - s.first

	if i == len(s.text) || s.text[i] != '\n' {
		return nil
	}

	s.last++

	var ends []int

	for i++; i < len(s.text) && s.text[i] != '\n'; {
		blank := i

		for i < len(s.text) && (isBlank(s.text[i]) || invisible(s.text[i])) {
			// A blank ends after itself.
			for end := s.text.sequenceEnd(i); i < end; i++ {
				if isBlank(s.text[i]) {
					blank = i
				} else if !invisible(s.text[i]) {
					ends = append(ends, i)
				}
			}
		}

		if i < len(s.text) && s.text[i] != '\n' {
			ends = append(ends, i)
		} else if isBlank(s.text[blank]) {
			// The secret may have a blank here.
			ends = append(ends, blank)
		}

		for i < len(s.text) && s.text[i] != '\n' && s.text[i] != '\r' {
			i++
		}
	}

	s.steps += i - s.last

	return ends
}

func isBlank(char rune) bool {
	return char == ' ' || char == '\t'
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
