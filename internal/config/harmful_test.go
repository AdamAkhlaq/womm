package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestHarmfulVariablesAreRefused(t *testing.T) {
	t.Parallel()

	const inCommand = ". Remove it. If one command needs it, set it in that command"

	messages := map[string]string{
		"GIT_DIR":                          "git would use the repository it names instead of the clean copy" + inCommand,
		"GIT_COMMON_DIR":                   "git would use the repository it names instead of the clean copy" + inCommand,
		"GIT_CONFIG":                       "git config would read and write the file it names instead of the clean copy's settings" + inCommand,
		"GIT_WORK_TREE":                    "git would read and write files in the folder it names instead of the clean copy" + inCommand,
		"GIT_IMPLICIT_WORK_TREE":           "git could treat the clean copy as a repository without files" + inCommand,
		"GIT_PREFIX":                       "a script written for git could look for files in the wrong folder" + inCommand,
		"GIT_INDEX_FILE":                   "git would use the index it names instead of the clean copy's" + inCommand,
		"GIT_OBJECT_DIRECTORY":             "git would use stored files and commits from outside the clean copy" + inCommand,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": "git would use stored files and commits from outside the clean copy" + inCommand,
		"GIT_OBJECT_STORAGE_FORMAT":        "git would use stored files and commits from outside the clean copy" + inCommand,
		"GIT_NAMESPACE":                    "git could use other branches and tags than the clean copy's" + inCommand,
		"GIT_REF_STORAGE_FORMAT":           "git could use other branches and tags than the clean copy's" + inCommand,
		"GIT_REFERENCE_BACKEND":            "git could use other branches and tags than the clean copy's" + inCommand,
		"GIT_SHALLOW_FILE":                 "git could show another history than the clean copy has" + inCommand,
		"GIT_GRAFT_FILE":                   "git could show another history than the clean copy has" + inCommand,
		"GIT_REPLACE_REF_BASE":             "git could show another history than the clean copy has" + inCommand,

		"CDPATH":    `"cd" could enter a folder outside the clean copy. Remove it, and write the full path after "cd" where a command needs one`,
		"SHELLOPTS": `it can make bash skip every command and still report success. Remove it, and use "set" in the command to change an option`,
		"BASHOPTS":  `it can make bash read a command differently from how it is written. Remove it, and use "shopt" in a bash script to change an option`,
		"BASH_ENV":  "bash would run the file it names before each script, and that file can end the script early. Remove it, and load that file in the scripts that need it",
	}

	for name := range harmfulVariables {
		if _, found := messages[name]; !found {
			t.Errorf("%s is refused and this test does not hold its message", name)
		}
	}

	for name, message := range messages {
		want := fmt.Sprintf("%q may not be named here, because %s", name, message)

		assertProblems(t, "env: {set: {"+name+": x}}"+restOfFile, []string{"1:13: " + want})
		assertProblems(t, "env: {inherit: ["+name+"]}"+restOfFile, []string{"1:17: " + want})
		assertProblems(t, "env: {inherit_untracked: ["+name+"]}"+restOfFile, []string{"1:27: " + want})
	}

	assertProblems(t, "env: {inherit: [$GIT_DIR]}"+restOfFile, []string{
		`1:17: "$GIT_DIR" is not a valid variable name. Use only letters, digits and underscores, and do not start with a digit. Choose another name`,
	})
}

func TestHarmlessVariablesAreAllowed(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_AUTHOR_DATE", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_COMMITTER_DATE",
		"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0",
		"GIT_CONFIG_PARAMETERS", "GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSL_CAINFO", "GIT_SSL_NO_VERIFY", "GIT_HTTP_USER_AGENT",
		"GIT_HTTP_LOW_SPEED_TIME", "GIT_TERMINAL_PROMPT", "GIT_ASKPASS", "GIT_EDITOR", "GIT_PAGER", "GIT_CEILING_DIRECTORIES",
		"GIT_NO_REPLACE_OBJECTS", "GIT_ATTR_SOURCE", "GIT_DEFAULT_REF_FORMAT", "GIT_EXEC_PATH", "GIT_QUARANTINE_PATH",
		"GIT_TEMPLATE_DIR", "GIT_TRACE", "GIT_TRACE2_EVENT",
		// Not git's own, but common names for facts about a build.
		"GIT_BRANCH", "GIT_COMMIT", "GIT_SHA",
		"ENV", "NODE_OPTIONS", "git_dir",
	} {
		for _, env := range []string{"{set: {" + name + ": x}}", "{inherit: [" + name + "]}", "{inherit_untracked: [" + name + "]}"} {
			if _, err := Parse([]byte("env: "+env+restOfFile), runningVersion); err != nil {
				t.Errorf("%s: %v", env, err)
			}
		}
	}
}

// Git lists the variables that tie a command to one repository. One that a newer
// git adds to its list has to be refused too, or allowed here on purpose.
func TestGitsOwnListIsCovered(t *testing.T) {
	t.Parallel()

	allowed := []string{
		"GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS", "GIT_NO_REPLACE_OBJECTS",
		// Only in git older than 2.40, which uses it between its own programs.
		"GIT_INTERNAL_SUPER_PREFIX",
	}

	names := strings.Fields(gittest.New(t).Git("rev-parse", "--local-env-vars"))
	if !slices.Contains(names, "GIT_DIR") {
		t.Fatalf("git listed %q, which should hold GIT_DIR", names)
	}

	for _, name := range names {
		if isFreeVariable(name) && !slices.Contains(allowed, name) {
			t.Errorf("%s ties git to one repository, and env may name it. Refuse it, or add it to the names this test allows", name)
		}
	}
}

// These run real shells to show why the names are refused, and why ENV is not.
func TestWhatShellVariablesDo(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	if err := os.Mkdir(filepath.Join(outside, "src"), 0o700); err != nil {
		t.Fatal(err)
	}

	startup := filepath.Join(outside, "startup")
	if err := os.WriteFile(startup, []byte("exit 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		variable string
		command  string
		needs    string
		without  int
		with     int
	}{
		"SHELLOPTS hides a failure":             {"SHELLOPTS=noexec", "exit 7", "bash as sh", 7, 0},
		"SHELLOPTS hides a failure in a script": {"SHELLOPTS=noexec", "bash -c 'exit 7'; exit $?", "bash", 7, 0},
		"BASHOPTS hides a failure":              {"BASHOPTS=nocasematch", "case FAIL in fail) exit 0 ;; esac; exit 7", "new bash as sh", 7, 0},
		"BASH_ENV hides a failure":              {"BASH_ENV=" + startup, "bash -c 'exit 7'; exit $?", "bash", 7, 0},
		"CDPATH leaves the folder":              {"CDPATH=" + outside, "cd src || exit 7", "", 7, 0},
		"ENV does nothing":                      {"ENV=" + startup, "exit 7", "", 7, 7},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			skipWithout(t, test.needs)

			if got := exitCode(t, "UNUSED=x", test.command); got != test.without {
				t.Errorf("without the variable, sh ended with %d, want %d", got, test.without)
			}

			if got := exitCode(t, test.variable, test.command); got != test.with {
				t.Errorf("with %s, sh ended with %d, want %d", test.variable, got, test.with)
			}
		})
	}
}

func skipWithout(t *testing.T, needs string) {
	t.Helper()

	switch needs {
	case "bash":
		if _, err := exec.LookPath("bash"); err != nil {
			t.Skip("bash is not installed")
		}
	case "bash as sh":
		if exitCode(t, "UNUSED=x", `test -n "$BASH_VERSION"`) != 0 {
			t.Skip("/bin/sh is not bash, and only bash reads the variable")
		}
	case "new bash as sh":
		// BASHOPTS came with bash 4.1. macOS has 3.2.
		if exitCode(t, "UNUSED=x", `test -n "$BASHOPTS"`) != 0 {
			t.Skip("/bin/sh is not a bash that knows BASHOPTS")
		}
	}
}

// exitCode runs a command as womm runs a check, in an empty folder.
func exitCode(t *testing.T, variable, command string) int {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-e", "-c", command) //nolint:gosec // The test chooses the command.
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), variable}

	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}

	if err != nil {
		t.Fatal(err)
	}

	return 0
}
