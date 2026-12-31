package config

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"

	"github.com/AdamAkhlaq/womm/internal/pattern"
)

// noBase is the value of base for a project with no base branch.
const noBase = "none"

// removeIt is the advice on a needless part of a path with no spelling to offer.
const removeIt = "Remove it"

var (
	portPattern     = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	variablePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	repoPattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*/[A-Za-z0-9._-]+$`)
	repoAddress     = regexp.MustCompile(`^(?:(?:https?://|ssh://git@)?github\.com/|git@github\.com:)?(.+?)(?:\.git)?/?$`)

	// minimalVariables are the ones every command receives, with LC_*.
	minimalVariables = []string{"PATH", "HOME", "USER", "SHELL", "TERM", "TMPDIR", "LANG"}
	tokenVariables   = []string{"GH_TOKEN", "GITHUB_TOKEN", "WOMM_GITHUB_TOKEN"}
)

func (p *parser) parallel(label string, node *yaml.Node) int {
	number, ok := p.wholeNumber(label, node)
	if ok && number < 1 {
		p.report(node, "%s must be at least 1. Write how many checks may run at once, or remove it to use half the machine's cores", label)
	}

	return number
}

func (p *parser) base(label string, node *yaml.Node) string {
	name := p.text(label, node)

	switch {
	case name == "":
	case name != noBase && strings.EqualFold(name, noBase):
		p.report(node, "%s must be a branch name, or none in lowercase, not %s. Did you mean %q?", label, quote(name), noBase)
	case !isBranchName(name):
		p.report(node, "%s must be a branch name or none, and git does not accept %s as a branch name. Write the name of the branch this project merges into, such as main", label, quote(name))
	case strings.HasPrefix(name, "refs/"):
		advice := "Write only the name, such as main"
		if branch, found := strings.CutPrefix(name, "refs/heads/"); found && !strings.EqualFold(branch, noBase) {
			advice = didYouMean(branch, accepts((*parser).base), advice)
		}

		p.report(node, `%s must be only the name of a branch, without "refs/". %s`, label, advice)
	}

	return name
}

// isBranchName follows the rules of git check-ref-format --branch. It also
// refuses "@", which git reads as HEAD.
func isBranchName(name string) bool {
	if name == "@" || name == "HEAD" || strings.HasPrefix(name, "-") || strings.HasSuffix(name, ".") ||
		strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.ContainsAny(name, " ~^:?*[\\\x7f") ||
		strings.ContainsFunc(name, func(char rune) bool { return char < ' ' }) {
		return false
	}

	for part := range strings.SplitSeq(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}

	return true
}

func (p *parser) repo(label string, node *yaml.Node) string {
	repo := p.text(label, node)
	if repo == "" || isRepo(repo) {
		return repo
	}

	advice := didYouMean(repoAddress.ReplaceAllString(repo, "$1"), isRepo, "")
	if advice != "" {
		advice = " " + advice
	}

	shown := notShown
	if text, ok := visible(repo); ok {
		shown = quote(text)
	}

	p.report(node, `%s must be the owner and name of a GitHub repository, such as "octo/app", not %s.%s`, label, shown, advice)

	return repo
}

func isRepo(text string) bool {
	_, name, _ := strings.Cut(text, "/")

	return repoPattern.MatchString(text) && name != "." && name != ".." && !strings.HasSuffix(name, ".git")
}

func (p *parser) ports(label string, node *yaml.Node) []string {
	seen := map[string]int{}

	return listOf(p, func(label string, item *yaml.Node) string {
		name := p.text(label, item)

		switch {
		case name == "":
		case !portPattern.MatchString(name):
			p.report(item, "%s must start with a lowercase letter and use only lowercase letters, digits and underscores, because it becomes part of a variable name such as WOMM_PORT_APP. %s",
				label, suggestValid(respell(name, '_'), portPattern.MatchString))
		default:
			p.isNew(seen, item, name)
		}

		return name
	})(label, node)
}

// isNew reports a list item whose name is repeated. The map holds the line of
// each earlier name. The item may be another spelling of the name.
func (p *parser) isNew(seen map[string]int, item *yaml.Node, name string) bool {
	if line, found := seen[name]; found {
		what := "is"
		if item.Value != name {
			what = "names a file that is"
		}

		p.report(item, "%s %s already in this list, on line %d. Keep only one of them", quote(item.Value), what, line)

		return false
	}

	seen[name] = item.Line

	return true
}

// patterns returns a function that reads a list of patterns. The entries are
// read one by one with read, and then go through pattern.Compile together. For
// an entry that it reports, read returns "!" if the entry can only exclude, and
// "" if not. Every list of patterns in womm.yml must be read this way.
func (p *parser) patterns(read func(string, *yaml.Node) string) func(string, *yaml.Node) []string {
	return func(label string, node *yaml.Node) []string {
		patterns := listOf(p, read)(label, node)
		_, err := pattern.Compile(patterns)

		if malformed, ok := errors.AsType[*pattern.CompileError](err); ok {
			for _, problem := range malformed.Problems {
				if problem.Pattern != "" && problem.Pattern != "!" {
					item := node.Content[problem.Index]
					p.report(item, "%s is not a valid pattern: %s", itemIn(label), patternAdvice(problem, item))
				}
			}
		}

		return patterns
	}
}

// patternAdvice returns the problem's message, fitted to the file.
func patternAdvice(problem pattern.Problem, item *yaml.Node) string {
	message := problem.Message
	every, below := strings.TrimSuffix(problem.Pattern, "/"), problem.Pattern+"*/"

	// Only the message about "**/" at the end repeats the pattern. It does so as
	// the pattern stands, which YAML may not read back, or as strconv.Quote does.
	for _, shown := range []func(string) string{func(text string) string { return `"` + text + `"` }, strconv.Quote} {
		if !strings.Contains(message, shown(below)) {
			continue
		}

		if offer(below, isPattern) == "" {
			return strings.NewReplacer("Write "+shown(every), `Remove the "/" at the end`, shown(below), `put "*/" after it`).Replace(message)
		}

		everyOffered, belowOffered := strconv.Quote(every), strconv.Quote(below)

		return keepQuotes(strings.NewReplacer(shown(every), everyOffered, shown(below), belowOffered).Replace(message), everyOffered, belowOffered)
	}

	return twiceInDoubleQuotes(message, item)
}

// twiceInDoubleQuotes fits advice about a "\" to how the entry is quoted.
func twiceInDoubleQuotes(advice string, item *yaml.Node) string {
	if item.Style&yaml.DoubleQuotedStyle != 0 && strings.Contains(advice, `\`) {
		advice += `. In double quotes, YAML reads "\\" as one "\", so write each "\" in this advice twice`
	}

	return advice
}

func isPattern(text string) bool {
	_, err := pattern.Compile([]string{text})

	return err == nil
}

// pattern reads one pattern, judging only what pattern.Compile leaves to it.
func (p *parser) pattern(label string, node *yaml.Node) string {
	text := p.text(label, node)

	switch {
	case text == "!":
		p.report(node, `%s is only a "!", which excludes nothing. Write the pattern to exclude after it, or remove it`, label)
	case p.hasControl(label, node, text):
		return refused(text)
	}

	return text
}

// refused returns what stands for a pattern that has a problem already.
func refused(text string) string {
	if includesAny([]string{text}) {
		return ""
	}

	return "!"
}

// pathPattern is like pattern, but the pattern must also be a path inside the
// repository. A "!" at the start is an exclusion and not part of the path.
func (p *parser) pathPattern(label string, node *yaml.Node) string {
	text := p.pattern(label, node)

	target, excludes := strings.CutPrefix(text, "!")
	if target == "" {
		return text
	}

	if !p.isInside(label, node, target) {
		return refused(text)
	}

	clean := path.Clean(target)
	if folderEnding(target) != "" {
		clean += "/"
	}

	if clean == target {
		return text
	}

	otherwise := removeIt

	// The name must not become an exclusion, or malformed after another "!".
	if strings.HasPrefix(clean, "!") && !strings.HasPrefix(target, "!") {
		clean = `\` + clean
		otherwise = twiceInDoubleQuotes(`Remove it, and write "\!" for the "!" that the name starts with`, node)
	}

	if excludes {
		clean = "!" + clean
	}

	p.reportSpelling(label, node, clean, accepts((*parser).onlyPathPattern), otherwise)

	return refused(text)
}

func (p *parser) onlyPathPattern(label string, node *yaml.Node) []string {
	return p.patterns(p.pathPattern)(label, &yaml.Node{Kind: yaml.SequenceNode, Tag: typeList, Content: []*yaml.Node{node}})
}

// folderEnding returns the end of a path that can only be a folder, or "".
func folderEnding(text string) string {
	for _, ending := range []string{"/", "/."} {
		if strings.HasSuffix(text, ending) {
			return ending
		}
	}

	return ""
}

func (p *parser) hasControl(label string, node *yaml.Node, text string) bool {
	found := strings.ContainsFunc(text, unicode.IsControl)
	if found {
		p.report(node, "%s contains a line break or another control character. Remove it", label)
	}

	return found
}

// isInside reports a path that could lead outside the repository or into its
// .git folder.
func (p *parser) isInside(label string, node *yaml.Node, text string) bool {
	clean := path.Clean(text)
	first, _, _ := strings.Cut(clean, "/")

	switch {
	case p.hasControl(label, node, text):
	case strings.HasPrefix(text, "/"):
		p.report(node, `%s is an absolute path. Write it relative to the repository root, without a "/" at the start`, label)
	case slices.Contains(strings.Split(text, "/"), ".."):
		p.report(node, `%s contains "..", which could lead outside the repository. Write the path from the repository root, without ".."`, label)
	case first == "~":
		p.report(node, `%s starts with "~", which womm does not expand. Write a path relative to the repository root`, label)
	// macOS does not tell .git from .GIT.
	case strings.EqualFold(first, ".git"):
		p.report(node, "%s is inside the .git folder, which womm manages itself in the clean copy. Remove it", label)
	case clean == ".":
		p.report(node, "%s is the repository root itself. Name something inside it, or remove it", label)
	default:
		return true
	}

	return false
}

// reportSpelling says how to write a path, unless it is an address, because that is no
// path and can hold a password.
func (p *parser) reportSpelling(label string, node *yaml.Node, want string, isValid func(string) bool, otherwise string) {
	advice := otherwise
	if shown := offer(want, isValid); shown != "" && !strings.Contains(node.Value, "://") {
		advice = keepQuotes("Write it as "+shown, shown)
	}

	p.report(node, `%s has a "." or an extra "/" that is not needed. %s`, label, advice)
}

func (p *parser) copyFiles(label string, node *yaml.Node) []string {
	seen := map[string]int{}

	return listOf(p, func(label string, item *yaml.Node) string {
		return p.file(seen, label, item)
	})(label, node)
}

func (p *parser) file(seen map[string]int, label string, node *yaml.Node) string {
	text := p.text(label, node)
	if text == "" || !p.isInside(label, node, text) {
		return text
	}

	ending, clean := folderEnding(text), path.Clean(text)

	switch {
	case ending != "":
		p.report(node, `%s must be a file, and a %q at the end means a folder. Name each file in the folder that is needed`, label, ending)
	case p.isNew(seen, node, clean) && clean != text:
		p.reportSpelling(label, node, clean, accepts(func(p *parser, label string, node *yaml.Node) string {
			return p.file(map[string]int{}, label, node)
		}), removeIt)
	}

	return text
}

func (p *parser) folder(label string, node *yaml.Node) string {
	text := p.text(label, node)
	if text == "" || !p.isInside(label, node, text) {
		return text
	}

	if clean := path.Clean(text); clean != text {
		p.reportSpelling(label, node, clean, accepts((*parser).folder), removeIt)
	}

	return text
}

// files refuses a list that includes nothing. It would mean that the check
// depends on nothing, and its pass would fit every commit.
func (p *parser) files(label string, node *yaml.Node) []string {
	files := p.patterns(p.pattern)(label, node)

	switch {
	case files == nil || includesAny(files):
	case len(files) == 0:
		p.report(node, "%s is empty, so this check's pass would fit every commit. List the files the check depends on, or remove %[1]s to depend on every file", label)
	default:
		p.report(node, `%s only excludes files, so this check's pass would fit every commit. To depend on every other file, put "**" first in the list`, label)
	}

	return files
}

// includesAny reports whether any entry could include files. One that starts
// with "!!" could, because it is malformed and may be meant as a name that
// starts with "!".
func includesAny(patterns []string) bool {
	return slices.ContainsFunc(patterns, func(text string) bool {
		return !strings.HasPrefix(text, "!") || strings.HasPrefix(text, "!!")
	})
}

func (p *parser) env(label string, node *yaml.Node) Env {
	type use struct {
		list string
		line int
	}

	var env Env

	uses := map[string]use{}
	claim := func(list string, name *yaml.Node) {
		if !p.isVariable(name) {
			return
		}

		earlier, found := uses[name.Value]

		switch {
		case !found:
			uses[name.Value] = use{list, name.Line}
		case earlier.list == list:
			p.report(name, "%s is already in this list, on line %d. Keep only one of them", quote(name.Value), earlier.line)
		default:
			p.report(name, `%s is already in %s, on line %d. A variable may be in only one of "set", "inherit" and "inherit_untracked". Keep only one of them`,
				quote(name.Value), earlier.list, earlier.line)
		}
	}

	names := func(list string, node *yaml.Node) []string {
		return listOf(p, func(label string, item *yaml.Node) string {
			name := p.text(label, item)
			if name != "" {
				claim(list, item)
			}

			return name
		})(list, node)
	}

	variables := func(list string, node *yaml.Node) map[string]string {
		values := map[string]string{}

		p.entries(list, node, func(key, value *yaml.Node) {
			claim(list, key)
			values[key.Value] = p.textOrEmpty(quote(key.Value), value)
		})

		return values
	}

	p.group(label, node, []setting{
		{"set", store(&env.Set, variables)},
		{"inherit", store(&env.Inherit, names)},
		{"inherit_untracked", store(&env.InheritUntracked, names)},
	})

	return env
}

func (p *parser) isVariable(node *yaml.Node) bool {
	name := node.Value
	harm, isHarmful := harmfulVariables[name]

	switch {
	case !variablePattern.MatchString(name):
		near, _, _ := strings.Cut(strings.TrimPrefix(name, "$"), "=")
		p.report(node, "%s is not a valid variable name. Use only letters, digits and underscores, and do not start with a digit. %s",
			quote(name), suggestValid(strings.ReplaceAll(near, "-", "_"), isFreeVariable))
	case isFreeVariable(name):
		return true
	case slices.Contains(tokenVariables, name):
		p.report(node, "%s may not be named here, because womm never passes a GitHub token to commands. Remove it", quote(name))
	case isOwnVariable(name):
		p.report(node, `%s may not be named here, because womm keeps WOMM and names that start with "WOMM_" for itself. Remove it, or use another name`, quote(name))
	case isHarmful:
		p.report(node, "%s may not be named here, because %s. %s", quote(name), harm.effect, harm.advice)
	default:
		p.report(node, "%s may not be named here, because womm always passes it from your shell. Remove it. To change it for one command, set it in that command", quote(name))
	}

	return false
}

func isOwnVariable(name string) bool {
	return name == "WOMM" || strings.HasPrefix(name, "WOMM_")
}

// isFreeVariable reports whether a project may name the variable in env.
func isFreeVariable(name string) bool {
	_, isHarmful := harmfulVariables[name]

	return !isHarmful && variablePattern.MatchString(name) && !isOwnVariable(name) && !strings.HasPrefix(name, "LC_") &&
		!slices.Contains(tokenVariables, name) && !slices.Contains(minimalVariables, name)
}
