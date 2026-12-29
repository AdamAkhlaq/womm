package cli

import (
	"context"
	"errors"
	"flag"
	"strings"
	"sync"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/run"
)

var (
	errTwice   = errors.New("the flag is given twice. Give it once")
	errNoValue = errors.New("the flag takes no value. Give it alone")
	errBase    = errors.New("give the name of a branch, as in `--base main`, or `--base none` to test the commit exactly as it is")
)

// runFlags are the flags of a run.
type runFlags struct {
	noMark bool
	// base is nil if the flag was not given.
	base *string
}

func (f *runFlags) addTo(flags *flag.FlagSet) {
	onOff(flags, "no-mark", &f.noMark)
	flags.Func("base", "", func(value string) error {
		switch {
		case f.base != nil:
			return errTwice
		case value == "", strings.HasPrefix(value, "-"):
			return errBase
		}

		f.base = &value

		return nil
	})
}

// onOff adds a flag without a value that may be given once.
func onOff(flags *flag.FlagSet, name string, given *bool) {
	flags.BoolFunc(name, "", func(value string) error {
		switch {
		case *given:
			return errTwice
		case value != "true":
			return errNoValue
		}

		*given = true

		return nil
	})
}

// runChecks tests the last commit and returns the exit code of the run.
func runChecks(ctx context.Context, flags *runFlags, process *Process) int {
	if !flags.noMark {
		report(process.Stderr, "this build cannot mark a commit yet, so nothing was run. Use `womm --no-mark` to run the checks without marking.\n")

		return exitUsage
	}

	cacheDir, err := process.CacheDir()
	if err != nil {
		report(process.Stderr, "%s.\n", sentence(err))

		return exitCouldNotRun
	}

	ctx, stopNow, end := process.Stops(ctx)
	ended := make(chan struct{})

	// What is printed during the run is printed on the side, because a reader or a
	// terminal that takes nothing must not keep womm from stopping.
	var printing sync.WaitGroup

	printing.Go(func() { sayStopping(ctx, stopNow, ended, process.Stderr) })

	summary := &summary{out: &output{to: process.Stdout}}

	subject, err := run.Choose(ctx, &run.Options{
		Dir: process.Dir, Environ: process.Environ, CacheDir: cacheDir, Base: flags.base, Version: currentVersion(), StopNow: stopNow,
	})

	outcome := &run.Outcome{Err: err}
	if err == nil {
		summary.subject = subject
		outcome = test(ctx, subject)
	}

	// From here on nothing has to be put away, and a signal may end womm.
	close(ended)
	end()
	printing.Wait()

	code := outcome.ExitCode()
	if ctx.Err() != nil {
		code = exitInterrupted
	}

	warn(process.Stderr, subject, outcome)

	// One that says no more than that womm was told to stop is not shown.
	if err := outcome.Err; err != nil && (!errors.Is(err, git.ErrStopped) || errors.Is(err, git.ErrStillRunning)) {
		report(process.Stderr, "%s.\n", sentence(err))
	}

	if code == exitInterrupted {
		report(process.Stderr, "stopped (%v), so no result counts. Run womm again to start over.\n", context.Cause(ctx))
	}

	if outcome.Record != nil {
		summary.verdict(outcome.Record, code)
	}

	// The exit code is about the checks, whoever reads the summary.
	if summary.out.err != nil && !errors.Is(summary.out.err, syscall.EPIPE) {
		report(process.Stderr, "could not write all of the summary: %v. Check where the output is being sent. The exit code still says how the run ended.\n", summary.out.err)
	}

	return code
}

// test tests the subject and gives up its lock, also after a panic.
func test(ctx context.Context, subject *run.Subject) (outcome *run.Outcome) {
	defer func() {
		if err := subject.Release(); err != nil && outcome != nil {
			outcome.Warnings = append(outcome.Warnings, err)
		}
	}()

	return subject.Test(ctx, &run.TestOptions{})
}

// sentence returns the text of an error for a sentence that goes on, because what
// git printed can end with a full stop of its own.
func sentence(err error) string {
	return strings.TrimRight(err.Error(), ".\n")
}
