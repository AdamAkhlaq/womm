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
	// longestUnreadable is the size in bytes up to which the lines of a file that
	// is not KEY=value lines are looked for.
	longestUnreadable = 1 << 20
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

type secrets []secret

// sort makes the order independent of where a secret was found.
func (s *secrets) sort() {
	slices.SortFunc(*s, func(a, b secret) int {
		return cmp.Or(cmp.Compare(a.name, b.name), slices.Compare(a.want, b.want))
	})
}

// unique returns the first of all secrets that look for the same.
func (s *secrets) unique() []secret {
	known := map[string]bool{}

	return slices.DeleteFunc(*s, func(one secret) bool {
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
	if len(content) > longestUnreadable {
		return
	}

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
	want := pattern(value)
	if len(want) < shortestSecret || strings.TrimSpace(string(want)) == "" {
		return
	}

	*s = append(*s, secret{name: name, want: want})

	// In base64 a value looks different in each of three places. The characters at
	// both ends that also depend on what is next to the value are not looked for.
	for shift := range 3 {
		text := base64.RawStdEncoding.EncodeToString(append(make([]byte, shift), value...))
		text = text[(shift*8+5)/6 : (shift+len(value))*8/6]
		*s = append(*s,
			secret{name: name, want: []rune(text), encoded: true},
			secret{name: name, want: []rune(strings.NewReplacer("+", "-", "/", "_").Replace(text)), encoded: true})
	}
}

// pattern returns what to look for to find a value, without the characters that
// are skipped in output.
func pattern(value string) []rune {
	return slices.DeleteFunc([]rune(value), invisible)
}
