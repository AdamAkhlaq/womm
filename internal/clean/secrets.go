package clean

import (
	"cmp"
	"encoding/base64"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// shortestSecret is in characters. Shorter values are left alone.
	shortestSecret = 8
	// largestFiles is how many bytes of copy files are searched for values.
	largestFiles = 1 << 20
	// mostCharacters is how many characters all secrets may have together, in all
	// forms. A few kilobytes can hold far more, as an address with many passwords.
	mostCharacters = 16 << 20
	// readsByCharacter is how many characters may be read for each of these. Values
	// that are met again are not kept, but to read them takes time too.
	readsByCharacter = 4
	// longestAddress is how many bytes of an address are searched for more than
	// one end of its password.
	longestAddress = 1000
	// mostHashes is how many places a value without quotes may have at which a
	// comment can start.
	mostHashes    = 10
	byteOrderMark = "\ufeff"
)

var (
	pair = regexp.MustCompile(`^(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_.-]*)[ \t]*=[ \t]*(.*)$`)
	// brokenEnd is a comment after a character of several bytes: go-envparse then
	// drops the last of these bytes.
	brokenEnd = regexp.MustCompile(`[^\x00-\x7f]["']?[ \t]*#`)
	// noValue is a name with only blanks after its =, for which Node takes the start
	// of the next line that is not empty.
	noValue = regexp.MustCompile(`=[ \t]+$`)
	// braces are what bash replaces by several words.
	braces    = regexp.MustCompile(`\{.*(,|\.\.)`)
	mixedCase = regexp.MustCompile(`[a-z].*[A-Z]|[A-Z].*[a-z]`)
)

// secret is one text to look for, and the name to show in its place.
type secret struct {
	name string
	want []rune
	// encoded says that want is a part of a base64 text.
	encoded bool
	// mark is a negative character, which stands for the secret in a text.
	mark rune
}

// secrets collects what to look for.
type secrets struct {
	found []secret
	// names holds the name under which each value was added last. Most values are met
	// several times.
	names map[string]string
	// left is how many more characters may be added. Below 0, values are missing.
	left int
	// unread is how many more characters of values may be read, also of known ones.
	unread int
}

func newSecrets(characters int) *secrets {
	return &secrets{names: map[string]string{}, left: characters, unread: readsByCharacter * characters}
}

// sort makes the order independent of where a secret was found.
func (s *secrets) sort() {
	slices.SortFunc(s.found, func(a, b secret) int {
		order := cmp.Or(cmp.Compare(a.name, b.name), slices.Compare(a.want, b.want))
		if order == 0 && a.encoded != b.encoded {
			// As a part of a base64 text it hides all of that.
			return map[bool]int{true: -1, false: 1}[a.encoded]
		}

		return order
	})
}

// unique returns the first of all secrets that look for the same.
func (s *secrets) unique() []secret {
	known := map[string]bool{}

	return slices.DeleteFunc(s.found, func(one secret) bool {
		key := string(one.want)
		repeated := known[key]
		known[key] = true

		return repeated
	})
}

// addFile adds the values of a file. It returns false if the file is not KEY=value
// lines that every loader reads in one of the ways that are looked for.
func (s *secrets) addFile(content string) bool {
	rest := strings.ReplaceAll(strings.TrimPrefix(content, byteOrderMark), "\r\n", "\n")
	if !utf8.ValidString(rest) || strings.ContainsFunc(rest, invisible) {
		return false
	}

	// Node takes a comment after the mark for a name.
	if strings.HasPrefix(content, byteOrderMark) && strings.HasPrefix(strings.TrimLeft(rest, " \t\n"), "#") {
		return false
	}

	for rest != "" {
		var line string

		all := rest
		line, rest, _ = strings.Cut(rest, "\n")
		blanks := noValue.MatchString(line)
		line = strings.Trim(line, " \t")

		if line == "" {
			continue
		}

		// A value that was commented out may still be in use.
		if old := strings.TrimLeft(line, "# \t"); old != line {
			if found := pair.FindStringSubmatch(old); found != nil {
				s.addFile(old)
				s.addUnquoted(found[1], found[2])
			}

			continue
		}

		found := pair.FindStringSubmatch(line)
		if found == nil || blanks || brokenEnd.MatchString(line) {
			return false
		}

		name, value := found[1], found[2]

		var ok bool

		switch {
		// This may be the last line of a base64 text.
		case value == "", value == "=":
			ok = !mixedCase.MatchString(name)
		case value[0] == '"', value[0] == '\'':
			if value, rest, ok = unquote(all[strings.IndexAny(all, `"'`):]); ok {
				s.add(name, value)
				// Some loaders also take off quotes inside the quotes.
				s.add(name, strings.Trim(value, `"'`))

				// Java takes every line for a name and a value.
				if strings.Contains(value, "\n") {
					s.addLines(name, value)
				}
			}
		default:
			if ok = isPlain(value); ok {
				s.addUnquoted(name, value)
			}
		}

		if !ok {
			return false
		}
	}

	return true
}

// unquote returns the value in the quotes at the start of a text, and the lines
// after it. It refuses what loaders do not agree on.
func unquote(text string) (value, rest string, ok bool) {
	value, after, ok := strings.Cut(text[1:], text[:1])
	if !ok {
		return "", "", false
	}

	// Loaders keep \n, or make it a line break or an n. Of every other escape, each
	// knows some and not others, and one of them can move the end of the value.
	if strings.ContainsAny(strings.ReplaceAll(value, `\n`, ""), "\\$`") {
		return "", "", false
	}

	after, rest, _ = strings.Cut(after, "\n")
	if comment := strings.TrimLeft(after, " \t"); comment != "" && (comment[0] != '#' || comment == after) {
		return "", "", false
	}

	// A quote that nobody closed must not hide the next KEY=value line, and some
	// loaders take every line for one.
	for i, line := range strings.Split(value, "\n") {
		_, assigned, _ := strings.Cut(line, "=")
		if i > 0 && strings.Trim(assigned, "= \t") != "" {
			return "", "", false
		}
	}

	return value, rest, true
}

// isPlain reports whether a value without quotes has nothing in it that a loader
// may replace or take out, so that they can only differ on where it ends.
func isPlain(value string) bool {
	beforeComment, _, _ := strings.Cut(strings.ReplaceAll(value, "\t#", " #"), " #")

	return !strings.ContainsAny(value, "\\$`") && !braces.MatchString(beforeComment) && !strings.ContainsAny(beforeComment, `"'`) &&
		len(hashes(value)) <= mostHashes
}

// hashes returns where a comment can start in a value, but no more places than
// show that there are too many.
func hashes(value string) []int {
	var starts []int

	for i, char := range value {
		if char == '#' && (i == 0 || value[i-1] != '#') && len(starts) <= mostHashes {
			starts = append(starts, i)
		}
	}

	return starts
}

// addLines adds what looks like a value in text that is not KEY=value lines.
func (s *secrets) addLines(name, content string) {
	for line := range strings.Lines(content) {
		s.add(name, strings.TrimSpace(line))

		if i := strings.IndexAny(line, ":="); i >= 0 {
			s.add(name, strings.Trim(line[i+1:], " \t\r\n,;\"'"))
		}
	}
}

// addUnquoted adds a value without quotes up to each place where it may end, and
// each word of it: a shell reads what follows the first as more values or commands.
func (s *secrets) addUnquoted(name, value string) {
	s.add(name, value)

	for _, end := range hashes(value) {
		s.add(name, strings.TrimRight(value[:end], " \t"))
	}

	for word := range strings.FieldsSeq(value) {
		s.add(name, word)
	}
}

// add adds a value as each loader may read its line breaks, and the parts of it
// that are printed on their own: its lines, the values in a connection string, and
// the user and password in an address.
func (s *secrets) add(name, value string) {
	s.addText(name, value)

	if strings.Contains(value, `\n`) {
		s.add(name, strings.ReplaceAll(value, `\n`, "\n"))
		s.addText(name, strings.ReplaceAll(value, `\n`, "n"))
	}

	for line := range strings.Lines(value) {
		s.addText(name, strings.TrimSpace(line))
	}

	for part := range strings.FieldsFuncSeq(value, isSeparator) {
		s.addText(name, strings.TrimSpace(part))
		s.addAssigned(name, part)

		for word := range strings.FieldsFuncSeq(part, func(char rune) bool { return strings.ContainsRune(" \t?", char) }) {
			s.addAssigned(name, word)
		}
	}

	addresses := strings.Split(value, "://")
	if len(addresses) == 1 {
		// This may be user:password@host.
		if _, password, ok := strings.Cut(value, ":"); ok {
			s.addLogin(name, ":"+password)
		}

		return
	}

	// The first may have :// in its password.
	s.addLogin(name, value[len(addresses[0])+len("://"):])

	for _, address := range addresses[1:] {
		s.addLogin(name, address)
	}
}

// addAssigned adds the value in a text such as name=value.
func (s *secrets) addAssigned(name, text string) {
	if _, assigned, ok := strings.Cut(text, "="); ok {
		s.addDecoded(name, strings.TrimSpace(assigned))
	}
}

// addLogin adds the user and the password at the start of an address.
func (s *secrets) addLogin(name, address string) {
	// A password may hold an @, and so may what follows the server's name.
	for end, char := range address {
		// Nothing would be added any more, and there can be a million of these.
		if s.left < 0 {
			return
		}

		if char != '@' {
			continue
		}

		if end > longestAddress && strings.Contains(address[:end], "@") {
			break
		}

		user, password, _ := strings.Cut(address[:end], ":")
		s.addDecoded(name, user)
		s.addDecoded(name, password)
	}
}

// addDecoded adds a part of an address as it is and with its %40 and the like read.
func (s *secrets) addDecoded(name, value string) {
	s.addText(name, value)

	if plain, err := url.PathUnescape(value); err == nil && plain != value {
		s.addText(name, plain)
	}
}

// isSeparator reports whether a character can end a part of a value: in a connection
// string, in the query of an address, or for a shell.
func isSeparator(char rune) bool {
	return strings.ContainsRune(";&|<>()\n", char)
}

func (s *secrets) addText(name, value string) {
	if s.unread -= len(value); s.unread < 0 {
		s.left = -1
	}

	if len(value) < shortestSecret || s.left < 0 {
		return
	}

	// The first name in the alphabet is kept in the end, so a later one changes nothing.
	if known, ok := s.names[value]; ok && known <= name {
		return
	}

	want := pattern(value)
	if len(want) < shortestSecret || strings.TrimSpace(string(want)) == "" {
		return
	}

	s.names[value] = name
	s.append(secret{name: name, want: want})

	// In base64 a value looks different in each of three places. The characters at
	// both ends that also depend on what is next to the value are not looked for.
	for shift := range 3 {
		text := base64.RawStdEncoding.EncodeToString(append(make([]byte, shift), value...))
		text = text[(shift*8+5)/6 : (shift+len(value))*8/6]
		s.append(secret{name: name, want: []rune(text), encoded: true})

		if strings.ContainsAny(text, "+/") {
			s.append(secret{name: name, want: []rune(strings.NewReplacer("+", "-", "/", "_").Replace(text)), encoded: true})
		}
	}
}

func (s *secrets) append(one secret) {
	s.found = append(s.found, one)
	s.left -= len(one.want)
}

// pattern returns what to look for to find a value, without the characters that
// are skipped in output.
func pattern(value string) []rune {
	return slices.DeleteFunc([]rune(value), invisible)
}
