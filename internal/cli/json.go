package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/marking"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

// objectVersion goes up when a field goes away or changes its meaning, once a
// release has had it.
const objectVersion = 1

// object is what --json prints. Every field is always there, and is null if it
// does not apply. The note on the run command describes them.
type object struct {
	Version     int    `json:"version"`
	WommVersion string `json:"womm_version"`
	Result      string `json:"result"`
	ExitCode    int    `json:"exit_code"`
	// Error is why the run came to no result, or why the commit is not marked.
	Error           *string `json:"error"`
	Marked          bool    `json:"marked"`
	NotMarkedReason *string `json:"not_marked_reason"`
	// Status is what womm posted, if GitHub has confirmed it.
	Status     *string `json:"status"`
	Account    *string `json:"account"`
	Repository *string `json:"repository"`
	// PullRequests are those whose comment GitHub has confirmed. Without any, it is null if
	// womm did not look through all open pull requests.
	PullRequests []int64 `json:"pull_requests"`
	// Only has the checks that --only named, and is null for a full run.
	Only           []string   `json:"only"`
	RunID          *string    `json:"run_id"`
	Started        *string    `json:"started"`
	Duration       *int64     `json:"duration_ms"`
	Tested         *tested    `json:"tested"`
	Commands       []command  `json:"commands"`
	Changes        []change   `json:"changes"`
	ChangesOmitted int        `json:"changes_omitted"`
	SetupCache     setupCache `json:"setup_cache"`
	Warnings       []string   `json:"warnings"`
	KeptCopy       *string    `json:"kept_copy"`
}

type tested struct {
	Commit           string  `json:"commit"`
	Branch           *string `json:"branch"`
	Tree             *string `json:"tree"`
	OwnFiles         *bool   `json:"own_files"`
	Base             *string `json:"base"`
	BaseCommit       *string `json:"base_commit"`
	BaseStale        *bool   `json:"base_stale"`
	BaseUnusedReason *string `json:"base_unused_reason"`
}

type command struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Advisory bool   `json:"advisory"`
	State    string `json:"state"`
	ExitCode *int   `json:"exit_code"`
	Signal   *int   `json:"signal"`
	// SignalName is there because the numbers differ between systems.
	SignalName *string `json:"signal_name"`
	BlockedBy  *string `json:"blocked_by"`
	Error      *string `json:"error"`
	Started    *string `json:"started"`
	Duration   *int64  `json:"duration_ms"`
	HasLog     bool    `json:"has_log"`
	Reused     *reused `json:"reused"`
}

// reused has when the check really ran, for how long, and for which commit.
type reused struct {
	Started  *string `json:"started"`
	Duration *int64  `json:"duration_ms"`
	Commit   string  `json:"commit"`
}

type change struct {
	// Path is nil for the clean copy as a whole, and for a path that is not UTF-8,
	// which JSON cannot hold. PathBase64 then has its bytes.
	Path       *string `json:"path"`
	PathBase64 *string `json:"path_base64"`
	Change     string  `json:"change"`
	When       string  `json:"when"`
	Text       string  `json:"text"`
}

// setupCache has nil for what was not tried.
type setupCache struct {
	Restored    *bool   `json:"restored"`
	NotRestored *string `json:"not_restored_reason"`
	Saved       *bool   `json:"saved"`
	NotSaved    *string `json:"not_saved_reason"`
}

func (f *finished) object() *object {
	outcome := f.outcome
	made := &object{
		Version: objectVersion, WommVersion: currentVersion(), Result: resultName(f.code), ExitCode: f.code, NotMarkedReason: orNull("no_mark"), Only: f.only, RunID: orNull(outcome.RunID),
		Commands: []command{}, Changes: []change{}, Warnings: []string{}, Tested: testedBy(f.subject, outcome.Err), Error: textOf(f.reason()),
	}

	switch {
	case f.wip:
		made.NotMarkedReason = orNull("wip")
	case len(f.only) > 0:
		made.NotMarkedReason = orNull("only")
	case f.marker != nil:
		made.addMark(f.marker, f.code)
	}

	for _, each := range slices.Concat(notices(f.subject, outcome), f.marker.notices(f.subject, f.code)) {
		if each.kind != problem {
			made.Warnings = append(made.Warnings, each.text)
		}
	}

	made.Warnings = append(made.Warnings, f.marker.doubts(f.subject)...)

	if outcome.Record != nil {
		made.add(outcome.Record)
	}

	switch {
	case f.left.is == cleancopy.Same:
		made.KeptCopy = &f.left.path
	case f.left.isOdd():
		made.Warnings = append(made.Warnings, f.left.String())
	}

	return made
}

func (o *object) addMark(marker *marker, code int) {
	o.NotMarkedReason, o.PullRequests = orNull(marker.reason(code)), marker.confirmed()

	result := marker.result
	if result == nil {
		return
	}

	account, repository, _ := marker.where()
	o.Marked, o.Account = result.Mark == marking.Marked, orNull(account)

	if repository.ID != 0 {
		o.Repository = new(repository.String())
	}

	if o.Marked {
		o.Status = new(string(github.StateSuccess))
	} else if result.Mark == marking.MarkedFailed {
		o.Status = new(string(github.StateFailure))
	}
}

// reason is why the run came to no result or the commit has no mark, if so. An error that came from
// the stop never hides another one.
func (f *finished) reason() error {
	errs := []error{f.outcome.Err}
	if f.outcome.Record != nil {
		errs = append(errs, problemOf(f.outcome.Record, f.subject))
	}

	if f.code == exitNotMarked {
		errs = append(errs, f.marker.result.Err)
	}

	if f.cause == nil {
		return errors.Join(errs...)
	}

	if err := errors.Join(slices.DeleteFunc(errs, cameFromStop)...); err != nil {
		return err
	}

	return fmt.Errorf("womm was stopped (%w)", f.cause)
}

func (o *object) add(record *engine.Record) {
	o.Started, o.Duration = utc(record.Started), milliseconds(record.Duration)
	o.SetupCache = setupCacheOf(record)

	results := all(record)
	for i := range results {
		o.Commands = append(o.Commands, commandOf(&results[i]))
	}

	when := "during_checks"
	if record.ChangedBefore {
		when = "before_checks"
	}

	o.addChanges(when, record.Changed)
	o.addChanges("after_checks", record.ChangedAtEnd)
}

// setupCacheOf is the one place that says what became of the setup cache.
func setupCacheOf(record *engine.Record) setupCache {
	cache := &record.Cache
	made := setupCache{NotRestored: orNull(cache.NotRestored), NotSaved: orNull(cache.NotSaved)}

	switch {
	case len(record.Setup) > 0 && record.Setup[0].State == engine.SetupRestored:
		made.Restored = new(true)
	case cache.AskedToRestore:
		made.Restored = new(false)
	}

	if cache.AskedToSave {
		made.Saved = &cache.Saved
	}

	return made
}

func commandOf(result *engine.Result) command {
	kind, _, _ := strings.Cut(result.Command.String(), " ")
	made := command{
		Name: label(result.Command), Kind: kind, Advisory: result.Advisory, State: token(string(result.State)),
		Signal: orNull(result.Signal), SignalName: orNull(signalNames[syscall.Signal(result.Signal)]), Error: textOf(result.Err), HasLog: result.Log != "",
	}

	if result.State == engine.Blocked {
		made.BlockedBy = orNull(label(result.By))
	}

	if pass := result.Reused; pass != nil {
		made.Reused = &reused{Started: utc(pass.Started), Duration: milliseconds(pass.Took), Commit: pass.Commit}
	}

	if !result.Started.IsZero() {
		made.Started, made.Duration = utc(result.Started), milliseconds(result.Duration)

		if result.State != engine.SetupRestored && result.ExitCode >= 0 {
			made.ExitCode = &result.ExitCode
		}
	}

	return made
}

// mergedCommits finds the commit and its base in the text of snapshot.ErrConflict,
// which has no field for them.
var mergedCommits = regexp.MustCompile(`merging commit ([0-9a-f]+) into base ([0-9a-f]+): `)

// testedBy returns what was tested, or what an error says of what was to be. It
// returns nil if that is nothing.
func testedBy(subject *run.Subject, err error) *tested {
	if subject != nil {
		decision, taken := subject.Decision, &subject.Snapshot
		unused := map[base.Reason]string{base.ReasonDetached: "detached", base.ReasonNoBase: "no_base", base.ReasonOnBase: "on_base"}[decision.Reason]

		if isWIP(subject) {
			unused = "wip"
		}

		return &tested{
			Commit: decision.Head.Commit, Branch: orNull(decision.Head.Branch), Tree: &taken.Tree, OwnFiles: &taken.OwnFiles,
			Base: orNull(decision.Base), BaseCommit: orNull(taken.Base), BaseStale: new(subject.StaleBase != nil), BaseUnusedReason: orNull(unused),
		}
	}

	if wrong, ok := errors.AsType[*run.ConfigError](err); ok {
		made := &tested{Commit: wrong.Head, Tree: orNull(wrong.Snapshot.Tree), OwnFiles: &wrong.Snapshot.OwnFiles, BaseCommit: orNull(wrong.Snapshot.Base)}
		if wrong.Snapshot.Kind == snapshot.WorkInProgress {
			made.BaseUnusedReason = new("wip")
		}

		return made
	}

	if wrong, ok := errors.AsType[*base.FileError](err); ok {
		return &tested{Commit: wrong.Commit}
	}

	if errors.Is(err, snapshot.ErrConflict) {
		if found := mergedCommits.FindStringSubmatch(err.Error()); found != nil {
			return &tested{Commit: found[1], BaseCommit: &found[2]}
		}
	}

	return nil
}

func resultName(code int) string {
	switch code {
	case run.ExitPassed:
		return "passed"
	case run.ExitFailed:
		return "failed"
	case run.ExitUsage:
		return "invalid"
	case exitNotMarked:
		return "not_marked"
	case run.ExitInterrupted:
		return "interrupted"
	default:
		return "could_not_run"
	}
}

func token(words string) string { return strings.ReplaceAll(words, " ", "_") }

func orNull[T comparable](value T) *T {
	if value == *new(T) {
		return nil
	}

	return &value
}

func textOf(err error) *string {
	if err == nil {
		return nil
	}

	return new(sentence(err))
}

func utc(at time.Time) *string { return new(at.UTC().Format("2006-01-02T15:04:05.000Z")) }

func milliseconds(d time.Duration) *int64 { return new(d.Milliseconds()) }

// print writes the object on one line. What could drive a terminal is escaped, and
// no such character is ever outside a string.
func (o *object) print(stdout io.Writer) error {
	var encoded strings.Builder

	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(o); err != nil {
		return err
	}

	var line strings.Builder

	for _, char := range strings.TrimSuffix(encoded.String(), "\n") {
		switch {
		case unicode.IsPrint(char):
			line.WriteRune(char)
		case char > 0xffff:
			first, second := utf16.EncodeRune(char)
			_, _ = fmt.Fprintf(&line, `\u%04x\u%04x`, first, second)
		default:
			_, _ = fmt.Fprintf(&line, `\u%04x`, char)
		}
	}

	_, err := io.WriteString(stdout, line.String()+"\n")

	return err
}

// runForScript is a run with --json. All text goes to standard error, and the
// object to standard output when the run is over.
func runForScript(ctx context.Context, flags *runFlags, process *Process) int {
	// The summary and the messages are written side by side.
	stderr := &sharedWriter{to: process.Stderr}
	own := *process
	own.Stderr = stderr

	ended := conduct(ctx, flags, &own, stderr)
	ended.only, ended.wip = flags.only, flags.wip

	if err := ended.object().print(process.Stdout); err != nil && !errors.Is(err, syscall.EPIPE) {
		report(stderr, "could not write the JSON object: %v. Check where the output is being sent. The exit code still says how the run ended.\n", err)
	}

	return ended.code
}

// asOne returns the two streams so that what is written to one of them in one piece stays in
// one piece if both lead to the same place. The system promises that only for short texts:
// while one waits for room in a full pipe, it lets the other write in the middle.
func asOne(stdout, stderr io.Writer) (out, err io.Writer) {
	type file interface{ Stat() (os.FileInfo, error) }

	first, isFile := stdout.(file)
	second, too := stderr.(file)

	if !isFile || !too {
		return stdout, stderr
	}

	one, firstErr := first.Stat()
	other, secondErr := second.Stat()

	if firstErr != nil || secondErr != nil || !os.SameFile(one, other) {
		return stdout, stderr
	}

	shared := &sharedWriter{to: stdout}

	return shared, shared
}

// sharedWriter is for several goroutines.
type sharedWriter struct {
	mutex sync.Mutex
	to    io.Writer
}

func (w *sharedWriter) Write(block []byte) (int, error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	return w.to.Write(block)
}
