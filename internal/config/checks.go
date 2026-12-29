package config

import (
	"regexp"
	"slices"
	"strconv"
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

	graph := needGraph{parser: p, entries: entries, byName: p.checksByName(entries), nodes: make([]graphNode, len(entries))}
	graph.misnamed = misnamedChecks(checks)
	graph.anyUnnamed = slices.ContainsFunc(checks, func(check Check) bool { return check.Name == "" })

	for i := range entries {
		graph.judgeNeeds(i)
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
		{"dir", store(&entry.Dir, p.folder)},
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

func misnamedChecks(checks []Check) map[string]bool {
	suggested := map[string]bool{}

	for i := range checks {
		if name := checks[i].Name; !isCheckName(name) {
			suggested[respell(name, '-')] = true
		}
	}

	return suggested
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
	// anyUnnamed is true when the name of some check could not be read. A name
	// in needs that matches no check may then be that one.
	anyUnnamed bool
	// misnamed holds the names suggested for checks whose own name is invalid.
	misnamed map[string]bool
	nodes    []graphNode
	unknown  int
	// path holds the checks being visited, each needed by the one before it.
	path []int
}

type graphNode struct {
	needs []need
	state visitState
	// depth is the check's place in the path while it is being visited.
	depth int
}

// need is an entry in needs that names another check, without repeats.
type need struct {
	check int
	node  *yaml.Node
}

func (g *needGraph) judgeNeeds(i int) {
	entry := &g.entries[i]
	seen := map[string]int{}

	for j, name := range entry.Needs {
		node := entry.needsNode.Content[j]
		if name == "" || !g.isNew(seen, node, name) {
			continue
		}

		if name == entry.Name {
			g.report(node, "a check cannot need itself. Remove %s from this list", quote(name))

			continue
		}

		needed, found := g.byName[name]
		if !found {
			g.reportUnknown(node, entry)

			continue
		}

		g.nodes[i].needs = append(g.nodes[i].needs, need{needed, node})

		if g.entries[needed].Advisory && !entry.Advisory {
			g.report(node, "%s is advisory and this check is not, so this check cannot need it. Remove it from this list, or give both checks the same \"advisory\" setting", quote(name))
		}
	}
}

func (g *needGraph) reportUnknown(node *yaml.Node, entry *checkEntry) {
	// Correcting the name of the misnamed check solves this too.
	if g.anyUnnamed || g.misnamed[node.Value] {
		return
	}

	g.unknown++

	advice := "Add that check, or remove the name from this list"

	// The search is slow in a large file. These problems are found in file
	// order, so any after the first maxProblems are never shown.
	if g.unknown <= maxProblems {
		if near := closest(node.Value, g.namesFor(entry)); near != "" {
			advice = "Did you mean " + strconv.Quote(near) + "?"
		}
	}

	g.report(node, "there is no check named %s. %s", quote(node.Value), advice)
}

// namesFor returns the names of the checks that the given one may need.
func (g *needGraph) namesFor(entry *checkEntry) []string {
	names := make([]string, 0, len(g.entries))

	for i := range g.entries {
		other := &g.entries[i]
		if other.Name != entry.Name && isCheckName(other.Name) && (entry.Advisory || !other.Advisory) {
			names = append(names, other.Name)
		}
	}

	return names
}

// findCycles reports each entry in needs that leads back to a check on the way
// to it.
func (g *needGraph) findCycles(i int) {
	current := &g.nodes[i]
	if current.state != notVisited {
		return
	}

	current.state, current.depth = visiting, len(g.path)
	g.path = append(g.path, i)

	for _, need := range current.needs {
		if g.nodes[need.check].state == visiting {
			g.report(need.node, "these checks wait for each other, so none could start: %s. Remove one of these needs", g.describeCycle(need.check))
		}

		g.findCycles(need.check)
	}

	g.path = g.path[:len(g.path)-1]
	current.state = visited
}

// describeCycle names the checks from start to the end of the path, and start
// again. It shortens a long cycle first, because a large file can hold many.
func (g *needGraph) describeCycle(start int) string {
	cycle := g.path[g.nodes[start].depth:]
	names := make([]string, 0, longestCycle+1)

	if half := longestCycle / 2; len(cycle) >= longestCycle {
		names = append(g.appendNames(names, cycle[:half]), "...")
		cycle = cycle[len(cycle)-half+1:]
	}

	names = append(g.appendNames(names, cycle), quote(g.entries[start].Name))

	return strings.Join(names, " needs ")
}

func (g *needGraph) appendNames(names []string, checks []int) []string {
	for _, check := range checks {
		names = append(names, quote(g.entries[check].Name))
	}

	return names
}
