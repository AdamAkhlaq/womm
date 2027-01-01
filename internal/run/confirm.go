package run

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

// ErrPassGone is in the error of ConfirmPass if a blocking check has no pass that counts.
// The run itself can have passed all the same.
var ErrPassGone = errors.New("womm does not mark a commit without a valid pass of every blocking check")

// ConfirmPass returns nil only if the commit, given by its full hash, may be marked as
// passed at this moment. It holds the conditions of section 9 of the build plan, under
// "Success", in the order that they have there. Nothing else in womm may decide this.
//
// It judges what the last call of Test came to. Ask it only after a run whose exit code is 0,
// right before every try to mark the commit, and before Release. It changes nothing. Its
// error says what to do next, so the caller adds nothing to it.
func (s *Subject) ConfirmPass(ctx context.Context, commit string) error {
	// Asked last of all, so that nothing is marked once womm was told to stop.
	return interrupted(ctx, s.stopNow, s.confirm(ctx, commit))
}

func (s *Subject) confirm(ctx context.Context, commit string) error {
	if s.lock == nil || s.released || s.passes == nil || s.outcome == nil || s.outcome.Record == nil {
		return errors.New("womm tried to mark a commit for a run that has no result or is over, so it did not mark it. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues")
	}

	// "The tested snapshot is exactly the commit's own files."
	if err := s.confirmOwnFiles(ctx, commit); err != nil {
		return err
	}

	// "At least one blocking check exists."
	if len(s.blocking()) == 0 {
		return errors.New("womm does not mark a commit without a blocking check. In womm.yml, take `advisory: true` away from a check that has to pass, commit that and run womm again")
	}

	// "Every blocking check holds a valid pass for that snapshot", and "each of those passes
	// has just been read again from the store".
	if err := s.confirmPasses(time.Now()); err != nil {
		return err
	}

	// "Nothing blocking failed in this run." Neither may it have been a partial run, or one
	// that womm cannot judge.
	if verdict := s.outcome.Record.Verdict(); s.outcome.Err != nil || verdict != engine.RunPassed {
		return fmt.Errorf("womm does not mark a commit as passed after a run that did not pass as a whole (%s). Correct what did not pass, then run womm again with every check, which means without `--only`", verdict)
	}

	// The plan does not name this one. It comes last, so that as little as possible can
	// happen between it and the request.
	if err := s.lock.InPlace(); err != nil {
		return fmt.Errorf("womm did not mark the commit: %w", err)
	}

	return nil
}

// confirmOwnFiles takes the snapshot of the commit once more and compares it with the one
// that was tested. That has to be of the commit that HEAD named at the start of the run,
// wherever HEAD is by now. OwnFiles has no say in this: a branch behind its base is not
// marked, also if the merge changes no file.
func (s *Subject) confirmOwnFiles(ctx context.Context, commit string) error {
	tested := &s.Snapshot
	if tested.Kind != snapshot.Exact || tested.Commit != commit || s.Decision.Head.Commit != commit {
		return fmt.Errorf("womm does not mark commit %s, because this run did not test exactly that commit. Check that commit out and run womm again without `--wip`. If its branch is behind its base, first merge the base into the branch or rebase the branch, because womm marks a commit only if it already contains its base branch", commit)
	}

	again, err := s.Store.Exact(ctx, commit)
	if err != nil {
		return fmt.Errorf("womm could not make sure that it tested the files of commit %s: %w", commit, err)
	}

	if again.Kind != snapshot.Exact || again.Commit != commit || again.Tree != tested.Tree {
		return fmt.Errorf("womm does not mark commit %s, because its files are not the ones that this run tested. Run womm again. If this comes back, it is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", commit)
	}

	return nil
}

// blocking returns the checks that have to pass.
func (s *Subject) blocking() []*config.Check {
	var found []*config.Check

	for i := range s.Config.Checks {
		if check := &s.Config.Checks[i]; !check.Advisory {
			found = append(found, check)
		}
	}

	return found
}

// confirmPasses reads the pass of every blocking check from the store, whether this run
// saved or reused it. The error names each check without one.
func (s *Subject) confirmPasses(now time.Time) error {
	var gone []error

	for _, check := range s.blocking() {
		// Without an entry there is no fingerprint.
		each := s.outcome.Record.Fingerprints[check.Name]
		name := runlog.Check(check.Name)

		made, err := each.Get()
		if err != nil {
			if s.leftOut(name) {
				err = fmt.Errorf("%w, because this run left it out. Run womm again with every check, which means without `--only`", err)
			}

			gone = append(gone, fmt.Errorf("%s has none: %w", name, err))

			continue
		}

		why, err := s.passCounts(check, made.Fingerprint, now)

		switch {
		case err != nil:
			gone = append(gone, fmt.Errorf("womm could not look for that of %s: %w", name, err))
		case why != "":
			gone = append(gone, fmt.Errorf("that of %s does not count now: %s", name, why))
		}
	}

	if len(gone) == 0 {
		return nil
	}

	return fmt.Errorf("%w:\n%w", ErrPassGone, errors.Join(gone...))
}

// leftOut reports whether --only kept a check from running. Without a fingerprint alone
// that is not known, because a versions command that failed leaves none either.
func (s *Subject) leftOut(check runlog.Command) bool {
	return slices.ContainsFunc(s.outcome.Record.Checks, func(result engine.Result) bool {
		return result.Command == check && result.State == engine.NotSelected
	})
}

// passCounts looks for the pass of a check, and says why there is none that counts. It
// alone decides how old one may be: less than max_age, also if this run has saved it.
func (s *Subject) passCounts(check *config.Check, of fingerprint.Fingerprint, now time.Time) (why string, err error) {
	limit := s.Config.MaxAgeOf(check)

	found, why, err := s.passes.Find(of, now, limit)
	if err != nil || found != nil {
		return "", err
	}

	return fmt.Sprintf("%s (max_age is %s). %s", why, limit, s.passAdvice(check, limit, now)), nil
}

// passAdvice says what to do about a pass that does not count. Running womm again does not
// help if the pass of this very run would be too old by now.
func (s *Subject) passAdvice(check *config.Check, limit time.Duration, now time.Time) string {
	if limit <= 0 {
		return "With 0 no pass ever counts, so running womm again does not help. For a mark, give this check a `max_age` in womm.yml that is longer than a whole run takes, and commit it"
	}

	for i := range s.outcome.Record.Checks {
		result := &s.outcome.Record.Checks[i]
		if result.Command == runlog.Check(check.Name) && !result.Started.IsZero() && now.Sub(result.Started) >= limit {
			return "This run has gone on for longer than that since the check started, so running womm again helps only if it is faster. Otherwise give this check a longer `max_age` in womm.yml, and commit it"
		}
	}

	return "Run womm again"
}
