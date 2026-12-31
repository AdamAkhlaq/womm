package run_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

func lastAttempt(t *testing.T, folder string) *runlog.Attempt {
	t.Helper()

	last, err := runlog.LastAttempt(folder)
	if err != nil {
		t.Fatal(err)
	}

	return last
}

// logsFolder is the only one below the cache folder of a project.
func (p *project) logsFolder(t *testing.T) string {
	t.Helper()

	found, err := filepath.Glob(filepath.Join(p.options.CacheDir, "womm", "v*", "folders", "*", "logs"))
	if err != nil || len(found) != 1 {
		t.Fatalf("the logs folders are %q, %v, want one", found, err)
	}

	return found[0]
}

func TestAttemptWithoutLogs(t *testing.T) {
	t.Parallel()

	p := newCached(t)
	p.repo.Checkout("feature")
	p.repo.Git("remote", "add", "origin", "file:///nowhere")
	p.options.Base = new("main")

	fetches, before := 0, time.Now()

	_, err := run.ChooseFetching(t.Context(), &p.options, func(*snapshot.Store, context.Context, string) (snapshot.Base, error) {
		fetches++

		if last := lastAttempt(t, p.logsFolder(t)); last.Began.Before(before) || last.Began.After(time.Now()) || !last.Ended.IsZero() || last.RunID != "" {
			t.Errorf("while womm fetches, the attempt is %+v", last)
		}

		return snapshot.Base{}, snapshot.ErrNoSuchBranch
	})
	if fetches != 1 || !errors.Is(err, snapshot.ErrNoSuchBranch) {
		t.Fatalf("%d fetches, and Choose = %v", fetches, err)
	}

	if last := lastAttempt(t, p.logsFolder(t)); last.Ended.Before(last.Began) || last.ExitCode != 2 || last.RunID != "" {
		t.Errorf("the attempt is %+v, want that it ended with exit code 2", last)
	}
}

// Whoever does not get the lock leaves alone what the one that has it wrote.
func TestAttemptBesideAnother(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	subject := c.choose(t)
	before := *lastAttempt(t, c.logsFolder(t))

	second, err := run.Choose(t.Context(), &c.options)
	if held, ok := errors.AsType[*lock.HeldError](err); !ok || second != nil || run.ExitCode(err) != 4 || held.Path != c.lockPath(t) {
		t.Errorf("a second Choose = %v, %v, want that the lock is held", second, err)
	}

	if last := lastAttempt(t, c.logsFolder(t)); *last != before {
		t.Errorf("the attempt is %+v, want %+v", last, before)
	}

	c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	before = *lastAttempt(t, c.logsFolder(t))
	subject.Test(t.Context(), &run.TestOptions{})

	if last := lastAttempt(t, c.logsFolder(t)); *last != before {
		t.Errorf("without the lock the attempt became %+v, want %+v", last, before)
	}
}

func TestAttemptThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	subject := c.choose(t)
	path := filepath.Join(c.logsFolder(t), "last-attempt")

	// block makes only the next writing fail, as a disk does that has room again once the
	// old file is gone.
	block := func() {
		if err := errors.Join(os.RemoveAll(path), os.Mkdir(path, 0o700)); err != nil {
			t.Fatal(err)
		}
	}

	// With the logs, which then have no folder.
	block()

	outcome := c.test(t, t.Context(), subject, &run.TestOptions{}, 4)
	if outcome.Record != nil || len(outcome.Warnings) != 0 || !strings.Contains(outcome.Err.Error(), "could not write down") {
		t.Errorf("Err = %v and warnings = %v", outcome.Err, outcome.Warnings)
	}

	assertNoLogs := func() {
		if last := lastAttempt(t, c.logsFolder(t)); last.RunID != "" || last.ExitCode != 4 || last.Ended.IsZero() {
			t.Errorf("the attempt is %+v, want one without an id that ended with exit code 4", last)
		}
	}
	assertNoLogs()

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	// At the start.
	block()

	if _, err := run.Choose(t.Context(), &c.options); run.ExitCode(err) != 4 || !strings.Contains(err.Error(), "could not write down") {
		t.Errorf("Choose = %v, want that the attempt cannot be written", err)
	}

	c.assertLockFree(t)

	assertNoLogs()

	// At the end, when the checks count all the same.
	c.put(t, "setup-hook", "mkdir -p '"+path+".new/in it'")

	outcome, _ = c.run(t, t.Context(), 0)
	if len(outcome.Warnings) != 1 || !strings.Contains(outcome.Warnings[0].Error(), "could not write down") {
		t.Errorf("warnings = %v", outcome.Warnings)
	}

	if last, err := runlog.LastAttempt(c.logsFolder(t)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("LastAttempt = %+v, %v, want none, because it would say that the run is still going", last, err)
	}
}

// The folder for the logs cannot be made, so there are none to look for.
func TestAttemptWhoseLogsCannotStart(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	subject := c.choose(t)

	if err := os.Mkdir(filepath.Join(c.logsFolder(t), "999999999999999999-raaaaaaaaaaaa"), 0o700); err != nil {
		t.Fatal(err)
	}

	c.test(t, t.Context(), subject, &run.TestOptions{}, 4)

	if last := lastAttempt(t, c.logsFolder(t)); last.RunID != "" || last.ExitCode != 4 || last.Ended.IsZero() {
		t.Errorf("the attempt is %+v, want one without an id that ended with exit code 4", last)
	}
}
