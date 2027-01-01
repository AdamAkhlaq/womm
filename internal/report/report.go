// Package report makes the text of the pull request comment from a finished run. It asks
// nobody, reads only the run's logs, and posts nothing.
// See docs/decisions/2027-01-01-filling-in-the-comment.md.
package report

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/comment"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/marking"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

// mostOutput is how many bytes of output are kept for one comment. Each log is cut to its
// end before that, but a run can have many.
const mostOutput = 64 << 20

// Run is a run that ended with exit code 0 or 1, and what became of its mark.
type Run struct {
	Subject *run.Subject
	Outcome *run.Outcome
	Mark    *marking.Result
	// Account is the GitHub account that posts the comment. The Mark has none if the commit
	// is behind its base, because nobody was asked then.
	Account string
	// Version is that of the running womm.
	Version string
}

// Logs are those of the run. A runlog.Run has them.
type Logs interface {
	RawEnd(command runlog.Command) (output []byte, earlier bool, err error)
}

// Text returns the comment without the hidden line by which womm finds it. The cleaner and
// the names of the files that it could not read are those of Subject.Cleaner.
//
// The warnings are about logs that could not be read, and are for the terminal. The comment
// says in their place that the output is missing. With an error there is no comment: this is
// no run that one may be posted for, or its parts contradict each other.
func Text(of *Run, logs Logs, cleaner *clean.Cleaner, unreadable []string) (text string, warnings []error, err error) {
	return write(of, logs, cleaner, unreadable, mostOutput)
}

func write(of *Run, logs Logs, cleaner *clean.Cleaner, unreadable []string, most int) (text string, warnings []error, err error) {
	filled, commands, err := fill(of)
	if err != nil {
		return "", nil, fault(err)
	}

	filled.Unreadable = unreadable
	warnings = addOutput(filled, commands, logs, most)

	if text, err = comment.Text(filled, cleaner); err != nil {
		return "", warnings, fault(err)
	}

	return text, warnings, nil
}

func fault(err error) error {
	return fmt.Errorf("womm did not write a comment for the pull request: %w. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", err)
}

// fill returns all but the output, and the command of each row.
func fill(of *Run) (*comment.Report, []runlog.Command, error) {
	subject, outcome := of.Subject, of.Outcome
	code, record := outcome.ExitCode(), outcome.Record

	switch {
	case code != run.ExitPassed && code != run.ExitFailed:
		return nil, nil, fmt.Errorf("the run ended with exit code %d", code)
	case len(record.Only) > 0:
		return nil, nil, errors.New("the run was for selected checks only")
	case of.Mark == nil:
		return nil, nil, errors.New("nobody tried to mark the commit")
	case of.Account == "":
		return nil, nil, errors.New("there is no account")
	}

	filled := &comment.Report{
		Commit: subject.Decision.Head.Commit, Passed: code == run.ExitPassed, Changed: len(record.Changed) > 0,
		Started: record.Started, Took: record.Duration, Version: of.Version, Account: of.Account,
		Excerpts: comment.Excerpts(subject.Config.Comment.Excerpts),
	}

	switch subject.Snapshot.Kind {
	case snapshot.Exact:
	case snapshot.Merged:
		filled.Base = &comment.Base{Branch: subject.Decision.Base, Commit: subject.Snapshot.Base}
	default:
		return nil, nil, fmt.Errorf("the run tested neither a commit nor a merge result, but %q", subject.Snapshot.Kind)
	}

	if err := addMark(filled, of.Mark); err != nil {
		return nil, nil, err
	}

	var commands []runlog.Command

	// The comment itself leaves out what is not worth a row.
	results := slices.Concat(record.Versions, record.Setup, record.Before, record.Checks, record.After)
	for i := range results {
		row, err := newRow(&results[i])
		if err != nil {
			return nil, nil, err
		}

		filled.Rows, commands = append(filled.Rows, row), append(commands, results[i].Command)
	}

	return filled, commands, nil
}

var states = map[marking.Mark]comment.MarkState{
	marking.Marked: comment.MarkedPassed, marking.MarkedFailed: comment.MarkedFailed, marking.Behind: comment.Behind,
	marking.PassGone: comment.PassGone, marking.Refused: comment.Refused, marking.Unreachable: comment.Unreachable, marking.Unknown: comment.Unknown,
}

func addMark(filled *comment.Report, result *marking.Result) error {
	state, known := states[result.Mark]

	switch {
	case result.Stopped != nil:
		return errors.New("womm was told to stop")
	case !known:
		return fmt.Errorf("the mark %q is not one to report", result.Mark)
	case result.MaybeDone:
		// An earlier try may have reached GitHub, whatever the reason was not to try again.
		state = comment.Unknown
	}

	filled.Mark.State = state
	if result.Err != nil {
		filled.Mark.Detail = result.Err.Error()
	}

	if older := result.Older; older != nil {
		filled.Warnings = append(filled.Warnings, fmt.Sprintf("GitHub still shows this commit as passed, posted by %s. This run contradicts that.", older.Creator))
	}

	return nil
}

func newRow(result *engine.Result) (comment.Row, error) {
	row := comment.Row{
		Name: nameOf(result.Command), Kind: kindOf(result.Command), Advisory: result.Advisory, Took: result.Duration,
		// It is -1 for a command that did not end by itself.
		ExitCode: max(result.ExitCode, 0), Signal: result.Signal,
	}

	switch result.State {
	case engine.Passed:
		row.State = comment.Passed
	case engine.Failed:
		row.State = comment.Failed
	case engine.TimedOut:
		row.State = comment.TimedOut
	case engine.NotStarted:
		row.State = comment.NotStarted
	case engine.Unverified:
		row.State = comment.Unverified
	case engine.Blocked:
		row.State, row.BlockedBy = comment.Blocked, nameOf(result.By)
	case engine.SetupRestored:
		// How long the setup took that was saved, and when, is not known. Duration is how
		// long it took to restore it.
		row.State, row.Reused, row.Took = comment.Passed, true, 0
	case engine.Reused:
		if result.Reused == nil {
			return comment.Row{}, fmt.Errorf("%s is given as reused without the result", row.Name)
		}

		row.State, row.Reused, row.NoOutput = comment.Passed, true, true
		row.Ran, row.Took = result.Reused.Started, result.Reused.Took

		if !result.Reused.Passed {
			row.State = comment.Failed
		}
	case engine.Running, engine.Interrupted, engine.Restoring, engine.Saving, engine.NotSelected:
		return comment.Row{}, fmt.Errorf("%s is given as %s", row.Name, result.State)
	default:
		return comment.Row{}, fmt.Errorf("the state %q of %s is not known", result.State, row.Name)
	}

	return row, nil
}

// nameOf returns what the summary and `womm logs` call a command.
func nameOf(command runlog.Command) string {
	if name, ok := strings.CutPrefix(command.String(), "check "); ok {
		return strings.Trim(name, `"`)
	}

	return command.String()
}

func kindOf(command runlog.Command) comment.Kind {
	kind, _, _ := strings.Cut(command.String(), " ")

	return comment.Kind(kind)
}

// addOutput reads the logs that the comment shows something of, and those that a run failed
// for first. It returns why any could not be read.
func addOutput(filled *comment.Report, commands []runlog.Command, logs Logs, most int) []error {
	var warnings []error

	for _, advisory := range []bool{false, true} {
		for i := range filled.Rows {
			row := &filled.Rows[i]
			if row.Advisory != advisory || row.NoOutput || !filled.Shows(row) {
				continue
			}

			if most <= 0 {
				row.Gap = comment.TooMuch

				continue
			}

			output, earlier, err := logs.RawEnd(commands[i])

			_, noLog := errors.AsType[*runlog.NoLogError](err)
			_, removed := errors.AsType[*runlog.RemovedError](err)

			switch {
			case noLog || removed:
				row.NoOutput = true
			case err != nil:
				row.Gap = comment.Unreadable

				warnings = append(warnings, fmt.Errorf("the output of %s is missing in the comment: %w", row.Name, err))
			default:
				// RawEnd returns the end of a much larger piece of memory.
				row.Output, row.Earlier = bytes.Clone(output), earlier
				most -= len(output)
			}
		}
	}

	return warnings
}
