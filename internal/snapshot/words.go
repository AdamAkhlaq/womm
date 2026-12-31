package snapshot

import (
	"cmp"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	// Replacing anything shorter would only garble the text.
	shortestSecret = 4
	shortestWord   = 8

	// cutMark is what internal/git puts where it left out the start of a text.
	cutMark = "..."
)

// escapePattern matches the sequences of a terminal as ECMA-48 defines them.
var escapePattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[\x20-\x2f]*[\x40-\x7e]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[\x20-\x2f]*[\x30-\x7e])?`)

// secret is a text that must not be shown, and what is shown for it.
type secret struct {
	text, name string
}

// explain puts an error from git into words that can be printed. They hold no
// control characters, and names in place of what must not be shown. Only git's
// words are changed: what womm adds, such as a path to remove, has to stay. An
// error that is not git's answer keeps its identity, and isNoAnswer knows it.
func explain(err error, hidden []secret) error {
	failure, ok := errors.AsType[*git.CommandError](err)

	switch {
	case err == nil:
		return nil
	case !ok:
		return &shownError{error: err, text: hide(printable(err.Error()), hidden)}
	case failure.Stderr == "":
		return errors.New("git stopped without saying why")
	}

	text := printable(failure.Stderr)

	// The cut can have gone through a secret and left its end, and through a
	// letter, which shows as a replacement character.
	if rest, cut := strings.CutPrefix(text, cutMark); cut {
		text = cutMark + hideEnd(strings.TrimLeft(rest, string(utf8.RuneError)), hidden)
	}

	return errors.New("git printed: " + hide(text, hidden))
}

// shownError is an error from internal/git that is not an answer from git, with
// other words. Git was stopped, for example, or did not start.
type shownError struct {
	error

	text string
}

func (e *shownError) Error() string { return e.text }
func (e *shownError) Unwrap() error { return e.error }

// killed returns the error for a git that a signal ended.
func killed(err error) error {
	return &shownError{error: err, text: printable(err.Error()) + ". Something else on this machine ended git. Try again"}
}

// isNoAnswer reports whether an error that went through explain says something
// else than that git ran and failed. Nothing follows from it about origin or a
// repository, so whatever womm was doing has to end with it.
func isNoAnswer(err error) bool {
	_, ok := errors.AsType[*shownError](err)

	return ok
}

func printable(text string) string {
	return strings.Map(func(char rune) rune {
		switch {
		case char == '\n':
			return char
		case char == '\t', char == '\r':
			return ' '
		case unicode.IsControl(char):
			return -1
		}

		return char
	}, escapePattern.ReplaceAllString(text, ""))
}

// hide puts names in place of secrets. A secret from an address can have other
// characters written with percent signs than the setting has, in either direction.
func hide(text string, hidden []secret) string {
	for _, one := range hidden {
		text = strings.ReplaceAll(text, one.text, one.name)

		want, _ := decoded(one.text)
		if len(want) < shortestSecret {
			continue
		}

		var shown strings.Builder

		plain, places := decoded(text)
		done := 0

		for {
			start := strings.Index(plain[done:], want)
			if start < 0 {
				break
			}

			shown.WriteString(text[places[done]:places[done+start]] + one.name)

			done += start + len(want)
		}

		text = shown.String() + text[places[done]:]
	}

	return text
}

// decoded returns a text without its percent signs, and where in the text each
// byte of that comes from, with the end of the text as the last place.
func decoded(text string) (plain string, places []int) {
	var bytes []byte

	for at := 0; at < len(text); at++ {
		places = append(places, at)
		char := text[at]

		if char == '%' && at+2 < len(text) {
			if code, err := strconv.ParseUint(text[at+1:at+3], 16, 8); err == nil {
				char = byte(code)
				at += 2
			}
		}

		bytes = append(bytes, char)
	}

	return string(bytes), append(places, len(text))
}

// hideEnd hides what is left of a secret at the start of a text. The cut can also
// have gone through a percent sign and its two digits.
func hideEnd(text string, hidden []secret) string {
	for _, one := range hidden {
		want, _ := decoded(one.text)

		for skipped := range min(3, len(text)) {
			plain, places := decoded(text[skipped:])

			for start := 1; start <= len(want)-shortestSecret; start++ {
				if strings.HasPrefix(plain, want[start:]) {
					return one.name + text[skipped+places[len(want)-start]:]
				}
			}
		}
	}

	return text
}

// secretVariables can hold what the settings hold, and git repeats them alike.
// Git gets no other program from the environment: internal/git sets the
// variables that name one to ask for a password.
var secretVariables = []string{
	"GIT_PROXY_COMMAND", "GIT_SSH", "GIT_SSH_COMMAND",
	"ALL_PROXY", "HTTPS_PROXY", "HTTP_PROXY", "all_proxy", "http_proxy", "https_proxy",
}

// secretsIn returns what to hide of the settings, the longest first. A program
// can print part of a setting, so its lines and longer words are hidden too.
func secretsIn(settings []setting) []secret {
	var hidden []secret

	for _, entry := range settings {
		section, rest, _ := strings.Cut(entry.name, ".")
		last := entry.name[strings.LastIndex(entry.name, ".")+1:]

		// Between the two there can be an address with a password.
		shown := "[" + section + "." + last + "]"
		if section == "remote" || section == last {
			shown = "[" + entry.name + "]"
		}

		add := func(text string, shortest int) {
			text = strings.TrimSpace(printable(text))
			if len(text) >= shortest && text != "true" && text != "false" {
				hidden = append(hidden, secret{text: text, name: shown})
			}
		}

		addName := func(name string) {
			if len(name) >= shortestSecret {
				hidden = append(hidden, secret{text: name + "@", name: shown + "@"})
			}
		}

		switch {
		case section == "url" || last == "url":
			for _, address := range []string{rest, entry.value} {
				addUser(address, addName, add)

				if start := strings.IndexAny(address, "?#"); start >= 0 {
					addQuery(strings.TrimSuffix(strings.TrimSuffix(address[start+1:], ".insteadof"), ".pushinsteadof"), add)
				}
			}
		case last == "extraheader":
			addParts(entry.value, add)

			_, value, _ := strings.Cut(entry.value, ":")
			add(value, shortestSecret)
			add(value[strings.LastIndex(value, " ")+1:], shortestSecret)
		case section == "core", last == "helper", last == "uploadpack", slices.Contains(secretVariables[:3], last):
			// The name of a program alone, such as cache or a path, is no secret, and
			// without it the message says little. Anything else can be a command.
			if strings.ContainsFunc(strings.TrimSpace(entry.value), isUnusualInPath) {
				addParts(entry.value, add)
			}
		case section == "credential", last == "serveroption", strings.HasSuffix(strings.ToLower(last), "proxy"):
			addParts(entry.value, add)
		}
	}

	slices.SortStableFunc(hidden, func(a, b secret) int { return cmp.Compare(len(b.text), len(a.text)) })

	return hidden
}

func isUnusualInPath(char rune) bool {
	return !unicode.IsLetter(char) && !unicode.IsDigit(char) && !strings.ContainsRune("/._~+-", char)
}

// addUser adds the user name and password of an address. They are gone from what git
// printed, unless one of them holds a character that ends the user or the host for git
// or for the program that it runs. Such a program can then take any piece for the host,
// or name it alone.
func addUser(address string, addName func(name string), add func(text string, shortest int)) {
	_, rest, _ := strings.Cut(address, "://")
	// The last @, because a password can hold one too.
	user, _, found := strings.CutLast(rest, "@")
	if !found {
		return
	}

	name, password, _ := strings.Cut(user, ":")
	plain, _ := decoded(user)

	if !strings.ContainsFunc(plain, endsUser) && !strings.Contains(name, "@") {
		// Some programs print it decoded. Hiding does not find that by itself if it then
		// still looks like percent signs, or is not valid UTF-8.
		plainName, _ := decoded(name)
		plainPassword, _ := decoded(password)

		// An ordinary name, such as octocat, is often also the owner in the path.
		addName(name)
		addName(printable(plainName))

		if password != "" {
			add(user, shortestSecret)
			add(plain, shortestSecret)
			addPieces(password, add)
			addPieces(plainPassword, add)
		}

		return
	}

	// Git decodes some addresses itself, and an escape sequence can take the start of
	// a piece with it.
	for _, text := range []string{user, plain, printable(plain)} {
		addPieces(text, add)
	}
}

// endsUser reports whether a character has a meaning in an address, so that none of
// them belongs into a user name or password as it is.
func endsUser(char rune) bool {
	return strings.ContainsRune(`/?#[]\`, char) || unicode.IsControl(char)
}

func endsPiece(char rune) bool {
	return char == '@' || char == ':' || endsUser(char)
}

// addPieces adds a user or password, every end of it after an @, and all its pieces.
func addPieces(text string, add func(text string, shortest int)) {
	for _, piece := range strings.FieldsFunc(text, endsPiece) {
		add(piece, shortestSecret)

		// A word may not go on into another piece, not even when it is decoded: it would
		// be replaced before a shorter piece that it overlaps, and leave the end of that.
		if plain, _ := decoded(piece); !strings.ContainsFunc(plain, endsPiece) {
			addParts(piece, add)
		}
	}

	for more := true; more; {
		add(text, shortestSecret)

		for line := range strings.Lines(text) {
			add(line, shortestSecret)
		}

		_, text, more = strings.Cut(text, "@")
	}
}

// addQuery adds the end of an address and each piece of it.
func addQuery(query string, add func(text string, shortest int)) {
	endsValue := func(char rune) bool { return strings.ContainsRune("?#&=;,", char) }
	pieces := append(strings.FieldsFunc(query, endsValue), query)

	// Up to an @ it can also be the end of a password. A piece of the one can then
	// overlap a piece of the other, so what is left of either is added as well.
	if password, _, found := strings.CutLast(query, "@"); found {
		plain, _ := decoded(password)
		pieces = append(pieces, strings.FieldsFunc(plain, func(char rune) bool { return endsValue(char) || endsPiece(char) })...)
	}

	for _, text := range pieces {
		add(text, shortestSecret)
	}
}

func addParts(value string, add func(text string, shortest int)) {
	add(value, shortestSecret)
	// Git takes the mark away before it runs a helper.
	add(strings.TrimPrefix(value, "!"), shortestSecret)

	for line := range strings.Lines(value) {
		add(line, shortestSecret)
	}

	for _, word := range strings.FieldsFunc(value, func(char rune) bool { return unicode.IsSpace(char) || strings.ContainsRune(`"';=`, char) }) {
		add(word, shortestWord)
	}
}
