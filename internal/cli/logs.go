package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const logsHelpText = `womm logs - show the output of the last run in this folder

Usage:
  womm logs [--raw]          show the output of every command
  womm logs [--raw] <name>   show the output of one check, or of setup,
                             versions, before or after

A run that is still going is shown as far as it has got.

The output may hold secrets: nothing is removed from it. In a file or a pipe it
is exactly what the commands wrote. On a terminal, colours and cursor movements
are left out, and other control characters are shown and not obeyed. With --raw
a terminal gets exactly what the commands wrote too.
`

var errNothingLogged = errors.New("the last run has no logs. If it is still going, wait for its first command to start and try again. Otherwise it ended before that, so run womm again")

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

	out := &output{to: process.Stdout}

	run, err := lastRun(ctx, process)
	if err == nil {
		err = showRun(out, run, names, process.Terminal && !*raw)
	}

	switch {
	case out.err != nil:
		return outputError(process.Stderr, out.err)
	case errors.Is(err, context.Canceled):
		return exitInterrupted
	case err != nil:
		_, _ = fmt.Fprintf(process.Stderr, "womm: could not show the logs: %v.\n", err)

		return exitCouldNotRun
	}

	return exitOK
}

// lastRun returns the most recent run of the working folder. The error is
// context.Canceled if womm was told to stop meanwhile. Afterwards a signal ends
// womm at once again, which matters when it waits for a reader that is slow.
func lastRun(ctx context.Context, process *Process) (runlog.Run, error) {
	// Git does not get the signals of a terminal, so it has to be stopped.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer stop()

	store, err := openStorage(ctx, process)
	if ctx.Err() != nil {
		return runlog.Run{}, ctx.Err()
	}

	if err != nil {
		return runlog.Run{}, err
	}

	folder, err := store.LogsDir()
	if err != nil {
		return runlog.Run{}, err
	}

	runs, err := runlog.Runs(folder)
	if err != nil {
		return runlog.Run{}, err
	}

	return runs[0], nil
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
	commands, err := choose(run, names)
	if err != nil {
		return err
	}

	headings := len(names) == 0 || len(commands) > 1

	for _, command := range commands {
		if err := showLog(out, run, command, headings, forTerminal); err != nil {
			return err
		}
	}

	return nil
}

// choose returns the commands to show. A name is that of a check, or what womm
// calls a command elsewhere, such as "setup" and "before command 1", where the
// number can be left out to get them all.
func choose(run runlog.Run, names []string) ([]runlog.Command, error) {
	found, err := run.Commands()
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, errNothingLogged
	}

	if len(names) == 0 {
		return found, nil
	}

	check := runlog.Check(names[0])
	chosen := slices.DeleteFunc(slices.Clone(found), func(command runlog.Command) bool {
		return command != check && command.String() != names[0] && !strings.HasPrefix(command.String(), names[0]+" command ")
	})

	if len(chosen) == 0 {
		return nil, &runlog.NoLogError{Command: check, Found: found}
	}

	return chosen, nil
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
