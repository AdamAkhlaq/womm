package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// ErrNotBegun is in Record.Err when an old pass of a check could not be deleted, or not be
// looked for, so that neither setup nor anything after it ran.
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
// could still be there, and then nothing more may run.
func (r *run) begin(ctx context.Context) bool {
	if r.Begin == nil {
		return true
	}

	// Asked before any pass goes, because the others are still true.
	if err := r.unknown(); err != nil && !r.interrupted(ctx) {
		r.record.Err = err

		return false
	}

	for i := range r.Config.Checks {
		if r.record.Checks[i].State == NotSelected {
			continue
		}

		if r.interrupted(ctx) {
			break
		}

		name := r.Config.Checks[i].Name

		attempt, err := r.askToBegin(name, new(r.record.Fingerprints[name].made))
		if err != nil {
			r.record.Err = fmt.Errorf("%w. For %s: %w", ErrNotBegun, runlog.Check(name), err)

			return false
		}

		r.attempts[i] = attempt
	}

	return true
}

// unknown returns an error if a check that is to run has no fingerprint at all. It could
// fail while an old pass of it stays, and a later run would find that.
func (r *run) unknown() error {
	for i := range r.record.Checks {
		found := r.record.Fingerprints[r.Config.Checks[i].Name]
		if r.record.Checks[i].State == NotSelected || !found.made.Fingerprint.IsZero() {
			continue
		}

		_, why := found.Get()

		return fmt.Errorf("%w, because it could not tell under which fingerprint an old result of %s may be saved, and so could not delete it:\n%w\nCorrect that if you can, and run womm again", ErrNotBegun, r.record.Checks[i].Command, why)
	}

	return nil
}

func (r *run) askToBegin(name string, made *fingerprint.Check) (attempt Attempt, err error) {
	defer catch("the deletion of an old pass", &err)

	return r.Begin(name, made)
}

// end ends the attempt of a check, if it has one that is not over. It goes by what the
// check came to, which nothing changes any more, and keeps no pass that does not cover
// everything.
func (r *run) end(i int, passed bool) {
	attempt := r.attempts[i]
	if attempt == nil {
		return
	}

	r.attempts[i] = nil

	var warning, failure error

	found := r.record.Fingerprints[r.Config.Checks[i].Name]
	if _, uncovered := found.Get(); passed && uncovered == nil {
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
