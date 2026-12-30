package passes

import (
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
)

// history holds what many runs of one check did, on a clock that only counts. A run is
// known by the version of womm in its record.
type history struct {
	clock atomic.Int64

	mutex sync.Mutex
	// asked and began say when Begin was called and when it had returned.
	asked, began map[string]int64
}

func (h *history) note(times map[string]int64, run string, at int64) {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	times[run] = at
}

// overtaken returns a run that began wholly after another one, and before a moment.
func (h *history) overtaken(run string, before int64) string {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	for other, at := range h.began {
		if h.asked[other] > h.began[run] && at < before {
			return other
		}
	}

	return ""
}

// look reports whether there was a pass.
func (h *history) look(t *testing.T, store *Store) bool {
	t.Helper()

	before := h.clock.Add(1)

	record, _, err := store.Find(hash(t, "f"), now, day)
	if err != nil {
		t.Error(err)
	}

	if record == nil {
		return false
	}

	if later := h.overtaken(record.Womm, before); later != "" {
		t.Errorf("the pass of run %s was found after run %s had begun", record.Womm, later)
	}

	return true
}

// run begins a run, which ends in a pass most of the time, and reports whether that was
// saved.
func (h *history) run(t *testing.T, store *Store, name string, passes bool) bool {
	t.Helper()

	record := result(t, hash(t, "f"))
	record.Womm = name

	h.note(h.asked, name, h.clock.Add(1))

	attempt, err := store.Begin(hash(t, "f"))
	if err != nil {
		t.Error(err)

		return false
	}

	h.note(h.began, name, h.clock.Add(1))

	saved := false
	if passes {
		saved, err = attempt.Save(record)
	} else {
		// To the others this is as if yet another run had begun.
		h.note(h.asked, name+" failed", h.clock.Add(1))

		if err = attempt.Discard(); err == nil {
			h.note(h.began, name+" failed", h.clock.Add(1))
		}
	}

	if err != nil {
		t.Error(err)
	}

	return saved
}

// Runs in several folders begin, pass, fail and look at any time. Nobody ever finds the
// pass of a run after a later one has begun, or after any run that was going on at the same
// time has failed.
func TestManyRunsAtOnce(t *testing.T) {
	t.Parallel()

	const (
		folders = 4
		runs    = 200
	)

	path := t.TempDir()
	past := &history{asked: map[string]int64{}, began: map[string]int64{}}

	var (
		all         sync.WaitGroup
		saved, seen atomic.Int64
	)

	for folder := range folders {
		all.Go(func() {
			random := rand.New(rand.NewPCG(3, uint64(folder))) //nolint:gosec // The same choices every time.

			for run := range runs {
				if past.run(t, New(path), fmt.Sprintf("%d-%d", folder, run), random.IntN(4) > 0) {
					saved.Add(1)
				}

				if past.look(t, New(path)) {
					seen.Add(1)
				}
			}
		})
	}

	// These only look, also while a pass is being replaced.
	all.Go(func() {
		for range folders * runs {
			past.look(t, New(path))
		}
	})

	all.Wait()

	t.Logf("of %d runs, %d were saved, and a pass was seen %d times", folders*runs, saved.Load(), seen.Load())

	// Nobody else is there any more.
	if !past.run(t, New(path), "last", true) || !past.look(t, New(path)) {
		t.Error("the last run has no pass")
	}
}
