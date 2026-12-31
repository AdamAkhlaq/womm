package run_test

import (
	"testing"

	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/run"
)

// Whoever marks a commit does it before Release, and needs the passes until then.
func TestPassesAreHeldUntilRelease(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedRepo(t))
	p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen)

	subject := p.choose(t)
	p.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	other := passes.New(ask(t, subject.Storage.PassesDir))

	for _, want := range []int{5, 0} {
		if left, err := other.RemoveUnused(t.Context()); err != nil || left != want {
			t.Errorf("%d passes are in use, %v, want %d", left, err, want)
		}

		if err := subject.Release(); err != nil {
			t.Error(err)
		}
	}
}
