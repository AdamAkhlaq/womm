// Package git runs the git program and reads facts about a repository. It is the
// only place where womm runs git, and nothing in it writes to the project.
package git

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// defaultStopDelay is how long git and what it started may take to clean up
	// after being asked to stop.
	defaultStopDelay = 5 * time.Second
	groupPoll        = 10 * time.Millisecond

	maxStderr = 1024
)

// Git is an installed git that is new enough for womm.
type Git struct {
	path        string
	environment []string
	config      []string
	version     string
	stopDelay   time.Duration
}

// Find returns the git on the PATH in environ, which is normally os.Environ().
// It returns ErrNotInstalled or a TooOldError when there is none that womm can
// use.
func Find(ctx context.Context, environ []string) (*Git, error) {
	path, err := lookUp(environ)
	if err != nil {
		return nil, err
	}

	git := &Git{path: path, environment: baseEnvironment(environ), config: fixedConfig, stopDelay: defaultStopDelay}

	git.version, err = git.readVersion(ctx)
	if err != nil {
		return nil, err
	}

	return git, nil
}

func lookUp(environ []string) (string, error) {
	var folders string

	for _, variable := range environ {
		if value, found := strings.CutPrefix(variable, "PATH="); found {
			folders = value
		}
	}

	for _, folder := range filepath.SplitList(folders) {
		// A relative entry could find a program inside the project.
		if !filepath.IsAbs(folder) {
			continue
		}

		if path, err := exec.LookPath(filepath.Join(folder, "git")); err == nil {
			return path, nil
		}
	}

	return "", ErrNotInstalled
}

// Version returns the version as git prints it, such as "2.39.3 (Apple
// Git-145)".
func (g *Git) Version() string {
	return g.version
}

// Command is one run of git.
type Command struct {
	// Dir is the folder git starts in.
	Dir string
	// Args are the arguments without the program name. Use plumbing commands and
	// machine-readable formats, and see the decision note on git plumbing for
	// commands that write to a repository while reading it.
	Args []string
	// Env holds further variables, as NAME=value. They win over the ones every
	// command gets, so GIT_DIR and the like can be set here.
	Env []string
	// Stdin is what git reads on standard input. Without it git reads nothing.
	Stdin []byte
	// Network allows git to contact a remote. Without it every transport is
	// refused, which also stops git from fetching objects that a partial clone
	// lacks into the project.
	Network bool
}

// Run runs git and returns its standard output. When git exits with a code other
// than zero the error is a CommandError, and the output is returned with it. When
// the context ends first, git and everything it started are stopped, and the
// error wraps the context's cause.
//
// Git looks for the repository from Dir. To run a command in a repository that
// Discover returned, use Repository.Run.
func (g *Git) Run(ctx context.Context, command *Command) ([]byte, error) {
	args := make([]string, len(command.Args))
	for i, arg := range command.Args {
		args[i] = withoutCredentials(arg)
	}

	name := "git " + strings.Join(args, " ")

	stdout, stderr, err := g.start(ctx, command)

	if ctx.Err() != nil && err != nil {
		return stdout, fmt.Errorf("%s was stopped before it finished: %w", name, context.Cause(ctx))
	}

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return stdout, &CommandError{Args: args, ExitCode: exit.ExitCode(), Stderr: ending(stderr)}
	}

	if err != nil {
		return stdout, fmt.Errorf("could not run %s: %w. Check that the folder exists and that git works there, then try again", name, err)
	}

	return stdout, nil
}

// start runs git until it exits and returns what it printed.
func (g *Git) start(ctx context.Context, command *Command) (printed, complaints []byte, err error) {
	stdout, err := newOutput()
	if err != nil {
		return nil, nil, err
	}
	defer stdout.close()

	stderr, err := newOutput()
	if err != nil {
		return nil, nil, err
	}
	defer stderr.close()

	cmd := g.prepare(ctx, command)
	cmd.Stdout = stdout.writer
	cmd.Stderr = stderr.writer

	// Set by Cancel, which has returned by the time Wait does.
	var stopBy time.Time

	cmd.Cancel = func() error {
		stopBy = time.Now().Add(g.stopDelay)

		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}

	if startErr := cmd.Start(); startErr != nil {
		return nil, nil, startErr
	}

	stdout.start()
	stderr.start()

	err = cmd.Wait()
	// Git succeeded, and only the feeding of its input had not finished.
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}

	if !stopBy.IsZero() {
		stopGroup(cmd.Process.Pid, stopBy)
	}

	printed, printedErr := stdout.finish()
	complaints, complaintsErr := stderr.finish()

	return printed, complaints, cmp.Or(err, printedErr, complaintsErr)
}

func (g *Git) prepare(ctx context.Context, command *Command) *exec.Cmd {
	cmd := exec.CommandContext(ctx, g.path, slices.Concat(g.config, command.Args)...) //nolint:gosec // The program is git, and no shell reads the arguments.
	cmd.Dir = command.Dir
	cmd.Env = slices.Clone(g.environment)
	cmd.WaitDelay = g.stopDelay

	if command.Stdin != nil {
		cmd.Stdin = bytes.NewReader(command.Stdin)
	}

	if !command.Network {
		cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=none")
	}

	cmd.Env = append(cmd.Env, command.Env...)

	// In a session of its own git has no terminal, so no program it starts can
	// ask for a password there, whatever settings that program honours. It also
	// makes git the leader of a process group that can be stopped as a whole.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	return cmd
}

// stopGroup waits for a process group that was asked to terminate, and kills
// what is left of it at the deadline. Its leader has already exited, and the
// system does not say when the others do, so this has to look.
func stopGroup(group int, deadline time.Time) {
	ticker := time.NewTicker(groupPoll)
	defer ticker.Stop()

	for syscall.Kill(-group, 0) == nil {
		if !time.Now().Before(deadline) {
			_ = syscall.Kill(-group, syscall.SIGKILL)

			return
		}

		<-ticker.C
	}
}

// ending returns the last part of what git printed, where it says why it failed.
// Credentials go first, because a cut could remove the start of an address and
// leave its password.
func ending(printed []byte) string {
	text := strings.TrimSpace(withoutCredentials(string(printed)))
	if len(text) > maxStderr {
		text = "..." + text[len(text)-maxStderr:]
	}

	return strings.ToValidUTF8(text, "\uFFFD")
}

// credentialsPattern matches the start of an address up to the last @ before
// its path. The name before a password is included, because GitHub accepts a
// token there.
var credentialsPattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\n]*@`)

func withoutCredentials(text string) string {
	return credentialsPattern.ReplaceAllString(text, "$1")
}
