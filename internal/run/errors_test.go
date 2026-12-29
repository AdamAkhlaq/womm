package run

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// No test can tell womm to stop just after the last git command has ended, so
// what follows from that is tested here.
func TestInterrupted(t *testing.T) {
	t.Parallel()

	ended, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("the cause")
	cancel(cause)

	closed := make(chan struct{})
	close(closed)

	step := errors.New("the step failed")
	stoppedStep := fmt.Errorf("the step: %w", git.ErrStopped)
	explained := fmt.Errorf("%w: %w", stoppedStep, cause)

	for name, test := range map[string]struct {
		ctx     context.Context //nolint:containedctx // It belongs to the case.
		stopNow chan struct{}
		err     error
		want    string
	}{
		"goes on":                             {ctx: t.Context(), want: "<nil>"},
		"goes on, with a channel":             {ctx: t.Context(), stopNow: make(chan struct{}), err: step, want: "the step failed"},
		"by the context, after success":       {ctx: ended, want: git.ErrStopped.Error() + " (the cause)"},
		"by the channel, after success":       {ctx: t.Context(), stopNow: closed, want: git.ErrStopped.Error()},
		"by both, after a failure":            {ctx: ended, stopNow: closed, err: step, want: git.ErrStopped.Error() + " (the cause)\nBefore that: the step failed"},
		"by the context, already noticed":     {ctx: ended, err: explained, want: explained.Error()},
		"by the channel, already noticed":     {ctx: t.Context(), stopNow: closed, err: stoppedStep, want: stoppedStep.Error()},
		"by the channel, then by the context": {ctx: ended, stopNow: closed, err: stoppedStep, want: stoppedStep.Error() + " (the cause)"},
	} {
		if got := fmt.Sprint(interrupted(test.ctx, test.stopNow, test.err)); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

func TestReleaseWithoutLock(t *testing.T) {
	t.Parallel()

	for _, subject := range []*Subject{nil, {}} {
		if err := subject.Release(); err != nil {
			t.Errorf("Release of %v = %v, want nothing", subject, err)
		}
	}
}
