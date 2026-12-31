package run

import (
	"cmp"
	"context"
	"fmt"
	"runtime/debug"
	"sync"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/lastseen"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

// notes keep what the checks of a run see, for womm to explain later what has changed.
// They have no part in any result.
type notes struct {
	save   func(check string, sight *lastseen.Sight) error
	checks []noted
	saving sync.WaitGroup
	// failed is the first error of save. Only wait may read it.
	failed error
}

type noted struct {
	check string
	sight *lastseen.Sight
}

// noting returns the Begin of engine.Input. When the last check has begun, and so nothing
// keeps the checks from running any more, it starts to save what they see. The caller then
// calls wait.
func (s *Subject) noting(ctx context.Context, maker *fingerprinter, kept *notes) func(string, *fingerprint.Check) (engine.Attempt, error) {
	return func(check string, made *fingerprint.Check) (engine.Attempt, error) {
		begun, err := s.begin(check, made)
		if err != nil {
			return nil, err
		}

		kept.checks = append(kept.checks, noted{check, &lastseen.Sight{Parts: *made, Files: maker.seen[check], At: s.attempt.Began, Womm: s.version}})
		if len(kept.checks) == len(maker.seen) {
			kept.start(ctx)
		}

		return begun, nil
	}
}

// saveSight needs the lock of the working folder, as whatever writes into the storage.
func (s *Subject) saveSight(check string, sight *lastseen.Sight) error {
	store, err := lastseen.New(s.Storage)
	if err != nil {
		return err
	}

	return store.Save(check, sight)
}

// start saves one after the other, beside the checks, because each takes a moment in a
// large project. It begins with no other once the context has ended.
func (n *notes) start(ctx context.Context) {
	n.saving.Go(func() {
		for i := range n.checks {
			if ctx.Err() != nil {
				return
			}

			n.failed = cmp.Or(n.failed, n.saveOne(&n.checks[i]))
			// The list of files can be long.
			n.checks[i].sight = nil
		}
	})
}

func (n *notes) saveOne(each *noted) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = &schedule.PanicError{Task: "the saving of what a check saw", Value: value, Stack: debug.Stack()}
		}
	}()

	return n.save(each.check, each.sight)
}

// wait returns when nothing is being saved any more, with a warning if something could not
// be. The same reason mostly holds for every check, so there is only one.
func (n *notes) wait() error {
	n.saving.Wait()

	if n.failed == nil {
		return nil
	}

	return fmt.Errorf("womm could not note what all the checks of this run saw, so it may not be able to say later what has changed since then. It changes no result: %w", n.failed)
}
