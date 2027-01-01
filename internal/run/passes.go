package run

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/passes"
)

// attempt is one run of a check on what the subject tests.
type attempt struct {
	*passes.Attempt

	subject *Subject
	check   string
	made    fingerprint.Check
}

// RemoveExpired removes the passes of the project that are too old for every check of the
// config, but none that a run is using, this one included. Call it when the result is known
// and nothing needs the run's own passes any more, before Release. It does nothing if Test
// never came to the passes, or once womm was told to stop.
//
// An error is no more than a warning: no pass that is too old is reused because of it, and
// the next run tries again.
func (s *Subject) RemoveExpired(ctx context.Context) error {
	if s.passes == nil || s.released {
		return nil
	}

	err := s.passes.RemoveExpired(ctx, time.Now(), s.Config.LongestMaxAge())
	if err == nil || ctx.Err() != nil {
		return nil //nolint:nilerr // The next run does the rest.
	}

	return fmt.Errorf("womm could not remove all old results of checks, which takes nothing away from this run: %w", err)
}

func (s *Subject) begin(check string, made *fingerprint.Check) (engine.Attempt, error) {
	begun, err := s.passes.Begin(made.Fingerprint)
	if err != nil {
		return nil, err
	}

	return &attempt{Attempt: begun, subject: s, check: check, made: *made}, nil
}

// Save says nothing if the attempt has lost the right to save, because the same check has
// begun or failed in another run since.
func (a *attempt) Save(result *engine.Result) error {
	taken := &a.subject.Snapshot

	var output *passes.Output
	if result.Advisory {
		var err error

		if output, err = a.subject.output(result.Command); output == nil {
			return errors.Join(err, a.Discard())
		}
	}

	_, err := a.Attempt.Save(&passes.Record{
		Name: a.check, Check: a.made, Passed: true, Output: output,
		Tree: taken.Tree, Commit: taken.Commit, Base: taken.Base,
		Started: result.Started, Took: result.Duration, Womm: a.subject.version,
	})

	return err
}
