package config

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestHarmfulVariablesAreRefused(t *testing.T) {
	t.Parallel()

	const (
		inCommand     = ". Remove it. If one command needs it, set it in that command"
		pathInCommand = inCommand + ", to a path inside the clean copy"
	)

	messages := map[string]string{ //nolint:gosec // OLDPWD is a folder and not a password.
		"GIT_DIR":                           "git would use the repository it names instead of the clean copy" + pathInCommand,
		"GIT_COMMON_DIR":                    "git would use the repository it names instead of the clean copy" + pathInCommand,
		"GIT_CONFIG":                        "git config would read and write the file it names instead of the clean copy's settings" + pathInCommand,
		"GIT_WORK_TREE":                     "git would read and write files in the folder it names instead of the clean copy" + pathInCommand,
		"GIT_IMPLICIT_WORK_TREE":            "git could treat the clean copy as a repository without files" + inCommand,
		"GIT_PREFIX":                        "a script written for git could look for files in the wrong folder" + inCommand,
		"GIT_INDEX_FILE":                    "git would use the index it names instead of the clean copy's" + pathInCommand,
		"GIT_OBJECT_DIRECTORY":              "git would use stored files and commits from outside the clean copy" + pathInCommand,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES":  "git would use stored files and commits from outside the clean copy" + pathInCommand,
		"GIT_OBJECT_STORAGE_FORMAT":         "git would use stored files and commits from outside the clean copy" + inCommand + `, to the name of a format, such as "files"`,
		"GIT_NAMESPACE":                     "git could use other branches and tags than the clean copy's" + inCommand,
		"GIT_REF_STORAGE_FORMAT":            "git could use other branches and tags than the clean copy's" + inCommand + `, to the name of the format that its repository already has, such as "files"`,
		"GIT_REFERENCE_BACKEND":             "git could use other branches and tags than the clean copy's" + inCommand + `, to the name of the format that its repository already has, such as "files"`,
		"GIT_DEFAULT_REF_STORAGE_FORMAT":    "a repository that a command creates could keep its branches and tags outside the clean copy" + inCommand + `, to the name of a format, such as "reftable"`,
		"GIT_DEFAULT_REF_FORMAT":            "a repository that a command creates could keep its branches and tags outside the clean copy" + inCommand + `, to the name of a format, such as "reftable"`,
		"GIT_DEFAULT_OBJECT_STORAGE_FORMAT": "a repository that a command creates could keep its files and commits outside the clean copy" + inCommand + `, to the name of a format, such as "files"`,
		"GIT_SHALLOW_FILE":                  "git could show another history than the clean copy has" + pathInCommand,
		"GIT_GRAFT_FILE":                    "git could show another history than the clean copy has" + pathInCommand,
		"GIT_REPLACE_REF_BASE":              "git could show another history than the clean copy has" + inCommand,

		"CDPATH":      `"cd" could enter a folder outside the clean copy. Remove it, and write the path after "cd" from the folder the command runs in, such as "cd packages/api"`,
		"OLDPWD":      `"cd -" could enter a folder outside the clean copy. Remove it, and name the folder after "cd", from the folder the command runs in, such as "cd packages/api"`,
		"TMOUT":       `bash would stop waiting for input after the time it gives, and a check that reads slow output could end early and pass. Remove it, and use "read -t" in a bash script to limit one wait`,
		"SHELLOPTS":   `it can make bash skip every command and still report success. Remove it, and use "set" in the command to change an option`,
		"BASHOPTS":    `it can make bash read a command differently from how it is written. Remove it, and use "shopt" in a bash script to change an option`,
		"BASH_ENV":    "bash would run the file it names before each script, and that file can end the script early. Remove it, and load a file of the project in the scripts that need it",
		"BASH_COMPAT": "it can make bash read a command differently from how it is written. Remove it, and set it inside the bash script that needs it",
		"ZDOTDIR":     "zsh would run the start-up files in the folder it names before each script, and they can end the script early. Remove it, and load a file of the project in the scripts that need it",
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
		"GIT_NO_REPLACE_OBJECTS", "GIT_ATTR_SOURCE", "GIT_DEFAULT_HASH", "GIT_EXEC_PATH", "GIT_QUARANTINE_PATH",
		"GIT_TEMPLATE_DIR", "GIT_TRACE", "GIT_TRACE2_EVENT", "GIT_LITERAL_PATHSPECS", "GIT_EXTERNAL_DIFF",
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
			t.Errorf("a newer git has added %s to the variables that tie it to one repository. This has nothing to do with your own change. "+
				"Either refuse the name, by adding it to harmfulVariables in both internal/config and internal/runenv, or add it to the names "+
				"that this test allows, with the reason in docs/decisions/2026-12-28-refused-environment-names.md", name)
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

	// zsh finds the file by its name, and the others are given its path.
	startup := filepath.Join(outside, ".zshenv")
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
		"BASH_COMPAT hides a failure":           {"BASH_COMPAT=3.1", `bash -c '[[ v1x2 =~ "1.2" ]] || exit 7'; exit $?`, "new bash", 7, 0},
		"ZDOTDIR hides a failure":               {"ZDOTDIR=" + outside, "zsh -c 'exit 7'; exit $?", "zsh", 7, 0},
		"OLDPWD leaves the folder":              {"OLDPWD=" + outside, "cd - && cd src || exit 7", "sh that inherits the last folder", 7, 0},
		"ENV does nothing":                      {"ENV=" + startup, "exit 7", "", 7, 7},
		// This shows that the file above would be noticed if it were read.
		"ENV reaches an interactive shell": {"ENV=" + startup, "/bin/sh -i -c 'exit 7'; exit $?", "", 7, 0},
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

// TMOUT is tried on a pipe that stays open. Without it bash waits for the line
// that the test writes, and with it bash gives up by itself.
func TestTMOUTHidesAFailure(t *testing.T) {
	t.Parallel()

	skipWithout(t, "bash")

	for variable, want := range map[string]int{"UNUSED=x": 7, "TMOUT=1": 0} {
		t.Run(variable, func(t *testing.T) {
			t.Parallel()

			cmd := shell(t, variable, "exec bash -c 'echo waiting; while read -r line; do exit 7; done'")

			input, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}

			output, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}

			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}

			if line, err := bufio.NewReader(output).ReadString('\n'); err != nil {
				t.Errorf("bash printed %q and then: %v", line, err)
			}

			if want != 0 {
				if _, err := io.WriteString(input, "error: found a problem\n"); err != nil {
					t.Error(err)
				}
			}

			if got := codeOf(t, cmd.Wait()); got != want {
				t.Errorf("bash ended with %d, want %d", got, want)
			}
		})
	}
}

func skipWithout(t *testing.T, needs string) {
	t.Helper()

	// Each command succeeds where the case can be tried.
	condition, found := map[string]struct {
		command string
		missing string
	}{
		"":     {"true", ""},
		"bash": {"command -v bash", "bash is not installed"},
		"zsh":  {"command -v zsh", "zsh is not installed"},
		// BASH_COMPAT came with bash 4.3. macOS has 3.2.
		"new bash":       {`bash -c '[ "${BASH_VERSINFO[0]}" -ge 5 ]'`, "bash is not installed, or is older than 5.0"},
		"bash as sh":     {`test -n "$BASH_VERSION"`, "/bin/sh is not bash"},
		"new bash as sh": {`test -n "$BASHOPTS"`, "/bin/sh is not bash 4.1 or newer"},
		"sh that inherits the last folder": {
			`test -z "$ZSH_VERSION" && case "$BASH_VERSION" in [1-4].*) exit 1 ;; esac`,
			"/bin/sh is zsh or a bash older than 5.0, which do not take OLDPWD from the environment",
		},
	}[needs]
	if !found {
		t.Fatalf("there is no condition for %q", needs)
	}

	if exitCode(t, "UNUSED=x", condition.command) != 0 {
		t.Skip(condition.missing)
	}
}

func exitCode(t *testing.T, variable, command string) int {
	t.Helper()

	return codeOf(t, shell(t, variable, command).Run())
}

// shell prepares a command as womm runs a check, in an empty folder. It has a
// session of its own, so an interactive shell cannot reach the terminal of
// whoever runs the tests.
func shell(t *testing.T, variable, command string) *exec.Cmd {
	t.Helper()

	// Nothing here takes long. The limit only keeps a fault from hanging.
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)

	cmd := exec.CommandContext(ctx, "/bin/sh", "-e", "-c", command) //nolint:gosec // The test chooses the command.
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), variable}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	return cmd
}

func codeOf(t *testing.T, err error) int {
	t.Helper()

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}

	if err != nil {
		t.Fatal(err)
	}

	return 0
}
