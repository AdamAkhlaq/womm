package pattern

import "unicode/utf8"

// segment is the part of a pattern between two slashes.
type segment struct {
	// anyDepth marks a "**" segment, which matches any number of folders.
	anyDepth bool
	// name is the exact name to match when glob is nil.
	name string
	glob []token
}

// token matches one character, or any run of characters when star is set.
type token struct {
	star   bool
	negate bool
	ranges []runeRange
}

type runeRange struct {
	low, high rune
}

// match tries each run of segments between two "**" at the first place it fits
// and never goes back to an earlier run. The first fit leaves the most path for
// what follows, so no other fit can succeed where it fails. This bounds the
// work by the length of the pattern times the length of the path.
func (p *pattern) match(path []string) bool {
	next, at := 0, 0
	retry, retryAt := -1, 0

	for next < len(p.segments) {
		switch {
		case p.segments[next].anyDepth:
			next++
			retry, retryAt = next, at
		case at == len(path):
			return false
		case p.segments[next].match(path[at]):
			next++
			at++
		case retry >= 0:
			retryAt++
			next, at = retry, retryAt
		default:
			return false
		}
	}

	return !p.beneath || at < len(path)
}

// match uses the same method as pattern.match, with stars in place of "**".
func (s *segment) match(name string) bool {
	if s.glob == nil {
		return name == s.name
	}

	next, at := 0, 0
	retry, retryAt := -1, 0

	for next < len(s.glob) || at < len(name) {
		if next < len(s.glob) && s.glob[next].star {
			next++
			retry, retryAt = next, at

			continue
		}

		if at < len(name) && next < len(s.glob) {
			char, size := decode(name[at:])
			if s.glob[next].match(char) {
				next++
				at += size

				continue
			}
		}

		if retry < 0 || retryAt == len(name) {
			return false
		}

		_, size := decode(name[retryAt:])
		retryAt += size
		next, at = retry, retryAt
	}

	return true
}

func (t *token) match(char rune) bool {
	for _, r := range t.ranges {
		if r.low <= char && char <= r.high {
			return !t.negate
		}
	}

	return t.negate
}

// decode returns the first character of text and its size in bytes. A byte that
// is not valid UTF-8 is a character of its own, above every real one, so that
// two different names never look the same.
func decode(text string) (char rune, size int) {
	char, size = utf8.DecodeRuneInString(text)
	if char == utf8.RuneError && size == 1 {
		return utf8.MaxRune + 1 + rune(text[0]), 1
	}

	return char, size
}
