package run

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

// Outcome is what came of testing a Subject. ExitCode judges it, and Record alone
// does not.
type Outcome struct {
	// RunID is also the name of the run's logs. It is empty if womm did not get that
	// far. There are no logs of that name if they could not be started.
	RunID string
	// Record says what happened to each command. It is nil if none was to run.
	Record *engine.Record
	// Err is why there is no Record, or why the one that there is does not count.
	Err error
	// Warnings are to be shown, in this order, and do not change the exit code.
	Warnings []error
	// Kept says what became of a clean copy that was to stay. It is nil if none was.
	Kept *Kept
	// ToldOfLeft is set if one of the Warnings says that something could not be removed
	// from the path of the clean copy.
	ToldOfLeft bool

	copyPath string
	// oldCopy is why something that an earlier run left is still at the copy's path.
	oldCopy error
}

// Kept is what was at the path of a clean copy when the run was over. If that is the
// copy, it holds the `copy` files, and the next run in the working folder removes it.
type Kept struct {
	Path string
	// Is is empty if womm could not find out, and Err then says why.
	Is  cleancopy.Identity
	Err error
}

// PrintedError is a warning with what git, or a filter that git started, printed while
// it wrote the files of a clean copy and succeeded. womm does not judge it.
type PrintedError struct {
	Text string
}

func (e *PrintedError) Error() string {
	return "git or one of its filters printed this while womm made the clean copy, and git reported no failure:\n  " + strings.ReplaceAll(e.Text, "\n", "\n  ")
}

// ExitCode returns the exit code for the whole run.
func (o *Outcome) ExitCode() int {
	if o.Err != nil || o.Record == nil {
		return ExitCode(o.Err)
	}

	switch o.Record.Verdict() {
	case engine.RunPassed, engine.SelectedPassed:
		return ExitPassed
	case engine.RunFailed:
		return ExitFailed
	case engine.RunInterrupted:
		return ExitInterrupted
	default:
		return ExitCouldNotRun
	}
}

func (o *Outcome) warn(err error) {
	if err != nil {
		o.Warnings = append(o.Warnings, err)
	}
}

func (o *Outcome) warnOfLeft(err error) {
	o.warn(err)
	o.ToldOfLeft = o.ToldOfLeft || err != nil
}

// warnOfPrinted says the same only once if womm had to make a second copy.
func (o *Outcome) warnOfPrinted(text string) {
	text = strings.TrimRight(text, " \n")
	if text == "" || slices.ContainsFunc(o.Warnings, func(err error) bool {
		said, ok := errors.AsType[*PrintedError](err)

		return ok && said.Text == text
	}) {
		return
	}

	o.warn(&PrintedError{text})
}

// all has every error that the outcome tells of besides Err.
func (o *Outcome) all() error {
	all := slices.Clone(o.Warnings)

	if o.Record != nil {
		all = append(all, o.Record.Err, o.Record.Warning)
		all = append(all, o.Record.Cache.Warnings...)

		for _, results := range [][]engine.Result{o.Record.Versions, o.Record.Setup, o.Record.Before, o.Record.Checks, o.Record.After} {
			for i := range results {
				all = append(all, results[i].Err)
			}
		}

		for name := range o.Record.Fingerprints {
			each := o.Record.Fingerprints[name]
			_, err := each.Get()
			all = append(all, err)
		}
	}

	return errors.Join(all...)
}

// leftRunning reports whether something that the run started may still be running.
func (o *Outcome) leftRunning() bool { return stillRuns(errors.Join(o.Err, o.all())) }

// stillRuns reports whether an error says that something may still be running. After a
// panic nobody knows.
func stillRuns(err error) bool {
	_, panicked := errors.AsType[*schedule.PanicError](err)

	return panicked || errors.Is(err, git.ErrStillRunning) || errors.Is(err, command.ErrStillRunning)
}

// conclude sets Err. No result counts if a git command may still be running,
// wherever that is said, because it can write into the copy at any time.
func (o *Outcome) conclude(err error) {
	o.Err = err

	if !errors.Is(err, git.ErrStillRunning) {
		if !errors.Is(o.all(), git.ErrStillRunning) {
			return
		}

		err = errors.Join(err, git.ErrStillRunning)
	}

	o.Err = fmt.Errorf("%w\nWhat is still running may write into womm's clean copy at %q, also during the next run. Stop it before you run womm again", err, o.copyPath)
}
