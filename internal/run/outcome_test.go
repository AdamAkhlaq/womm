package run

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// A process that womm cannot stop takes many seconds to be given up, so what
// follows from one is tested here.
func TestConclude(t *testing.T) {
	t.Parallel()

	passed := func() *engine.Record {
		return &engine.Record{Checks: []engine.Result{{Command: runlog.Check("unit"), State: engine.Passed}}}
	}
	failed := passed()
	failed.Checks[0].State = engine.Failed

	still := fmt.Errorf("git status: %w", git.ErrStillRunning)
	withError, withWarning, interrupted := passed(), passed(), passed()
	withError.Err, withWarning.Warning, interrupted.Interrupted = still, still, true

	other := errors.New("something else")

	for name, test := range map[string]struct {
		outcome Outcome
		err     error
		want    int
		running bool
	}{
		"nothing ran":                     {want: 4},
		"passed":                          {outcome: Outcome{Record: passed()}, want: 0},
		"passed, with warnings":           {outcome: Outcome{Record: passed(), Warnings: []error{other}}, want: 0},
		"failed":                          {outcome: Outcome{Record: failed}, want: 1},
		"could not run":                   {outcome: Outcome{Record: &engine.Record{}}, want: 4},
		"interrupted":                     {outcome: Outcome{Record: interrupted}, want: 130},
		"passed, then stopped":            {outcome: Outcome{Record: passed()}, err: git.ErrStopped, want: 130},
		"failed, then stopped":            {outcome: Outcome{Record: failed}, err: git.ErrStopped, want: 130},
		"still running":                   {err: still, want: 4, running: true},
		"still running, stopped":          {err: fmt.Errorf("%w: %w", git.ErrStopped, still), want: 130, running: true},
		"still running, in a warning":     {outcome: Outcome{Record: passed(), Warnings: []error{other, still}}, want: 4, running: true},
		"still running, in the record":    {outcome: Outcome{Record: withError}, want: 4, running: true},
		"still running, at the end":       {outcome: Outcome{Record: withWarning}, want: 4, running: true},
		"still running, at the end, stop": {outcome: Outcome{Record: withWarning}, err: git.ErrStopped, want: 130, running: true},
	} {
		test.outcome.copyPath = "/the/copy"
		test.outcome.conclude(test.err)

		if got := test.outcome.ExitCode(); got != test.want {
			t.Errorf("%s: exit code %d, want %d", name, got, test.want)
		}

		if test.err != nil && !errors.Is(test.outcome.Err, test.err) {
			t.Errorf("%s: %v does not hold %v", name, test.outcome.Err, test.err)
		}

		said := errors.Is(test.outcome.Err, git.ErrStillRunning) && strings.Contains(test.outcome.Err.Error(), `"/the/copy"`)
		if said != test.running {
			t.Errorf("%s: error = %v, says that something is still running: %t, want %t", name, test.outcome.Err, said, test.running)
		}
	}
}

func TestUntilSecondStop(t *testing.T) {
	t.Parallel()

	for name, order := range map[string]string{
		"the context first": "context, channel, start, wait",
		"the channel first": "channel, context, start, wait",
		"one before":        "context, start, channel, wait",
		"the other before":  "channel, start, context, wait",
		"both after":        "start, context, channel, wait",
	} {
		ctx, stop := context.WithCancel(t.Context())
		stopNow := make(chan struct{})

		var (
			removal context.Context
			cancel  context.CancelCauseFunc
			stops   int
		)

		for step := range strings.SplitSeq(order, ", ") {
			switch step {
			case "context":
				stop()

				stops++
			case "channel":
				close(stopNow)

				stops++
			case "start":
				removal, cancel = untilSecondStop(ctx, stopNow) //nolint:fatcontext // Each case has a context of its own.
				if ended := removal.Err() != nil; ended != (stops == 2) {
					t.Errorf("%s: ended = %t after %d stops", name, ended, stops)
				}
			default:
				<-removal.Done()

				if got := context.Cause(removal); !errors.Is(got, errSecondStop) {
					t.Errorf("%s: cause = %v", name, got)
				}

				cancel(nil)
			}
		}

		stop()
	}
}

// Git's own answer for one such name is in the test of a full run.
func TestHideFromGit(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	list := filepath.Join(root, ".git", "info", "exclude")

	if err := hideFromGit(root, nil); err != nil {
		t.Error(err)
	}

	if _, err := os.Lstat(filepath.Dir(list)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("something was made for no files: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(list), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(list, []byte("of a filter"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := hideFromGit(root, []string{`a\b*?[c] `, "!d/#e"}); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(list) //nolint:gosec // The path is in the test's own folder.
	if want := "of a filter\n/a\\\\b\\*\\?\\[c]\\ \n/!d/#e\n"; err != nil || string(content) != want {
		t.Errorf("the list is %q, %v, want %q", content, err, want)
	}
}
