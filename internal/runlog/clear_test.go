package runlog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func clearLogs(t *testing.T, ctx context.Context, folder string) error { //nolint:revive // As everywhere in tests.
	t.Helper()

	logs, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = logs.Close() }()

	return Clear(ctx, logs, folder)
}

func put(t *testing.T, path string) {
	t.Helper()

	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("not womm's"), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func names(t *testing.T, folder string) []string {
	t.Helper()

	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}

	found := make([]string, 0, len(entries))
	for _, entry := range entries {
		found = append(found, entry.Name())
	}

	return found
}

func TestClear(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)

	for range 3 {
		run := start(t, folder)
		for _, command := range []Command{Versions(1), Setup(), Before(2), Check("unit"), After(3)} {
			writeLog(t, run, command, "output")
		}

		if err := run.NoteReused(Check("lint")); err != nil {
			t.Fatal(err)
		}
	}

	if err := (&Attempt{RunID: "r", Began: time.Now()}).Write(folder); err != nil {
		t.Fatal(err)
	}

	put(t, filepath.Join(folder, attemptName+newSuffix))

	if err := errors.Join(clearLogs(t, t.Context(), folder), clearLogs(t, t.Context(), folder)); err != nil {
		t.Fatal(err)
	}

	if left := names(t, folder); len(left) != 0 {
		t.Errorf("there is %q", left)
	}
}

func TestClearLeavesWhatIsNotWomms(t *testing.T) {
	t.Parallel()

	folder, outside := gittest.TempDir(t), gittest.TempDir(t)
	put(t, filepath.Join(outside, "setup.log"))

	run := start(t, folder)
	writeLog(t, run, Setup(), "output")

	strangers := []string{"notes.log", "check-Unit.log", "versions-01.log", "setup.log.old", "setup.reused", "deep/setup.log", "check-dir.log/setup.log"}
	for _, name := range strangers {
		put(t, filepath.Join(run.path, name))
	}

	for _, name := range []string{"notes", "mine/setup.log", "1-rabcdefghijkl/setup.log", "000000000009-rabcdefghijk/setup.log"} {
		put(t, filepath.Join(folder, name))
	}

	// Links with the names that womm uses.
	linked := filepath.Join(folder, "000000000007-rabcdefghijkl")
	if err := errors.Join(os.Symlink(outside, linked), os.Symlink(filepath.Join(outside, "setup.log"), filepath.Join(run.path, "check-link.log")), os.Symlink(outside, filepath.Join(folder, attemptName))); err != nil {
		t.Fatal(err)
	}

	before := gittest.Fingerprint(t, folder)

	gittest.AssertUnchanged(t, outside, func() {
		if err := clearLogs(t, t.Context(), folder); err != nil {
			t.Error(err)
		}
	})

	gone := gittest.Changes(before, gittest.Fingerprint(t, folder))
	// The folder of the run changes with it.
	name := filepath.Base(run.path)
	if want := []string{name, filepath.Join(name, "setup.log")}; !slices.Equal(gone, want) {
		t.Errorf("%q changed or went, want %q", gone, want)
	}
}

// The oldest run goes first, and what says how the last one ended before any.
func TestClearIsStopped(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)

	var logs []string

	for range 3 {
		run := start(t, folder)
		for _, command := range []Command{Setup(), Versions(1)} {
			writeLog(t, run, command, "output")
			logs = append(logs, logPath(t, run, command))
		}
	}

	put(t, filepath.Join(folder, attemptName))

	// Once for the run, and once for its first file.
	for len(logs) > 0 {
		err := clearLogs(t, &asked{Context: t.Context(), stop: 2}, folder)
		logs = logs[1:]

		if len(logs) > 0 {
			assertAdvice(t, err, "Try again")

			if !errors.Is(err, context.Canceled) {
				t.Errorf("error = %v, want that it was stopped", err)
			}
		} else if err != nil {
			t.Error(err)
		}

		left, err := filepath.Glob(filepath.Join(folder, "*", "*"))
		if err != nil || !slices.Equal(left, logs) {
			t.Errorf("there is %q, %v, want %q", left, err, logs)
		}

		if slices.Contains(names(t, folder), attemptName) {
			t.Error("the last attempt is still there")
		}
	}

	if left := names(t, folder); len(left) != 0 {
		t.Errorf("there is %q", left)
	}
}

// Folders that are closed too early stand in for a disk with errors, each time at another
// point.
func TestClearAfterAnError(t *testing.T) {
	t.Parallel()

	for nth := 1; ; nth++ {
		folder := gittest.TempDir(t)
		first, second := start(t, folder), start(t, folder)
		writeLog(t, first, Setup(), "output")
		writeLog(t, second, Setup(), "output")
		put(t, filepath.Join(folder, attemptName))

		logs, err := os.OpenRoot(folder)
		if err != nil {
			t.Fatal(err)
		}

		var (
			failing string
			ofRun   bool
			steps   int
			opened  []*os.Root
		)

		err = clearAll(t.Context(), logs, folder, func(path string, in *os.Root) {
			if in != logs {
				opened = append(opened, in)
			}

			steps++
			if steps == nth {
				failing, ofRun = path, in != logs
				_ = in.Close()
			}
		})
		_ = logs.Close()

		for _, folder := range opened {
			if _, closed := folder.Stat("."); !errors.Is(closed, os.ErrClosed) {
				t.Errorf("step %d: %q is still open", nth, folder.Name())
			}
		}

		if failing == "" {
			// Three for the folder, and four for each run.
			if err != nil || steps != 11 {
				t.Errorf("there were %d steps, and then %v", steps, err)
			}

			break
		}

		if !errors.Is(err, os.ErrClosed) {
			t.Errorf("step %d: error = %v", nth, err)
		}

		assertAdvice(t, err, strconv.Quote(failing))

		// The last attempt speaks of the last run.
		if failing == filepath.Join(folder, attemptName) {
			assertAdvice(t, err, "womm left the logs of every run")
			assertRuns(t, folder, second, first)

			if left := names(t, folder); !slices.Contains(left, attemptName) {
				t.Errorf("there is %q", left)
			}
		}

		// What is wrong with one run does not keep the next.
		if ofRun && strings.HasPrefix(failing, first.path) {
			assertRuns(t, folder, first)
		}
	}
}

func TestClearWhenARunGoes(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	run := start(t, folder)

	err := clearLogs(t, &asked{Context: t.Context(), stop: 1, before: func() {
		if err := os.Remove(run.path); err != nil {
			t.Error(err)
		}
	}}, folder)
	if err != nil {
		t.Error(err)
	}
}

// asked ends after it was asked a number of times.
type asked struct {
	context.Context //nolint:containedctx // It is one.

	stop int
	// before is called each time, unless it is nil.
	before func()
}

func (a *asked) Err() error {
	a.stop--

	if a.before != nil {
		a.before()
	}

	if a.stop < 0 {
		return context.Canceled
	}

	return nil
}

func TestClearGoesOn(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("permission bits do not stop root")
	}

	folder := gittest.TempDir(t)
	first, second := start(t, folder), start(t, folder)
	writeLog(t, first, Setup(), "output")
	writeLog(t, second, Setup(), "output")

	if err := os.Chmod(first.path, 0o500); err != nil { //nolint:gosec // It is a folder.
		t.Fatal(err)
	}

	err := clearLogs(t, t.Context(), folder)
	assertAdvice(t, err, logPath(t, first, Setup()))
	assertAdvice(t, err, "try again")
	assertRuns(t, folder, first)

	if strings.Count(err.Error(), "could not be removed") != 1 {
		t.Errorf("the error says one thing twice: %v", err)
	}

	if err := os.Chmod(first.path, 0o700); err != nil { //nolint:gosec // It is a folder.
		t.Fatal(err)
	}
}
