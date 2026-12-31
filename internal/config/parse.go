package config

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v4"
)

// The YAML types that womm.yml uses.
const (
	typeNull    = "!!null"
	typeText    = "!!str"
	typeBoolean = "!!bool"
	typeInteger = "!!int"
	typeFloat   = "!!float"
	typeList    = "!!seq"
	typeGroup   = "!!map"
	typeMerge   = "!!merge"
)

const (
	// longestQuoted is how much of a value from the file a message shows.
	longestQuoted = 40
	// longestOffered is the longest value that a message says to write.
	longestOffered = 100
)

var (
	wholeNumberPattern  = regexp.MustCompile(`^(0|[1-9]\d*)$`)
	durationPattern     = regexp.MustCompile(`^([1-9]\d*)([smh])$`)
	zeroDurationPattern = regexp.MustCompile(`^0+[smh]?$`)
	digitsPattern       = regexp.MustCompile(`^[1-9]\d*$`)
	durationUnits       = map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour}
)

// Parse reads the content of womm.yml and checks every rule that can be judged
// from the file alone. Every error it returns is a *ParseError.
//
// The running version is that of womm itself. Any form but vX.Y.Z or X.Y.Z is a
// development build, which satisfies any requires: see
// RequiresUnchecked in Config and in ParseError.
func Parse(data []byte, running string) (*Config, error) {
	root, src, problems := readDocument(data)
	if root == nil {
		return nil, newParseError(problems)
	}

	p := parser{source: src, running: running, problems: problems}

	config := p.config(root)
	if len(p.unsupported) > 0 {
		p.problems = p.unsupported
	}

	if len(p.problems) > 0 {
		err := newParseError(p.problems)
		err.RequiresUnchecked = p.requiresUnchecked

		return nil, err
	}

	config.RequiresUnchecked = p.requiresUnchecked

	return config, nil
}

// parser collects problems. Its methods return a zero value for anything they
// cannot read, which is safe because Parse returns no config once there is a
// problem.
type parser struct {
	source   source
	running  string
	problems []Problem
	// unsupported holds the problems that only a newer womm solves. Parse
	// returns them alone, since such a womm may accept the rest of the file.
	unsupported []Problem

	requiresUnchecked bool
}

type setting struct {
	name string
	read func(label string, node *yaml.Node)
}

func (p *parser) config(root *yaml.Node) *Config {
	config := &Config{
		MaxAge:  defaultMaxAge,
		Comment: Comment{Enabled: true, Excerpts: ExcerptsAuto},
	}

	if root.ShortTag() == typeNull {
		if p.isPlainYAML(root) {
			p.report(root, emptyMessage)
		}

		return config
	}

	commands := listOf(p, p.command)

	seen := p.group("womm.yml", root, []setting{
		{"version", store(&config.Version, p.version)},
		{"requires", store(&config.Requires, p.requires)},
		{"base", store(&config.Base, p.base)},
		{"parallel", storeRef(&config.Parallel, p.parallel)},
		{"max_age", store(&config.MaxAge, p.maxAge)},
		{"repo", store(&config.Repo, p.repo)},
		{"copy", store(&config.Copy, p.copyFiles)},
		{"env", store(&config.Env, p.env)},
		{"versions", store(&config.Versions, commands)},
		{"ports", store(&config.Ports, p.ports)},
		{"setup", storeRef(&config.Setup, p.setup)},
		{"before", store(&config.Before, commands)},
		{"after", store(&config.After, commands)},
		{"comment", store(&config.Comment, p.comment)},
		{"checks", store(&config.Checks, p.checks)},
	}, "checks")

	if _, found := seen["version"]; seen != nil && !found {
		p.report(root, `womm.yml must have a "version" setting. Add "version: %d"`, knownVersion)
	}

	return config
}

func (p *parser) setup(label string, node *yaml.Node) Setup {
	setup := Setup{Timeout: defaultTimeout}
	patterns := p.patterns(p.pathPattern)

	var files, cache *yaml.Node

	p.group(label, node, []setting{
		{"run", store(&setup.Run, p.command)},
		{"files", noting(&files, store(&setup.Files, patterns))},
		{"cache", noting(&cache, store(&setup.Cache, patterns))},
		{"timeout", store(&setup.Timeout, p.timeout)},
	}, "run")

	switch {
	case len(setup.Cache) == 0 && len(setup.Files) > 0 && !includesAny(setup.Files):
		p.report(files, `"files" only excludes files, so womm could not tell when a check has to run again. List everything that setup reads, such as the lockfile. To depend on every other file, put "**" first in the list`)
	case len(setup.Cache) == 0:
	case !includesAny(setup.Cache):
		p.report(cache, `"cache" only excludes files, so womm would save an empty cache and later skip the install. List the folders that the install creates, such as node_modules`)
	case files == nil:
		p.report(cache, `"cache" is set and "files" is not, so womm could not tell when the cache is out of date. Add "files" to %s, listing everything the install reads, such as the lockfile`, label)
	case setup.Files != nil && !includesAny(setup.Files):
		p.report(files, `"files" includes no files, so womm could not tell when the cache is out of date. List everything the install reads, such as the lockfile`)
	}

	return setup
}

func (p *parser) comment(label string, node *yaml.Node) Comment {
	comment := Comment{Enabled: true, Excerpts: ExcerptsAuto}

	p.group(label, node, []setting{
		{"enabled", store(&comment.Enabled, p.boolean)},
		{"excerpts", store(&comment.Excerpts, p.excerpts)},
	})

	return comment
}

func store[T any](target *T, read func(string, *yaml.Node) T) func(string, *yaml.Node) {
	return func(label string, node *yaml.Node) {
		*target = read(label, node)
	}
}

func storeRef[T any](target **T, read func(string, *yaml.Node) T) func(string, *yaml.Node) {
	return func(label string, node *yaml.Node) {
		value := read(label, node)
		*target = &value
	}
}

// noting also keeps the node, for a problem that is found later.
func noting(target **yaml.Node, read func(string, *yaml.Node)) func(string, *yaml.Node) {
	return func(label string, node *yaml.Node) {
		*target = node
		read(label, node)
	}
}

func listOf[T any](p *parser, read func(string, *yaml.Node) T) func(string, *yaml.Node) []T {
	return func(label string, node *yaml.Node) []T {
		if !p.accept(label, node, `a list, in square brackets or with each item on its own line after "- "`, typeList) {
			return nil
		}

		items := make([]T, len(node.Content))
		for i, item := range node.Content {
			items[i] = read(itemIn(label), item)
		}

		return items
	}
}

func itemIn(label string) string {
	return "an item in " + label
}

func (p *parser) report(node *yaml.Node, format string, args ...any) {
	p.problems = append(p.problems, problemAt(node, format, args...))
}

// group reads a mapping whose keys must all be among settings. It returns the
// same as entries.
func (p *parser) group(label string, node *yaml.Node, settings []setting, required ...string) map[string]int {
	seen := p.entries(label, node, func(key, value *yaml.Node) {
		i := slices.IndexFunc(settings, func(s setting) bool { return s.name == key.Value })
		if i < 0 {
			p.report(key, "unknown setting %s in %s. %s", quote(key.Value), label, suggest(key.Value, settings))

			return
		}

		settings[i].read(quote(key.Value), value)
	})
	if seen == nil {
		return nil
	}

	for _, name := range required {
		if _, found := seen[name]; !found {
			p.report(node, "%s must have a %q setting. Add it", label, name)
		}
	}

	return seen
}

// entries calls visit for each well-formed, first use of a key and returns the
// line each key was first seen on, or nil if the node is not a mapping.
func (p *parser) entries(label string, node *yaml.Node, visit func(key, value *yaml.Node)) map[string]int {
	if !p.accept(label, node, `a group of settings, each written as "name: value"`, typeGroup) {
		return nil
	}

	seen := map[string]int{}

	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if !p.isKey(key) {
			continue
		}

		if line, found := seen[key.Value]; found {
			p.report(key, "%s is already set on line %d. Keep only one of them", quote(key.Value), line)

			continue
		}

		seen[key.Value] = key.Line
		visit(key, value)
	}

	return seen
}

func (p *parser) isKey(key *yaml.Node) bool {
	switch {
	case !p.isPlainYAML(key) || !p.isOneLine(key, ""):
		return false
	case key.Kind != yaml.ScalarNode || strings.TrimSpace(key.Value) == "":
		p.report(key, `expected the name of a setting here. Write it as "name: value"`)

		return false
	case key.ShortTag() == typeMerge:
		p.report(key, `womm does not accept the YAML merge key "<<". Write the settings out in full`)

		return false
	default:
		return true
	}
}

// isPlainYAML reports a tag, anchor or alias. Every node that is read passes
// through here and then isOneLine. A node that is not read already has a
// problem reported on it or on a node that contains it.
func (p *parser) isPlainYAML(node *yaml.Node) bool {
	switch {
	case node.Kind == yaml.AliasNode:
		p.report(node, aliasMessage)
	case node.Anchor != "":
		p.report(node, anchorMessage)
	// A lone "!" is the one tag the library does not mark with TaggedStyle.
	case node.Style&yaml.TaggedStyle != 0 || node.Tag == "!":
		p.report(node, tagMessage)
	default:
		return true
	}

	return false
}

// isOneLine reports unquoted text that YAML would join from several lines. The
// advice is added to the message.
func (p *parser) isOneLine(node *yaml.Node, advice string) bool {
	// Unquoted text on one line is always exactly what the file holds there.
	if node.Kind != yaml.ScalarNode || node.Style != 0 || p.source.holds(node.Line, node.Column, node.Value) {
		return true
	}

	p.report(node, "this unquoted text continues on the next line, and YAML would join the lines with spaces. Put it all on one line%s", advice)

	return false
}

// accept reports whether the node has one of the given YAML types. If not, it
// adds a problem saying what was wanted.
func (p *parser) accept(label string, node *yaml.Node, want string, types ...string) bool {
	switch {
	case !p.isPlainYAML(node) || !p.isOneLine(node, ""):
		return false
	case slices.Contains(types, node.ShortTag()):
		return true
	case node.ShortTag() == typeNull:
		p.report(node, "%s has no value. Give it a value, or remove it", label)
	default:
		p.report(node, "%s must be %s, not %s", label, want, describe(node))
	}

	return false
}

func (p *parser) text(label string, node *yaml.Node) string {
	if !p.isText(label, node) {
		return ""
	}

	if strings.TrimSpace(node.Value) == "" {
		p.report(node, "%s is blank. Give it a value, or remove it", label)

		return ""
	}

	return node.Value
}

// command refuses text that the shell would skip, since doing nothing succeeds.
func (p *parser) command(label string, node *yaml.Node) string {
	command := p.text(label, node)
	if command == "" {
		return ""
	}

	for line := range strings.SplitSeq(command, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return command
		}
	}

	p.report(node, `%s holds only comments, so it would succeed without running anything. Write a command that does not start with "#"`, label)

	return command
}

func (p *parser) textOrEmpty(label string, node *yaml.Node) string {
	if !p.isText(label, node) {
		return ""
	}

	return node.Value
}

func (p *parser) isText(label string, node *yaml.Node) bool {
	switch {
	case !p.isPlainYAML(node) || !p.isOneLine(node, `. To keep the line breaks, write "|" here and the text on the lines below`):
		return false
	case node.ShortTag() == typeGroup:
		p.report(node, "%s must be text, not a group of settings. If it is text with a colon in it, put all of it in quotes", label)

		return false
	case node.Kind == yaml.ScalarNode && node.ShortTag() != typeText && node.ShortTag() != typeNull:
		p.report(node, "%s must be text, and YAML does not read %s as text. Put it in quotes", label, describe(node))

		return false
	case strings.ContainsRune(node.Value, 0):
		p.report(node, `%s contains the character U+0000, which cannot be passed to a command. Remove the "\0" or other escape that stands for it`, label)

		return false
	default:
		return p.accept(label, node, "text", typeText)
	}
}

func (p *parser) boolean(label string, node *yaml.Node) bool {
	const want = "true or false, in lowercase and without quotes"

	if !p.accept(label, node, want, typeBoolean) {
		return false
	}

	if node.Value != "true" && node.Value != "false" {
		p.report(node, "%s must be %s, not %s", label, want, node.Value)
	}

	return node.Value == "true"
}

func (p *parser) wholeNumber(label string, node *yaml.Node) (int, bool) {
	const want = "a whole number such as 1, in plain digits and without quotes"

	if !p.accept(label, node, want, typeInteger) {
		return 0, false
	}

	if !wholeNumberPattern.MatchString(node.Value) {
		p.report(node, "%s must be %s, not %s", label, want, describe(node))

		return 0, false
	}

	number, err := strconv.Atoi(node.Value)
	if err != nil {
		p.report(node, "%s is too large. Use a smaller number", label)

		return 0, false
	}

	return number, true
}

func (p *parser) excerpts(label string, node *yaml.Node) Excerpts {
	const want = "auto, always or never"

	if !p.accept(label, node, want, typeText) {
		return ""
	}

	switch value := Excerpts(node.Value); value {
	case ExcerptsAuto, ExcerptsAlways, ExcerptsNever:
		return value
	default:
		p.report(node, "%s must be %s, not %s", label, want, describe(node))

		return ""
	}
}

func (p *parser) maxAge(label string, node *yaml.Node) time.Duration {
	return p.duration(label, node, true)
}

func (p *parser) timeout(label string, node *yaml.Node) time.Duration {
	return p.duration(label, node, false)
}

func (p *parser) duration(label string, node *yaml.Node, zeroAllowed bool) time.Duration {
	const want = "a whole number and one unit (s, m or h), such as 90s, 20m or 24h"

	// YAML reads a very large whole number as a float.
	if !p.accept(label, node, want, typeText, typeInteger, typeFloat) {
		return 0
	}

	switch {
	case zeroAllowed && node.Value == "0":
		return 0
	case zeroAllowed && zeroDurationPattern.MatchString(node.Value):
		p.report(node, "%s cannot be %s. To never reuse a pass, write 0 on its own", label, shorten(node.Value))

		return 0
	case zeroDurationPattern.MatchString(node.Value):
		p.report(node, "%s cannot be %s. Write a time longer than zero, such as 90s, 20m or 24h", label, shorten(node.Value))

		return 0
	case digitsPattern.MatchString(node.Value) && !fitsEveryUnit(node.Value):
		p.report(node, "%s has no unit, and %s is too large a number for hours. Write %s", label, shorten(node.Value), want)

		return 0
	case digitsPattern.MatchString(node.Value):
		p.report(node, "%s has no unit. Write %[2]ss for seconds, %[2]sm for minutes or %[2]sh for hours", label, node.Value)

		return 0
	}

	parts := durationPattern.FindStringSubmatch(node.Value)
	if parts == nil {
		p.report(node, "%s must be %s, not %s", label, want, describe(node))

		return 0
	}

	unit := durationUnits[parts[2]]

	count, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || count > math.MaxInt64/int64(unit) {
		p.report(node, "%s is too long. Write a shorter time", label)

		return 0
	}

	return time.Duration(count) * unit
}

func fitsEveryUnit(number string) bool {
	count, err := strconv.ParseInt(number, 10, 64)

	return err == nil && count <= math.MaxInt64/int64(time.Hour)
}

func describe(node *yaml.Node) string {
	switch node.ShortTag() {
	case typeList:
		return "a list"
	case typeGroup:
		return "a group of settings"
	case typeText:
		if shown := quote(node.Value); shown != notShown {
			return "the text " + shown
		}

		return notShown
	default:
		return shorten(node.Value)
	}
}

// quote describes text from the file. It may be shortened, so it is never
// something to write: see offer. An address in the wrong place can hold a password.
func quote(text string) string {
	if strings.Contains(text, "://") {
		var ok bool
		if text, ok = visible(text); !ok {
			return notShown
		}
	}

	return strconv.Quote(shorten(text))
}

// shorten never cuts between a "\" and the character it belongs to, or before a
// combining mark, where the last character shown would look like another one.
func shorten(text string) string {
	chars := []rune(text)
	if len(chars) <= longestQuoted {
		return text
	}

	end := longestQuoted
	for end > 0 && unicode.IsMark(chars[end]) {
		end--
	}

	shown := string(chars[:end])
	if escapes := len(shown) - len(strings.TrimRight(shown, `\`)); escapes%2 == 1 {
		shown = strings.TrimSuffix(shown, `\`)
	}

	return shown + "..."
}
