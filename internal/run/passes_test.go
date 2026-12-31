package run_test

import (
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
