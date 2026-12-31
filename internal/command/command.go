// Package command runs one command of a project in a shell, in a session of its
// own, and reports how it ended.
package command

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultGrace is how long a process group has to end after it is asked to.
const DefaultGrace = 5 * time.Second

// Command is one command and everything it needs.
type Command struct {
	// Text is what the shell runs. It may hold several lines.
	Text string
	// Dir is the absolute path of the folder to run in.
	Dir string
	// Env is the complete environment, as NAME=value. Nothing is added to it or
	// inherited, so an empty list gives the shell an empty environment.
	Env []string
	// LogPath is the absolute path of the file that receives standard output and
	// standard error. It is created if needed, readable only by its owner, and
	// appended to if it exists. Its folder must exist, and what is already at the
	// path must be a regular file.
	LogPath string
	// Timeout is how long the command may run. Zero means no limit.
	Timeout time.Duration
	// Grace is how long the process group has between being asked to end and
	// being killed. Zero means DefaultGrace.
	Grace time.Duration
	// StopNow, once closed, stops the command without any grace period: one that
	// runs is killed, one that is already being stopped is killed without waiting
	// any longer, and one that has not started never does. Run still waits for the
	// group to go. Nil means never.
	//
	// Many commands can share the channel. It must be closed and never sent on,
	// because a value reaches only one of them. The Done channel of a context is a
	// good one, if that context is made from context.Background(). One made from
	// the run's own context ends with it, so the first signal would already stop
	// everything at once.
	StopNow <-chan struct{}
	// Alive is the open file by which the next run finds what a killed womm left
	// running: see internal/survivors. The command gets it as descriptor 83, and so
	// does whatever it starts, unless a program closes it. Files that womm itself was
	// handed as 3 to 82 do not reach the command then. Nil means that the command gets
	// no such file. A file that has been closed is an error, and nothing starts. It
	// must stay open until Run has returned: one that is closed while the command is
	// being started can be missing there, or be another file, without an error.
	Alive *os.File
}

// ErrStillRunning means that something the command started may still be running and
// changing files: womm refused to signal its process group because the number could
// not be right, the group was not seen empty after womm had killed it, or the main
// process did not end when it was killed. Whatever the outcome and the exit code,
// such a result is no pass, and the caller must not call End on the survivors.Run.
var ErrStillRunning = errors.New("something that the command started may still be running and changing files")

// Outcome is the way a command ended.
type Outcome string

const (
	// Unknown means that womm could not learn how the command ended. It is the
	// zero value, so a Result that nobody filled in is not a pass.
	Unknown Outcome = ""
	// NotStarted means that the command never ran.
	NotStarted Outcome = "not started"
	// Exited means that the command ended by itself with an exit code.
	Exited Outcome = "exited"
	// Signalled means that a signal which womm did not send ended the command.
	Signalled Outcome = "signalled"
	// TimedOut means that the command reached its timeout, however it then ended.
	TimedOut Outcome = "timed out"
	// Cancelled means that the caller's context ended, or StopNow was closed,
	// before the command was seen to end, however it then ended, or before it
	// started.
	Cancelled Outcome = "cancelled"
)

// Result says how a command ended. Use Passed to ask whether it succeeded.
type Result struct {
	Outcome Outcome
	// ExitCode is the exit code when Outcome is Exited, and -1 otherwise.
	ExitCode int
	// Signal is the number of the signal when Outcome is Signalled, and 0
	// otherwise.
	Signal int
	// Duration is how long the command ran, up to when it ended or womm began to
	// stop it. Time the machine spent asleep counts.
	Duration time.Duration
	// Err says what went wrong and what to do. It is always set for NotStarted and
	// Unknown. With any other outcome it is an ErrStillRunning. It can be one with
	// Unknown too.
	Err error
}

// Passed reports whether the command ended by itself with exit code 0, within its
// timeout, and that womm saw everything in its process group gone.
func (r Result) Passed() bool {
	return r.Outcome == Exited && r.ExitCode == 0 && r.Err == nil
}

func failed(outcome Outcome, err error) Result {
	return Result{Outcome: outcome, ExitCode: -1, Err: err}
}

func (c *Command) check() error {
	if strings.TrimSpace(c.Text) == "" {
		return errors.New("there is no command to run, and an empty one would count as a success. Write the command to run")
	}
	if strings.ContainsRune(c.Text, 0) {
		return errors.New("the command contains a NUL byte, which cannot be passed to a program. Remove it from the command")
	}
	if !filepath.IsAbs(c.Dir) {
		return fmt.Errorf("the working folder %q is not an absolute path. Give its full path", c.Dir)
	}
	if !filepath.IsAbs(c.LogPath) {
		return fmt.Errorf("the log file %q is not an absolute path. Give its full path", c.LogPath)
	}

	// Starting a program with a closed file would leave it out without a word.
	if c.Alive != nil && c.Alive.Fd() == ^uintptr(0) {
		return errors.New("the file that shows whether the command still runs was closed before the command started. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues")
	}

	info, err := os.Stat(c.Dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("the working folder %s does not exist. Create it, or correct the path: %w", c.Dir, err)
	case err != nil:
		return fmt.Errorf("the working folder %s cannot be read. Check its permissions: %w", c.Dir, err)
	case !info.IsDir():
		return fmt.Errorf("the working folder %s is not a folder. Correct the path", c.Dir)
	}

	// Asked before the file is opened, because opening a named pipe waits for
	// somebody to read from it. Any error here comes back when it is opened.
	if info, err := os.Stat(c.LogPath); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("the log file %s exists and is not a regular file. Remove it, or give another path", c.LogPath)
	}

	return nil
}
