// Package git runs the git program and reads facts about a repository. It is the
// only place where womm runs git, and nothing in it writes to the project.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// stopDelay is how long git may take to clean up after being asked to stop.
	stopDelay = 5 * time.Second

	maxStderr = 1024
)

// Git is an installed git that is new enough for womm.
type Git struct {
	path        string
	environment []string
	version     string
}

// Find returns the git on the PATH in environ, which is normally os.Environ().
// It returns ErrNotInstalled or a TooOldError when there is none that womm can
// use.
func Find(ctx context.Context, environ []string) (*Git, error) {
	path, err := lookUp(environ)
	if err != nil {
		return nil, err
	}

	git := &Git{path: path, environment: baseEnvironment(environ)}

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
	// Network allows git to contact a remote. Without it every transport is
	// refused, which also stops git from fetching objects that a partial clone
	// lacks into the project.
	Network bool
}

// Run runs git and returns its standard output. When git exits with a code other
// than zero the error is a CommandError, and the output is returned with it. When
// the context ends first, git is stopped and the error wraps the context's cause.
func (g *Git) Run(ctx context.Context, command Command) ([]byte, error) {
	var stdout, stderr bytes.Buffer

	cmd := g.prepare(ctx, command)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}

	name := "git " + strings.Join(command.Args, " ")

	if ctx.Err() != nil {
		return stdout.Bytes(), fmt.Errorf("%s was stopped before it finished: %w", name, context.Cause(ctx))
	}

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return stdout.Bytes(), &CommandError{
			Args:     slices.Clone(command.Args),
			ExitCode: exit.ExitCode(),
			Stderr:   ending(stderr.String()),
		}
	}

	return stdout.Bytes(), fmt.Errorf("could not run %s: %w. Check that the folder exists and that git works there, then try again", name, err)
}

func (g *Git) prepare(ctx context.Context, command Command) *exec.Cmd {
	cmd := exec.CommandContext(ctx, g.path, slices.Concat(fixedConfig, command.Args)...) //nolint:gosec // The program is git, and no shell reads the arguments.
	cmd.Dir = command.Dir
	cmd.Env = slices.Clone(g.environment)

	if !command.Network {
		cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=none")
	}

	cmd.Env = append(cmd.Env, command.Env...)

	// In a session of its own git has no terminal, so no program it starts can
	// ask for a password there, whatever settings that program honours. It also
	// makes git the leader of a process group that can be stopped as a whole.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = stopDelay

	return cmd
}

// ending returns the last part of what git printed, where it says why it failed.
func ending(text string) string {
	text = strings.TrimSpace(text)
	if len(text) > maxStderr {
		text = "..." + text[len(text)-maxStderr:]
	}

	return strings.ToValidUTF8(text, "\uFFFD")
}
