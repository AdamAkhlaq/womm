package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// summary prints what a run does and what came of it. All of it is made visible,
// because names and logs come from the project.
type summary struct {
	out     *output
	screen  *screen
	subject *run.Subject
	// inWords is set if the marks cannot be symbols.
	inWords bool
	// now is when the run began, from which the age of a pass is told.
	now time.Time
	// restoring is set while setup is being restored.
	restoring bool
	// again is set once womm has begun again, after which it restores nothing.
	again bool
	// marker is nil for a run that is not to mark its commit.
	marker *marker
}

func (s *summary) print(format string, args ...any) {
	_, _ = io.WriteString(s.out, visible(fmt.Sprintf(format, args...)))
}

// counted is what a verdict is made of. The names are those that did not pass.
type counted struct {
	// These are about blocking checks only.
	total, reused int
	missing       names

	reusedAdvisory int
	advisory       names
	// stopper is why no check was started, or nil.
	stopper *engine.Result
}

func countResults(record *engine.Record) *counted {
	found := &counted{}
	selected := record.Selected()

	for i := range selected {
		result := &selected[i]
		if !result.Advisory {
			found.total++
		}

		switch {
		case result.State == engine.Passed:
		case result.State == engine.Reused && result.Advisory:
			found.reusedAdvisory++
		case result.State == engine.Reused:
			found.reused++
		case result.Advisory:
			found.advisory = append(found.advisory, label(result.Command))
		default:
			found.missing = append(found.missing, label(result.Command))
		}
	}

	// These run in order, so the first that did not pass is why the rest did not run.
	first := slices.Concat(record.Versions, record.Setup, record.Before)
	for i := range first {
		if first[i].State != engine.Passed && first[i].State != engine.SetupRestored {
			found.stopper = &first[i]

			break
		}
	}

	return found
}

// verdict prints the last lines, which say what the exit code says.
func (s *summary) verdict(record *engine.Record, code int) {
	took := duration(record.Duration)
	counted := countResults(record)
	total, reused, partial := counted.total, counted.reused, len(record.Only) > 0

	checks, left, praise := count(total, "check"), "", "LGTM  "
	if code == exitNotMarked {
		// The checks passed, but nobody may take the run for done.
		code, praise = run.ExitPassed, ""
	}

	if partial {
		// Nobody may take this for a pass of the project.
		checks, praise = count(total, "selected check"), ""
		left = fmt.Sprintf(", %d not selected", len(record.Checks)-len(record.Selected()))
	}

	passed := checks + " passed"
	if reused > 0 {
		passed += fmt.Sprintf(" (%d reused)", reused)
	}

	switch {
	case code == exitInterrupted && s.marker.reached():
		s.print("Stopped after the checks, which took %s\n", took)
	case code == exitInterrupted:
		s.print("Stopped after %s, so no result counts\n", took)
	case code == run.ExitPassed && total == 0 && counted.reusedAdvisory > 0:
		s.print("Only advisory checks were selected (%d reused), in %s%s\n", counted.reusedAdvisory, took, left)
	case code == run.ExitPassed && total == 0:
		s.print("Only advisory checks ran, in %s%s\n", took, left)
	case code == run.ExitPassed && isWIP(s.subject):
		s.print("%s%s in %s, for your files as they were%s\n", praise, passed, took, left)
	case code == run.ExitPassed && !s.subject.Snapshot.OwnFiles:
		s.print("%s%s in %s, for the merge result%s\n", praise, passed, took, left)
	case code == run.ExitPassed:
		s.print("%s%s in %s%s\n", praise, passed, took, left)
	case errors.Is(record.Err, engine.ErrTouched):
		s.print("Nothing ran after the `versions` commands, because files changed or could not be compared\n")
	case errors.Is(record.Err, engine.ErrNotBegun):
		s.print("No check was started, because womm could not make sure that no old result is left\n")
	case counted.stopper != nil:
		s.print("%s did not pass, so no check was started, after %s\n", label(counted.stopper.Command), took)
	case code != run.ExitFailed:
		s.print("womm could not find out whether the checks pass\n")
	case total == 0:
		s.print("Files changed in the clean copy, so the selected checks do not count, after %s%s\n", took, left)
	default:
		s.print("%d of %s did not pass, after %s: %s%s\n", len(counted.missing), checks, took, counted.missing, left)
	}

	if len(counted.advisory) > 0 && code != exitInterrupted {
		s.print("Advisory only: %s did not pass\n", counted.advisory)
	}

	if s.marker != nil {
		s.print("%s\n", s.marker.fate(s.subject, code))

		for _, each := range s.marker.doubts(s.subject) {
			s.print("%s\n", each)
		}

		s.print("This build does not write a comment on the pull request yet\n")

		return
	}

	reason := "--no-mark"

	switch {
	case isWIP(s.subject):
		reason = "--wip"
	case partial:
		reason = "--only"
	}

	s.print("Not marked: %s was given\n", reason)
}

func count(number int, what string) string {
	if number != 1 {
		what += "s"
	}

	return fmt.Sprintf("%d %s", number, what)
}

// kept says what is left at the path of the clean copy. After a run it is part of
// the summary, and only if the copy was to be kept.
func (s *summary) kept(stderr io.Writer, wanted bool, left *left) {
	switch {
	case left.told:
		return
	case left.early && left.isOdd():
		report(stderr, "%s\n", left)

		return
	case left.early:
		if wanted && s.subject != nil {
			report(stderr, "no clean copy was kept, because the run ended before a command could run in it.\n")
		}

		return
	case !wanted:
		return
	case left.is == cleancopy.Gone:
		s.print("No clean copy was kept: something moved or removed it. womm does not remove one that was moved\n")

		return
	case left.is != cleancopy.Same:
		s.print("%s\n", left)

		return
	case len(s.subject.Config.Copy) > 0:
		s.print("Kept the clean copy, with the `copy` files and any secrets in them: %s\n", left.shown())
	default:
		s.print("Kept the clean copy: %s\n", left.shown())
	}

	s.print("%s\n", removedLater)
}

const (
	aFolder      = "a folder"
	notSeen      = "unknown"
	removedLater = "The next run in this folder removes it"
)

// left is what is at the path of the clean copy when a run is over.
type left struct {
	path string
	// is says whether that is the copy of this run. It is empty if womm could not find
	// out, if no copy was to stay, or if the run ended early.
	is cleancopy.Identity
	// what is there, if that has to be said because it is not the copy of this run.
	what string
	// err is why womm could not find out.
	err error
	// early is true if the run ended before its first command. What is there is then
	// from another run, or what is left of an unfinished copy.
	early bool
	// told is true if a warning of the run already says what is left there.
	told bool
}

// leftOf takes over what the run found, and adds only a word for something else.
func leftOf(kept *run.Kept) *left {
	if kept == nil {
		return &left{}
	}

	found := &left{path: kept.Path, is: kept.Is, err: kept.Err}
	if found.is == cleancopy.Other {
		if found.what, _ = standing(kept.Path); found.what == "" {
			found.is = cleancopy.Gone
		}
	}

	return found
}

// leftBefore looks at the path after a run that made no copy, or could not finish it.
func leftBefore(path string) *left {
	found := &left{path: path, early: true}
	found.what, found.err = standing(path)

	return found
}

// lookAtCopy looks at the path of the clean copy when a run is over. If the run
// ended early, it says nothing about a folder that another run is using. Once womm
// was told to stop, no git starts any more, so a path that needs one is not found.
func lookAtCopy(ctx context.Context, process *Process, subject *run.Subject, outcome *run.Outcome) *left {
	switch {
	case outcome.Record != nil:
		return leftOf(outcome.Kept)
	case outcome.ToldOfLeft:
		return &left{early: true, told: true}
	}

	var (
		place *storage.Storage
		err   error
	)

	_, held := errors.AsType[*lock.HeldError](outcome.Err)

	switch {
	case subject != nil:
		place = subject.Storage
	case held:
		return &left{early: true}
	default:
		place, err = openStorage(ctx, process)
	}

	if err != nil {
		return &left{early: true}
	}

	// Without a path there is nothing.
	path, _ := place.CopyPath()

	return leftBefore(path)
}

// shown returns the path so that nothing in it ends the line.
func (l *left) shown() string {
	return strings.NewReplacer("\n", "^J", "\t", "^I").Replace(l.path)
}

// isOdd reports whether there is something to say that is not about the copy of this run.
func (l *left) isOdd() bool { return l.what != "" || l.err != nil }

// String says what is there if it is not the clean copy of this run.
func (l *left) String() string {
	switch {
	case l.early && l.err != nil:
		return fmt.Sprintf("womm could not look at the place of the clean copy, %s: %v", l.shown(), l.err)
	case l.early:
		// Nothing here knows which run it is from.
		return fmt.Sprintf("something is in the place of the clean copy, %s: %s\nIt can hold `copy` files and any secrets in them. The next run that gets as far as making its own copy removes it.", l.what, l.shown())
	case l.err != nil:
		return sentence(l.err)
	default:
		return fmt.Sprintf("In the place of the clean copy there is now %s that womm did not make: %s\n%s\nIf something moved the clean copy, womm does not remove it where it is now", l.what, l.shown(), removedLater)
	}
}

// standing says what is at a path, and nothing if that is nothing. It follows no
// link. The error is why it could not look, without the path.
func standing(path string) (what string, err error) {
	info, err := os.Lstat(path)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		if failure, ok := errors.AsType[*fs.PathError](err); ok {
			err = failure.Err
		}

		return notSeen, err
	case info.IsDir():
		return aFolder, nil
	case info.Mode()&fs.ModeSymlink != 0:
		return "a link", nil
	case info.Mode().IsRegular():
		return "a file", nil
	default:
		return "a special file", nil
	}
}

type names []string

func (n names) String() string { return strings.Join(n, ", ") }

type noticeKind int

const (
	warning noticeKind = iota
	// remark is a warning that is not printed as one.
	remark
	// problem is part of the result.
	problem
)

// notice is what the user has to know beside the summary.
type notice struct {
	kind noticeKind
	text string
}

func (n *notice) report(stderr io.Writer) {
	prefix := ""
	if n.kind == warning {
		prefix = "warning: "
	}

	report(stderr, "%s%s\n", prefix, n.text)
}

func notices(subject *run.Subject, outcome *run.Outcome) []notice {
	var found []notice

	add := func(kind noticeKind, format string, args ...any) {
		found = append(found, notice{kind, fmt.Sprintf(format, args...)})
	}

	if run.RequiresUnchecked(outcome.Err) || subject != nil && subject.Config.RequiresUnchecked {
		add(remark, "womm.yml asks for a version of womm with `requires`, which this development build cannot check. Use a released womm if something in the file is not understood.")
	}

	for _, each := range outcome.Warnings {
		if printed, ok := errors.AsType[*run.PrintedError](each); ok {
			// These are not womm's words, so nothing is added to them.
			add(warning, "%s", printed)

			continue
		}

		if subject != nil && errors.Is(each, subject.StaleBase) {
			each = fmt.Errorf("the base %q could not be fetched, so womm used what the project last fetched of it: %w", subject.Decision.Base, each)
		}

		add(warning, "%s", sentence(each))
	}

	record := outcome.Record
	if record == nil {
		return found
	}

	results := all(record)
	for i := range results {
		if result := &results[i]; result.Err != nil {
			add(problem, "%s: %s", label(result.Command), sentence(result.Err))
		}
	}

	for i := range record.After {
		if result := &record.After[i]; failed(result) {
			add(warning, "%s failed, so something may be left to clear up by hand. It changes no result.", label(result.Command))
		}
	}

	for _, each := range record.Cache.Warnings {
		add(warning, "%s", sentence(each))
	}

	for _, each := range record.PassWarnings {
		add(warning, "%s", sentence(each))
	}

	if text := withoutPass(record); text != "" {
		add(warning, "%s", text)
	}

	if record.Err != nil {
		add(problem, "%s", sentence(problemOf(record, subject)))
	}

	if record.Warning != nil {
		add(warning, "%s", sentence(record.Warning))
	}

	if len(record.ChangedAtEnd) > 0 {
		text := fmt.Sprintf("the clean copy no longer matched %s after the last check had passed. It changes no result, but look at what the `after` commands and anything left running do:\n  %s\n%s",
			source(subject), indented(record.ChangedAtEnd), adviceOnLoss(record.ChangedAtEnd, subject.Config))
		add(warning, "%s", strings.TrimSuffix(text, "\n"))
	}

	return found
}

// withoutPass says which checks of a run cannot have a pass, and why. After a stop, when
// no check was started and when nobody asked for fingerprints, it says nothing.
func withoutPass(record *engine.Record) string {
	if record.Interrupted || record.Fingerprints == nil || errors.Is(record.Err, engine.ErrNotBegun) {
		return ""
	}

	var (
		reasons []string
		checks  = map[string]names{}
	)

	selected := record.Selected()
	for i := range selected {
		name := label(selected[i].Command)
		found := record.Fingerprints[name]

		_, err := found.Get()
		if err == nil {
			continue
		}

		reason := sentence(err)
		if checks[reason] == nil {
			reasons = append(reasons, reason)
		}

		checks[reason] = append(checks[reason], name)
	}

	if len(reasons) == 0 {
		return ""
	}

	lines := []string{"womm cannot save the result of these checks for a later run, so they always run:"}
	for _, reason := range reasons {
		lines = append(lines, fmt.Sprintf("  %s: %s", checks[reason], reason))
	}

	return strings.Join(lines, "\n")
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
