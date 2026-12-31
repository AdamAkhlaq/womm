package engine

import (
	"fmt"
	"slices"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// State says what happened to a command.
type State string

// The states of a command. All but Running, Restoring and Saving are final.
const (
	// NotStarted means that womm could not start the command, and Err says why.
	// Without an Err it is a check, and the Err of the Record says why.
	NotStarted State = "not started"
	// Running is only ever seen in Input.Progress.
	Running State = "running"
	Passed  State = "passed"
	// Failed means a wrong exit code or a signal, or that Err says more.
	Failed   State = "failed"
	TimedOut State = "timed out"
	// Blocked means that the command did not start because the one in By did not
	// pass.
	Blocked State = "blocked"
	// Interrupted means that the run was stopped before the command had passed,
	// whether or not it had started.
	Interrupted State = "interrupted"
	// Unverified is a check that did not fail by itself, but does not count: the
	// tracked files had changed when it ended or was to start, or womm could not
	// find out. The Record says which. Started is zero if the check never ran. With a
	// Cache it can be setup too, after which nothing else starts.
	Unverified State = "unverified"
	// SetupRestored means that setup did not run, because the Cache restored what an
	// earlier one had made, and counts like Passed. Started and Duration are those of
	// the restore and the verification after it, and there is no Log.
	SetupRestored State = "restored"
	// Restoring and Saving are only ever seen in Input.Progress, for setup.
	Restoring State = "restoring"
	Saving    State = "saving"
	// NotSelected is a check that Input.Only leaves out. Nobody is told about it, and
	// it says nothing about the project.
	NotSelected State = "not selected"
	// Reused is a check that did not run, because the pass in Reused counts for it. It
	// counts like Passed.
	Reused State = "reused"
)

// Result is what happened to one command.
type Result struct {
	Command  runlog.Command
	Advisory bool
	State    State
	// By is set for a Blocked command only.
	By runlog.Command
	// Reused is the pass that counts for a Reused check, and nil for everything else. When
	// and how long the check really ran is in it, and not in Started and Duration.
	Reused *passes.Record
	// ExitCode is -1 if the command did not end by itself.
	ExitCode int
	// Signal is the number of the signal that ended the command, or 0.
	Signal int
	// Started is zero if the command never ran, unless it is SetupRestored.
	Started time.Time
	// Duration is how long the command ran, up to when it ended or womm began to
	// stop it, as command.Result has it. Time the machine spent asleep counts, and
	// the wait for the rest of the process group does not.
	Duration time.Duration
	// Log is the path of the command's output, and empty if the command never ran,
	// even if an empty file was made for it.
	Log string
	// Output is the SHA-256, in hexadecimal, of all that a versions command wrote.
	// It is set only if the command passed.
	Output string
	// Err says what went wrong beyond an exit code and must be shown, whatever the
	// state: a process of the command may still be running.
	Err error
}

// good reports whether what follows the command may run. A Reused check without a pass is
// a fault in womm and never good.
func (r *Result) good() bool {
	if r.State == Reused {
		return r.Reused != nil && r.Reused.Passed
	}

	return r.State == Passed || r.State == SetupRestored
}

// Record is what happened in a run. Every command of the config has a Result, in
// the order of the config.
type Record struct {
	Versions []Result
	// Setup has one Result, or none if the config has no setup.
	Setup  []Result
	Before []Result
	Checks []Result
	After  []Result

	// Only has the checks that Input.Only names, each once and in the order of the
	// config. If it is not empty, this was a partial run, also when it left out no
	// check, and it says nothing about the project as a whole.
	Only []string

	// Cache is empty if Input has no Cache.
	Cache CacheRecord

	// Changed has what Verify said about the tracked files that had changed
	// before or during the checks, after which no check passed. ChangedBefore is set
	// if none had started, so that setup or before must have done it. It was setup if
	// that is Unverified.
	Changed       []cleancopy.Change
	ChangedBefore bool
	// Touched is what the versions commands changed. If it holds anything, Err is an
	// ErrTouched that says the same.
	Touched Touched
	// Fingerprints has what Input.Fingerprints returned, by the name of the check. It is
	// nil if nobody was asked, such as when a versions command did not pass.
	Fingerprints map[string]CheckFingerprint
	// PassWarnings say which passes could not be saved. They must be shown, and do not
	// affect the verdict.
	PassWarnings []error
	// Err means that womm itself failed during the checks, or while it verified the
	// files after setup, so that it cannot say that they pass. An ErrTouched or an
	// ErrNotBegun means that nothing ran after the versions commands. It also says when an
	// old pass of a check that did not pass may still be there.
	Err error
	// ChangedAtEnd has what Verify said about files that had changed only after
	// every check was verified, and Warning says why womm could not find out. Both
	// must be shown, and neither affects the verdict.
	ChangedAtEnd []cleancopy.Change
	Warning      error
	// Interrupted is set when the run was stopped at any time before Run returned.
	Interrupted bool

	Started time.Time
	// Duration leaves out time asleep, so that of a command can be longer.
	Duration time.Duration
}

// Selected returns the results of the checks that this run was to run, which are all
// of them unless it was partial.
func (r *Record) Selected() []Result {
	if len(r.Only) == 0 {
		return r.Checks
	}

	return slices.DeleteFunc(slices.Clone(r.Checks), func(result Result) bool { return result.State == NotSelected })
}

// selectOnly leaves out every check that is neither named nor needed by one that is
// selected. If there is no check of a name, Err says so.
func (r *Record) selectOnly(checks []config.Check, names []string) {
	selected := make([]bool, len(checks))

	for next := slices.Clone(names); len(next) > 0; next = next[1:] {
		i := indexOf(checks, next[0])
		if i < 0 {
			r.Err = fmt.Errorf("womm was to run the check %q, which womm.yml does not have, so it ran nothing. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", next[0])

			break
		}

		if !selected[i] {
			selected[i] = true
			next = append(next, checks[i].Needs...)
		}
	}

	for i := range checks {
		if slices.Contains(names, checks[i].Name) {
			r.Only = append(r.Only, checks[i].Name)
		}

		if !selected[i] {
			r.Checks[i].State = NotSelected
		}
	}
}

// Verdict is the result of a run as a whole. The zero value is none of them.
type Verdict string

// The verdicts, with the exit code that the build plan gives each.
const (
	// RunPassed means that every blocking check passed: 0.
	RunPassed Verdict = "passed"
	// SelectedPassed is what RunPassed is for a partial run: of the checks that were
	// selected, every blocking one passed: 0. Nothing may be marked for it.
	SelectedPassed Verdict = "selected checks passed"
	// RunFailed means that a blocking check, setup or before failed: 1.
	RunFailed Verdict = "failed"
	// CouldNotRun means that womm cannot say whether the checks pass: 4.
	CouldNotRun Verdict = "could not run"
	// RunInterrupted means that the run was stopped: 130.
	RunInterrupted Verdict = "interrupted"
)

// Verdict judges the run. An interruption comes before everything else, and a
// failure that womm saw before something that it could not find out. A record
// without a blocking check that passed or was reused is never RunPassed, and neither is a partial
// one. A nil record panics.
func (r *Record) Verdict() Verdict {
	if r.Interrupted {
		return RunInterrupted
	}

	failed, unknown, checked := false, r.Err != nil, false
	selected := r.Selected()

	for i := range r.Versions {
		unknown = unknown || r.Versions[i].State != Passed
	}

	for _, results := range [][]Result{r.Setup, r.Before, selected} {
		for i := range results {
			if results[i].Advisory {
				continue
			}

			unknown = unknown || !results[i].good()
			failed = failed || results[i].State == Failed || results[i].State == TimedOut ||
				results[i].State == Unverified && len(r.Changed) > 0
		}
	}

	for i := range selected {
		checked = checked || !selected[i].Advisory
	}

	partial := len(r.Only) > 0
	if partial && !checked {
		// No check can show these, as a blocking one does in any other run.
		failed = failed || len(r.Changed) > 0
		unknown = unknown || len(selected) == 0 || slices.ContainsFunc(selected, func(result Result) bool { return result.State == NotStarted })
	}

	switch {
	case failed:
		return RunFailed
	case unknown, !checked && !partial:
		return CouldNotRun
	case partial:
		return SelectedPassed
	default:
		return RunPassed
	}
}
