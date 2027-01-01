package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/run"
)

var (
	errTwice = errors.New("the flag is given twice. Give it once")
	errBase  = errors.New("give the name of a branch, as in `--base main`, or `--base none` to test the commit exactly as it is")
	errOnly  = errors.New("give the name of a check, as in `--only unit`. For several checks, give the flag several times")
)

// runFlags are the flags of a run.
type runFlags struct {
	noMark, wip, keep, json bool
	// base is nil if the flag was not given.
	base *string
	// only has the names of checks that were given, each once.
	only []string
}

func (f *runFlags) addTo(flags *flag.FlagSet) {
	onOff(flags, "no-mark", &f.noMark)
	onOff(flags, "wip", &f.wip)
	onOff(flags, "keep", &f.keep)
	onOff(flags, "json", &f.json)
	flags.Func("base", errBase.Error(), func(value string) error {
		switch {
		case f.base != nil:
			return errTwice
		case value == "", strings.HasPrefix(value, "-"):
			return errBase
		}

		f.base = &value

		return nil
	})
	flags.Func("only", errOnly.Error(), func(value string) error {
		if value == "" || strings.HasPrefix(value, "-") {
			return errOnly
		}

		if !slices.Contains(f.only, value) {
			f.only = append(f.only, value)
		}

		return nil
	})
}

// onOff adds a flag without a value that may be given once.
func onOff(flags *flag.FlagSet, name string, given *bool) {
	flags.BoolFunc(name, "", func(string) error {
		if *given {
			return errTwice
		}

		*given = true

		return nil
	})
}

// finished is how a run ended.
type finished struct {
	// subject is nil if womm did not get as far as to know what to test.
	subject *run.Subject
	outcome *run.Outcome
	// cause is why womm was told to stop, or nil.
	cause error
	code  int
	left  *left
	// only has the checks that --only named, and wip says that --wip was given. Both
	// are set for the object alone.
	only []string
	wip  bool
	// marker is nil for a run that is not to mark its commit.
	marker *marker
}

// runChecks tests the last commit, or the working files, and returns the exit code of the run.
func runChecks(ctx context.Context, flags *runFlags, process *Process) int {
	if flags.json {
		return runForScript(ctx, flags, process)
	}

	return conduct(ctx, flags, process, process.Stdout).code
}

// conduct does a run, and tells the user about it as it goes on and at its end.
func conduct(ctx context.Context, flags *runFlags, process *Process, text io.Writer) finished {
	marker, err := newMarker(flags, process.Environ)
	if err != nil {
		return notBegun(process, err, exitUsage)
	}

	cacheDir, err := process.CacheDir()
	if err != nil {
		return notBegun(process, err, exitCouldNotRun)
	}

	ctx, stopNow, end := process.Stops(ctx)
	ended := make(chan struct{})

	// What is printed during the run is printed on the side, because a reader or a
	// terminal that takes nothing must not keep womm from stopping.
	var printing sync.WaitGroup

	text, messages := asOne(text, process.Stderr)

	screen, endScreen := newScreen(process, text, flags.json)
	defer endScreen()

	stdout, stderr := screen.above(text), screen.aboveToo(messages)
	said := make(chan struct{})

	printing.Go(func() { sayStopping(ctx, stopNow, ended, said, stderr) })

	summary := &summary{out: &output{to: stdout}, screen: screen, inWords: needsWords(process.Environ), now: time.Now(), marker: marker}

	subject, err := run.Choose(ctx, &run.Options{
		Dir: process.Dir, Environ: process.Environ, CacheDir: cacheDir, Base: flags.base, WorkInProgress: flags.wip, Only: flags.only,
		Marks: marker != nil, Version: currentVersion(), StopNow: stopNow,
	})
	if _, ok := errors.AsType[*github.RepositoryError](err); ok {
		err = fmt.Errorf("%w. `womm --no-mark` runs the checks without one", err)
	}

	outcome := &run.Outcome{Err: err}
	if err == nil {
		summary.subject = subject
		// With this much room the engine never drops a result, even if all commands
		// have to run once more after a restore.
		progress := make(chan engine.Result, 2*(2*countCommands(subject.Config)+2))
		tested := make(chan *run.Outcome, 1)
		posting := make(chan string, 1)

		printing.Go(func() {
			summary.header()
			summary.watch(progress)

			summary.results(ctx, <-tested, said)

			for line := range posting {
				summary.print("%s\n", line)
			}
		})

		outcome = test(ctx, subject, &run.TestOptions{Keep: flags.keep, Progress: progress}, func(outcome *run.Outcome) {
			close(progress)
			tested <- outcome

			marker.post(ctx, stopNow, subject, outcome, posting)
		})
	}

	// From here on nothing has to be put away, and a signal may end womm.
	close(ended)
	end()
	printing.Wait()

	code := marker.code(ctx, outcome)

	for _, each := range slices.Concat(notices(subject, outcome), marker.notices(subject, code)) {
		each.report(process.Stderr)
	}

	reportEnd(process.Stderr, outcome.Err, context.Cause(ctx), marker.reached())

	if outcome.Record != nil {
		summary.verdict(outcome.Record, code)
	}

	left := lookAtCopy(ctx, process, subject, outcome)
	summary.kept(process.Stderr, flags.keep, left)

	// The exit code is about the checks, whoever reads the summary.
	if summary.out.err != nil && !errors.Is(summary.out.err, syscall.EPIPE) {
		report(process.Stderr, "could not write all of the summary: %v. Check where the output is being sent. The exit code still says how the run ended.\n", summary.out.err)
	}

	return finished{subject: subject, outcome: outcome, cause: context.Cause(ctx), code: code, left: left, marker: marker}
}

// notBegun is for a run that cannot even look at the project.
func notBegun(process *Process, err error, code int) finished {
	report(process.Stderr, "%s\n", sentence(err))

	return finished{outcome: &run.Outcome{Err: err}, code: code, left: &left{}}
}

// test tests the subject and gives up its lock, also after a panic. It calls tested while the
// lock is still held and signals are still caught, and no command runs any more. That must
// not wait for anything that is printed.
func test(ctx context.Context, subject *run.Subject, options *run.TestOptions, tested func(*run.Outcome)) (outcome *run.Outcome) {
	defer func() { release(subject, outcome) }()

	outcome = subject.Test(ctx, options)
	tested(outcome)

	// The lock is held until then, so nothing here may wait for what is printed.
	if err := subject.RemoveExpired(ctx); err != nil {
		outcome.Warnings = append(outcome.Warnings, err)
	}

	return outcome
}

// release gives up a lock. The outcome is nil after a panic.
func release(lock interface{ Release() error }, outcome *run.Outcome) {
	if err := lock.Release(); err != nil && outcome != nil {
		outcome.Warnings = append(outcome.Warnings, err)
	}
}

// reportEnd says why a run came to no result, if it did not. The cause is why womm
// was told to stop, or nil. An error that says no more than that is not shown. Posted is set
// if GitHub has the result or may have it.
func reportEnd(stderr io.Writer, err, cause error, posted bool) {
	if err != nil && !cameFromStop(err) {
		report(stderr, "%s\n", sentence(err))
	}

	switch {
	case cause != nil && posted:
		report(stderr, "stopped (%v) when the checks were over and the result was on its way to GitHub. The summary says what became of it.\n", cause)
	case cause != nil:
		report(stderr, "stopped (%v), so no result counts. Run womm again to start over.\n", cause)
	}
}

// cameFromStop reports whether an error came from the stop and needs no showing.
func cameFromStop(err error) bool {
	return errors.Is(err, git.ErrStopped) && !errors.Is(err, git.ErrStillRunning)
}

// sentence returns the text of an error with one full stop at its end, or none after
// a question. What git printed can end with one of its own.
func sentence(err error) string {
	text := strings.TrimRight(err.Error(), ".\n")
	if strings.HasSuffix(text, "?") {
		return text
	}

	return text + "."
}
