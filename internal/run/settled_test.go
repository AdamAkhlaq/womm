package run

import (
	"errors"
	"fmt"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

// No command that womm can start in a test is still running after womm killed it.
func TestStillRunsWhereverItIsSaid(t *testing.T) {
	t.Parallel()

	still := fmt.Errorf("sh: %w", command.ErrStillRunning)
	results := func(err error) []engine.Result { return []engine.Result{{}, {Err: err}} }

	for _, err := range []error{still, &schedule.PanicError{}, errors.New("something else")} {
		for name, outcome := range map[string]Outcome{
			"the error":              {Err: err},
			"a warning":              {Warnings: []error{nil, err}},
			"the files":              {Record: &engine.Record{Err: err}},
			"the files at the end":   {Record: &engine.Record{Warning: err}},
			"the setup cache":        {Record: &engine.Record{Cache: engine.CacheRecord{Warnings: []error{err}}}},
			"versions":               {Record: &engine.Record{Versions: results(err)}},
			"setup":                  {Record: &engine.Record{Setup: results(err)}},
			"before":                 {Record: &engine.Record{Before: results(err)}},
			"a check":                {Record: &engine.Record{Checks: results(err)}},
			"after":                  {Record: &engine.Record{After: results(err)}},
			"after, was interrupted": {Record: &engine.Record{After: results(err), Interrupted: true}},
		} {
			if got, want := outcome.leftRunning(), err.Error() != "something else"; got != want {
				t.Errorf("%v in %s: %t, want %t", err, name, got, want)
			}
		}
	}
}
