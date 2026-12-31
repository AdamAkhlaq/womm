package run

import (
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

	_, err := a.Attempt.Save(&passes.Record{
		Name: a.check, Check: a.made, Passed: true,
		Tree: taken.Tree, Commit: taken.Commit, Base: taken.Base,
		Started: result.Started, Took: result.Duration, Womm: a.subject.version,
	})

	return err
}
