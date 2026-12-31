package run

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/lastseen"
)

// The checks go on while something is saved, and the run does not end before that.
func TestNotesAreSavedOnTheSide(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		stop, fault bool
		fails, want string
		says        string
	}{
		"all":                {want: "a b c finish"},
		"a stop":             {stop: true, want: "a"},
		"one fails":          {fails: "b", want: "a b c finish", says: "cannot save b"},
		"several fail":       {fails: "b c", want: "a b c finish", says: "cannot save b"},
		"a panic":            {fails: "a", fault: true, want: "a b c finish", says: "stopped unexpectedly"},
		"a panic at the end": {fails: "finish", want: "a b c finish", says: "stopped unexpectedly"},
		"a stop, a failure":  {stop: true, fails: "a", want: "a", says: "cannot save a"},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		begun, goOn := make(chan struct{}), make(chan struct{})

		var saved []string

		kept := &notes{save: func(check string, _ *lastseen.Sight) error {
			if saved = append(saved, check); check == "a" {
				close(begun)
				<-goOn
			}

			switch {
			case !slices.Contains(strings.Fields(test.fails), check):
				return nil
			case test.fault:
				panic("fault")
			default:
				return errors.New("cannot save " + check)
			}
		}, finish: func() {
			if saved = append(saved, "finish"); test.fails == "finish" {
				panic("fault")
			}
		}}
		for _, check := range []string{"a", "b", "c"} {
			kept.checks = append(kept.checks, noted{check, &lastseen.Sight{}})
		}

		kept.start(ctx)
		<-begun

		if test.stop {
			cancel()
		}

		close(goOn)

		err := kept.wait()
		if (err == nil) != (test.says == "") || err != nil && !strings.Contains(err.Error(), test.says) {
			t.Errorf("%s: %v, want %q", name, err, test.says)
		}

		if got := strings.Join(saved, " "); got != test.want {
			t.Errorf("%s: %q were saved, want %q", name, got, test.want)
		}

		cancel()
	}
}
