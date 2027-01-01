package clean

import (
	"cmp"
	"html"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// text is output. A negative character is the mark of a secret that was replaced.
type text []rune

// region is a part of a text that is replaced by the name of a secret.
type region struct {
	start, end, secret int
}

// place is a character of a secret.
type place struct {
	secret, want int32
}

// step is a character of a text, and the one of a secret that has to be there.
type step struct {
	text, want int
}

// search finds secrets in one text. It counts its steps, because a text can be
// made so that every place in it has to be tried in very many ways.
type search struct {
	text        text
	steps, most int
	// end is where only blanks and line breaks are left.
	end int
	// lines are the last ends of lines that were looked at, the newest first. A secret
	// that is compared again and again can go from one to the next.
	lines [4]lineEnd
}

// lineEnd says where a secret may go on after the blanks from first to last. The
// line break counts as one.
type lineEnd struct {
	first, last int
	next        []reading
}

// Limits on steps. One search may take leastSteps, and stepsByCharacter more for each
// character. All searches of one output together may take leastSteps, and
// allStepsByCharacter more for each. An ordinary log takes a few for a character.
const (
	leastSteps          = 2_000_000
	stepsByCharacter    = 100
	allStepsByCharacter = 200
)

// budget is how many steps the searches of one output may still take.
type budget struct {
	least, left int
}

func newBudget(least, characters int) *budget {
	return &budget{least, least + allStepsByCharacter*characters}
}

// take takes the steps of a search off the budget. It returns false if the search
// took too long.
func (b *budget) take(done *search) bool {
	b.left -= done.steps

	return !done.gaveUp()
}

func (b *budget) search(output text) *search {
	end := len(output)
	for end > 0 && unicode.IsSpace(output[end-1]) {
		end--
	}

	return &search{text: output, most: min(b.least+stepsByCharacter*len(output), b.left), end: end}
}

// gaveUp reports whether the search took too long, so that secrets may be left.
func (s *search) gaveUp() bool {
	return s.steps > s.most
}

// regions returns the regions of all secrets, in order and apart from each other.
func (s *search) regions(known *known) []region {
	var found []region

	// The output may start in the middle of a secret that is wrapped, with an indent.
	// The rest can only start after it, or in its last sequence if that is broken off.
	// To look for it before that takes very long if a coloured box comes first.
	start, last := 0, 0
	for start < len(s.text) && (isBlank(s.text[start]) || invisible(s.text[start]) || s.text[start] == '\n') {
		last = start
		start = s.text.sequenceEnd(start)
	}

	// Up to there the text may go on with the rest of a secret. The rest of a character
	// can come first, but not after an indent.
	afterCut := start
	if start == 0 || s.text.has(start, `\`) {
		afterCut = s.text.cutEnd(start)
	}

	// What a secret can start with at i.
	var first []rune

	for i, char := range s.text {
		s.steps++
		if s.gaveUp() {
			return nil
		}

		first = append(first[:0], char)
		for _, reading := range s.text.decoded(i) {
			first = append(first, reading.char)
		}

		found = append(found, s.regionsAt(i, first, known.secrets, known.starting)...)

		if i >= afterCut && s.isCut(i) {
			afterCut = s.text.cutEnd(i)
		}

		if i < last || i > afterCut {
			continue
		}

		if invisible(char) {
			afterCut = max(afterCut, s.text.sequenceEnd(i))
		}

		found = append(found, s.regionsAt(i, first, known.secrets, known.inside)...)
	}

	return merge(s.text.wholeCodes(found, known.secrets))
}

// regionsAt returns the regions at i of secrets from those of their characters on
// that are listed under one of the first ones.
func (s *search) regionsAt(i int, first []rune, secrets []secret, places map[rune][]place) []region {
	var found []region

	for _, char := range first {
		for _, place := range places[char] {
			if s.gaveUp() {
				return nil
			}

			want := secrets[place.secret].want
			if end, ok := s.match(i, want, int(place.want), enough(want)); ok {
				found = append(found, region{i, end, int(place.secret)})
			}
		}
	}

	return found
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

// wholeCodes extends the regions in base64 to the whole text in it around them.
func (t text) wholeCodes(found []region, secrets []secret) []region {
	isBase64 := func(char rune) bool {
		return char != '#' && isCode(char) || strings.ContainsRune("+/-_=", char)
	}

	var last region

	for i := range found {
		if !secrets[found[i].secret].encoded {
			continue
		}

		// Many regions may be in one such text.
		if start := found[i].start; start >= last.end {
			last = found[i]
			for last.start > 0 && isBase64(t[last.start-1]) {
				last.start--
			}
		}

		last.end = max(last.end, found[i].end)
		for last.end < len(t) && isBase64(t[last.end]) {
			last.end++
		}

		found[i].start, found[i].end = last.start, last.end
	}

	return found
}

// enough returns how many characters of a secret are too many to show.
func enough(want []rune) int {
	return min(shortestSecret, (len(want)+1)/2)
}

// match looks for want from its character first on at i, and returns where it ends.
// It also finds it without its end, if the text is cut after enough of it. It tries
// every reading of the text, because it cannot know which one is right: a sequence
// that is broken off takes the first characters of what follows with it.
func (s *search) match(i int, want []rune, first, enough int) (end int, ok bool) {
	var (
		left []branch
		// seen holds the steps after which there was a branch, each as one number.
		seen map[int]struct{}
	)

	cut := 0

	for at, more := (step{i, first}), true; more && !s.gaveUp(); at, more = s.goOn(&left, want) {
		for ; ; at = (step{at.text + 1, at.want + 1}) {
			if at.want == len(want) {
				return at.text, true
			}

			if at.want >= first+enough && s.isCut(at.text) {
				cut = max(cut, at.text)
			}

			s.steps++
			if at.text == len(s.text) || s.gaveUp() {
				break
			}

			number := at.text*len(want) + at.want
			if _, again := seen[number]; again {
				break
			}

			if next := s.read(at, want); len(next.readings) > 0 {
				if seen == nil {
					seen = map[int]struct{}{}
				}

				seen[number] = struct{}{}
				left = append(left, next)

				break
			}

			if s.text[at.text] != want[at.want] {
				break
			}
		}
	}

	return cut, cut > 0
}

// branch is a place where a text can be read in several ways. To list where each
// of them goes on would take very much memory, if the text has a long sequence there
// and the secret many blanks.
type branch struct {
	at step
	// readings are those that are left, apart from the character itself.
	readings []reading
	// blanks is up to where a secret may go on after a reading that is invisible,
	// and next where it does so next.
	blanks, next int
}

// read returns what the text at a place can stand for, and no readings if that is
// only the character itself.
func (s *search) read(at step, want []rune) branch {
	readings := append(s.skips(at.text), s.text.decoded(at.text)...)
	if len(readings) == 0 {
		return branch{}
	}

	// This takes about as long as ten comparisons.
	s.steps += 10 + len(readings)

	// A line is wrapped at a blank, which is then gone, a secret of several lines may
	// be indented, and a sequence can move over a blank instead of printing it.
	blanks := at.want
	for blanks+1 < len(want) && unicode.IsSpace(want[blanks]) {
		blanks++
	}

	return branch{at: at, readings: readings, blanks: blanks, next: blanks}
}

// goOn returns where to go on after the last branch, and takes that way off it. The
// last reading is tried first, and the character itself at the end.
func (s *search) goOn(left *[]branch, want []rune) (at step, ok bool) {
	for len(*left) > 0 {
		last := &(*left)[len(*left)-1]

		for len(last.readings) > 0 {
			next := last.readings[len(last.readings)-1]
			if invisible(next.char) && last.next >= last.at.want {
				last.next--

				return step{next.end, last.next + 1}, true
			}

			last.readings = last.readings[:len(last.readings)-1]
			last.next = last.blanks

			if next.char == want[last.at.want] {
				return step{next.end, last.at.want + 1}, true
			}
		}

		at = last.at
		*left = (*left)[:len(*left)-1]

		if s.text[at.text] == want[at.want] {
			return step{at.text + 1, at.want + 1}, true
		}
	}

	return step{}, false
}

// longestCode is how many characters an entity or an escaped character may have.
const longestCode = len(`\U0010ffff`)

// halfQuotes are what can be left of the two ways to write a quote between quotes in
// a shell, after the first character. That one is taken for the quote itself.
var halfQuotes = []string{`\'`, `"'`, `"`}

// isCut reports whether the text ends at i or says that something is left out,
// perhaps in the middle of an encoded character.
func (s *search) isCut(i int) bool {
	// Most characters are none of this.
	if i < s.end && s.text[i] < utf8.RuneSelf && !strings.ContainsRune(`.\%&"`, s.text[i]) {
		return false
	}

	start := i

	for _, half := range halfQuotes {
		if i > 0 && s.text[i-1] == '\'' && s.text.has(i, half) {
			i += len(half)
		}
	}

	for range utf8.UTFMax - 1 {
		next := s.text.byteEnd(i)
		if next == i {
			break
		}

		i = next
	}

	if i < s.end && strings.ContainsRune(`\%&`, s.text[i]) {
		i++
		for most := i + longestCode; i < min(s.end, most) && (isCode(s.text[i]) || s.text[i] == '{'); {
			i++
		}
	}

	s.steps += i - start

	return i >= s.end || s.text[i] == '…' || s.text.has(i, "...")
}

// cutEnd returns up to where the text may go on with a secret after it said that
// something is left out. The rest of an encoded character may come first.
func (t text) cutEnd(i int) int {
	for i < len(t) && (t[i] == '.' || t[i] == '…') {
		i++
	}

	// An entity ends with a semicolon, and some codes with a brace.
	end := i
	for end < min(len(t), i+longestCode) && (isCode(t[end]) || t[end] == '{') {
		end++
	}

	if end < len(t) && (t[end] == ';' || t[end] == '}') {
		return end + 1
	}

	end = i
	for end < min(len(t), i+utf8.UTFMax*len(`\xff`)) {
		if next := t.byteEnd(end); next > end {
			end = next
		} else if end == i && !unicode.IsSpace(t[i]) || strings.ContainsRune(`0123456789abcdefABCDEF'"\`, t[end]) {
			end++
		} else {
			break
		}
	}

	return end
}

// byteEnd returns where the text at i ends, if it stands for one byte of a character
// that has several, and otherwise i.
func (t text) byteEnd(i int) int {
	if i < len(t) && t[i] == utf8.RuneError {
		return i + 1
	}

	if i < len(t) && (t[i] == '\\' || t[i] == '%') {
		for _, code := range t.codes(i) {
			if code.char >= utf8.RuneSelf && code.char <= unicode.MaxLatin1 {
				return code.end
			}
		}
	}

	return i
}

// isCode reports whether a character can be in the middle of an encoded one.
func isCode(char rune) bool {
	return char == '#' || char < utf8.RuneSelf && (unicode.IsLetter(char) || unicode.IsDigit(char))
}

func (t text) has(i int, part string) bool {
	return i+len(part) <= len(t) && string(t[i:i+len(part)]) == part
}

// isSlash reports whether the text at i stands for a slash.
func (t text) isSlash(i int) bool {
	return t[i] == '/' || t.has(i, `\/`) || slices.ContainsFunc(t.decoded(i), func(at reading) bool { return at.char == '/' })
}

// isNameEnd reports whether the name of a file or folder ends at i. It also does
// where something was removed, and apart says where that is.
func (t text) isNameEnd(i int, apart []bool) bool {
	if apart[i] {
		return true
	}

	char := t[i]
	for _, reading := range t.decoded(i) {
		char = reading.char
	}

	if char == '.' {
		return t.has(i, "..") || t.isNameEnd(i+1, apart)
	}

	return char != '_' && char != '-' && !unicode.IsLetter(char) && !unicode.IsDigit(char)
}

// reading is what the characters up to end can stand for. An invisible character
// stands for nothing.
type reading struct {
	char rune
	end  int
}

// skips returns where a secret may go on after the text at i.
func (s *search) skips(i int) []reading {
	switch char := s.text[i]; {
	case invisible(char):
		end := s.text.sequenceEnd(i)
		ends := make([]reading, 0, end-i)

		for i++; i <= end; i++ {
			ends = append(ends, reading{0, i})
		}

		return ends
	// A terminal writes over this character, or over the one before it with this
	// blank. A spinner does so again and again, and is not skipped as a whole.
	case char != '\n' && i+1 < len(s.text) && s.text[i+1] == '\b' && (i == 0 || s.text[i-1] != '\b' || isBlank(char)):
		return []reading{{0, i + 2}}
	// A line may have blanks at its end. The first of them stands for all.
	case char == '\n', isBlank(char) && i > 0 && s.text[i-1] != '\n' && !isBlank(s.text[i-1]):
		for _, line := range s.lines {
			if i >= line.first && i < line.last {
				return line.next
			}
		}

		copy(s.lines[1:], s.lines[:])
		s.lines[0] = s.afterLine(i)

		return s.lines[0].next
	default:
		return nil
	}
}

// afterLine returns where a secret may go on if the line ends at i, apart from
// blanks and escape sequences, because a long line may be wrapped. That is after
// the indent of the next line, and also after each carriage return on it, since
// what is before that is written over. If nothing is on the next line, this was the
// end of a paragraph.
func (s *search) afterLine(i int) lineEnd {
	line := lineEnd{first: i}
	i = s.text.blanksEnd(i)
	line.last = i
	s.steps += line.last - line.first

	if i == len(s.text) {
		// The secret may be cut here.
		line.next = []reading{{0, i}}
	}

	if i == len(s.text) || s.text[i] != '\n' {
		return line
	}

	line.last++

	for i++; i < len(s.text) && s.text[i] != '\n'; {
		blank := i

		for i < len(s.text) && (isBlank(s.text[i]) || invisible(s.text[i])) {
			// A blank ends after itself.
			for end := s.text.sequenceEnd(i); i < end; i++ {
				if isBlank(s.text[i]) {
					blank = i
				} else if !invisible(s.text[i]) {
					line.next = append(line.next, reading{0, i})
				}
			}
		}

		if i == len(s.text) || s.text[i] != '\n' {
			line.next = append(line.next, reading{0, i})
		} else if isBlank(s.text[blank]) {
			// The secret may have a blank here.
			line.next = append(line.next, reading{0, blank})
		}

		for i < len(s.text) && s.text[i] != '\n' && s.text[i] != '\r' {
			i++
		}
	}

	s.steps += i - line.last

	return line
}

// blanksEnd returns where the blanks and escape sequences from i on end.
func (t text) blanksEnd(i int) int {
	for i < len(t) && (isBlank(t[i]) || invisible(t[i])) {
		i = t.sequenceEnd(i)
	}

	return i
}

func isBlank(char rune) bool {
	return char == ' ' || char == '\t'
}

// decoded returns what the text at i can stand for in one of the usual encodings.
func (t text) decoded(i int) []reading {
	switch char := t[i]; {
	case char == '\\', char == '%':
		return t.codes(i)
	case char == '+':
		return []reading{{' ', i + 1}}
	case char == '&':
		return t.entity(i)
	case char == '\'' && t.has(i, `'\''`):
		return []reading{{char, i + 4}}
	case char == '\'' && t.has(i, `'"'"'`):
		return []reading{{char, i + 5}}
	case (char == '\'' || char == '"') && i+1 < len(t) && t[i+1] == char:
		return []reading{{char, i + 2}}
	default:
		return nil
	}
}

// codes returns what a backslash or a percent sign and the characters after it can
// stand for in JSON, in an address and in the usual languages: the first code as a
// character of its own, or several as the bytes of one character in UTF-8.
func (t text) codes(i int) []reading {
	var (
		found []reading
		bytes []byte
	)

	if t[i] == '\\' {
		found = append(found, reading{0, i + 1})
	}

	for len(bytes) < utf8.UTFMax {
		code := string(t[i:min(i+longestCode, len(t))])
		if hex, _, ok := strings.Cut(code, "}"); ok && strings.HasPrefix(hex, `\u{`) {
			// JavaScript, Ruby and Rust write any number of digits.
			char, err := strconv.ParseUint(hex[len(`\u{`):], 16, 31)
			if err != nil {
				break
			}

			return append(found, reading{rune(char), i + len(hex) + 1})
		}

		if hex, ok := strings.CutPrefix(code, "%"); ok {
			code = `\x` + hex
			i--
		}

		char, _, rest, err := strconv.UnquoteChar(code, 0)
		if err != nil || code[0] != '\\' {
			break
		}

		i += len(code) - len(rest)

		if char > unicode.MaxLatin1 {
			return append(found, reading{char, i})
		}

		bytes = append(bytes, byte(char&0xff))
		if several, size := utf8.DecodeRune(bytes); size > 1 && size == len(bytes) {
			char = several
		} else if len(bytes) > 1 {
			continue
		}

		found = append(found, reading{char, i})
	}

	return found
}

// entity returns the character that an HTML entity stands for.
func (t text) entity(i int) []reading {
	size := slices.Index(t[i:min(i+longestCode, len(t))], ';') + 1

	plain := []rune(html.UnescapeString(string(t[i : i+size])))
	if len(plain) != 1 {
		return nil
	}

	return []reading{{plain[0], i + size}}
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
