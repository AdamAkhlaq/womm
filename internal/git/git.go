// Package git runs the git program and reads facts about a repository. It is the
// only place where womm runs git, and nothing in it writes to the project.
package git

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
	// killLimit is how long to wait for them to be gone once they are killed.
	killLimit = 5 * time.Second

	maxStderr = 1024
)

// Git is an installed git that is new enough for womm.
type Git struct {
	path        string
	environment []string
	config      []string
	version     string
	stopDelay   time.Duration
	stopNow     <-chan struct{}
	alive       func() *os.File
	group       grouper
	feed        feeder
}

// Option is a choice for every command that a Git runs.
type Option func(*Git)

// StopNow gives a channel that, once closed, stops git without any grace period:
// a git that runs is killed, one that is already being stopped is killed without
// waiting any longer, and one that has not started never does. It holds for
// everything that comes from the Git, repositories included. Nil means never.
//
// The channel must be closed and never sent on, because a value reaches only one
// command. The Done channel of a context is a good one, if that context is made
// from context.Background(). One made from the run's own context ends with it, so
// the first signal would already stop everything at once.
func StopNow(channel <-chan struct{}) Option {
	return func(g *Git) { g.stopNow = channel }
}

// Alive gives the open file by which the next run finds what a killed womm left
// running: see internal/survivors. Git gets it as descriptor 83, and so do the filters
// and whatever else git starts. The function is asked each time that git starts, because
// the file belongs to a folder that git has to find first. Until then it returns nil. A
// file that has been closed is an error, and git does not start. It holds for everything
// that comes from the Git, repositories included.
//
// A Command with Network does not get the file, because what it leaves behind is meant
// to stay. Files that womm itself was handed as 3 to 83 do not reach git with this
// option, so no such command keeps the file of another run either.
func Alive(file func() *os.File) Option {
	return func(g *Git) { g.alive = file }
}

// Find returns the git on the PATH in environ, which is normally os.Environ().
// It returns ErrNotInstalled or a TooOldError when there is none that womm can
// use.
func Find(ctx context.Context, environ []string, options ...Option) (*Git, error) {
	path, err := lookUp(environ)
	if err != nil {
		return nil, err
	}

	git := &Git{
		path:        path,
		environment: baseEnvironment(environ),
		config:      fixedConfig,
		stopDelay:   defaultStopDelay,
		group:       grouper{kill: syscall.Kill, limit: killLimit},
		feed:        feed,
	}

	for _, option := range options {
		option(git)
	}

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
	//
	// What such a command leaves in the background is left alone when it exits by
	// itself, because it can be the developer's credential cache or part of a
	// shared ssh connection. It also gets GH_TOKEN and GITHUB_TOKEN, which other
	// commands do not. So it must not also check out files, which runs filters.
	Network bool
	// Stderr, unless it is nil, receives the end of what git printed on standard
	// error, also when git succeeds. It is what CommandError.Stderr holds when git
	// fails, and as clean. It is for people to read, and whoever prints it has to
	// make control characters visible, as for a CommandError.
	Stderr *string

	// keep is how many bytes of the output are kept. The rest is read and thrown
	// away. Zero means all.
	keep int
}

// Run runs git and returns its standard output. When git exits with a code other
// than zero the error is a CommandError, and the output is returned with it.
//
// When the context ends or the StopNow channel is closed before womm has seen git
// end, git and everything in its process group are stopped, and the error is
// ErrStopped, whatever git's exit code. It also wraps the context's cause if the
// context ended.
//
// Without Network, or when something else killed git, whatever git leaves in its
// process group is stopped too, and that does not change the result. In every
// case, an ErrStillRunning means that womm could not see the group empty, or had a
// wrong number for it and sent nothing. It is never a CommandError as well, so
// nobody takes the exit code for an answer.
//
// Git looks for the repository from Dir. To run a command in a repository that
// Discover returned, use Repository.Run.
func (g *Git) Run(ctx context.Context, command *Command) ([]byte, error) {
	args := make([]string, len(command.Args))
	for i, arg := range command.Args {
		args[i] = withoutCredentials(arg)
	}

	name := "git " + strings.Join(args, " ")
	ran := g.start(ctx, command)

	if command.Stderr != nil {
		*command.Stderr = ending(ran.stderr)
	}

	if ran.stopped != nil {
		return ran.stdout, fmt.Errorf("%s: %w", name, errors.Join(ran.stopped, ran.left))
	}

	err := ran.err
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		err = &CommandError{Args: args, ExitCode: exit.ExitCode(), Stderr: ending(ran.stderr)}
	} else if errors.Is(err, errNotHandedOn) {
		err = fmt.Errorf("%s: %w", name, err)
	} else if err != nil {
		failure := &runError{command: name, err: err}

		// An ErrStillRunning names no folder, so it is for the caller to name.
		if ran.left == nil {
			failure.folder = cmp.Or(command.Dir, ".")
		}

		err = failure
	}

	switch {
	case ran.left != nil && err != nil:
		return ran.stdout, fmt.Errorf("%s: %w\n%s", name, ran.left, err.Error())
	case ran.left != nil:
		return ran.stdout, fmt.Errorf("%s: %w", name, ran.left)
	default:
		return ran.stdout, err
	}
}

// outcome is what came of one run of git.
type outcome struct {
	stdout, stderr []byte
	// stopped is set when womm stopped git, and says why.
	stopped error
	// left is set when something git started may still be running.
	left error
	// err says how git failed, or why it did not start.
	err error
}

// start runs git until it has ended or was stopped.
func (g *Git) start(ctx context.Context, command *Command) (ran outcome) {
	if _, ran.stopped = g.interruption(ctx, false); ran.stopped != nil {
		return ran
	}

	var stdout, stderr *output
	if stdout, ran.err = newOutput(); ran.err != nil {
		return ran
	}
	defer stdout.close()

	stdout.limit = command.keep

	if stderr, ran.err = newOutput(); ran.err != nil {
		return ran
	}
	defer stderr.close()

	cmd := g.prepare(command)
	if cmd.ExtraFiles, ran.err = g.handedOn(command); ran.err != nil {
		return ran
	}

	cmd.Stdout = stdout.writer
	cmd.Stderr = stderr.writer

	var stdin io.WriteCloser
	if command.Stdin != nil {
		if stdin, ran.err = cmd.StdinPipe(); ran.err != nil {
			return ran
		}
	}

	if ran.err = cmd.Start(); ran.err != nil {
		if g.alive != nil && errors.Is(ran.err, syscall.EBADF) {
			ran.err = fmt.Errorf("%w, because %s. Raise the limit to at least 256, such as with `ulimit -n 256`, and run womm again: %w", errNotHandedOn, openFilesLimit(), ran.err)
		}

		return ran
	}

	stdout.start()
	stderr.start()

	fed := g.feed(stdin, command.Stdin)

	collect := func() {
		var printedErr, complaintsErr error

		ran.stdout, printedErr = stdout.finish()
		ran.stderr, complaintsErr = stderr.finish()
		ran.err = cmp.Or(ran.err, fed(), printedErr, complaintsErr)
	}

	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()

	running, atOnce := true, false
	select {
	case ran.err = <-ended:
		running = false
	case <-ctx.Done():
	case <-g.stopNow:
		atOnce = true
	}

	// Asked even when git has ended, so that success never hides a request to stop
	// that came first.
	atOnce, ran.stopped = g.interruption(ctx, atOnce)

	// Before anything is stopped, so that nothing is added while that goes on.
	if !running {
		collect()
	}

	// A git that something else killed could not stop what it had started.
	exit, _ := errors.AsType[*exec.ExitError](ran.err)
	killed := exit != nil && !exit.Exited()

	if ran.stopped != nil || killed || !command.Network {
		grace := g.stopDelay
		if atOnce {
			grace = 0
		}

		ran.left = g.group.stop(cmd.Process.Pid, grace, g.stopNow)
	}

	if running {
		// Git is in the group until it has been waited for. If the group is not
		// empty, git may be what no signal can end.
		if ran.left == nil {
			ran.err = <-ended
		}

		collect()
	}

	return ran
}

// interruption says whether womm was told to stop, and whether to stop at once,
// which stays true if it was already known.
func (g *Git) interruption(ctx context.Context, known bool) (atOnce bool, err error) {
	ended := ctx.Err() != nil
	atOnce = known || received(g.stopNow)

	// A caller ends the context before it closes the channel, and may have done
	// both since the first look.
	if atOnce {
		ended = ctx.Err() != nil
	}

	switch {
	case ended:
		return atOnce, fmt.Errorf("%w (%w)", ErrStopped, context.Cause(ctx))
	case atOnce:
		return true, ErrStopped
	default:
		return false, nil
	}
}

// received reports whether a channel is closed or had a value waiting, which it
// takes.
func received(channel <-chan struct{}) bool {
	select {
	case <-channel:
		return true
	default:
		return false
	}
}

// feeder writes git's input while git runs. The function it returns ends the
// writing and says what went wrong.
type feeder func(pipe io.WriteCloser, input []byte) (finish func() error)

// feed is the feeder of every Git. Git need not read everything.
func feed(pipe io.WriteCloser, input []byte) (finish func() error) {
	if pipe == nil {
		return func() error { return nil }
	}

	done := make(chan error, 1)

	go func() {
		_, err := pipe.Write(input)
		_ = pipe.Close()
		done <- err
	}()

	return func() error {
		_ = pipe.Close()

		err := <-done
		if errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrClosed) {
			return nil
		}

		return err
	}
}

func (g *Git) prepare(command *Command) *exec.Cmd {
	// A context would let the exec package stop git alone and not its group.
	cmd := exec.Command(g.path, slices.Concat(g.config, command.Args)...) //nolint:gosec,noctx // The program is git, no shell reads the arguments, and start honours the context.
	cmd.Dir = command.Dir
	cmd.Env = slices.Clone(g.environment)

	if !command.Network {
		cmd.Env = append(withoutLoginTokens(cmd.Env), "GIT_ALLOW_PROTOCOL=none")
	}

	cmd.Env = append(cmd.Env, command.Env...)

	// In a session of its own git has no terminal, so no program it starts can
	// ask for a password there, whatever settings that program honours. It also
	// makes git the leader of a process group that can be stopped as a whole.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	return cmd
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
