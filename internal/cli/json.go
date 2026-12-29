package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/run"
)

// objectVersion goes up when a field goes away or changes its meaning.
const objectVersion = 1

// object is what --json prints. Every field is always there, and is null if it
// does not apply. The note on the run command describes them.
type object struct {
	Version  int    `json:"version"`
	Result   string `json:"result"`
	ExitCode int    `json:"exit_code"`
	// Error is why the run came to no result.
	Error           *string    `json:"error"`
	Marked          bool       `json:"marked"`
	NotMarkedReason *string    `json:"not_marked_reason"`
	RunID           *string    `json:"run_id"`
	Started         *string    `json:"started"`
	Duration        *int64     `json:"duration_ms"`
	Tested          *tested    `json:"tested"`
	Commands        []command  `json:"commands"`
	Changes         []change   `json:"changes"`
	SetupCache      setupCache `json:"setup_cache"`
	Warnings        []string   `json:"warnings"`
	KeptCopy        *string    `json:"kept_copy"`
}

type tested struct {
	Commit      string  `json:"commit"`
	Branch      *string `json:"branch"`
	Tree        string  `json:"tree"`
	OwnFiles    bool    `json:"own_files"`
	ExactReason *string `json:"exact_reason"`
	Base        *string `json:"base"`
	BaseCommit  *string `json:"base_commit"`
	BaseStale   bool    `json:"base_stale"`
}

type command struct {
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`
	Advisory  bool    `json:"advisory"`
	State     string  `json:"state"`
	ExitCode  *int    `json:"exit_code"`
	Signal    *int    `json:"signal"`
	BlockedBy *string `json:"blocked_by"`
	Error     *string `json:"error"`
	Started   *string `json:"started"`
	Duration  *int64  `json:"duration_ms"`
	HasLog    bool    `json:"has_log"`
}

type change struct {
	When string `json:"when"`
	What string `json:"what"`
}

type setupCache struct {
	NotRestored *string `json:"not_restored_reason"`
	NotSaved    *string `json:"not_saved_reason"`
}

func (f *finished) object() *object {
	outcome := f.outcome
	made := &object{
		Version: objectVersion, Result: resultName(f.code), ExitCode: f.code, NotMarkedReason: orNull("no_mark"), RunID: orNull(outcome.RunID),
		Commands: []command{}, Changes: []change{}, Warnings: []string{},
	}

	err := outcome.Err
	if f.subject != nil {
		made.Tested = testedBy(f.subject)
	}

	for _, each := range notices(f.subject, outcome) {
		if each.kind != problem {
			made.Warnings = append(made.Warnings, each.text)
		}
	}

	if record := outcome.Record; record != nil {
		err = errors.Join(err, record.Err)
		made.add(record)

		switch left := leftAt(outcome); {
		case left.isCopy:
			made.KeptCopy = &left.path
		case left.what != "":
			made.Warnings = append(made.Warnings, left.String())
		}
	}

	if f.cause != nil && (err == nil || cameFromStop(err)) {
		err = fmt.Errorf("womm was stopped (%w)", f.cause)
	}

	made.Error = textOf(err)

	return made
}

func (o *object) add(record *engine.Record) {
	o.Started, o.Duration = utc(record.Started), milliseconds(record.Duration)
	o.SetupCache = setupCache{orNull(record.Cache.NotRestored), orNull(record.Cache.NotSaved)}

	results := all(record)
	for i := range results {
		o.Commands = append(o.Commands, commandOf(&results[i]))
	}

	when := "during_checks"
	if record.ChangedBefore {
		when = "before_checks"
	}

	for _, what := range record.Changed {
		o.Changes = append(o.Changes, change{when, what})
	}

	for _, what := range record.ChangedAtEnd {
		o.Changes = append(o.Changes, change{"after_checks", what})
	}
}

func commandOf(result *engine.Result) command {
	kind, _, _ := strings.Cut(result.Command.String(), " ")
	made := command{
		Name: label(result.Command), Kind: kind, Advisory: result.Advisory, State: token(string(result.State)),
		Signal: orNull(result.Signal), Error: textOf(result.Err), HasLog: result.Log != "",
	}

	if result.State == engine.Blocked {
		made.BlockedBy = orNull(label(result.By))
	}

	if !result.Started.IsZero() {
		made.Started, made.Duration = utc(result.Started), milliseconds(result.Duration)

		if result.State != engine.SetupRestored && result.ExitCode >= 0 {
			made.ExitCode = &result.ExitCode
		}
	}

	return made
}

func testedBy(subject *run.Subject) *tested {
	decision, snapshot := subject.Decision, subject.Snapshot
	reasons := map[base.Reason]string{base.ReasonDetached: "detached", base.ReasonNoBase: "no_base", base.ReasonOnBase: "on_base"}

	return &tested{
		Commit: decision.Head.Commit, Branch: orNull(decision.Head.Branch), Tree: snapshot.Tree, OwnFiles: snapshot.OwnFiles,
		ExactReason: orNull(reasons[decision.Reason]), Base: orNull(decision.Base), BaseCommit: orNull(snapshot.Base), BaseStale: subject.StaleBase != nil,
	}
}

func resultName(code int) string {
	switch code {
	case run.ExitPassed:
		return "passed"
	case run.ExitFailed:
		return "failed"
	case run.ExitUsage:
		return "invalid"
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

	if err := ended.object().print(process.Stdout); err != nil && !errors.Is(err, syscall.EPIPE) {
		report(stderr, "could not write the JSON object: %v. Check where the output is being sent. The exit code still says how the run ended.\n", err)
	}

	return ended.code
}

type sharedWriter struct {
	mutex sync.Mutex
	to    io.Writer
}

func (w *sharedWriter) Write(block []byte) (int, error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	return w.to.Write(block)
}
