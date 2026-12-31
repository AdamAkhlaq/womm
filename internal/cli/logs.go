package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const logsHelpText = `womm logs - show the output of the last run in this folder

Usage:
  womm logs [--raw]          show the output of every command
  womm logs [--raw] <name>   show the output of one check, or of setup,
                             versions, before or after

A run that is still going is shown as far as it has got. Standard error says
which run it is and how it ended. A run that ended before its first command has
no logs. Standard error then says so, and the run before it is shown.

The output may hold secrets: nothing is removed from it. In a file or a pipe it
is exactly what the commands wrote, also if the pipe leads to a terminal. On a
terminal, colours and cursor movements are left out, and other control
characters are shown and not obeyed. With --raw a terminal gets exactly what the
commands wrote too.
`

const (
	// longestName is in characters. No check can have a longer name.
	longestName = 64
	mostNames   = 20
)

var (
	errRemoved       = errors.New("the logs of the last run were removed while womm was showing them, so anything above may not be all of it. Run `womm logs` again. If that finds no logs, run womm again")
	errNothingLogged = errors.New("the last run has no logs. If it is still going, wait for its first command to start and try again. Otherwise it ended before that, so run womm again")
)

func logs(ctx context.Context, args []string, process *Process) int {
	flags := flag.NewFlagSet("womm logs", flag.ContinueOnError)
	raw := flags.Bool("raw", false, "")

	names, err := parse(flags, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return printResult(process.Stdout, process.Stderr, logsHelpText)
	case err != nil:
		return usageError(process.Stderr, "womm logs", err.Error())
	case len(names) > 1:
		return usageError(process.Stderr, "womm logs", fmt.Sprintf("unexpected argument %q after the name %q", names[1], names[0]))
	}

	run, last, interrupted, err := lastRun(ctx, process)
	if interrupted || err != nil {
		return notFound(process, interrupted, err)
	}

	return showLogs(process, run, last, names, *raw)
}

// notFound says why there is nothing to show. An interruption needs no message,
// unless git left something running.
func notFound(process *Process, interrupted bool, err error) int {
	if !interrupted || errors.Is(err, git.ErrStillRunning) {
		report(process.Stderr, "could not show the logs: %v.\n", err)
	}

	if interrupted {
		return exitInterrupted
	}

	return exitCouldNotRun
}

func showLogs(process *Process, run runlog.Run, last *runlog.Attempt, names []string, raw bool) int {
	sayWhich(process.Stderr, run, last, len(names) == 0)

	out := &output{to: process.Stdout}
	err := showRun(out, run, names, process.Terminal && !raw)

	switch {
	case out.err != nil:
		return outputError(process.Stderr, out.err)
	case err != nil:
		report(process.Stderr, "could not show the logs: %v.\n", err)

		return exitCouldNotRun
	}

	return exitOK
}

// sayWhich names the run whose logs follow, and says how it ended or that a later one has
// no logs. It says nothing if there are no logs or they cannot be read, because an error
// follows then. If all of them follow, it also names the checks that have none because they
// were reused.
func sayWhich(stderr io.Writer, run runlog.Run, last *runlog.Attempt, all bool) {
	commands, err := run.Commands()
	if err != nil || len(commands) == 0 {
		return
	}

	path, err := run.LogPath(commands[0])
	if err != nil {
		return
	}

	// Nothing records when an older run began. The folder changes when a log is made in
	// it, and also when anything else is, so the text says no more than that.
	folder, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return
	}

	// A reader of standard error that went away must not keep the logs from being
	// shown. A write to it would end womm if nothing caught this signal.
	broken := make(chan os.Signal, 1)
	signal.Notify(broken, syscall.SIGPIPE)

	defer signal.Stop(broken)

	changed := " Its log folder last changed at " + clock(folder.ModTime()) + "."

	switch {
	case last == nil, last.RunID != "" && last.RunID != run.ID:
		// Nobody wrote it down, or another run began a moment ago.
		report(stderr, "these logs are from run %s.%s If a later run ended before its first command, it left no logs.\n", run.ID, changed)
	case last.RunID == "":
		report(stderr, "these logs are from run %s.%s They are not from the last run, which %s.\n", run.ID, changed, withoutLogs(last))
	case last.Ended.IsZero():
		report(stderr, "these logs are from run %s, which began at %s. It is still going or was killed, so they may not be all.\n", run.ID, clock(last.Began))
	default:
		report(stderr, "these logs are from run %s, which began at %s and ended with exit code %d.\n", run.ID, clock(last.Began), last.ExitCode)
	}

	if reused, err := run.Reused(); all && err == nil && len(reused) > 0 {
		report(stderr, "it reused earlier results, which have no log here: %s.\n", listed(reused))
	}
}

// withoutLogs says what became of a run without logs, for a sentence that goes on.
func withoutLogs(last *runlog.Attempt) string {
	if last.Ended.IsZero() {
		return "began at " + clock(last.Began) + " and has no logs yet, or was killed before it had any"
	}

	return fmt.Sprintf("began at %s and ended with exit code %d before its first command, so it has no logs", clock(last.Began), last.ExitCode)
}

func clock(at time.Time) string { return at.Local().Format("2006-01-02 15:04:05 -0700") }

// lastRun returns the most recent run of the working folder that has logs, the last
// attempt if one was written down, and whether womm was told to stop meanwhile.
func lastRun(ctx context.Context, process *Process) (run runlog.Run, last *runlog.Attempt, interrupted bool, err error) {
	interrupted, err = untilSignal(ctx, signal.Stop, func(ctx context.Context) error {
		var findErr error

		run, last, findErr = findLastRun(ctx, process)

		return findErr
	})

	return run, last, interrupted, err
}

func findLastRun(ctx context.Context, process *Process) (runlog.Run, *runlog.Attempt, error) {
	store, err := openStorage(ctx, process)
	if err != nil {
		return runlog.Run{}, nil, err
	}

	folder, err := store.LogsDir()
	if err != nil {
		return runlog.Run{}, nil, err
	}

	runs, err := runlog.Runs(folder)

	// It only adds to what womm says, so womm does without one that cannot be read. It is
	// read after the runs, so that it is never older than they are.
	last, _ := runlog.LastAttempt(folder)

	if _, none := errors.AsType[*runlog.NoRunError](err); none && last != nil && last.RunID == "" {
		advice := "Look at what it said, then run womm again"
		if last.Ended.IsZero() {
			advice = "If it is still going, wait and try again. Otherwise run womm again"
		}

		err = fmt.Errorf("no run of this working folder has kept any. The last one %s. %s", withoutLogs(last), advice)
	}

	if err != nil {
		return runlog.Run{}, nil, err
	}

	return runs[0], last, nil
}

// untilSignal does work that has to clean up when womm is told to stop, such as
// stopping git, which does not get the signals of a terminal. It says whether a
// signal came or the context ended. Before and after it a signal ends womm at
// once. None gets lost in between: once stop has returned, a signal has either
// reached the channel or ends womm.
func untilSignal(ctx context.Context, stop func(chan<- os.Signal), work func(context.Context) error) (interrupted bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)

	done := make(chan struct{})

	var watch sync.WaitGroup

	watch.Go(func() {
		select {
		case <-signals:
			cancel()
		case <-done:
		}
	})

	err = work(ctx)

	stop(signals)
	close(done)
	watch.Wait()

	return ctx.Err() != nil || len(signals) > 0, err
}

// openStorage opens the storage of the working folder that womm was started in.
func openStorage(ctx context.Context, process *Process) (*storage.Storage, error) {
	program, err := git.Find(ctx, process.Environ)
	if err != nil {
		return nil, err
	}

	repository, err := program.Discover(ctx, process.Dir)
	if err != nil {
		return nil, err
	}

	cacheDir, err := process.CacheDir()
	if err != nil {
		return nil, err
	}

	return storage.Open(cacheDir, repository)
}

func showRun(out *output, run runlog.Run, names []string, forTerminal bool) error {
	found, err := run.Commands()
	if err != nil {
		return ifRemoved(err)
	}

	reused, err := run.Reused()
	if err != nil {
		return ifRemoved(err)
	}

	commands, err := choose(found, reused, names)
	if err != nil {
		return err
	}

	// Without a heading only if what is shown is just what the name says.
	headings := len(names) == 0 || len(commands) > 1 || !isNamed(commands[0], names[0])

	for _, command := range commands {
		if err := showLog(out, run, command, headings, forTerminal); err != nil {
			return ifRemoved(err)
		}
	}

	return nil
}

// ifRemoved replaces the errors that mean that a log is gone which was there
// before. They give advice for someone who asked for a log that never was.
func ifRemoved(err error) error {
	_, removed := errors.AsType[*runlog.RemovedError](err)
	_, missing := errors.AsType[*runlog.NoLogError](err)

	if removed || missing {
		return errRemoved
	}

	return err
}

// choose returns the commands to show. A name is that of a check, or what womm
// calls a command elsewhere, such as "setup" and "before command 1", where the
// number can be left out to get them all.
func choose(found, reused []runlog.Command, names []string) ([]runlog.Command, error) {
	missing := slices.DeleteFunc(slices.Clone(reused), func(command runlog.Command) bool { return len(names) > 0 && !isNamed(command, names[0]) })
	if len(found) == 0 && len(missing) > 0 {
		return nil, reusedError(missing)
	}

	if len(found) == 0 {
		return nil, errNothingLogged
	}

	if len(names) == 0 {
		return found, nil
	}

	chosen := slices.DeleteFunc(slices.Clone(found), func(command runlog.Command) bool {
		return !isNamed(command, names[0]) && !strings.HasPrefix(command.String(), names[0]+" command ")
	})

	if len(chosen) == 0 && len(missing) > 0 {
		return nil, reusedError(missing)
	}

	if len(chosen) == 0 {
		return nil, unknownName(found, names[0])
	}

	return chosen, nil
}

func isNamed(command runlog.Command, name string) bool {
	return command == runlog.Check(name) || command.String() == name
}

func reusedError(checks []runlog.Command) error {
	return fmt.Errorf("the last run reused an earlier result, so it has no log of %s. To run every check again and get its log, run womm with `--fresh`", listed(checks))
}

func unknownName(found []runlog.Command, name string) error {
	if chars := []rune(name); len(chars) > longestName {
		name = string(chars[:longestName]) + "..."
	}

	return fmt.Errorf("the run has no log called %q. No command of that name started, `--only` left it out, or the logs of the run are being removed. Ask for one that has a log: %s", name, listed(found))
}

// listed names the first of the commands.
func listed(commands []runlog.Command) string {
	var list strings.Builder

	for i, command := range commands {
		if i == mostNames {
			_, _ = fmt.Fprintf(&list, " and %d more", len(commands)-i)

			break
		}

		if i > 0 {
			list.WriteString(", ")
		}

		list.WriteString(command.String())
	}

	return list.String()
}

func showLog(out *output, run runlog.Run, command runlog.Command, heading, forTerminal bool) error {
	log, err := run.Open(command)
	if err != nil {
		return err
	}
	defer log.Close() //nolint:errcheck // nothing was written to it

	if heading {
		if out.midLine {
			_, _ = io.WriteString(out, "\n")
		}

		_, _ = fmt.Fprintf(out, "==> %s <==\n", command)
	}

	return copyLog(out, log, command, forTerminal)
}

func copyLog(to io.Writer, log io.Reader, command runlog.Command, forTerminal bool) error {
	var err error

	if forTerminal {
		err = copyForTerminal(to, log)
	} else {
		_, err = io.Copy(to, log)
	}

	if err != nil {
		return fmt.Errorf("the log of %s could not be read to its end: %w. Make sure that its disk works, then try again", command, err)
	}

	return nil
}

// output keeps the first error of a writer, which tells it from an error in
// reading a log, and writes nothing more after it.
type output struct {
	to  io.Writer
	err error
	// midLine is true when the last thing written was not a line break.
	midLine bool
}

func (o *output) Write(block []byte) (int, error) {
	if o.err != nil {
		return 0, o.err
	}

	written, err := o.to.Write(block)
	if written > 0 {
		o.midLine = block[written-1] != '\n'
	}

	o.err = err

	return written, err
}
