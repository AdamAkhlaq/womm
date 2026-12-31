package run_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/run"
)

// Whoever marks a commit does it before Release, and needs the passes until then.
func TestPassesAreHeldUntilRelease(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedRepo(t))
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
