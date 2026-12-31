package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

var errNoFingerprint = errors.New("womm made no fingerprint for this check")

// CheckFingerprint is the fingerprint of a check, or why it has none that a pass can be
// kept under. The zero value has none, so a check that is missing in a map never seems to
// have one.
type CheckFingerprint struct {
	made fingerprint.Check
	why  error
}

// Fingerprinted has the fingerprint that fingerprint.OfCheck made.
func Fingerprinted(made *fingerprint.Check) CheckFingerprint { return CheckFingerprint{made: *made} }

// Uncovered has a fingerprint that does not cover everything the check can depend on, and
// says for the user why. No pass is kept under it. It only serves to delete an old one.
func Uncovered(made *fingerprint.Check, why error) CheckFingerprint {
	return CheckFingerprint{made: *made, why: why}
}

// NotFingerprinted says, for the user, why womm could not make any. An old pass of the
// check cannot be found then, so with Input.Begin nothing more runs.
func NotFingerprinted(why error) CheckFingerprint { return CheckFingerprint{why: why} }

// Get returns the fingerprint. With an error there is none, and no result of the check
// may be kept or used.
func (f *CheckFingerprint) Get() (fingerprint.Check, error) {
	switch {
	case f.why != nil:
		return fingerprint.Check{}, f.why
	case f.made.Fingerprint.IsZero():
		return fingerprint.Check{}, errNoFingerprint
	default:
		return f.made, nil
	}
}

// fingerprints asks for those of the checks that are to run. What comes of it is for begin
// to judge.
func (r *run) fingerprints(ctx context.Context) {
	if r.Fingerprints == nil || r.interrupted(ctx) {
		return
	}

	checks := make([]config.Check, 0, len(r.Config.Checks))

	for i := range r.Config.Checks {
		if r.record.Checks[i].State != NotSelected {
			checks = append(checks, r.Config.Checks[i])
		}
	}

	found, err := r.askFingerprints(ctx, checks)
	if err != nil {
		found = make(map[string]CheckFingerprint, len(checks))
		for i := range checks {
			found[checks[i].Name] = NotFingerprinted(err)
		}
	}

	r.record.Fingerprints = found
}

func (r *run) askFingerprints(ctx context.Context, checks []config.Check) (found map[string]CheckFingerprint, err error) {
	defer catch("the making of the fingerprints", &err)

	return r.Fingerprints(ctx, checks, slices.Clone(r.record.Versions)), nil
}
