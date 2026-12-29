package engine

import (
	"time"

	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// State says what happened to a command.
type State string

// The states of a command. All but Running are final.
const (
	// NotStarted means that womm could not start the command, and Err says why.
	// Without an Err, it is a check, because this package does not run them yet.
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
)

// Result is what happened to one command.
type Result struct {
	Command  runlog.Command
	Advisory bool
	State    State
	// By is set for a Blocked command only.
	By runlog.Command
	// ExitCode is -1 if the command did not end by itself.
	ExitCode int
	// Signal is the number of the signal that ended the command, or 0.
	Signal int
	// Started is zero if the command never ran.
	Started time.Time
	// Duration lasts until everything in the command's process group was gone, by
	// a clock that cannot be set.
	Duration time.Duration
	// Log is the path of the command's output, and empty if there is none.
	Log string
	// Output is the SHA-256, in hexadecimal, of all that a versions command wrote.
	// It is set only if the command passed.
	Output string
	// Err says what went wrong beyond an exit code and must be shown, whatever the
	// state: a process of the command may still be running.
	Err error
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

	// Interrupted is set when the run was stopped at any time before Run returned.
	Interrupted bool

	Started  time.Time
	Duration time.Duration
}

// Verdict is the result of a run as a whole. The zero value is none of them.
type Verdict string

// The verdicts, with the exit code that the build plan gives each.
const (
	// RunPassed means that every blocking check passed: 0.
	RunPassed Verdict = "passed"
	// RunFailed means that a blocking check, setup or before failed: 1.
	RunFailed Verdict = "failed"
	// CouldNotRun means that womm cannot say whether the checks pass: 4.
	CouldNotRun Verdict = "could not run"
	// RunInterrupted means that the run was stopped: 130.
	RunInterrupted Verdict = "interrupted"
)

// Verdict judges the run. An interruption comes before everything else, and a
// failure that womm saw before something that it could not find out. A record
// without a blocking check that passed is never RunPassed.
func (r *Record) Verdict() Verdict {
	if r.Interrupted {
		return RunInterrupted
	}

	failed, unknown, checked := false, false, false

	for i := range r.Versions {
		unknown = unknown || r.Versions[i].State != Passed
	}

	for _, results := range [][]Result{r.Setup, r.Before, r.Checks} {
		for i := range results {
			if results[i].Advisory {
				continue
			}

			unknown = unknown || results[i].State != Passed
			failed = failed || results[i].State == Failed || results[i].State == TimedOut
		}
	}

	for i := range r.Checks {
		checked = checked || !r.Checks[i].Advisory
	}

	switch {
	case failed:
		return RunFailed
	case unknown, !checked:
		return CouldNotRun
	default:
		return RunPassed
	}
}
