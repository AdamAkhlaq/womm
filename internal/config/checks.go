package config

import (
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

const (
	longestCheckName = 64
	// longestCycle is how many names an error about a cycle shows.
	longestCycle = 8
)

var (
	checkNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	reservedNames    = []string{"setup", "before", "after"}
)

// checkEntry is a check with the nodes that later problems point at. needsNode
// has one child for each entry in Needs.
type checkEntry struct {
	Check

	nameNode  *yaml.Node
	needsNode *yaml.Node
}

func (p *parser) checks(label string, node *yaml.Node) []Check {
	entries := listOf(p, p.check)(label, node)
	if entries == nil {
		return nil
	}

	checks := make([]Check, len(entries))
	for i := range entries {
		checks[i] = entries[i].Check
	}

	switch {
	case len(checks) == 0:
		p.report(node, "%s is empty, so there is nothing to run. Add at least one check", label)
	case !slices.ContainsFunc(checks, func(check Check) bool { return !check.Advisory }):
		p.report(node, `every check is advisory, so nothing could stop a tick. Remove "advisory: true" from at least one check`)
	}

	graph := needGraph{parser: p, entries: entries, byName: p.checksByName(entries), states: make([]visitState, len(entries))}
	for i := range entries {
		graph.judgeNeeds(&entries[i])
	}

	for i := range entries {
		graph.findCycles(i)
	}

	return checks
}

func (p *parser) check(_ string, node *yaml.Node) checkEntry {
	entry := checkEntry{Timeout: defaultTimeout}

	p.group("a check", node, []setting{
		{"name", noting(&entry.nameNode, store(&entry.Name, p.checkName))},
		{"run", store(&entry.Run, p.command)},
		{"files", store(&entry.Files, p.files)},
		{"needs", noting(&entry.needsNode, store(&entry.Needs, listOf(p, p.text)))},
		{"timeout", store(&entry.Timeout, p.timeout)},
		{"advisory", store(&entry.Advisory, p.boolean)},
		{"dir", store(&entry.Dir, p.path)},
		{"max_age", storeRef(&entry.MaxAge, p.maxAge)},
		{"uses_git", store(&entry.UsesGit, p.boolean)},
	}, "name", "run")

	return entry
}

// checkName returns a name even if it breaks a rule, so that a check that needs
// it does not get a second error.
func (p *parser) checkName(label string, node *yaml.Node) string {
	name := p.text(label, node)

	switch {
	case name == "":
	case slices.Contains(reservedNames, name):
		p.report(node, "%s cannot be %s, because womm uses that name for its own step. Choose another name", label, quote(name))
	case !checkNamePattern.MatchString(name):
		p.report(node, "%s must use only lowercase letters, digits and dashes, and start and end with a letter or digit, not %s. %s",
			label, quote(name), suggestValid(respell(name, '-'), isCheckName))
	case len(name) > longestCheckName:
		p.report(node, "%s is longer than %d characters. Choose a shorter name", label, longestCheckName)
	}

	return name
}

func isCheckName(name string) bool {
	return checkNamePattern.MatchString(name) && len(name) <= longestCheckName && !slices.Contains(reservedNames, name)
}

// checksByName returns the index of each named check and reports repeated
// names.
func (p *parser) checksByName(entries []checkEntry) map[string]int {
	byName := make(map[string]int, len(entries))

	for i := range entries {
		entry := &entries[i]
		if entry.Name == "" {
			continue
		}

		if first, found := byName[entry.Name]; found {
			p.report(entry.nameNode, "a check on line %d is already named %s. Give each check its own name", entries[first].nameNode.Line, quote(entry.Name))

			continue
		}

		byName[entry.Name] = i
	}

	return byName
}

type visitState int

const (
	notVisited visitState = iota
	visiting
	visited
)

type needGraph struct {
	*parser

	entries []checkEntry
	byName  map[string]int
	states  []visitState
	// path holds the checks being visited, each needed by the one before it.
	path []int
}

func (g *needGraph) judgeNeeds(entry *checkEntry) {
	seen := map[string]int{}

	for i, name := range entry.Needs {
		node := entry.needsNode.Content[i]
		if name == "" || !g.isNew(seen, node) {
			continue
		}

		needed, found := g.byName[name]

		switch {
		case name == entry.Name:
			g.report(node, "a check cannot need itself. Remove %s from this list", quote(name))
		case !found:
			g.report(node, "there is no check named %s. %s", quote(name), g.suggestNeed(name, entry.Name))
		case g.entries[needed].Advisory && !entry.Advisory:
			g.report(node, "%s is advisory and this check is not, so this check cannot need it. Remove it from this list, or give both checks the same \"advisory\" setting", quote(name))
		}
	}
}

func (g *needGraph) suggestNeed(name, own string) string {
	names := make([]string, 0, len(g.entries))

	for i := range g.entries {
		if other := g.entries[i].Name; other != "" && other != own {
			names = append(names, other)
		}
	}

	if near := closest(name, names); near != "" {
		return "Did you mean " + quote(near) + "?"
	}

	return "Add that check, or remove the name from this list"
}

// findCycles reports each entry in needs that leads back to a check on the way
// to it.
func (g *needGraph) findCycles(i int) {
	if g.states[i] != notVisited {
		return
	}

	entry := &g.entries[i]
	g.states[i] = visiting
	g.path = append(g.path, i)

	for j, name := range entry.Needs {
		needed, found := g.byName[name]
		if !found || name == entry.Name {
			continue
		}

		if g.states[needed] == visiting {
			g.report(entry.needsNode.Content[j], "these checks wait for each other, so none could start: %s. Remove one of these needs", g.describeCycle(needed))
		}

		g.findCycles(needed)
	}

	g.path = g.path[:len(g.path)-1]
	g.states[i] = visited
}

func (g *needGraph) describeCycle(start int) string {
	cycle := append(slices.Clone(g.path[slices.Index(g.path, start):]), start)

	names := make([]string, len(cycle))
	for i, check := range cycle {
		names[i] = quote(g.entries[check].Name)
	}

	if half := longestCycle / 2; len(names) > longestCycle {
		names = slices.Concat(names[:half], []string{"..."}, names[len(names)-half:])
	}

	return strings.Join(names, " needs ")
}
