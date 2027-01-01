// Package comment writes the text of the pull request comment. Names, reasons and
// warnings come from the project, so none of them may do anything on GitHub.
package comment

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/clean"
)

// Report is a run that ended, and what GitHub was told about it.
type Report struct {
	// Commit is the full name of the commit that the pull request ends in.
	Commit string
	// Base is what the commit was merged with, or nil if its own files were tested.
	Base *Base
	// Passed is whether the run passed. The rows have to say the same.
	Passed bool
	// Changed is set if files changed in the clean copy. Without it, an Unverified command
	// means that womm could not compare them.
	Changed bool
	Mark    Mark
	Started time.Time
	Took    time.Duration
	Version string
	Account string
	// Rows are the results in the order in which they are shown.
	Rows []Row
	// Warnings may hold secrets. They are cleaned.
	Warnings []string
	Excerpts Excerpts
	// Unreadable are the files that clean.New could not read as KEY=value lines.
	Unreadable []string
}

// Base is the commit of the base branch in a merge result.
type Base struct {
	Branch, Commit string
}

// Mark is what GitHub shows for the commit.
type Mark struct {
	State MarkState
	// Detail may say why there is no mark. It may hold secrets, and is cleaned.
	Detail string
}

// MarkState says whether the commit was marked, and if not, why.
type MarkState string

// Either the commit has a mark, or one of the others is the reason why not.
const (
	MarkedPassed MarkState = "marked as passed"
	MarkedFailed MarkState = "marked as failed"
	Behind       MarkState = "behind its base"
	NotOnGitHub  MarkState = "not on GitHub"
	Refused      MarkState = "refused"
	Unreachable  MarkState = "unreachable"
	// PassGone means that a pass did not count any more when it was read again.
	PassGone MarkState = "pass gone"
	// Unknown means that GitHub's answer was lost.
	Unknown MarkState = "unknown"
)

// Row is the result of one check or other command.
type Row struct {
	Name string
	Kind Kind
	// Advisory is only looked at for a check.
	Advisory bool
	State    State
	// ExitCode and Signal say how a command ended. At most one of them is not 0.
	ExitCode, Signal int
	// BlockedBy is the name of what did not pass before it.
	BlockedBy string
	// Took is how long it ran, and for a reused result how long it did then, or zero if
	// that is not known. An Unverified command without it was not started.
	Took   time.Duration
	Reused bool
	// Ran is when a reused result really ran.
	Ran time.Time
	// Output is the end of the raw log, from the start of a line on and with at most
	// 1,048,576 characters. It is cleaned, so it must not have been before.
	Output []byte
	// Earlier says that the log has more before Output.
	Earlier bool
	// NoOutput says that there is no log any more, as for a reused result.
	NoOutput bool
	// Gap says why Output is missing although there is a log, or is empty.
	Gap Gap
}

// Gap is why the output of a command is not in the report.
type Gap string

// The comment says these after "because".
const (
	Unreadable Gap = "womm could not read its log"
	TooMuch    Gap = "this run has more output than womm reads for one comment"
)

// Kind is what a command is for.
type Kind string

// A run has these kinds of commands.
const (
	Check    Kind = "check"
	Setup    Kind = "setup"
	Before   Kind = "before"
	After    Kind = "after"
	Versions Kind = "versions"
)

// State is what came of a command.
type State string

// Only Passed and NotNeeded let a run pass.
const (
	Passed    State = "passed"
	NotNeeded State = "not needed"
	Failed    State = "failed"
	TimedOut  State = "timed out"
	// NoStart is a check that failed because it could not be started.
	NoStart    State = "failed, because it could not be started"
	Blocked    State = "blocked"
	NotStarted State = "not started"
	// Unverified means that files changed, or could not be compared.
	Unverified State = "unverified"
)

// Limits on the comment, in bytes, which are never fewer than characters. The whole
// may have 60,000, of which 100 are left for the line that womm finds it by.
const (
	mostBytes    = 60_000 - 100
	mostRows     = 100
	mostWarnings = 20
	longestName  = 100
	longestText  = 300
)

// mostSteps is how long all outputs and other texts together may be searched for
// secrets. One of full length takes at most 212 million steps, and an ordinary log a
// tenth of that.
const mostSteps = 1_000_000_000

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Text returns the comment without the hidden line by which womm finds it. It returns
// an error if the report contradicts itself, so that a mistake never reads as a pass.
func Text(report *Report, cleaner *clean.Cleaner) (string, error) {
	return text(report, cleaner, mostSteps)
}

func text(report *Report, cleaner *clean.Cleaner, steps int) (string, error) {
	if report == nil {
		return "", errors.New("the comment cannot be written: there is no report")
	}

	// Only clean.New makes a cleaner that works.
	if report.needsCleaner() && (cleaner == nil || reflect.ValueOf(*cleaner).IsZero()) {
		return "", errors.New("the comment cannot be written: there is no cleaner for its reason, warnings and output")
	}

	if cleaner != nil {
		cleaner = cleaner.Within(steps)
	}

	if err := report.check(); err != nil {
		return "", fmt.Errorf("the comment cannot be written: %w", err)
	}

	paragraphs := []string{
		"**womm: " + report.headline() + "**",
		report.mark(cleaner),
	}

	// Right before the facts, GitHub would take the two for one list.
	if len(report.Warnings) > 0 {
		paragraphs = append(paragraphs, "**Warnings**", report.warnings(cleaner))
	}

	paragraphs = append(paragraphs, report.table())
	last := []string{report.facts(), "This result is self-reported from a developer's machine. GitHub did not run these checks."}

	room := mostBytes - len(join(paragraphs, last))
	whole := join(paragraphs, report.outputs(cleaner, room), last)
	if len(whole) > mostBytes {
		return "", fmt.Errorf("the comment has %d bytes, and %d are allowed", len(whole), mostBytes)
	}

	return whole, nil
}

// Missing returns what stands in the place of a comment that could not be written. It says
// nothing about the result, and only the full name of the commit comes from outside.
func Missing(commit string) string {
	return join([]string{
		"**womm: the result could not be written here**",
		"womm tested " + span(commit, longestName) + " or its merge with the base branch, and could not write its comment about that. This is a fault in womm and says nothing about the result. Whoever ran womm can see the result in the terminal.",
		"If this comment showed a result before, that result is out of date.",
	})
}

func join(paragraphs ...[]string) string {
	return strings.Join(slices.Concat(paragraphs...), "\n\n") + "\n"
}

// check returns an error if the report contradicts itself.
func (r *Report) check() error {
	if !commitPattern.MatchString(r.Commit) || r.Base != nil && !commitPattern.MatchString(r.Base.Commit) {
		return errors.New("a commit is not given as 40 hexadecimal digits")
	}

	if r.Started.IsZero() {
		return errors.New("the run has no time")
	}

	if r.Excerpts != Auto && r.Excerpts != Always && r.Excerpts != Never {
		return fmt.Errorf("the value %q for showing output is not known", r.Excerpts)
	}

	passed, checks, needed, fresh := true, 0, true, false

	for i := range r.Rows {
		row := &r.Rows[i]
		if err := row.check(); err != nil {
			return err
		}

		if row.blocking() {
			passed = passed && row.good()
		}

		if row.counts() {
			checks++
		}

		needed = needed && row.State != NotNeeded
		fresh = fresh || row.Kind == Check && !row.Reused
	}

	if !needed && fresh {
		return errors.New("setup is given as not needed, but a check was not reused")
	}

	if passed = passed && checks > 0; passed != r.Passed {
		return fmt.Errorf("whether the run passed is given as %t, but its results say %t", r.Passed, passed)
	}

	return r.checkMark()
}

func (r *Report) checkMark() error {
	ok := r.Base == nil

	switch r.Mark.State {
	case MarkedPassed, PassGone:
		ok = ok && r.Passed
	case MarkedFailed:
		ok = ok && !r.Passed
	case Behind:
		ok = !ok
	case NotOnGitHub, Refused, Unreachable, Unknown:
	default:
		return fmt.Errorf("the mark %q is not known", r.Mark.State)
	}

	if !ok {
		return fmt.Errorf("the mark %q does not fit what was tested or its result", r.Mark.State)
	}

	return nil
}

func (r *Row) check() error {
	switch r.Kind {
	case Check, Setup, Before, After, Versions:
	default:
		return fmt.Errorf("the kind %q of a command is not known", r.Kind)
	}

	switch r.State {
	case Passed, NotNeeded:
		if r.ExitCode != 0 || r.Signal != 0 {
			return fmt.Errorf("a command is given as %s, but it ended with exit code %d or signal %d", r.State, r.ExitCode, r.Signal)
		}
	case Failed, TimedOut, NoStart, Blocked, NotStarted, Unverified:
	default:
		return fmt.Errorf("the state %q of a command is not known", r.State)
	}

	if r.NoOutput && len(r.Output) > 0 {
		return errors.New("a command is given with output and as without a log")
	}

	if r.Gap != "" && r.Gap != Unreadable && r.Gap != TooMuch {
		return fmt.Errorf("the reason %q for a missing output is not known", r.Gap)
	}

	if r.Gap != "" && (r.NoOutput || len(r.Output) > 0) {
		return errors.New("a command is given with output or without a log, and with another reason why its output is missing")
	}

	if r.State == NotNeeded && r.Kind != Setup {
		return errors.New("only setup can be given as not needed")
	}

	if r.Reused && r.blocking() && !r.good() {
		return errors.New("a result that did not pass is given as reused")
	}

	return nil
}

// blocking reports whether a run can only pass if this did.
func (r *Row) blocking() bool {
	return r.Kind != After && (r.Kind != Check || !r.Advisory)
}

// counts reports whether it is one of the checks that are counted.
func (r *Row) counts() bool {
	return r.Kind == Check && !r.Advisory
}

func (r *Row) good() bool {
	return r.State == Passed || r.State == NotNeeded
}

// started reports whether it ran, now or when a reused result did.
func (r *Row) started() bool {
	switch r.State {
	case NotNeeded, NoStart, Blocked, NotStarted:
		return false
	case Unverified:
		return r.Took > 0
	default:
		return true
	}
}

func (r *Report) headline() string {
	total, reused, failed, waiting, unverified := 0, 0, 0, 0, false

	for i := range r.Rows {
		row := &r.Rows[i]
		unverified = unverified || row.blocking() && row.State == Unverified

		switch {
		case !row.counts():
			continue
		case row.State == Failed, row.State == TimedOut, row.State == NoStart:
			failed++
		case !row.started():
			waiting++
		case row.Reused:
			reused++
		}

		total++
	}

	line, took := count(total, "check")+" passed", " in "

	switch {
	case !r.Passed && failed > 0:
		line = fmt.Sprintf("%d of %s failed", failed, count(total, "check"))
	case !r.Passed && unverified && r.Changed:
		line, took = "failed, because files changed in the clean copy", ", after "
	case !r.Passed && unverified:
		line, took = "failed, because files in the clean copy could not be compared", ", after "
	case !r.Passed && waiting == 0:
		line = "failed"
	case !r.Passed:
		line = fmt.Sprintf("failed, %d of %s not started", waiting, count(total, "check"))
	case reused > 0:
		line += fmt.Sprintf(" (%d reused)", reused)
	}

	line += took + duration(r.Took)
	if r.Base != nil {
		line += ", for the merge result"
	}

	return line
}

// mark says whether the commit is marked, and why not.
func (r *Report) mark(cleaner *clean.Cleaner) string {
	const earlier = " GitHub may still show an earlier result."

	commit := span(r.Commit[:7], longestName)
	line := ""

	switch r.Mark.State {
	case MarkedPassed:
		line = "Marked " + commit + " as passed."
	case MarkedFailed:
		line = "Marked " + commit + " as failed."
	case Behind:
		base := span(r.Base.Branch, longestName)
		line = "Not marked: " + commit + " is behind " + base + ", so its own files are not what was tested."

		if r.Passed {
			line += " Merge it and run womm on " + base + ", or update the branch and run womm again."
		}
	case NotOnGitHub:
		line = "Not marked: GitHub did not know " + commit + " yet. Push it and run womm again."
	case Refused:
		line = "Not marked: " + commit + " could not be marked." + earlier
	case Unreachable:
		line = "Not marked: GitHub could not be reached to mark " + commit + "." + earlier
	case PassGone:
		line = "Not marked: a saved pass for " + commit + " does not count any more." + earlier
	case Unknown:
		line = "It is not known whether " + commit + " was marked, because GitHub's answer was lost." + earlier
	}

	if r.Mark.Detail != "" {
		line += " Reason: " + cleanSpan(r.Mark.Detail, cleaner)
	}

	return line
}

// shown returns the rows of the table, and how many more there are.
func (r *Report) shown() (rows []*Row, more int) {
	for i := range r.Rows {
		// What prepares or tidies up is only worth a row if it did not pass.
		if row := &r.Rows[i]; row.Kind == Check || row.Kind == Setup || !row.good() {
			rows = append(rows, row)
		}
	}

	if len(rows) > mostRows {
		slices.SortStableFunc(rows, func(a, b *Row) int { return cmp.Compare(a.rank(), b.rank()) })
	}

	kept := min(len(rows), mostRows)

	return rows[:kept], len(rows) - kept
}

func (r *Report) table() string {
	rows, more := r.shown()

	lines := []string{"| Check | Result | Time | Run |", "|---|---|---|---|"}
	for _, row := range rows {
		lines = append(lines, "| "+strings.Join([]string{span(row.Name, longestName), row.result(), row.took(), row.run()}, " | ")+" |")
	}

	table := strings.Join(lines, "\n")
	if more > 0 {
		table += fmt.Sprintf("\n\nand %d more", more)
	}

	return table
}

// rank is lowest for the rows that are shown first if there are too many: those for
// which the run did not pass, and then others that did not.
func (r *Row) rank() int {
	switch {
	case r.good():
		return 2
	case r.blocking():
		return 0
	default:
		return 1
	}
}

func (r *Row) result() string {
	what := string(r.State)

	switch r.State {
	case NotNeeded:
		what = "not needed, because every check was reused"
	case Blocked:
		what = "not started, because " + span(r.BlockedBy, longestName) + " did not pass"
	case Unverified:
		what = "does not count, because files changed or could not be compared"
	case Passed, Failed, TimedOut, NoStart, NotStarted:
	}

	advisory := r.Kind == Check && r.Advisory

	switch {
	case r.State == Failed && r.Signal != 0:
		what = fmt.Sprintf("ended by signal %d", r.Signal)
	case r.State == Failed && r.ExitCode != 0 && !advisory:
		what = fmt.Sprintf("failed, exit %d", r.ExitCode)
	case r.State == Failed && r.ExitCode != 0, r.State == Passed && advisory:
		what = fmt.Sprintf("exit %d", r.ExitCode)
	}

	switch {
	case advisory:
		return "advisory, " + what
	case r.Kind == After:
		return what + " (only a warning)"
	default:
		return what
	}
}

func (r *Row) took() string {
	if !r.started() || r.Reused && r.Took == 0 {
		return "-"
	}

	return duration(r.Took)
}

func (r *Row) run() string {
	switch {
	case !r.started():
		return "-"
	case !r.Reused:
		return "fresh"
	case r.Ran.IsZero():
		return "reused"
	default:
		return "reused from " + moment(r.Ran)
	}
}

func (r *Report) warnings(cleaner *clean.Cleaner) string {
	var lines []string
	for _, warning := range r.Warnings[:min(len(r.Warnings), mostWarnings)] {
		lines = append(lines, "- "+cleanSpan(warning, cleaner))
	}

	if more := len(r.Warnings) - mostWarnings; more > 0 {
		lines = append(lines, fmt.Sprintf("- and %d more", more))
	}

	return strings.Join(lines, "\n")
}

func (r *Report) facts() string {
	tested := "the commit's own files"
	if r.Base != nil {
		tested = "the merge result with " + span(r.Base.Branch, longestName) + " at " + span(r.Base.Commit, longestName)
	}

	return "- Commit: " + span(r.Commit, longestName) + "\n" +
		"- Tested: " + tested + "\n" +
		"- Run: " + moment(r.Started) + ", with womm " + span(r.Version, longestName) + ", by " + span(r.Account, longestName)
}

func count(number int, what string) string {
	if number != 1 {
		what += "s"
	}

	return fmt.Sprintf("%d %s", number, what)
}

func duration(d time.Duration) string {
	return strings.NewReplacer("h", "h ", "m", "m ").Replace(max(d, 0).Truncate(time.Second).String())
}

func moment(at time.Time) string {
	return at.UTC().Format("2 January 2006, 15:04 UTC")
}
