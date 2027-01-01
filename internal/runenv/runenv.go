// Package runenv builds the environment of the commands womm runs for a
// project. It holds what the build plan lists and nothing else, so a variable
// that is only in the developer's shell can never decide a check's result
// unnoticed, and a GitHub token never reaches a project's commands.
package runenv

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/config"
)

const (
	ownVariable    = "WOMM"
	ownPrefix      = "WOMM_"
	portPrefix     = "WOMM_PORT_"
	localePrefix   = "LC_"
	commitVariable = "WOMM_COMMIT"

	highestPort = 65535
)

// These rules repeat those of the config package on purpose. This package is
// the last to see a name before a command does, so it relies on nobody else's
// check.
var (
	minimalVariables = []string{"PATH", "HOME", "USER", "SHELL", "TERM", "TMPDIR", "LANG"}
	tokenVariables   = []string{"GH_TOKEN", "GITHUB_TOKEN", "WOMM_GITHUB_TOKEN"}
	// harmfulVariables would point a check at something other than the clean
	// copy, or stop a shell from running it as written.
	harmfulVariables = []string{
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_CONFIG", "GIT_DEFAULT_OBJECT_STORAGE_FORMAT",
		"GIT_DEFAULT_REF_FORMAT", "GIT_DEFAULT_REF_STORAGE_FORMAT", "GIT_DIR", "GIT_GRAFT_FILE",
		"GIT_IMPLICIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_NAMESPACE", "GIT_OBJECT_DIRECTORY", "GIT_OBJECT_STORAGE_FORMAT",
		"GIT_PREFIX", "GIT_REFERENCE_BACKEND", "GIT_REF_STORAGE_FORMAT", "GIT_REPLACE_REF_BASE", "GIT_SHALLOW_FILE",
		"GIT_WORK_TREE",
		"BASHOPTS", "BASH_COMPAT", "BASH_ENV", "CDPATH", "OLDPWD", "SHELLOPTS", "TMOUT", "ZDOTDIR",
	}

	variablePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	portPattern     = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	commitPattern   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// Run holds the facts of one run that its commands are told.
type Run struct {
	// ID comes from NewRunID.
	ID string
	// Root is the absolute path of the clean copy.
	Root string
	// Ports holds the number reserved for each name in the config's ports.
	Ports map[string]int
}

// Environment is what the commands of one run receive. Only New makes a usable
// one. It never changes, so commands that run at the same time can share it.
type Environment struct {
	// always holds the minimal variables and womm's own.
	always map[string]string
	// The rest is kept as the config groups it, because only set and tracked
	// are part of a pass.
	set       map[string]string
	tracked   []inherited
	untracked []inherited
}

// inherited is a variable that the config takes from the shell.
type inherited struct {
	name  string
	value string
	// isSet tells a variable that is not in the shell from an empty one.
	isSet bool
}

// New works out the environment for one run. The shell's environment is a list
// of NAME=value entries, normally os.Environ(). The arguments are not changed
// or kept.
//
// Every error is an *InputError. It means that an argument breaks a rule that
// config.Parse or the run should have guaranteed.
func New(shell []string, env config.Env, ports []string, run Run) (*Environment, error) {
	if err := checkNames(env); err != nil {
		return nil, err
	}

	always, err := ownVariables(ports, run)
	if err != nil {
		return nil, err
	}

	values := parse(shell)
	for name, value := range values {
		if isMinimal(name) {
			always[name] = value
		}
	}

	return &Environment{
		always:    always,
		set:       maps.Clone(env.Set),
		tracked:   lookUp(env.Inherit, values),
		untracked: lookUp(env.InheritUntracked, values),
	}, nil
}

// Variables returns the complete environment for a command as NAME=value
// entries, sorted by name. Each call returns a new list.
func (e *Environment) Variables() []string {
	return list(e.merged())
}

// VariablesWithCommit returns the same as Variables with WOMM_COMMIT added. It
// is only for a check with uses_git, whose pass is tied to the commit. The
// commit is the full hash of the one being tested, and any other text is an
// *InputError.
func (e *Environment) VariablesWithCommit(commit string) ([]string, error) {
	if !commitPattern.MatchString(commit) {
		return nil, refuse("%q is not the full hash of a commit", commit)
	}

	variables := e.merged()
	variables[commitVariable] = commit

	return list(variables), nil
}

// Variable is a variable that the config names. Its value can be a secret.
type Variable struct {
	Name string
	// Value is what the commands get, and is empty if they do not get the variable.
	Value string
	// IsSet tells a variable that the shell does not have from an empty one.
	IsSet bool
}

// Counted returns the variables of env.set and those of env.inherit, each sorted by
// name, with the values that Variables gives to the commands. They are part of what a
// result depends on. Those of env.inherit_untracked are not, and are left out.
func (e *Environment) Counted() (set, inherited []Variable) {
	merged := e.merged()

	counted := func(names []string) []Variable {
		variables := make([]Variable, 0, len(names))

		for _, name := range slices.Sorted(slices.Values(names)) {
			value, isSet := merged[name]
			variables = append(variables, Variable{Name: name, Value: value, IsSet: isSet})
		}

		return variables
	}

	tracked := make([]string, len(e.tracked))
	for i, variable := range e.tracked {
		tracked[i] = variable.name
	}

	return counted(slices.Collect(maps.Keys(e.set))), counted(tracked)
}

// Inherited returns every variable of env.inherit and env.inherit_untracked that the shell
// has. A value can be a secret, so this is only for taking the values out of what womm
// shows to others.
func (e *Environment) Inherited() []Variable {
	var variables []Variable

	for _, variable := range slices.Concat(e.tracked, e.untracked) {
		if variable.isSet {
			variables = append(variables, Variable{Name: variable.name, Value: variable.value, IsSet: true})
		}
	}

	return variables
}

func (e *Environment) merged() map[string]string {
	variables := maps.Clone(e.always)
	maps.Copy(variables, e.set)

	for _, variable := range slices.Concat(e.tracked, e.untracked) {
		if variable.isSet {
			variables[variable.name] = variable.value
		}
	}

	return variables
}

func list(variables map[string]string) []string {
	entries := make([]string, 0, len(variables))
	for _, name := range slices.Sorted(maps.Keys(variables)) {
		entries = append(entries, name+"="+variables[name])
	}

	return entries
}

// parse reads the shell's environment the way sh does: the last of several
// entries for one name counts, and an entry with no "=" is ignored. One with no
// name is harmless, because no command is ever given an empty name.
func parse(shell []string) map[string]string {
	values := make(map[string]string, len(shell))

	for _, entry := range shell {
		if name, value, found := strings.Cut(entry, "="); found {
			values[name] = value
		}
	}

	return values
}

func lookUp(names []string, values map[string]string) []inherited {
	variables := make([]inherited, len(names))
	for i, name := range names {
		value, isSet := values[name]
		variables[i] = inherited{name, value, isSet}
	}

	return variables
}

func checkNames(env config.Env) error {
	seen := map[string]bool{}

	for _, name := range slices.Concat(slices.Sorted(maps.Keys(env.Set)), env.Inherit, env.InheritUntracked) {
		switch {
		case !variablePattern.MatchString(name):
			return refuseInvalid(name)
		case slices.Contains(tokenVariables, name):
			return refuse("env names %s, and womm never passes a GitHub token to commands", name)
		case name == ownVariable || strings.HasPrefix(name, ownPrefix):
			return refuse("env names %s, which only womm may set", name)
		case slices.Contains(harmfulVariables, name):
			return refuse("env names %s, which can make a check test something other than the clean copy, or not run at all", name)
		case isMinimal(name):
			return refuse("env names %s, which womm always passes from the shell", name)
		case seen[name]:
			return refuse("env names %s more than once", name)
		}

		seen[name] = true
	}

	return nil
}

// refuseInvalid leaves out whatever follows a "=", which may be a value.
func refuseInvalid(name string) error {
	if before, _, found := strings.Cut(name, "="); found {
		return refuse(`%q in env, shown only up to its first "=", is not a valid variable name`, before)
	}

	return refuse("%q in env is not a valid variable name", name)
}

// isMinimal takes only valid names that start with LC_, because dash drops the
// others and bash passes them on.
func isMinimal(name string) bool {
	return slices.Contains(minimalVariables, name) ||
		strings.HasPrefix(name, localePrefix) && variablePattern.MatchString(name)
}

func ownVariables(ports []string, run Run) (map[string]string, error) {
	switch {
	case !runIDPattern.MatchString(run.ID):
		return nil, refuse("%q is not a run id", run.ID)
	case !filepath.IsAbs(run.Root):
		return nil, refuse("the clean copy's path %q is not absolute", run.Root)
	}

	variables := map[string]string{
		ownVariable:   "1",
		"WOMM_RUN_ID": run.ID,
		"WOMM_ROOT":   run.Root,
	}
	owners := map[int]string{}

	for _, port := range ports {
		number, found := run.Ports[port]
		owner, taken := owners[number]

		switch {
		case !portPattern.MatchString(port):
			return nil, refuse("%q is not a valid port name", port)
		case !found:
			return nil, refuse("no number was reserved for the port %s", port)
		case number < 1 || number > highestPort:
			return nil, refuse("the port %s has the number %d, which is not between 1 and %d", port, number, highestPort)
		case owner == port:
			return nil, refuse("the port %s is listed more than once", port)
		case taken:
			return nil, refuse("the ports %s and %s have the same number, %d", owner, port, number)
		}

		owners[number] = port
		variables[portPrefix+strings.ToUpper(port)] = strconv.Itoa(number)
	}

	for _, port := range slices.Sorted(maps.Keys(run.Ports)) {
		if !slices.Contains(ports, port) {
			return nil, refuse("a number was reserved for the port %q, which is not in the config", port)
		}
	}

	return variables, nil
}
