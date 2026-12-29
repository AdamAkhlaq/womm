package config

import (
	"cmp"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"
)

const (
	knownVersion = 1

	releaseNumber = `(0|[1-9]\d*)`
	releaseForm   = releaseNumber + `\.` + releaseNumber + `\.` + releaseNumber
)

var (
	releasePattern  = regexp.MustCompile(`^v?` + releaseForm + `$`)
	requiresPattern = regexp.MustCompile(`^>=` + releaseForm + `$`)
	// nearRequiresPattern matches other ways to ask for at least a release.
	nearRequiresPattern = regexp.MustCompile(`^(?:>=|=|\^|~)?\s*v?` + releaseNumber + `(?:\.` + releaseNumber + `)?(?:\.` + releaseNumber + `)?$`)
)

// release holds the three numbers of a version as they are written, so that a
// number of any size can be compared.
type release [3]string

// parseRelease returns false for anything but vX.Y.Z or X.Y.Z, which makes it a
// development build.
func parseRelease(version string) (release, bool) {
	return matchRelease(releasePattern, version)
}

func matchRelease(pattern *regexp.Regexp, text string) (release, bool) {
	parts := pattern.FindStringSubmatch(text)
	if parts == nil {
		return release{}, false
	}

	return release(parts[1:]), true
}

func (r release) String() string {
	return strings.Join(r[:], ".")
}

func (r release) isOlderThan(other release) bool {
	for i := range r {
		// The numbers have no leading zeros, so a longer one is larger.
		if order := cmp.Or(cmp.Compare(len(r[i]), len(other[i])), cmp.Compare(r[i], other[i])); order != 0 {
			return order < 0
		}
	}

	return false
}

func (p *parser) version(label string, node *yaml.Node) int {
	number, ok := p.wholeNumber(label, node)

	switch {
	case !ok || number == knownVersion:
	case number < knownVersion:
		p.report(node, "%s cannot be %d. Write %d, the version of the format that this womm reads", label, number, knownVersion)
	default:
		running := "development build"
		if current, isRelease := parseRelease(p.running); isRelease {
			running = current.String()
		}

		p.unsupported = append(p.unsupported, problemAt(node,
			"this file uses version %d of the womm.yml format, and this womm (%s) reads only version %d. Update womm to a release that reads version %[1]d",
			number, running, knownVersion))
	}

	return number
}

func (p *parser) requires(label string, node *yaml.Node) string {
	text := p.text(label, node)
	if text == "" {
		return ""
	}

	oldest, ok := matchRelease(requiresPattern, text)
	if !ok {
		p.report(node, `%s must be ">=" and a full version, such as ">=0.1.0", not %s. %s`, label, quote(text), suggestRequires(text))

		return ""
	}

	current, isRelease := parseRelease(p.running)
	p.requiresUnchecked = !isRelease

	if isRelease && current.isOlderThan(oldest) {
		p.unsupported = append(p.unsupported, problemAt(node,
			"this file needs womm %s or newer, and this is womm %s. Update womm and try again", shorten(oldest.String()), current))
	}

	return text
}

func suggestRequires(text string) string {
	const otherwise = "Write the oldest womm that may use this file"

	near, ok := matchRelease(nearRequiresPattern, text)
	if !ok {
		return otherwise
	}

	for i := range near {
		near[i] = cmp.Or(near[i], "0")
	}

	return didYouMean(">="+near.String(), requiresPattern.MatchString, otherwise)
}
