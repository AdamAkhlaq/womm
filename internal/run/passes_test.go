package run_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/run"
)

// Whoever marks a commit does it before Release, and needs the passes until then.
func TestPassesAreHeldUntilRelease(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedProject.copy(t))
	p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen)

	subject := p.choose(t)
	outcome := p.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	other := passes.New(ask(t, subject.Storage.PassesDir))

	for i := range outcome.Record.Checks {
		check := &outcome.Record.Checks[i]
		each := outcome.Record.Fingerprints[subject.Config.Checks[i].Name]

		made, err := each.Get()
		if err != nil {
			t.Fatal(err)
		}

		// How old a pass is goes by when its check started.
		found, why, err := other.Find(made.Fingerprint, time.Now(), time.Hour)
		if found == nil || !found.Started.Equal(check.Started) || found.Took != check.Duration {
			t.Errorf("%s: the pass is %+v, %q, %v, want that of %+v", check.Command, found, why, err, check)
		}
	}

	// This one is not to hold any itself.
	other.Close()

	for _, want := range []int{5, 0} {
		if left, err := other.RemoveUnused(t.Context()); err != nil || left != want {
			t.Errorf("%d passes are in use, %v, want %d", left, err, want)
		}

		if err := subject.Release(); err != nil {
			t.Error(err)
		}
	}
}

// With a limit of 0 every pass is too old that no run uses.
func TestRemoveExpired(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.mustRun(t, "first", true)
	c.repo.Write("womm.yml", "max_age: 0\n"+cachedConfig)
	c.repo.Write("config/tracked", "two\n")
	c.repo.Commit("no pass is young enough")

	subject := c.choose(t)
	left := func() int {
		found, err := os.ReadDir(ask(t, subject.Storage.PassesDir))
		if err != nil {
			t.Fatal(err)
		}

		return len(found)
	}
	remove := func(ctx context.Context, want int) {
		t.Helper()

		if err := subject.RemoveExpired(ctx); err != nil || left() != want {
			t.Errorf("RemoveExpired = %v and leaves %d passes, want %d", err, left(), want)
		}
	}

	// Before the run has come to its passes.
	remove(t.Context(), 1)

	c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	stopped, stop := context.WithCancel(t.Context())
	stop()
	remove(stopped, 2)
	remove(t.Context(), 1)

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	// Without the lock it leaves alone what is no longer held.
	remove(t.Context(), 1)
}

// The longest limit is that of a check, and longer than the one that holds without any.
func TestRemoveExpiredGoesByAge(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.repo.Write("womm.yml", strings.Replace(cachedConfig, "{name: unit,", "{name: unit, max_age: 48h,", 1))
	c.repo.Commit("a limit")

	subject := c.choose(t)
	c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	folder := ask(t, subject.Storage.PassesDir)
	stays := map[string]bool{}

	// An hour is more than this test can take.
	for char, age := range map[string]time.Duration{"1": 47 * time.Hour, "2": 49 * time.Hour} {
		of, err := fingerprint.Parse(strings.Repeat(char, 64))
		if err != nil {
			t.Fatal(err)
		}

		store, started := passes.New(folder), time.Now().Add(-age)

		attempt, err := store.Begin(of)
		if err != nil {
			t.Fatal(err)
		}

		made := fingerprint.Check{Fingerprint: of, Definition: of, Files: of, Setup: of, Versions: of, Machine: of, Environment: of, Copied: of}
		if saved, saveErr := attempt.Save(&passes.Record{Name: "unit", Check: made, Passed: true, Tree: subject.Snapshot.Tree, Commit: subject.Snapshot.Commit, Started: started, Womm: development}); !saved || saveErr != nil {
			t.Fatalf("Save = %t, %v", saved, saveErr)
		}

		store.Close()

		path := filepath.Join(folder, of.String())
		if err = os.Chtimes(path, started, started); err != nil {
			t.Fatal(err)
		}

		stays[path] = age < 48*time.Hour
	}

	if err := subject.RemoveExpired(t.Context()); err != nil {
		t.Fatal(err)
	}

	for path, want := range stays {
		if _, err := os.Lstat(path); (err == nil) != want {
			t.Errorf("%q is there: %t, want %t", path, err == nil, want)
		}
	}
}
