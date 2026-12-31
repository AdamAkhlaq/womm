package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/passes"
)

func TestOnly(t *testing.T) {
	t.Parallel()

	const (
		text = "true"
		left = " not selected"
		ran  = " passed"
	)

	// The first two are a chain, the next four a diamond, and lint needs one that
	// is advisory.
	names := []string{"last", "first", "bottom", "left", "right", "top", "lint", "style"}

	for name, test := range map[string]struct {
		only []string
		// want are the checks that run, and record what Record.Only has.
		want, record []string
	}{
		"one that needs none":     {only: []string{"first"}, want: []string{"first"}},
		"a chain":                 {only: []string{"last"}, want: []string{"last", "first"}},
		"a diamond":               {only: []string{"bottom"}, want: []string{"bottom", "left", "right", "top"}},
		"one side of it":          {only: []string{"left"}, want: []string{"left", "top"}},
		"several":                 {only: []string{"right", "first"}, want: []string{"first", "right", "top"}, record: []string{"first", "right"}},
		"one that another needs":  {only: []string{"top", "left"}, want: []string{"left", "top"}, record: []string{"left", "top"}},
		"the same one twice":      {only: []string{"first", "first"}, want: []string{"first"}, record: []string{"first"}},
		"one that needs a review": {only: []string{"lint"}, want: []string{"lint", "style"}},
		"a review":                {only: []string{"style"}, want: []string{"style"}},
		"every one":               {only: names, want: names},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := parallel(2, check("last", text, "first"), check("first", text),
				check("bottom", text, "left", "right"), check("left", text, "top"), check("right", text, "top"), check("top", text),
				check("lint", text, "style"), advisory(check("style", text)))
			c.Versions, c.Setup, c.Before, c.After = []string{"true"}, &config.Setup{Run: "true", Timeout: shortTimeout}, []string{"true"}, []string{"true"}

			f := setUp(t, c)
			f.Only = test.only
			progress := make(chan Result, 100)
			f.Progress = progress

			record := f.run(t.Context())

			want := []string{"versions 1 passed", "setup passed", "before 1 passed"}
			for _, check := range names {
				state := left
				if slices.Contains(test.want, check) {
					state = ran
				}

				want = append(want, "check "+check+state)
			}

			expect(t, record, SelectedPassed, strings.Join(append(want, "after 1 passed"), ", "))

			if test.record == nil {
				test.record = test.only
			}

			if !slices.Equal(record.Only, test.record) || len(record.Selected()) != len(test.want) {
				t.Errorf("Only = %q and %d are selected, want %q and %d", record.Only, len(record.Selected()), test.record, len(test.want))
			}

			// Each command is told twice, and one that is left out never.
			close(progress)

			told := 0
			for range progress {
				told++
			}

			if told != 2*(4+len(test.want)) {
				t.Errorf("%d results were told, want two for each command that ran", told)
			}

			logs, err := os.ReadDir(filepath.Dir(record.Checks[slices.Index(names, test.want[0])].Log))
			if err != nil || len(logs) != 4+len(test.want) {
				t.Errorf("there are the logs %v, %v, want one for each command that ran", logs, err)
			}
		})
	}
}

// What is left out changes nothing for the rest.
func TestOnlyWithFailures(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		only    string
		change  func(*fixture)
		verdict Verdict
		want    string
	}{
		"a need fails":        {"b", func(f *fixture) { f.Config.Checks[0].Run = "exit 3" }, RunFailed, "check a failed, check b blocked by check a, check c blocked by check b, check d not selected"},
		"one that is not run": {"d", func(f *fixture) { f.Config.Checks[0].Run = "exit 3" }, SelectedPassed, "check a not selected, check b not selected, check c not selected, check d passed"},
		"files change":        {"a", func(f *fixture) { f.Config.Checks[0].Run = ": > x"; f.changedOnce() }, RunFailed, "check a unverified, check b not selected, check c not selected, check d not selected"},
		"versions fails":      {"a", func(f *fixture) { f.Config.Versions = []string{"exit 1"} }, CouldNotRun, "versions 1 failed, check a blocked by versions 1, check b not selected, check c not selected, check d not selected"},
		"before fails":        {"a", func(f *fixture) { f.Config.Before = []string{"exit 1"} }, RunFailed, "before 1 failed, check a blocked by before 1, check b not selected, check c not selected, check d not selected"},
		"stopped":             {"a", func(f *fixture) { f.stop() }, RunInterrupted, "check a interrupted, check b not selected, check c not selected, check d not selected"},
		"no such check":       {"e", func(f *fixture) { f.Config.Versions = []string{": > ran"} }, CouldNotRun, "versions 1 not started, check a not selected, check b not selected, check c not selected, check d not selected"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := setUp(t, parallel(1, check("a", "true"), check("b", "true", "a"), check("c", "true", "b"), check("d", "true")))
			f.Only = []string{test.only}

			if test.only == "b" {
				f.Only = []string{"c"}
			}

			test.change(f)

			record := f.run(t.Context())
			expect(t, record, test.verdict, test.want)

			_, err := os.Stat(filepath.Join(f.Root, "ran"))
			if unknown := test.only == "e"; (record.Err != nil) != unknown || err == nil {
				t.Errorf("Err = %v, and the commands ran: %t", record.Err, err == nil)
			}
		})
	}
}

// Setup is restored and saved before any check, so what runs later does not matter.
func TestOnlyWithACache(t *testing.T) {
	t.Parallel()

	for _, done := range []bool{true, false} {
		f, cache, calls := withCache(t, "true")
		// The calls are listed without a lock.
		f.Config.Parallel = new(1)
		f.Config.Checks = append(f.Config.Checks, check("b", "true"))
		cache.restore = func(context.Context, []Result) (Restored, error) { return Restored{Done: done}, nil }

		whole := states(f.run(t.Context()))
		// The files are verified once for each check that ran.
		wantCalls := slices.DeleteFunc(slices.Clone(*calls), func(call string) bool { return call == "check-b" })
		last := slices.Index(wantCalls, "after-1")
		wantCalls = slices.Delete(wantCalls, last-1, last)
		*calls, f.Only = nil, []string{"a"}

		record := f.run(t.Context())
		if got, want := states(record), strings.Replace(whole, "check b passed", "check b not selected", 1); got != want || got == whole || record.Verdict() != SelectedPassed {
			t.Errorf("%s, and the states are %s, want %s", record.Verdict(), got, want)
		}

		if !slices.Equal(*calls, wantCalls) {
			t.Errorf("the calls are %q, want %q", *calls, wantCalls)
		}
	}
}

func TestVerdictOfAPartialRun(t *testing.T) {
	t.Parallel()

	of := func(state State, isAdvisory bool) Result { return Result{State: state, Advisory: isAdvisory} }
	left := of(NotSelected, false)

	for name, test := range map[string]struct {
		record *Record
		want   Verdict
	}{
		"one passed":                      {&Record{Checks: []Result{of(Passed, false), left}}, SelectedPassed},
		"all passed":                      {&Record{Checks: []Result{of(Passed, false)}}, SelectedPassed},
		"one reused":                      {&Record{Checks: []Result{{State: Reused, Reused: &passes.Record{Passed: true}}, left}}, SelectedPassed},
		"one failed":                      {&Record{Checks: []Result{of(Failed, false), left}}, RunFailed},
		"one is unknown":                  {&Record{Checks: []Result{of(NotStarted, false), of(Passed, false)}}, CouldNotRun},
		"stopped":                         {&Record{Checks: []Result{of(Passed, false), left}, Interrupted: true}, RunInterrupted},
		"womm failed":                     {&Record{Checks: []Result{of(Passed, false), left}, Err: errors.New("fault")}, CouldNotRun},
		"none selected":                   {&Record{Checks: []Result{left}}, CouldNotRun},
		"no checks":                       {&Record{}, CouldNotRun},
		"setup is not selected":           {&Record{Setup: []Result{left}, Checks: []Result{of(Passed, false)}}, CouldNotRun},
		"an advisory one passed":          {&Record{Checks: []Result{of(Passed, true), left}}, SelectedPassed},
		"an advisory one failed":          {&Record{Checks: []Result{of(Failed, true), left}}, SelectedPassed},
		"an advisory one did not start":   {&Record{Checks: []Result{of(NotStarted, true), left}}, CouldNotRun},
		"an advisory one changed files":   {&Record{Checks: []Result{of(Unverified, true), left}, Changed: missing("x")}, RunFailed},
		"changed after the blocking ones": {&Record{Checks: []Result{of(Passed, false), of(Unverified, true), left}, Changed: missing("x")}, SelectedPassed},
	} {
		test.record.Only = []string{"a"}
		if got := test.record.Verdict(); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}

	// Without Only the record contradicts itself, and that is no pass.
	for _, checks := range [][]Result{{of(Passed, false), left}, {left}} {
		if got := (&Record{Checks: checks}).Verdict(); got != CouldNotRun {
			t.Errorf("a full run without a check gives %q", got)
		}
	}
}
