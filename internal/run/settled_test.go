package run

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/schedule"
	"github.com/AdamAkhlaq/womm/internal/survivors"
)

// No command that womm can start in a test is still running after womm killed it.
func TestStillRunsWhereverItIsSaid(t *testing.T) {
	t.Parallel()

	still := fmt.Errorf("sh: %w", command.ErrStillRunning)
	results := func(err error) []engine.Result { return []engine.Result{{}, {Err: err}} }

	for _, err := range []error{still, &schedule.PanicError{}, errors.New("something else")} {
		for name, outcome := range map[string]Outcome{
			"the error":              {Err: err},
			"a warning":              {Warnings: []error{nil, err}},
			"the files":              {Record: &engine.Record{Err: err}},
			"the files at the end":   {Record: &engine.Record{Warning: err}},
			"the setup cache":        {Record: &engine.Record{Cache: engine.CacheRecord{Warnings: []error{err}}}},
			"a fingerprint":          {Record: &engine.Record{Fingerprints: map[string]engine.CheckFingerprint{"a": {}, "b": engine.NotFingerprinted(err)}}},
			"versions":               {Record: &engine.Record{Versions: results(err)}},
			"setup":                  {Record: &engine.Record{Setup: results(err)}},
			"before":                 {Record: &engine.Record{Before: results(err)}},
			"a check":                {Record: &engine.Record{Checks: results(err)}},
			"after":                  {Record: &engine.Record{After: results(err)}},
			"after, was interrupted": {Record: &engine.Record{After: results(err), Interrupted: true}},
		} {
			if got, want := outcome.leftRunning(), err.Error() != "something else"; got != want {
				t.Errorf("%v in %s: %t, want %t", err, name, got, want)
			}
		}
	}
}

// After a stop the engine has no error of its own to say it in.
func TestGitStillListsTheFiles(t *testing.T) {
	t.Parallel()

	still := fmt.Errorf("git ls-tree: %w", git.ErrStillRunning)

	for name, test := range map[string]struct {
		stopped bool
		err     error
		// want is what the run has to find out, and code its exit code.
		want bool
		code int
	}{
		"still running":          {err: still, want: true, code: 4},
		"still running, stopped": {err: still, stopped: true, want: true, code: 130},
		"a panic":                {want: true, code: 4},
		"a panic, stopped":       {stopped: true, want: true, code: 130},
		"another error":          {err: errors.New("something else"), code: 4},
		"another error, stopped": {err: errors.New("something else"), stopped: true, code: 130},
	} {
		f := someFingerprinter(t)
		f.subject.Config.Versions = nil

		ctx, cancel := context.WithCancel(t.Context())

		outcome := &Outcome{copyPath: "/the/copy", Record: engine.Run(ctx, engine.Input{
			Config: f.subject.Config, Env: f.env,
			Begin: func(string, *fingerprint.Check) (engine.Attempt, error) {
				t.Errorf("%s: a check was begun", name)

				return nil, errors.New("not here")
			},
			Fingerprints: func(ctx context.Context, checks []config.Check, _ []engine.Result) map[string]engine.CheckFingerprint {
				if test.stopped {
					cancel()
				}

				if test.err == nil {
					panic("fault")
				}

				found := map[string]engine.CheckFingerprint{}
				for i := range checks {
					found[checks[i].Name] = f.ofCheck(ctx, &checks[i], nil, test.err, nil)
				}

				return found
			},
		})}

		outcome.conclude(interrupted(ctx, nil, nil))
		cancel()

		if got := outcome.leftRunning(); got != test.want {
			t.Errorf("%s: something may still be running: %t, want %t", name, got, test.want)
		}

		if said := errors.Is(outcome.Err, git.ErrStillRunning); said != errors.Is(test.err, git.ErrStillRunning) || outcome.ExitCode() != test.code {
			t.Errorf("%s: Err = %v and exit code %d, want %d", name, outcome.Err, outcome.ExitCode(), test.code)
		}
	}
}

// Saving a pass starts no program, so a panic there leaves nothing.
func TestPanicWhileAPassIsSaved(t *testing.T) {
	t.Parallel()

	outcome := &Outcome{Record: &engine.Record{PassWarnings: []error{&schedule.PanicError{}}}}
	if outcome.leftRunning() {
		t.Error("something may still be running, want that nothing is")
	}
}

// Another run could otherwise find the file of this one before it is gone. A zero Run
// makes End panic, which shows what had been done by then.
func TestEndComesBeforeTheLockIsGivenUp(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "lock")

	held, err := lock.Acquire(path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		if recover() == nil {
			t.Error("End did not panic, so this test shows nothing")
		}

		if _, err := lock.Acquire(path); err == nil {
			t.Error("the lock was given up before End")
		} else if _, ok := errors.AsType[*lock.HeldError](err); !ok {
			t.Error(err)
		}

		if err := held.Release(); err != nil {
			t.Error(err)
		}
	}()

	_ = (&Subject{lock: held, going: &survivors.Run{}, settled: true}).Release()
}
