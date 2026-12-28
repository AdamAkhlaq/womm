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
		if branch, found := strings.CutPrefix(name, "refs/heads/"); found && isBranchName(branch) &&
			!strings.HasPrefix(branch, "refs/") && !strings.EqualFold(branch, noBase) {
			advice = "Did you mean " + strconv.Quote(branch) + "?"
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

	advice := ""
	if near := repoAddress.ReplaceAllString(repo, "$1"); isRepo(near) {
		advice = " Did you mean " + strconv.Quote(near) + "?"
	}

	p.report(node, `%s must be the owner and name of a GitHub repository, such as "octo/app", not %s.%s`, label, quote(repo), advice)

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
			p.isNew(seen, item)
		}

		return name
	})(label, node)
}

// isNew reports a repeated list item. The map holds the line of each earlier
// one.
func (p *parser) isNew(seen map[string]int, item *yaml.Node) bool {
	if line, found := seen[item.Value]; found {
		p.report(item, "%s is already in this list, on line %d. Keep only one of them", quote(item.Value), line)

		return false
	}

	seen[item.Value] = item.Line

	return true
}

// path reads a path that must stay inside the repository.
func (p *parser) path(label string, node *yaml.Node) string {
	text := p.text(label, node)
	if text == "" || !p.isInside(label, node, text, "") {
		return ""
	}

	return text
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

// patternAdvice returns the problem's message, fitted to how the entry is
// written in the file. A long pattern in it is shortened.
func patternAdvice(problem pattern.Problem, item *yaml.Node) string {
	message := problem.Message

	// Only the message about this ending repeats the pattern. It escapes one that
	// cannot be printed, which is then right for double quotes as it stands.
	if start, found := strings.CutSuffix(problem.Pattern, "/**/"); found {
		if escaped := repeated(strconv.Quote(start)); strings.Contains(message, escaped) {
			return strings.ReplaceAll(message, escaped, repeated(quote(start)))
		}

		message = strings.ReplaceAll(message, `"`+start+"/**", `"`+shorten(start)+"/**")
	}

	if item.Style&yaml.DoubleQuotedStyle != 0 && strings.Contains(message, `\`) {
		message += `. In double quotes, YAML reads "\\" as one "\", so write each "\" in this advice twice`
	}

	return message
}

func repeated(quoted string) string {
	return strings.TrimSuffix(quoted, `"`) + "/**"
}

// pattern reads one pattern, without judging its form.
func (p *parser) pattern(label string, node *yaml.Node) string {
	text := p.text(label, node)
	if text == "!" {
		p.report(node, `%s is only a "!", which excludes nothing. Write the pattern to exclude after it, or remove it`, label)
	}

	return text
}

// pathPattern is like path, but takes a "!" at the start as an exclusion.
func (p *parser) pathPattern(label string, node *yaml.Node) string {
	text := p.pattern(label, node)
	target, excludes := strings.CutPrefix(text, "!")

	mark := ""
	if excludes {
		mark = "!"
	}

	switch {
	case target == "" || p.isInside(label, node, target, mark):
		return text
	case includesAny([]string{text}):
		return ""
	default:
		return "!"
	}
}

// isInside reports a path that could lead outside the repository or into its
// .git folder, or that has a needlessly long spelling. The mark is what stands
// before the path in the file.
func (p *parser) isInside(label string, node *yaml.Node, text, mark string) bool {
	clean := path.Clean(text)
	first, _, _ := strings.Cut(clean, "/")

	switch {
	case strings.ContainsFunc(text, unicode.IsControl):
		p.report(node, "%s contains a line break or another control character. Remove it", label)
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
	case clean != strings.TrimSuffix(text, "/") && strings.HasPrefix(clean, "!"):
		p.report(node, `%s has a "." or an extra "/" that is not needed. Remove it`, label)
	case clean != strings.TrimSuffix(text, "/"):
		p.reportSpelling(label, node, mark+clean)
	default:
		return true
	}

	return false
}

func (p *parser) reportSpelling(label string, node *yaml.Node, want string) {
	p.report(node, `%s has a "." or an extra "/" that is not needed. Write it as %s`, label, strconv.Quote(want))
}

func (p *parser) file(label string, node *yaml.Node) string {
	text := p.path(label, node)
	if strings.HasSuffix(text, "/") {
		p.report(node, `%s must be a file, and a "/" at the end means a folder. Name each file in the folder that is needed`, label)
	}

	return text
}

func (p *parser) folder(label string, node *yaml.Node) string {
	text := p.path(label, node)
	if short, found := strings.CutSuffix(text, "/"); found {
		p.reportSpelling(label, node, short)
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
