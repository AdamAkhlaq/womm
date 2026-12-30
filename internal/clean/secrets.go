package clean

import (
	"cmp"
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
	byteOrderMark  = "\ufeff"
)

var (
	pair = regexp.MustCompile(`^(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_.-]*)[ \t]*=[ \t]*(.*)$`)
	// expansion is what a shell or a loader of such files may replace by something
	// that womm does not know.
	expansion       = regexp.MustCompile("\\$[A-Za-z_{(]|`")
	quotedExpansion = regexp.MustCompile(`\$\{`)
	mixedCase       = regexp.MustCompile(`[a-z].*[A-Z]|[A-Z].*[a-z]`)

	escapes = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\\`, `\`, `\"`, `"`, `\'`, `'`, `\$`, `$`)
	quoting = strings.NewReplacer(`"`, "", `'`, "", `\`, "")
)

// secret is one text to look for, and the name to show in its place.
type secret struct {
	name string
	want []rune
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
// lines beyond doubt.
func (s *secrets) addFile(content string) bool {
	rest := strings.ReplaceAll(strings.TrimPrefix(content, byteOrderMark), "\r\n", "\n")
	if !utf8.ValidString(rest) || strings.ContainsFunc(rest, invisible) {
		return false
	}

	for rest != "" {
		var line string

		all := rest
		line, rest, _ = strings.Cut(rest, "\n")
		line = strings.TrimLeft(line, " \t")
		old := strings.HasPrefix(line, "#")
		found := pair.FindStringSubmatch(strings.TrimLeft(line, "# \t"))

		switch {
		case found == nil && (old || line == ""):
			continue
		case found == nil:
			return false
		}

		name, value := found[1], strings.TrimSpace(found[2])

		switch {
		// A value that was commented out may still be in use.
		case old:
			s.addUnquoted(name, value)
		// This may be the last line of a base64 text.
		case (value == "" || value == "=") && mixedCase.MatchString(name):
			return false
		case strings.HasPrefix(value, `"`), strings.HasPrefix(value, `'`):
			var ok bool
			if value, rest, ok = unquote(all[strings.IndexAny(all, `"'`):]); !ok {
				return false
			}

			s.addForms(name, value)
		case expansion.MatchString(value), strings.HasSuffix(value, `\`):
			return false
		default:
			s.addUnquoted(name, value)
		}
	}

	return true
}

// unquote returns the value in the quotes at the start of a text, and the lines
// after it.
func unquote(text string) (value, rest string, ok bool) {
	quote, unsafe := text[0], expansion
	if quote == '\'' {
		unsafe = quotedExpansion
	}

	end := 1
	for ; end < len(text) && text[end] != quote; end++ {
		if text[end] != '\\' {
			continue
		}

		// A shell ends the value here, and some loaders do not.
		if quote == '\'' && strings.HasPrefix(text[end+1:], "'") {
			return "", "", false
		}

		end++
	}

	if end >= len(text) {
		return "", "", false
	}

	value = text[1:end]
	after, rest, _ := strings.Cut(text[end+1:], "\n")

	if comment := strings.TrimLeft(after, " \t"); comment != "" && (comment[0] != '#' || comment == after) {
		return "", "", false
	}

	// A quote that nobody closed must not hide the next KEY=value line.
	for i, line := range strings.Split(value, "\n") {
		found := pair.FindStringSubmatch(strings.TrimLeft(line, " \t"))
		if i > 0 && found != nil && strings.Trim(found[2], "= \t") != "" {
			return "", "", false
		}
	}

	return value, rest, !unsafe.MatchString(value)
}

// addLines adds what looks like a value in a file that is not KEY=value lines.
func (s *secrets) addLines(name, content string) {
	if len(content) > longestUnreadable {
		return
	}

	for line := range strings.Lines(content) {
		s.addForms(name, strings.TrimSpace(line))

		if i := strings.IndexAny(line, ":="); i >= 0 {
			s.addForms(name, strings.Trim(line[i+1:], " \t\r\n,;\"'"))
		}
	}
}

// addUnquoted adds a value without quotes up to each place where it may end, since
// loaders do not agree on that.
func (s *secrets) addUnquoted(name, value string) {
	s.addForms(name, value)

	for _, end := range []string{" #", "#", " ", "\t"} {
		if short, _, ok := strings.Cut(value, end); ok {
			s.addForms(name, short)
		}
	}
}

// addForms adds a value of a file as written and as a loader may understand it.
func (s *secrets) addForms(name, value string) {
	s.add(name, value)

	if strings.ContainsAny(value, `\"'`) {
		s.add(name, escapes.Replace(value))
		s.add(name, quoting.Replace(value))
	}
}

// add adds a value, and the parts of it that are printed on their own: its lines
// and the user and password in an address.
func (s *secrets) add(name, value string) {
	s.addText(name, value)

	for line := range strings.Lines(value) {
		s.addText(name, strings.TrimSpace(line))
	}

	_, address, _ := strings.Cut(value, "://")
	// A password may hold an @, and so may what follows the server's name.
	for end, char := range address {
		if char != '@' {
			continue
		}

		if end > longestAddress && strings.Contains(address[:end], "@") {
			break
		}

		user, password, _ := strings.Cut(address[:end], ":")
		for _, part := range []string{user, password} {
			s.addText(name, part)

			if plain, err := url.PathUnescape(part); err == nil {
				s.addText(name, plain)
			}
		}
	}
}

func (s *secrets) addText(name, value string) {
	want := pattern(value)
	if len(want) < shortestSecret || strings.TrimSpace(string(want)) == "" {
		return
	}

	*s = append(*s, secret{name, want})
}

// pattern returns what to look for to find a value, without the characters that
// are skipped in output.
func pattern(value string) []rune {
	return slices.DeleteFunc([]rune(value), invisible)
}
