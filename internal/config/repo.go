package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// notShown stands in a message for a text that visible gives nothing for.
const notShown = "a text that womm does not show, because it can hold a password"

var schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)

// IsRepo reports whether a text can be the owner and name of a repository on
// GitHub, such as "octo/app". The "repo" setting follows the same rule.
func IsRepo(text string) bool {
	return isRepo(text)
}

// ShowAddress quotes what may be the address of a repository for a message,
// without anything that can be a password or a token.
func ShowAddress(address string) string {
	const longest = 200

	text, ok := visible(address)
	if !ok {
		return notShown
	}

	return fmt.Sprintf("%.*q", longest, text)
}

// ShowLine is ShowAddress for one of the lines that git printed. A password with a
// line break in it stands on two of them, so if any of them has a user other than
// git, no line is shown.
func ShowLine(line string, all []string) string {
	if len(all) > 1 && slices.ContainsFunc(all, hasUser) {
		return notShown
	}

	return ShowAddress(line)
}

func hasUser(line string) bool {
	_, rest := cutScheme(line)
	at := strings.LastIndex(rest, "@")

	return at >= 0 && rest[:at] != "git"
}

func cutScheme(address string) (scheme, rest string) {
	if before, after, found := strings.Cut(address, "://"); found {
		return before + "://", after
	}

	return "", address
}

// visible returns an address with "***" for its user, unless that is git. It says
// no when it cannot tell where a secret would stand.
func visible(address string) (text string, ok bool) {
	scheme, rest := cutScheme(address)

	// A query can hold a token, a remote helper can be given a whole command, and of two
	// addresses each can have a password.
	if scheme != "" && !schemePattern.MatchString(strings.TrimSuffix(scheme, "://")) ||
		strings.ContainsAny(address, "?#") || strings.Contains(address, "::") || strings.Count(address, "://") > 1 {
		return "", false
	}

	if hasUser(address) {
		// The last @, because a password can hold one too.
		return scheme + "***" + rest[strings.LastIndex(rest, "@"):], true
	}

	// After a host there can only be a port. Anything else can be the password of
	// an address that lost its end.
	host, _, _ := strings.Cut(rest, "/")
	_, port, _ := strings.Cut(host, ":")

	if scheme != "" && strings.Trim(port, "0123456789") != "" {
		return "", false
	}

	return address, true
}
