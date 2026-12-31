package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// aliveDescriptor is the number of Command.Alive in the command. Scripts use low numbers
// for files of their own, and node keeps those up to about 16 from what it starts. The
// decision note on commands of a killed run has what was tried.
const aliveDescriptor = 83

type runner struct {
	shell string
	// wall reads the clock on the wall, in nanoseconds since 1970. It is not a
	// time.Time, because that also carries Go's own clock, which stands still
	// while the machine sleeps and would be the one compared.
	wall func() int64
	// clockCheck is the longest time between two looks at the wall clock.
	clockCheck time.Duration
	group      grouper
}

// Run runs a command and returns once it has ended and whatever it left in its
// process group has gone. When ctx ends or the timeout passes, the group is asked
// to end, and killed if it has not ended after the grace period. Closing c.StopNow
// stops the command too, and leaves out the grace period or what remains of it. Run
// gives up on a group that is still not empty a few seconds after it was first
// killed, and the result has an error. It also has one, at once, if womm had a
// wrong number for the group and so sent no signal.
//
// Run may be called from many goroutines at once.
func Run(ctx context.Context, c Command) Result { //nolint:gocritic // a copy cannot change while the command runs
	return newRunner().run(ctx, &c)
}

func newRunner() runner {
	return runner{
		shell:      "/bin/sh",
		wall:       func() int64 { return time.Now().UnixNano() },
		clockCheck: time.Second,
		group:      grouper{kill: syscall.Kill, limit: 5 * time.Second},
	}
}

type ending struct {
	state interface {
		Sys() any
		String() string
	}
	err error
}

func (r runner) run(ctx context.Context, c *Command) Result {
	if err := c.check(); err != nil {
		return failed(NotStarted, err)
	}
	if ctx.Err() != nil || received(c.StopNow) {
		return failed(Cancelled, nil)
	}

	elapsed := r.stopwatch()
	process, err := r.start(c)
	if err != nil {
		return failed(NotStarted, err)
	}

	ended := make(chan ending, 1)
	go func() {
		state, waitErr := process.Wait()
		ended <- ending{state, waitErr}
	}()

	var end *ending
	var ran time.Duration
	atOnce := false
	interrupted := Unknown
	for end == nil && interrupted == Unknown {
		select {
		case e := <-ended:
			end = &e
		case <-ctx.Done():
		case <-c.StopNow:
			atOnce = true
		case <-r.nextCheck(c.Timeout, ran):
		}

		// Asked even when the command has ended, so that an exit code of 0 never
		// hides a cancellation or a timeout that came first.
		ran = elapsed()
		atOnce = atOnce || received(c.StopNow)
		interrupted = interruption(ctx, atOnce, c.Timeout, ran)
	}

	grace := c.Grace
	if grace == 0 {
		grace = DefaultGrace
	}
	if atOnce {
		grace = 0
	}
	err = r.group.stop(process.Pid, grace, c.StopNow)

	// Nothing ends a command that was sent no signal, so there is nothing to wait
	// for.
	if end == nil && !errors.Is(err, errNotSignalled) {
		select {
		case e := <-ended:
			end = &e
		case <-time.After(r.group.limit):
			err = notEnded(err, process.Pid)
		}
	}

	result := failed(interrupted, nil)
	if interrupted == Unknown {
		result = end.result()
	}
	result.Duration = ran
	result.Err = errors.Join(result.Err, err)

	return result
}

// notEnded adds the main process to an error of the group, or to none. The text of
// ErrStillRunning is there once.
func notEnded(err error, pid int) error {
	text := fmt.Sprintf("Process %d did not end when it was killed. Stop it by hand before running womm again", pid)
	if errors.Is(err, ErrStillRunning) {
		return fmt.Errorf("%w\n%s", err, text)
	}

	return errors.Join(err, fmt.Errorf("%w. %s", ErrStillRunning, text))
}

func (r runner) start(c *Command) (*os.Process, error) {
	input, err := os.Open(os.DevNull)
	if err != nil {
		return nil, fmt.Errorf("could not open %s as the command's input. Check that it exists and that few enough files are open: %w", os.DevNull, err)
	}
	defer input.Close() //nolint:errcheck // nothing is written to it

	// Appending keeps later output in order after a command that opens
	// /dev/stdout again, as in "echo done > /dev/stdout", which empties the file
	// on Linux.
	log, err := os.OpenFile(c.LogPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("could not open the log file %s. Check that its folder exists and can be written to, and that the disk is not full: %w", c.LogPath, err)
	}
	defer log.Close() //nolint:errcheck // womm writes nothing to it

	files := []*os.File{input, log, log}
	if c.Alive != nil {
		// The command gets nothing under the numbers in between.
		files = append(files, make([]*os.File, aliveDescriptor-len(files))...)
		files = append(files, c.Alive)
	}

	process, err := os.StartProcess(r.shell, []string{"sh", "-e", "-c", "--", c.Text}, &os.ProcAttr{
		Dir: c.Dir,
		// A nil list would make the command inherit womm's own environment.
		Env:   append([]string{}, c.Env...),
		Files: files,
		Sys:   &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		return nil, r.startError(c, err)
	}

	return process, nil
}

func (r runner) startError(c *Command, err error) error {
	switch {
	case errors.Is(err, syscall.E2BIG):
		return fmt.Errorf("the command or its environment is too long for the system. Move the command into a script and run that: %w", err)
	case errors.Is(err, syscall.EAGAIN), errors.Is(err, syscall.ENOMEM):
		return fmt.Errorf("the system has no room for another process. Close some programs, or run fewer checks at once: %w", err)
	case c.Alive != nil && errors.Is(err, syscall.EBADF):
		return fmt.Errorf("the command could not be given its files, because %s. The hard limit, which `ulimit -Hn` shows, is too low, and only root can raise it. Open a new shell if it was lowered in this one. Otherwise raise it to at least 256 where it is set, such as with Docker's `--ulimit nofile=256`. Then run womm again: %w", openFilesLimit(), err)
	default:
		return fmt.Errorf("could not start the shell %s in %s. Check that the shell exists and that you may open the folder: %w", r.shell, c.Dir, err)
	}
}

// openFilesLimit says which limit was too low for a high descriptor. How low is too
// low depends on Go, which needs a few numbers above it while it starts a program. It is
// the soft limit that counts, and Go raises that as far as the hard one lets it.
func openFilesLimit() string {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return "too few files may be open at once"
	}

	return fmt.Sprintf("at most %d files may be open at once", limit.Cur)
}

// stopwatch returns a function that says how much time has passed. Go's own
// timers stand still while the machine sleeps, and the wall clock can be set
// back, so the larger of the two counts.
func (r runner) stopwatch() func() time.Duration {
	start := time.Now()
	wallStart := r.wall()

	return func() time.Duration {
		return max(time.Since(start), time.Duration(r.wall()-wallStart))
	}
}

func (r runner) nextCheck(timeout, ran time.Duration) <-chan time.Time {
	if timeout == 0 {
		return nil
	}

	return time.After(min(timeout-ran, r.clockCheck))
}

func interruption(ctx context.Context, atOnce bool, timeout, ran time.Duration) Outcome {
	switch {
	case ctx.Err() != nil, atOnce:
		return Cancelled
	case timeout != 0 && ran >= timeout:
		return TimedOut
	default:
		return Unknown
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

func (e *ending) result() Result {
	if e.err != nil {
		return failed(Unknown, fmt.Errorf("could not learn how the command ended, so it counts as failed. Run womm again: %w", e.err))
	}

	status, ok := e.state.Sys().(syscall.WaitStatus)
	switch {
	case ok && status.Exited():
		return Result{Outcome: Exited, ExitCode: status.ExitStatus()}
	case ok && status.Signaled():
		return Result{Outcome: Signalled, ExitCode: -1, Signal: int(status.Signal())}
	default:
		return failed(Unknown, fmt.Errorf("could not learn how the command ended (%s), so it counts as failed. Run womm again", e.state))
	}
}
