package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

// excerptLines is how many lines of a failed command's log are shown.
const excerptLines = 40

func (s *summary) header() {
	decision, tested := s.subject.Decision, &s.subject.Snapshot

	name := short(decision.Head.Commit)
	if decision.Head.Branch != "" {
		name = decision.Head.Branch + " @ " + name
	}

	from := decision.Base + " @ " + short(tested.Base)

	switch {
	case isWIP(s.subject) && tested.OwnFiles:
		name += "  (your files are those of the commit)"
	case isWIP(s.subject):
		name += ", with your files as they are now"
	case !decision.Exact() && tested.OwnFiles:
		name += "  (contains " + from + ")"
	case !decision.Exact():
		name += ", merged with " + from
	case decision.Reason != base.ReasonOnBase:
		name += "  (" + string(decision.Reason) + ")"
	}

	s.print("womm  %s\n\n", name)
}

// watch follows the commands with the time of the screen.
func (s *summary) watch(progress <-chan engine.Result) {
	ticks, end := s.screen.ticks()
	defer end()

	s.follow(progress, ticks)
}

// follow shows how the commands go on, until the channel is closed.
func (s *summary) follow(progress <-chan engine.Result, ticks <-chan time.Time) {
	defer s.screen.end()

	for {
		select {
		case result, more := <-progress:
			if !more {
				return
			}

			s.progress(&result)
		case <-ticks:
			s.screen.tick()
		}
	}
}

// progress prints a line when a command is over. When one starts it draws a live line, or
// prints a line too if there are none.
func (s *summary) progress(result *engine.Result) {
	name := label(result.Command)

	var (
		what  string
		going *liveLine
	)

	switch result.State {
	case engine.Running:
		what, going = " started", &liveLine{began: result.Started}
	case engine.Restoring:
		what, going = " is being restored from an earlier run", &liveLine{what: ", being restored from an earlier run"}
	case engine.Saving:
		what, going = " is being saved for later runs", &liveLine{what: ", being saved for later runs"}
	case engine.SetupRestored:
		what = " reused"
	default:
		what = ": " + describe(result, s.now)
		if !result.Started.IsZero() {
			what = " ended" + what
		}
	}

	if s.restoring && result.State == engine.NotStarted {
		what = " could not be reused, so womm begins again"
		s.again = true
	}

	s.restoring = result.State == engine.Restoring
	if s.restoring && s.again {
		return
	}

	line := fmt.Sprintf("  %s%s\n", name, what)

	if going != nil {
		going.name, going.line = name, line
		if s.screen.begin(*going) {
			return
		}
	}

	s.screen.finish(name)
	s.print("%s", line)
}

// results prints what commands does in one piece, because a message can come at any time
// until the run has ended. Only if both streams lead to one pipe that is full can the message
// still come in the middle. After a stop, this waits until the run has ended, so that all that
// womm says about stopping comes first.
func (s *summary) results(ctx context.Context, outcome *run.Outcome, said <-chan struct{}) {
	if outcome.Record == nil {
		return
	}

	if ctx.Err() != nil {
		<-said
	}

	var text strings.Builder

	whole := *s
	whole.out = &output{to: &text}
	whole.commands(outcome)

	_, _ = io.WriteString(s.out, text.String())
}

// commands prints a line for every command, in the order of the config, and then
// what explains a failure.
func (s *summary) commands(outcome *run.Outcome) {
	record := outcome.Record
	results := all(record)
	width := 0

	for i := range results {
		width = max(width, len(label(results[i].Command)))
	}

	s.print("\n")

	for i := range results {
		result := &results[i]
		s.print("  %s %-*s   %s\n", markOf(result, i >= len(results)-len(record.After)).text(s.inWords), width, label(result.Command), describe(result, s.now))
	}

	if len(record.Changed) > 0 {
		when := "during the checks, so no check that was running counts"
		if record.ChangedBefore {
			when = "before the first check, so none was started"
		}

		s.print("\nThe clean copy no longer matched %s %s:\n  %s\n", source(s.subject), when, indented(record.Changed))

		s.print("%s", adviceOnLoss(record.Changed, s.subject.Config))
	}

	if reason := record.Cache.NotRestored; reason != "" {
		s.print("\nsetup was not reused: %s\n", sentence(errors.New(reason)))
	}

	if reason := record.Cache.NotSaved; reason != "" {
		s.print("\nsetup was not saved for later runs: %s\n", sentence(errors.New(reason)))
	}

	for i := range results {
		if failed(&results[i]) && !results[i].Advisory && results[i].Log != "" {
			s.excerpt(outcome.RunID, results[i].Command)
		}
	}

	s.print("\n")
}

// isWIP reports whether the working files were tested, and not a commit.
func isWIP(subject *run.Subject) bool { return subject.Snapshot.Kind == snapshot.WorkInProgress }

// source says what the clean copy was made from.
func source(subject *run.Subject) string {
	if isWIP(subject) {
		return "the files that womm took in"
	}

	return "the commit"
}

// adviceOnLoss returns a line about the `copy` files if the clean copy is gone and
// held any, and otherwise nothing.
func adviceOnLoss(changed []cleancopy.Change, settings *config.Config) string {
	if !isLost(changed) || len(settings.Copy) == 0 {
		return ""
	}

	return "If a command moved the copy, it still holds the `copy` files where it is now, and womm does not remove it. Look for it and delete it.\n"
}

// problemOf returns the error of a record, with that line if the clean copy was gone
// after the versions commands.
func problemOf(record *engine.Record, subject *run.Subject) error {
	if !isLost(record.Touched.Changes) {
		return record.Err
	}

	advice := adviceOnLoss(record.Touched.Changes, subject.Config)
	if advice == "" {
		return record.Err
	}

	return fmt.Errorf("%w.\n%s", record.Err, strings.TrimSuffix(advice, ".\n"))
}

// isLost reports whether the whole clean copy is gone, which is then the only change.
func isLost(changed []cleancopy.Change) bool {
	return len(changed) == 1 && changed[0].Kind == cleancopy.RemovedOrReplaced
}

// indented returns the lines of the changes as they stand below a heading.
func indented(changed []cleancopy.Change) string {
	return strings.Join(cleancopy.Lines(changed), "\n  ")
}

// excerpt prints the end of a command's log.
func (s *summary) excerpt(runID string, command runlog.Command) {
	name := label(command)

	end, err := s.tail(runID, command)
	if err != nil {
		s.print("\n%s: its output could not be shown: %s\n", name, sentence(err))

		return
	}

	switch shown := len(end.Lines); {
	case end.Total == 0:
		s.print("\n%s printed nothing.\n", name)

		return
	case shown < end.Total:
		s.print("\n%s, last %d of %d lines:\n", name, shown, end.Total)
	default:
		s.print("\n%s, its output:\n", name)
	}

	for _, line := range end.Lines {
		s.print("  %s\n", line)
	}

	if strings.Contains(name, " ") {
		name = `"` + name + `"`
	}

	s.print("  full log: womm logs %s\n", name)
}

func (s *summary) tail(runID string, command runlog.Command) (runlog.Excerpt, error) {
	folder, err := s.subject.Storage.LogsDir()
	if err != nil {
		return runlog.Excerpt{}, err
	}

	runs, err := runlog.Runs(folder)
	if err != nil {
		return runlog.Excerpt{}, err
	}

	// Another run may have begun by now.
	i := slices.IndexFunc(runs, func(each runlog.Run) bool { return each.ID == runID })
	if i < 0 {
		return runlog.Excerpt{}, errRemoved
	}

	return runs[i].Tail(command, excerptLines)
}

// countCommands counts a setup too, whether there is one or not.
func countCommands(settings *config.Config) int {
	return len(settings.Versions) + 1 + len(settings.Before) + len(settings.Checks) + len(settings.After)
}

func markOf(result *engine.Result, after bool) mark {
	switch {
	case result.Started.IsZero() && !failed(result) && result.Reused == nil:
		return markNone
	case result.Advisory, after && failed(result):
		return markNote
	case result.State == engine.Passed, result.State == engine.SetupRestored, result.State == engine.Reused:
		return markPassed
	default:
		return markFailed
	}
}

// describe says what happened to a command, after its duration if it counts.
func describe(result *engine.Result, now time.Time) string {
	what := string(result.State)

	switch {
	case result.State == engine.SetupRestored:
		return "reused"
	case result.State == engine.NotSelected:
		return string(result.State)
	case result.Reused != nil:
		what = "reused, same files as " + ago(now.Sub(result.Reused.Started))
	case result.State == engine.Blocked:
		what = "not started, because " + label(result.By) + " did not pass"
	case result.Started.IsZero() && result.State == engine.Failed:
		what = "failed before it started"
	case result.Started.IsZero() && result.State == engine.NotStarted:
		what = "could not be started"
	case result.Started.IsZero() && result.State == engine.Unverified:
		what = "not started, because files changed or could not be compared"
	case result.Started.IsZero():
		what = "not started, " + what
	case result.State == engine.Unverified:
		what = "does not count, because files changed or could not be compared"
	case failed(result) && result.Signal != 0:
		what = fmt.Sprintf("ended by signal %d (%s)", result.Signal, syscall.Signal(result.Signal))
	case result.State == engine.Failed, result.State == engine.Passed:
		what = fmt.Sprintf("exit %d", result.ExitCode)
	}

	switch {
	case result.Advisory:
		return "advisory, " + what
	case result.Started.IsZero():
		return what
	case result.State == engine.Passed:
		return duration(result.Duration)
	default:
		return duration(result.Duration) + ", " + what
	}
}

// ago says how long ago something was. The clock can have been set back since.
func ago(age time.Duration) string {
	const day = 24 * time.Hour

	switch {
	case age < time.Minute:
		return "less than a minute ago"
	case age < time.Hour:
		return count(int(age/time.Minute), "minute") + " ago"
	case age < 2*day:
		return count(int(age/time.Hour), "hour") + " ago"
	default:
		return count(int(age/day), "day") + " ago"
	}
}

func short(commit string) string {
	return commit[:min(len(commit), 7)]
}
