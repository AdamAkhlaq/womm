package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

func TestUntouched(t *testing.T) {
	t.Parallel()

	const (
		touched = "versions 1 passed, setup unverified, before 1 unverified, check a unverified, after 1 unverified"
		stopped = "versions 1 passed, setup interrupted, before 1 interrupted, check a interrupted, after 1 interrupted"
		first   = "versions-1 untouched"
		advice  = "Correct the `versions` command"
	)

	for name, test := range map[string]struct {
		answer func(ctx context.Context) (Touched, error)
		// stop is called before the answer.
		stop    bool
		verdict Verdict
		states  string
		calls   string
		wants   []string
	}{
		"as it was":          {verdict: RunPassed, states: allPassed, calls: first + " restore setup verify save " + rest},
		"changed":            {answer: func(context.Context) (Touched, error) { return Touched{Changes: missing("x", "y")}, nil }, verdict: CouldNotRun, states: touched, calls: first, wants: []string{":\n\"x\" is missing\n\"y\" is missing\n", advice}},
		"a copy file":        {answer: func(context.Context) (Touched, error) { return Touched{CopyFile: ".env\n"}, nil }, verdict: CouldNotRun, states: touched, calls: first, wants: []string{":\nthe `copy` file \".env\\n\" is no longer as womm copied it\n", advice}},
		"not compared":       {answer: func(context.Context) (Touched, error) { return Touched{}, errEnd }, verdict: CouldNotRun, states: touched, calls: first, wants: []string{"could not find out", errEnd.Error()}},
		"changed, and more":  {answer: func(context.Context) (Touched, error) { return Touched{Changes: missing("x")}, errEnd }, verdict: CouldNotRun, states: touched, calls: first, wants: []string{":\n\"x\" is missing\n", advice, "Besides that", errEnd.Error()}},
		"a panic":            {answer: func(context.Context) (Touched, error) { panic("fault") }, verdict: CouldNotRun, states: touched, calls: first, wants: []string{"could not find out", "fault"}},
		"stopped":            {stop: true, verdict: RunInterrupted, states: stopped, calls: first},
		"stopped, and so on": {stop: true, answer: func(ctx context.Context) (Touched, error) { return Touched{}, context.Cause(ctx) }, verdict: RunInterrupted, states: stopped, calls: first},
		"stopped too late":   {stop: true, answer: func(context.Context) (Touched, error) { return Touched{Changes: missing("x")}, nil }, verdict: RunInterrupted, states: stopped, calls: first, wants: []string{":\n\"x\" is missing\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, _, calls := withCache(t, "true")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			f.Untouched = func(ctx context.Context) (Touched, error) {
				*calls = append(*calls, "untouched")

				if test.stop {
					cancel()
				}

				if test.answer == nil {
					return Touched{}, nil
				}

				return test.answer(ctx)
			}

			record := f.run(ctx)
			expect(t, record, test.verdict, test.states)

			if got := strings.Join(*calls, " "); got != test.calls {
				t.Errorf("calls are %s, want %s", got, test.calls)
			}

			if errors.Is(record.Err, ErrTouched) != (len(test.wants) > 0) || record.Changed != nil || record.ChangedBefore {
				t.Errorf("Err = %v, Changed = %q", record.Err, record.Changed)
			}

			if found := len(record.Touched.Changes) > 0 || record.Touched.CopyFile != ""; found != slices.ContainsFunc(test.wants, func(want string) bool { return strings.HasPrefix(want, ":\n") }) {
				t.Errorf("Touched = %+v", record.Touched)
			}

			if _, panicked := errors.AsType[*schedule.PanicError](record.Err); panicked != (name == "a panic") {
				t.Errorf("Err = %v", record.Err)
			}

			for _, want := range test.wants {
				if !strings.Contains(record.Err.Error(), want) {
					t.Errorf("Err = %v, want it to contain %q", record.Err, want)
				}
			}
		})
	}
}

// Nothing has run by then that could have changed anything, or it did not pass.
func TestUntouchedIsNotAsked(t *testing.T) {
	t.Parallel()

	for verdict, versions := range map[Verdict][]string{RunPassed: nil, CouldNotRun: {"true", "exit 1"}} {
		f := setUp(t, &config.Config{Versions: versions, Checks: []config.Check{check("a", "true")}})
		f.Untouched = func(context.Context) (Touched, error) {
			t.Errorf("%s: somebody asked", verdict)

			return Touched{}, nil
		}

		if got := f.run(t.Context()); got.Verdict() != verdict || got.Err != nil {
			t.Errorf("%q: verdict = %s, Err = %v", versions, got.Verdict(), got.Err)
		}
	}
}
