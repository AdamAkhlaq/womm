package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

// attempts writes down what became of each attempt, among what else happened.
type attempts struct {
	mutex sync.Mutex
	calls []string
	// fails has what a call does, by its name.
	fails map[string]func() error
}

func (a *attempts) call(name string) error {
	a.mutex.Lock()
	defer a.mutex.Unlock()

	a.calls = append(a.calls, name)
	if fail := a.fails[name]; fail != nil {
		return fail()
	}

	return nil
}

type standInAttempt struct {
	all   *attempts
	check string
}

func (s standInAttempt) Save(result *Result) error {
	if result.State != Passed || result.Started.IsZero() || result.Duration <= 0 {
		return errors.New("this is no pass")
	}

	return s.all.call("save " + s.check)
}

func (s standInAttempt) Discard() error { return s.all.call("discard " + s.check) }

// withAttempts gives every check a fingerprint. That of the one named uncovered does not
// cover everything, and the one named bare has none.
func withAttempts(t *testing.T, c *config.Config, fails map[string]func() error) (*fixture, *attempts) {
	t.Helper()

	f, all := setUp(t, c), &attempts{fails: fails}
	c.Parallel = new(1)

	f.Fingerprints = func(_ context.Context, checks []config.Check, _ []Result) map[string]CheckFingerprint {
		found := map[string]CheckFingerprint{}

		for i := range checks {
			switch name := checks[i].Name; name {
			case "bare":
				found[name] = NotFingerprinted(errEnd)
			case "uncovered":
				found[name] = Uncovered(someFingerprint(t), errEnd)
			default:
				found[name] = Fingerprinted(someFingerprint(t))
			}
		}

		return found
	}
	f.Begin = func(check string, _ *fingerprint.Check) (Attempt, error) {
		return standInAttempt{all, check}, all.call("begin " + check)
	}

	execute := f.execute
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		_ = all.call(c.Text)

		return execute(ctx, c)
	}

	return f, all
}

// Every attempt ends once, on every way out of a run, and is a pass only after a check
// that passed and a look at the files after it.
func TestEveryAttemptEnds(t *testing.T) {
	t.Parallel()

	const begun = "begin a, begin b, "

	changed := func(f *fixture) {
		f.Verify = func(context.Context) ([]cleancopy.Change, error) {
			// The first look is that before the checks, and the second that after a.
			if f.looks > 2 {
				return missing("x"), nil
			}

			return nil, nil
		}
	}
	fail := func() error { return errEnd }

	for name, test := range map[string]struct {
		a, b   string
		needs  []string
		change func(*fixture)
		config func(*config.Config)
		fails  map[string]func() error
		want   string
		// verdict is RunPassed if it is empty.
		verdict Verdict
	}{
		"passed":           {want: begun + "true, save a, : b, save b, : after"},
		"failed":           {b: "exit 1", want: begun + "true, save a, exit 1, discard b, : after", verdict: RunFailed},
		"no folder":        {config: func(c *config.Config) { c.Checks[0].Dir = "none" }, want: begun + "discard a, : b, save b, : after", verdict: RunFailed},
		"timed out":        {config: func(c *config.Config) { c.Checks[0].Timeout = 1 }, want: begun + "true, discard a, : b, save b, : after", verdict: RunFailed},
		"blocked":          {a: "exit 1", needs: []string{"a"}, want: begun + "exit 1, discard a, discard b, : after", verdict: RunFailed},
		"advisory, failed": {b: "exit 1", config: func(c *config.Config) { c.Checks[1].Advisory = true }, want: begun + "true, save a, exit 1, discard b, : after"},
		"advisory, passed": {config: func(c *config.Config) { c.Checks[1].Advisory = true }, want: begun + "true, save a, : b, save b, : after"},
		"setup failed":     {config: func(c *config.Config) { c.Setup = &config.Setup{Run: "exit 2", Timeout: shortTimeout} }, want: begun + "exit 2, discard a, discard b", verdict: RunFailed},
		"before failed":    {config: func(c *config.Config) { c.Before = []string{"exit 2"} }, want: begun + "exit 2, discard a, discard b, : after", verdict: RunFailed},
		"changed":          {change: changed, want: begun + "true, save a, : b, discard b, : after", verdict: RunFailed},
		"changed at first": {change: func(f *fixture) {
			f.Verify = func(context.Context) ([]cleancopy.Change, error) { return missing("x"), nil }
		}, want: begun + "discard a, discard b, : after", verdict: RunFailed},
		"cannot compare":    {change: func(f *fixture) { f.Verify = func(context.Context) ([]cleancopy.Change, error) { return nil, errEnd } }, want: begun + "discard a, discard b, : after", verdict: CouldNotRun},
		"comparison panics": {change: func(f *fixture) { f.Verify = func(context.Context) ([]cleancopy.Change, error) { panic("fault") } }, want: begun + "discard a, discard b, : after", verdict: CouldNotRun},
		"a check panics": {
			fails: map[string]func() error{": b": func() error { panic("fault") }},
			want:  begun + "true, save a, : b, discard b, : after", verdict: CouldNotRun,
		},
		"only one":          {change: func(f *fixture) { f.Only = []string{"b"} }, want: "begin b, : b, save b, : after", verdict: SelectedPassed},
		"uncovered":         {config: func(c *config.Config) { c.Checks[0].Name = "uncovered" }, want: "begin uncovered, begin b, true, discard uncovered, : b, save b, : after"},
		"uncovered, failed": {a: "exit 1", config: func(c *config.Config) { c.Checks[0].Name = "uncovered" }, want: "begin uncovered, begin b, exit 1, discard uncovered, : b, save b, : after", verdict: RunFailed},
		"none: for a check": {config: func(c *config.Config) { c.Checks[1].Name = "bare" }, verdict: CouldNotRun},
		"none: for a need":  {needs: []string{"bare"}, config: func(c *config.Config) { c.Checks[0].Name = "bare" }, change: func(f *fixture) { f.Only = []string{"b"} }, verdict: CouldNotRun},
		"without one":       {config: func(c *config.Config) { c.Checks[0].Name = "bare" }, change: func(f *fixture) { f.Only = []string{"b"} }, want: "begin b, : b, save b, : after", verdict: SelectedPassed},
		"none: was made": {change: func(f *fixture) {
			f.Fingerprints = func(context.Context, []config.Check, []Result) map[string]CheckFingerprint { return nil }
		}, verdict: CouldNotRun},
		"none: a panic": {change: func(f *fixture) {
			f.Fingerprints = func(context.Context, []config.Check, []Result) map[string]CheckFingerprint { panic("fault") }
		}, verdict: CouldNotRun},
		"cannot begin":       {fails: map[string]func() error{"begin b": fail}, want: begun + "discard a", verdict: CouldNotRun},
		"beginning panics":   {fails: map[string]func() error{"begin b": func() error { panic("fault") }}, want: begun + "discard a", verdict: CouldNotRun},
		"cannot save":        {fails: map[string]func() error{"save a": fail}, want: begun + "true, save a, : b, save b, : after"},
		"saving panics":      {fails: map[string]func() error{"save a": func() error { panic("fault") }}, want: begun + "true, save a, : b, save b, : after"},
		"cannot discard":     {b: "exit 1", fails: map[string]func() error{"discard b": fail}, want: begun + "true, save a, exit 1, discard b, : after", verdict: RunFailed},
		"cannot discard one": {b: "exit 1", config: func(c *config.Config) { c.Checks[1].Advisory = true }, fails: map[string]func() error{"discard b": fail}, want: begun + "true, save a, exit 1, discard b, : after", verdict: CouldNotRun},
	} {
		if test.a == "" {
			test.a = "true"
		}

		if test.b == "" {
			test.b = ": b"
		}

		c := &config.Config{Checks: []config.Check{check("a", test.a), check("b", test.b, test.needs...)}, After: []string{": after"}}
		if test.config != nil {
			test.config(c)
		}

		f, all := withAttempts(t, c, test.fails)
		if test.change != nil {
			test.change(f)
		}

		record := f.run(t.Context())
		if got := strings.Join(all.calls, ", "); got != test.want {
			t.Errorf("%s: %s\nwant %s", name, got, test.want)
		}

		if test.verdict == "" {
			test.verdict = RunPassed
		}

		if got := record.Verdict(); got != test.verdict {
			t.Errorf("%s: the verdict is %q, want %q. Err = %v", name, got, test.verdict, record.Err)
		}

		assertPassErrors(t, name, record)
	}
}

// assertPassErrors goes by what the name of a case says that went wrong.
func assertPassErrors(t *testing.T, name string, record *Record) {
	t.Helper()

	if wrong := strings.Contains(name, "sav"); wrong != (len(record.PassWarnings) == 1) {
		t.Errorf("%s: the warnings are %v", name, record.PassWarnings)
	}

	begins := strings.Contains(name, "begin")
	if wrong := begins || strings.HasPrefix(name, "none: "); wrong != errors.Is(record.Err, ErrNotBegun) || wrong && record.Checks[0].State != NotStarted || begins && !strings.Contains(record.Err.Error(), `check "b"`) {
		t.Errorf("%s: Err = %v and the checks are %+v", name, record.Err, record.Checks)
	}

	if wrong := strings.HasPrefix(name, "cannot discard"); wrong && (!errors.Is(record.Err, errEnd) || !strings.Contains(record.Err.Error(), `check "b"`)) {
		t.Errorf("%s: Err = %v", name, record.Err)
	}
}

// A check that had finished keeps its pass when the run is stopped, at once or not.
func TestAttemptsOfAStoppedRun(t *testing.T) {
	t.Parallel()

	for _, atOnce := range []bool{false, true} {
		c := &config.Config{Checks: []config.Check{check("a", "true"), check("b", waits), check("c", "true")}, After: []string{": after"}}
		f, all := withAttempts(t, c, nil)
		ctx, cancel := context.WithCancel(t.Context())

		go func() {
			f.waiting(t)
			cancel()

			if atOnce {
				f.stop()
			}
		}()

		record := f.run(ctx)

		ends := slices.DeleteFunc(all.calls, func(call string) bool {
			return !strings.HasPrefix(call, "save ") && !strings.HasPrefix(call, "discard ")
		})
		if got := strings.Join(ends, ", "); got != "save a, discard b, discard c" || record.Verdict() != RunInterrupted {
			t.Errorf("at once: %t: %s, and the verdict is %q", atOnce, got, record.Verdict())
		}
	}
}

// Without a fingerprint nothing runs, setup neither, and the error says which check it is
// about and why.
func TestCheckWithoutAFingerprint(t *testing.T) {
	t.Parallel()

	f, all := withAttempts(t, &config.Config{Setup: &config.Setup{Run: "true", Timeout: shortTimeout}, Checks: []config.Check{check("a", "true"), check("bare", "true")}}, nil)
	record := f.run(t.Context())

	if len(all.calls) > 0 || !errors.Is(record.Err, ErrNotBegun) || !errors.Is(record.Err, errEnd) || !strings.Contains(record.Err.Error(), `an old result of check "bare" may be saved`) ||
		record.Setup[0].State != NotStarted || record.Checks[0].State != NotStarted {
		t.Errorf("%q ran, and the record is %+v", all.calls, record)
	}

	// A stop can be why there is none, and is what the run then ends with.
	ctx, cancel := context.WithCancel(t.Context())
	f.Fingerprints = func(context.Context, []config.Check, []Result) map[string]CheckFingerprint {
		cancel()

		return nil
	}

	if record = f.run(ctx); record.Err != nil || record.Verdict() != RunInterrupted {
		t.Errorf("after a stop the record is %+v", record)
	}
}

// A stop while the old passes are deleted ends those that were, and starts nothing.
func TestStoppedWhileItBegins(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	c := &config.Config{Checks: []config.Check{check("a", "true"), check("b", "true")}}
	f, all := withAttempts(t, c, map[string]func() error{"begin a": func() error {
		cancel()

		return nil
	}})

	record := f.run(ctx)
	if got := strings.Join(all.calls, ", "); got != "begin a, discard a" || record.Verdict() != RunInterrupted {
		t.Errorf("%s, and the verdict is %q", got, record.Verdict())
	}
}

// What no part of the engine catches still ends the attempts.
func TestAttemptsAfterAPanic(t *testing.T) {
	t.Parallel()

	c := &config.Config{Before: []string{"true"}, Checks: []config.Check{check("a", "true")}}
	f, all := withAttempts(t, c, map[string]func() error{"true": func() error { panic("fault") }})

	defer func() {
		if value := recover(); value != "fault" {
			t.Errorf("recovered %v", value)
		}

		if got := strings.Join(all.calls, ", "); got != "begin a, true, discard a" {
			t.Error(got)
		}
	}()

	f.run(t.Context())
}

func TestPanicsOfAttemptsAreNamed(t *testing.T) {
	t.Parallel()

	fault := func() error { panic("fault") }
	f, _ := withAttempts(t, &config.Config{Checks: []config.Check{check("a", "true"), check("b", "exit 1")}}, map[string]func() error{"save a": fault, "discard b": fault})
	record := f.run(t.Context())

	for _, err := range []error{errors.Join(record.PassWarnings...), record.Err} {
		if _, ok := errors.AsType[*schedule.PanicError](err); !ok {
			t.Errorf("%v, want the panic", err)
		}
	}
}

// Two checks run side by side, and b changes a tracked file. What a comes to depends on
// whether that was before the look at the files after a.
func TestPassesOfChecksSideBySide(t *testing.T) {
	t.Parallel()

	for _, aFirst := range []bool{true, false} {
		f, all := withAttempts(t, &config.Config{Checks: []config.Check{check("a", ": a"), check("b", ": b")}}, nil)
		f.Config.Parallel = new(2)

		var changed atomic.Bool

		aRuns, aSaved, bChanged := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
		all.fails = map[string]func() error{"save a": func() error {
			aSaved <- struct{}{}

			return nil
		}}

		execute := f.execute
		f.execute = func(ctx context.Context, c command.Command) command.Result {
			if c.Text == ": a" {
				aRuns <- struct{}{}

				if !aFirst {
					receive(t, bChanged)
				}

				return execute(ctx, c)
			}

			receive(t, aRuns)

			if aFirst {
				receive(t, aSaved)
			}

			changed.Store(true)

			bChanged <- struct{}{}

			return execute(ctx, c)
		}
		f.Verify = func(context.Context) ([]cleancopy.Change, error) {
			if changed.Load() {
				return missing("x"), nil
			}

			return nil, nil
		}

		record := f.run(t.Context())
		slices.Sort(all.calls)

		want := map[bool]string{true: "discard b, save a", false: "discard a, discard b"}[aFirst]
		if got := strings.Join(all.calls, ", "); !strings.HasSuffix(got, want) || strings.Count(got, "save")+strings.Count(got, "discard") != 2 || record.Verdict() != RunFailed {
			t.Errorf("a first: %t: %s, want %s at the end. The verdict is %q", aFirst, got, want, record.Verdict())
		}
	}
}
