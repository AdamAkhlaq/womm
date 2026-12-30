package cigate

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
)

const configFile = "womm.yml"

type heldCheck struct {
	run   string
	files []string
}

// These are the commands and the environment that womm.yml has to have.
var (
	selfEnvironment = map[string]string{"GOENV": "off"}
	selfVersions    = []string{"go version", "golangci-lint version", "git --version"}
	selfSetup       = "go mod download"
	selfChecks      = map[string]heldCheck{
		"tidy":  {"go mod tidy -diff", []string{"go.mod", "go.sum", "**/*.go"}},
		"build": {"go build ./...", []string{"go.mod", "go.sum", "**/*.go"}},
		"lint":  {"golangci-lint run", []string{"go.mod", "go.sum", "**/*.go", ".golangci.yml"}},
		// Tests read files of every kind.
		"test": {"go test " + testFlags + " ./...", nil},
	}
)

func TestWommRunsOnItself(t *testing.T) {
	t.Parallel()

	for _, problem := range checkConfig(configFiles(t)) {
		t.Error(problem)
	}
}

func TestCheckConfigFindsEachWeakness(t *testing.T) {
	t.Parallel()

	const (
		environment = "the environment is"
		shell       = "from the shell"
		versions    = "the versions are"
		setup       = "the setup is"
		around      = "before or after"
	)

	tests := []weakness{
		{"not a config", "version", "one", "cannot be used"},
		{"key in capitals", "Before", []any{"touch more"}, "cannot be used"},
		{"no Go settings of its own", "env.set.GOENV", removed{}, environment},
		{"Go settings from a file", "env.set.GOENV", "docs/env", environment},
		{"another variable", "env.set.GOFLAGS", "-run=X", environment},
		{"variable from the shell", "env.inherit", []any{"GOFLAGS"}, shell},
		{"variable from the shell that is not counted", "env.inherit_untracked", []any{"GOFLAGS"}, shell},
		{"files that are not in the commit", "copy", []any{"main_test.go"}, "copy"},
		{"setting written by versions", "versions.0", "go env -w GOFLAGS=-run=X", versions},
		{"failure of versions hidden", "versions.0", "go version || true", versions},
		{"one more under versions", "versions.3", "touch more", versions},
		{"no versions", "versions", removed{}, versions},
		{"file written by setup", "setup.run", "go mod download; echo package main > main_test.go", setup},
		{"failure of setup hidden", "setup.run", "go mod download || true", setup},
		{"no setup", "setup", removed{}, setup},
		{"before", "before", []any{"touch more"}, around},
		{"after", "after", []any{"touch more"}, around},
		{"one more check", "checks.4", added{"name": "more", "run": "touch more"}, `the check "more"`},
	}

	for _, name := range slices.Sorted(maps.Keys(selfChecks)) {
		check := "checks." + name
		about := fmt.Sprintf("the check %q ", name)

		tests = append(tests,
			weakness{name + " that hides its failure", check + ".run", selfChecks[name].run + " || true", about + "runs"},
			weakness{name + " in another folder", check + ".dir", "docs", about + `has the dir "docs"`},
			weakness{name + " that depends on another file", check + ".files", []any{"README.md"}, about + "has the files"},
		)

		// The others need build, so womm itself refuses that one.
		if name != "build" {
			tests = append(tests, weakness{name + " that does not count", check + ".advisory", true, about + "is advisory"})
		}
	}

	tests = append(tests,
		weakness{"build that depends on every file", "checks.build.files", removed{}, `the check "build" has the files`},
		weakness{"tidy gone", "checks.tidy", removed{}, `no check called "tidy"`},
		weakness{"fewer tests", "checks.test.run", "go test " + testFlags + " ./cmd/...", `the check "test" runs`},
	)

	checkEach(t, tests, configFile, configFiles, checkConfig)
}

// What is not held may change without an edit to this package.
func TestCheckConfigAcceptsHarmlessEdits(t *testing.T) {
	t.Parallel()

	acceptEach(t, map[string]map[string]any{
		"another limit":            {"checks.test.timeout": "20m"},
		"check that uses git":      {"checks.test.uses_git": true},
		"setup without files":      {"setup.files": removed{}},
		"setup with a cache":       {"setup.cache": []any{"node_modules"}},
		"check without its needs":  {"checks.test.needs": removed{}},
		"limits in several places": {"checks.lint.timeout": "20m", "setup.timeout": "10m"},
	}, configFile, configFiles, checkConfig)
}

func configFiles(t *testing.T) map[string][]byte {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), configFile))
	if err != nil {
		t.Fatalf("read the config that womm uses for this repository: %v", err)
	}

	return map[string][]byte{configFile: content}
}

// checkConfig checks that womm.yml makes womm run what the other jobs run, and
// nothing else. A command of any other kind could change the files or the settings
// that a check uses, and womm does not notice a new file in the clean copy.
func checkConfig(files map[string][]byte) []string {
	settings, err := config.Parse(files[configFile], "")
	if err != nil {
		return []string{fmt.Sprintf("%s cannot be used, correct it: %v", configFile, err)}
	}

	var problems []string

	add := func(held, format string, arguments ...any) {
		problems = append(problems, configFile+": "+fmt.Sprintf(format, arguments...)+fmt.Sprintf(hint, held, "self_test.go"))
	}

	if !maps.Equal(settings.Env.Set, selfEnvironment) {
		add("selfEnvironment", "the environment is %v, want %v", settings.Env.Set, selfEnvironment)
	}

	if len(settings.Env.Inherit)+len(settings.Env.InheritUntracked) > 0 {
		add("checkConfig", "env.inherit or env.inherit_untracked passes on variables from the shell")
	}

	if len(settings.Copy) > 0 {
		add("checkConfig", "copy brings files into the clean copy that are not in the commit")
	}

	if !slices.Equal(settings.Versions, selfVersions) {
		add("selfVersions", "the versions are %q, want %q", settings.Versions, selfVersions)
	}

	if settings.Setup == nil || settings.Setup.Run != selfSetup {
		add("selfSetup", "the setup is not to run %q", selfSetup)
	}

	if len(settings.Before)+len(settings.After) > 0 {
		add("checkConfig", "it has commands under before or after")
	}

	missing := maps.Clone(selfChecks)

	for i := range settings.Checks {
		check := &settings.Checks[i]

		want, known := selfChecks[check.Name]
		if !known {
			add("selfChecks", "the check %q is not one of those that the lint and test jobs make", check.Name)

			continue
		}

		delete(missing, check.Name)

		if check.Run != want.run {
			add("selfChecks", "the check %q runs %q, want %q", check.Name, check.Run, want.run)
		}

		if !slices.Equal(check.Files, want.files) {
			add("selfChecks", "the check %q has the files %q, want %q, or a pass could be used again after a change to a file that it reads", check.Name, check.Files, want.files)
		}

		if check.Advisory {
			add("checkConfig", "the check %q is advisory, so its failure would not count", check.Name)
		}

		if check.Dir != "" {
			add("checkConfig", "the check %q has the dir %q, and would look only at what is in it", check.Name, check.Dir)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(missing)) {
		add("selfChecks", "it has no check called %q, which runs %q", name, selfChecks[name].run)
	}

	return problems
}
