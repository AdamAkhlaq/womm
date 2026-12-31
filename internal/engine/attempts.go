package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// ErrNotBegun is in Record.Err when an old pass of a check could not be deleted, so that
// neither setup nor anything after it ran.
var ErrNotBegun = errors.New("womm started no check")

// Attempt is one run of a check whose old pass was deleted. Exactly one of its methods is
// called, once. Those of several attempts can be called at once.
type Attempt interface {
	// Save keeps the pass of a check. The result is that of a command that passed, after
	// which Verify has found every file as it was. The error is only a warning.
	Save(result *Result) error
	// Discard ends an attempt that did not end in a pass. After an error an old pass may
	// still be there.
	Discard() error
}

// begin has the old pass of each check that is to run deleted. It reports false if one
// could not be, and then nothing more may run. A check without a fingerprint has none.
func (r *run) begin(ctx context.Context) bool {
	if r.Begin == nil {
		return true
	}

	for i := range r.Config.Checks {
		name := r.Config.Checks[i].Name
		found := r.record.Fingerprints[name]

		made, err := found.Get()
		if err != nil {
			continue
		}

		if r.interrupted(ctx) {
			break
		}

		attempt, err := r.askToBegin(name, &made)
		if err != nil {
			r.record.Err = fmt.Errorf("%w. For %s: %w", ErrNotBegun, runlog.Check(name), err)

			return false
		}

		r.attempts[i] = attempt
	}

	return true
}

func (r *run) askToBegin(name string, made *fingerprint.Check) (attempt Attempt, err error) {
	defer catch("the deletion of an old pass", &err)

	return r.Begin(name, made)
}

// end ends the attempt of a check, if it has one that is not over. It goes by what the
// check came to, which nothing changes any more.
func (r *run) end(i int, passed bool) {
	attempt := r.attempts[i]
	if attempt == nil {
		return
	}

	r.attempts[i] = nil

	var warning, failure error

	if passed {
		warning = save(attempt, &r.record.Checks[i])
	} else {
		failure = discard(attempt)
	}

	r.ending.Lock()
	defer r.ending.Unlock()

	if warning != nil {
		r.record.PassWarnings = append(r.record.PassWarnings, warning)
	}

	if failure != nil {
		r.notDiscarded = append(r.notDiscarded, fmt.Errorf("%s: %w", r.record.Checks[i].Command, failure))
	}
}

// endAll ends the attempts of the checks that never ran. It is right to call it at any
// time when no check is running, and again.
func (r *run) endAll() {
	for i := range r.attempts {
		r.end(i, false)
	}
}

func save(attempt Attempt, result *Result) (err error) {
	defer catch("the saving of a pass", &err)

	return attempt.Save(result)
}

func discard(attempt Attempt) (err error) {
	defer catch("the deletion of an old pass", &err)

	return attempt.Discard()
}
