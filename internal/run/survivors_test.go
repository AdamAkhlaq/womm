package run_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/survivors"
)

// assertRunFiles counts the files by which the next run finds what is left.
func (p *project) assertRunFiles(t *testing.T, want int) {
	t.Helper()

	found, err := filepath.Glob(filepath.Join(p.options.CacheDir, "womm", "runs", "*", "run-*"))
	if err != nil || len(found) != want {
		t.Errorf("the files of runs are %q, %v, want %d", found, err, want)
	}
}

func TestSomethingOfAnEarlierRunStillRuns(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	subject := c.choose(t)
	c.assertRunFiles(t, 1)

	place := subject.Storage
	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	c.assertRunFiles(t, 0)

	earlier, err := survivors.Begin(ask(t, place.RunsPath))
	if err != nil {
		t.Fatal(err)
	}

	left := filepath.Join(ask(t, place.CopyPath), "left")
	if err = errors.Join(os.MkdirAll(filepath.Dir(left), 0o700), os.WriteFile(left, nil, 0o600)); err != nil {
		t.Fatal(err)
	}

	_, err = run.Choose(t.Context(), &c.options)
	if _, found := errors.AsType[*survivors.StillRunningError](err); !found || run.ExitCode(err) != 4 {
		t.Errorf("Choose = %v, with the exit code %d, want a StillRunningError and 4", err, run.ExitCode(err))
	}

	if _, err = os.Lstat(left); err != nil {
		t.Errorf("the copy of the earlier run was touched: %v", err)
	}

	if last := lastAttempt(t, c.logsFolder(t)); last.RunID != "" || last.ExitCode != 4 || last.Ended.IsZero() {
		t.Errorf("the attempt is %+v, want one without an id that ended with exit code 4", last)
	}

	c.assertLockFree(t)

	if err = earlier.End(); err != nil {
		t.Fatal(err)
	}

	subject = c.choose(t)
	c.test(t, t.Context(), subject, &run.TestOptions{Keep: true}, 0)
	c.assertRunFiles(t, 1)

	if err = subject.Release(); err != nil {
		t.Error(err)
	}

	c.assertRunFiles(t, 0)
}

// Whatever is said to be still running is for the next run to find.
func TestRunThatLeavesItsFile(t *testing.T) {
	t.Parallel()

	for name, left := range map[string]struct {
		err  error
		want int
	}{
		"of git":       {fmt.Errorf("git: %w", git.ErrStillRunning), 1},
		"of a command": {fmt.Errorf("unit: %w", command.ErrStillRunning), 1},
		"nothing":      {errors.New("something else"), 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := newCached(t)
			subject := c.choose(t)
			subject.StaleBase = left.err
			subject.Test(t.Context(), &run.TestOptions{})

			// One is enough, whatever comes later.
			subject.StaleBase = nil
			subject.Test(t.Context(), &run.TestOptions{})

			if err := subject.Release(); err != nil {
				t.Error(err)
			}

			c.assertRunFiles(t, left.want)
			c.assertLockFree(t)
		})
	}
}

// The same goes for git that Choose started, also if womm is told to stop.
func gitStillRuns(t *testing.T) {
	t.Parallel()

	for name, left := range map[string]struct {
		err  error
		want int
	}{
		"it is":   {fmt.Errorf("git: %w", git.ErrStillRunning), 1},
		"nothing": {errors.New("something else"), 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := copyAt(t, onBranch("feature"))
			ctx, cancel := context.WithCancel(t.Context())

			_, err := run.ChooseFetching(ctx, &p.options, func(*snapshot.Store, context.Context, string) (snapshot.Base, error) {
				cancel()

				return snapshot.Base{}, left.err
			})
			if !errors.Is(err, left.err) || run.ExitCode(err) != 130 {
				t.Errorf("Choose = %v", err)
			}

			p.assertRunFiles(t, left.want)
			p.assertLockFree(t)
		})
	}
}

// The checks count all the same.
func TestFileOfTheRunCannotBeRemoved(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	subject := c.choose(t)
	c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	// Not even root removes a file from what is no folder.
	c.spoilFull(t, ask(t, subject.Storage.RunsPath))

	if err := subject.Release(); err == nil || !strings.Contains(err.Error(), "womm could not remove its file") {
		t.Errorf("Release = %v", err)
	}

	c.assertLockFree(t)

	if _, err := run.Choose(t.Context(), &c.options); run.ExitCode(err) != 4 {
		t.Errorf("Choose = %v, with the exit code %d, want 4", err, run.ExitCode(err))
	}

	c.assertLockFree(t)
}

// spoilFull puts a file in the place of a folder with something in it.
func (c *commands) spoilFull(t *testing.T, folder string) {
	t.Helper()

	if err := errors.Join(os.Rename(folder, folder+"-moved"), os.WriteFile(folder, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
}
