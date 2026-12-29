package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// summary prints what a run does and what came of it. All of it is made visible,
// because names and logs come from the project.
type summary struct {
	out     *output
	subject *run.Subject
}

func (s *summary) print(format string, args ...any) {
	_, _ = io.WriteString(s.out, visible(fmt.Sprintf(format, args...)))
}

// verdict prints the last lines, which say what the exit code says.
func (s *summary) verdict(record *engine.Record, code int) {
	took := duration(record.Duration)
	total, missing := 0, 0

	for i := range record.Checks {
		if !record.Checks[i].Advisory {
			total++

			if record.Checks[i].State != engine.Passed {
				missing++
			}
		}
	}

	checks := fmt.Sprintf("%d checks", total)
	if total == 1 {
		checks = "1 check"
	}

	stopper := slices.IndexFunc(slices.Concat(record.Setup, record.Before), func(result engine.Result) bool { return failed(&result) })

	switch {
	case code == exitInterrupted:
		s.print("Stopped after %s, so no result counts\n", took)
	case code == run.ExitPassed && !s.subject.Snapshot.OwnFiles:
		s.print("LGTM  %s passed in %s, for the merge result\n", checks, took)
	case code == run.ExitPassed:
		s.print("LGTM  %s passed in %s\n", checks, took)
	case code != run.ExitFailed:
		s.print("womm could not find out whether the checks pass\n")
	case stopper >= 0:
		s.print("%s failed after %s, so no check was started\n", label(slices.Concat(record.Setup, record.Before)[stopper].Command), took)
	default:
		s.print("%d of %s did not pass, after %s\n", missing, checks, took)
	}

	s.print("Not marked: --no-mark was given\n")
}

// warn prints what the user has to know beside the results.
func warn(stderr io.Writer, subject *run.Subject, outcome *run.Outcome) {
	if run.RequiresUnchecked(outcome.Err) || subject != nil && subject.Config.RequiresUnchecked {
		report(stderr, "womm.yml asks for a version of womm with `requires`, which this development build cannot check. Use a released womm if something in the file is not understood.\n")
	}

	for _, warning := range outcome.Warnings {
		if subject != nil && errors.Is(warning, subject.StaleBase) {
			warning = fmt.Errorf("the base %q could not be fetched, so womm used what the project last fetched of it: %w", subject.Decision.Base, warning)
		}

		report(stderr, "warning: %s.\n", sentence(warning))
	}

	record := outcome.Record
	if record == nil {
		return
	}

	results := all(record)
	for i := range results {
		if result := &results[i]; result.Err != nil {
			report(stderr, "%s: %s.\n", label(result.Command), sentence(result.Err))
		}
	}

	for i := range record.After {
		if result := &record.After[i]; failed(result) {
			report(stderr, "warning: %s failed, so something may be left to clear up by hand. It changes no result.\n", label(result.Command))
		}
	}

	if record.Err != nil {
		report(stderr, "%s.\n", sentence(record.Err))
	}

	if record.Warning != nil {
		report(stderr, "warning: %s.\n", sentence(record.Warning))
	}

	if len(record.ChangedAtEnd) > 0 {
		report(stderr, "warning: files that are in git changed after the last check had passed. It changes no result, but look at what the `after` commands and anything left running do:\n  %s\n", strings.Join(record.ChangedAtEnd, "\n  "))
	}
}

// all returns the results in the order of the config.
func all(record *engine.Record) []engine.Result {
	return slices.Concat(record.Versions, record.Setup, record.Before, record.Checks, record.After)
}

// label is what `womm logs` calls a command.
func label(command runlog.Command) string {
	if name, ok := strings.CutPrefix(command.String(), "check "); ok {
		return strings.Trim(name, `"`)
	}

	return command.String()
}

func failed(result *engine.Result) bool {
	return result.State == engine.Failed || result.State == engine.TimedOut
}

// duration is written as in 8m 31s.
func duration(d time.Duration) string {
	return strings.NewReplacer("h", "h ", "m", "m ").Replace(d.Truncate(time.Second).String())
}
