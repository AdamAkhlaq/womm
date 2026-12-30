package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

// standIn is a Cache that writes down when it is asked.
type standIn struct {
	calls   *[]string
	restore func(context.Context, []Result) (Restored, error)
	save    func(context.Context) (bool, string, error)
}

func (s *standIn) Restore(ctx context.Context, versions []Result) (Restored, error) {
	*s.calls = append(*s.calls, "restore")

	return s.restore(ctx, versions)
}

func (s *standIn) Save(ctx context.Context) (saved bool, reason string, err error) {
	*s.calls = append(*s.calls, "save")

	return s.save(ctx)
}

// withCache returns a run with one command of each kind and a cache that restores
// nothing and saves everything. The calls of it, of Verify and of the commands are
// in the order in which they came.
func withCache(t *testing.T, setup string) (f *fixture, cache *standIn, calls *[]string) {
	t.Helper()

	c := &config.Config{
		Versions: []string{"echo 1"}, Setup: &config.Setup{Run: setup, Timeout: shortTimeout},
		Before: []string{"true"}, Checks: []config.Check{check("a", "true")}, After: []string{"true"},
	}
	f, calls = setUp(t, c), &[]string{}
	cache = &standIn{
		calls:   calls,
		restore: func(context.Context, []Result) (Restored, error) { return Restored{}, nil },
		save:    func(context.Context) (bool, string, error) { return true, "", nil },
	}
	f.Cache = cache
	execute := f.execute
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		*calls = append(*calls, strings.TrimSuffix(filepath.Base(c.LogPath), ".log"))

		return execute(ctx, c)
	}
	f.answers(calls)

	return f, cache, calls
}

// answers makes Verify give each answer once, and then none that is not clean.
func (f *fixture) answers(calls *[]string, answers ...answer) {
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		*calls = append(*calls, "verify")

		if f.looks > len(answers) {
			return nil, nil
		}

		given := answers[f.looks-1]
		if given.panics {
			panic("fault")
		}

		return given.changed, given.err
	}
}

type answer struct {
	changed []cleancopy.Change
	err     error
	panics  bool
}

var (
	errCache = errors.New("the cache")
	errEnd   = errors.New("the end")
)

const (
	untilSetup = "versions-1 restore "
	untilSave  = untilSetup + "setup verify save "
	rest       = "before-1 verify check-a verify after-1 verify"
	allPassed  = "versions 1 passed, setup passed, before 1 passed, check a passed, after 1 passed"
	blocked    = ", before 1 blocked by setup, check a blocked by setup, after 1 blocked by setup"
	nothing    = "versions 1 passed, setup interrupted, before 1 interrupted, check a interrupted, after 1 interrupted"
)

func TestCache(t *testing.T) {
	t.Parallel()

	restored := strings.Replace(allPassed, "setup passed", "setup restored", 1)

	for _, test := range []struct {
		name     string
		setup    string
		before   string
		restored Restored
		err      error
		reason   string
		saveErr  error
		answers  []answer
		verdict  Verdict
		states   string
		calls    string
		want     CacheRecord
	}{
		{name: "saved", verdict: RunPassed, states: allPassed, calls: untilSave + rest, want: CacheRecord{Saved: true}},
		{
			name: "restored", restored: Restored{Done: true},
			verdict: RunPassed, states: restored, calls: untilSetup + "verify " + rest,
		},
		{
			name: "restored, with a warning", restored: Restored{Done: true, Warning: errCache},
			verdict: RunPassed, states: restored, calls: untilSetup + "verify " + rest, want: CacheRecord{Warnings: []error{errCache}},
		},
		{
			name: "nothing there", restored: Restored{Reason: "none yet"}, reason: "nothing matches",
			verdict: RunPassed, states: allPassed, calls: untilSave + rest, want: CacheRecord{NotRestored: "none yet", NotSaved: "nothing matches"},
		},
		{
			name: "two problems", restored: Restored{Warning: errCache}, saveErr: errEnd,
			verdict: RunPassed, states: allPassed, calls: untilSave + rest, want: CacheRecord{Saved: true, Warnings: []error{errCache, errEnd}},
		},
		{
			name: "half restored", restored: Restored{Done: true}, err: errCache,
			verdict: CouldNotRun, states: "versions 1 passed, setup not started" + blocked, calls: "versions-1 restore", want: CacheRecord{Unusable: true},
		},
		{
			name: "restored files of the commit", restored: Restored{Done: true}, answers: []answer{{changed: missing("x.txt")}},
			verdict: CouldNotRun, states: "versions 1 passed, setup not started" + blocked, calls: untilSetup + "verify", want: CacheRecord{Unusable: true},
		},
		{
			name: "restored and not verified", restored: Restored{Done: true}, answers: []answer{{err: errCache}},
			verdict: CouldNotRun, states: "versions 1 passed, setup not started" + blocked, calls: untilSetup + "verify", want: CacheRecord{Unusable: true},
		},
		{
			name: "restored and the verification panics", restored: Restored{Done: true}, answers: []answer{{panics: true}},
			verdict: CouldNotRun, states: "versions 1 passed, setup not started" + blocked, calls: untilSetup + "verify", want: CacheRecord{Unusable: true},
		},
		{
			name: "restored files of the commit and not verified", restored: Restored{Done: true}, answers: []answer{{changed: missing("x.txt", "y.txt"), err: errCache}},
			verdict: CouldNotRun, states: "versions 1 passed, setup not started" + blocked, calls: untilSetup + "verify", want: CacheRecord{Unusable: true},
		},
		{
			name: "before changes files after a restore", restored: Restored{Done: true}, answers: []answer{{}, {changed: missing("x")}},
			verdict: RunFailed, states: "versions 1 passed, setup restored, before 1 passed, check a unverified, after 1 passed", calls: untilSetup + "verify before-1 verify after-1",
		},
		{
			name: "setup fails", setup: "exit 3",
			verdict: RunFailed, states: "versions 1 passed, setup failed" + blocked, calls: untilSetup + "setup",
		},
		{
			name: "before fails", before: "exit 3",
			verdict: RunFailed, states: "versions 1 passed, setup passed, before 1 failed, check a blocked by before 1, after 1 passed", calls: untilSave + "before-1 after-1",
		},
		{
			name: "setup changes files", answers: []answer{{changed: missing("x")}},
			verdict: RunFailed, states: "versions 1 passed, setup unverified" + blocked, calls: untilSetup + "setup verify",
		},
		{
			name: "setup is not verified", answers: []answer{{err: errCache}},
			verdict: CouldNotRun, states: "versions 1 passed, setup unverified" + blocked, calls: untilSetup + "setup verify",
		},
		{
			name: "before changes files", answers: []answer{{}, {changed: missing("x")}},
			verdict: RunFailed, states: "versions 1 passed, setup passed, before 1 passed, check a unverified, after 1 passed", calls: untilSave + "before-1 verify after-1",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			f, cache, calls := withCache(t, "true;"+test.setup)
			f.Config.Before[0] += ";" + test.before
			f.answers(calls, test.answers...)
			cache.restore = func(context.Context, []Result) (Restored, error) { return test.restored, test.err }
			cache.save = func(context.Context) (bool, string, error) { return test.want.Saved, test.reason, test.saveErr }
			record := f.run(t.Context())
			expectCache(t, record, test.verdict, test.states)

			if got := strings.Join(*calls, " "); got != test.calls {
				t.Errorf("calls are\n%s, want\n%s", got, test.calls)
			}

			test.want.AskedToRestore = strings.Contains(test.calls, "restore")
			test.want.AskedToSave = strings.Contains(test.calls, "save")

			if got := record.Cache; fmt.Sprint(got) != fmt.Sprint(test.want) {
				t.Errorf("Cache = %+v, want %+v", got, test.want)
			}

			last := answer{}
			if len(test.answers) > 0 {
				last = test.answers[len(test.answers)-1]
			}

			expectBlame(t, record, last, test.err)
		})
	}
}

// expectBlame looks where a record says who changed files, or what failed. The
// answer is the last one of Verify that was not clean, if any.
func expectBlame(t *testing.T, record *Record, last answer, restoring error) {
	t.Helper()

	setup := record.Setup[0]

	// The Err of setup is there only when nothing could be run on what was restored.
	if (setup.Err != nil) != (setup.State == NotStarted) {
		t.Errorf("setup is %s with Err = %v", setup.State, setup.Err)
	}

	if setup.State == NotStarted {
		for _, want := range []error{restoring, last.err} {
			if want != nil && !errors.Is(setup.Err, want) {
				t.Errorf("Err of setup = %v, want %v", setup.Err, want)
			}
		}

		changed, said := len(last.changed) > 0, setup.Err.Error()
		if errors.Is(setup.Err, ErrRestoreChanged) != changed || strings.Contains(said, "changed files that are tested, so womm ran nothing on them:\n") != changed || !strings.Contains(said, strings.Join(cleancopy.Lines(last.changed), "\n")) {
			t.Errorf("Err of setup = %v, want what changed", setup.Err)
		}

		if restoring == nil && !changed && !strings.HasPrefix(said, "womm restored the saved setup and could not find out") {
			t.Errorf("Err of setup = %v, want that the files were not compared", setup.Err)
		}

		// The caller begins again by itself.
		if both := changed && last.err != nil; strings.Contains(said, "Run womm again") || strings.Contains(said, "\nBesides that, not everything could be compared: ") != both {
			t.Errorf("Err of setup = %v", setup.Err)
		}
	}

	project := !record.Cache.Unusable && len(last.changed) > 0
	if record.ChangedBefore != project || (len(record.Changed) > 0) != project || (record.Err != nil) != (last.err != nil && setup.State == Unverified) {
		t.Errorf("ChangedBefore = %t, Changed = %q, Err = %v", record.ChangedBefore, record.Changed, record.Err)
	}
}

// expectCache is expect for a setup that may be restored, which has no log.
func expectCache(t *testing.T, r *Record, verdict Verdict, want string) {
	t.Helper()

	if setup := &r.Setup[0]; setup.State == SetupRestored {
		if setup.Started.IsZero() || setup.Duration <= 0 || setup.Log != "" || setup.ExitCode != -1 {
			t.Errorf("setup is %+v, want when it was restored and no log", setup)
		}

		// The commands that expect knows have a log if they have a start.
		started := setup.Started
		setup.Started = time.Time{}

		defer func() { setup.Started = started }()
	}

	expect(t, r, verdict, want)
}

func TestWhatRestoreGets(t *testing.T) {
	t.Parallel()

	f, cache, _ := withCache(t, "true")

	var output string

	cache.restore = func(_ context.Context, versions []Result) (Restored, error) {
		output = versions[0].Output
		versions[0] = Result{}

		return Restored{}, nil
	}
	record := f.run(t.Context())
	expect(t, record, RunPassed, allPassed)

	if got := record.Versions[0].Output; got == "" || got != output {
		t.Errorf("Restore got the output %q, and the record has %q", output, got)
	}
}

func TestCacheThatIsNotAsked(t *testing.T) {
	t.Parallel()

	f, _, calls := withCache(t, "true")
	f.Config.Setup = nil
	expect(t, f.run(t.Context()), RunPassed, strings.Replace(allPassed, "setup passed, ", "", 1))

	if want := "versions-1 " + rest; strings.Join(*calls, " ") != want {
		t.Errorf("calls are %q, want %q", *calls, want)
	}

	f, _, calls = withCache(t, "true")
	f.Config.Versions = []string{"exit 3"}
	expect(t, f.run(t.Context()), CouldNotRun, "versions 1 failed, setup blocked by versions 1, before 1 blocked by versions 1, check a blocked by versions 1, after 1 blocked by versions 1")

	if !slices.Equal(*calls, []string{"versions-1"}) {
		t.Errorf("calls are %q, want only the versions command", *calls)
	}

	// A stop by the channel ends no context.
	f, cache, calls := withCache(t, "true")
	cache.restore = func(context.Context, []Result) (Restored, error) {
		f.stop()

		return Restored{Done: true}, nil
	}
	expect(t, f.run(t.Context()), RunInterrupted, nothing)

	if want := "versions-1 restore"; strings.Join(*calls, " ") != want {
		t.Errorf("calls are %q, want %q", *calls, want)
	}

	// The run can be stopped just after the last versions command.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	f, _, calls = withCache(t, "true")
	if newRun(&f.Input, f.execute).restore(ctx) || len(*calls) > 0 {
		t.Errorf("calls are %q after the run was stopped, want none", *calls)
	}
}

func TestCacheThatPanics(t *testing.T) {
	t.Parallel()

	f, cache, _ := withCache(t, "true")
	cache.save = func(context.Context) (bool, string, error) { panic("fault") }
	record := f.run(t.Context())
	expect(t, record, RunPassed, allPassed)

	if len(record.Cache.Warnings) != 1 || !record.Cache.AskedToSave || record.Cache.Saved {
		t.Fatalf("Cache = %+v, want one warning and nothing saved", record.Cache)
	}

	if fault, ok := errors.AsType[*schedule.PanicError](record.Cache.Warnings[0]); !ok || fault.Value != "fault" || len(fault.Stack) == 0 {
		t.Errorf("the warning is %v, want the panic", record.Cache.Warnings[0])
	}

	// Nobody knows what is in the folder then.
	f, cache, calls := withCache(t, "true")
	cache.restore = func(context.Context, []Result) (Restored, error) { panic("fault") }
	record = f.run(t.Context())
	expect(t, record, CouldNotRun, "versions 1 passed, setup not started"+blocked)

	if _, ok := errors.AsType[*schedule.PanicError](record.Setup[0].Err); !ok || !record.Cache.Unusable || len(*calls) != 2 {
		t.Errorf("Err = %v, Unusable = %t, calls %q", record.Setup[0].Err, record.Cache.Unusable, *calls)
	}
}

// stopIn stops the run in a step, which goes on when the context that it was given
// has ended.
func (f *fixture) stopIn(t *testing.T, step string, cache *standIn, stop func()) {
	t.Helper()

	reached := func(ctx context.Context, name string) {
		if name == step {
			go stop()

			receive(t, ctx.Done())
		}
	}

	execute, verify, restore := f.execute, f.Verify, cache.restore
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		result := execute(ctx, c)
		name, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(c.LogPath), ".log"), "-")

		reached(ctx, name)

		return result
	}
	f.Verify = func(ctx context.Context) ([]cleancopy.Change, error) {
		changed, err := verify(ctx)

		reached(ctx, "verify")

		// The answer can come as if nothing had happened.
		return changed, err
	}
	cache.restore = func(ctx context.Context, versions []Result) (Restored, error) {
		reached(ctx, "restore")

		return restore(ctx, versions)
	}
	cache.save = func(ctx context.Context) (bool, string, error) {
		reached(ctx, "save")

		return false, "", context.Cause(ctx)
	}
}

// thenAnswer replaces the answer of Verify, unless there is nothing to replace it.
func (f *fixture) thenAnswer(answer func(context.Context) ([]cleancopy.Change, error)) {
	verify := f.Verify
	if answer == nil {
		return
	}

	f.Verify = func(ctx context.Context) ([]cleancopy.Change, error) {
		_, _ = verify(ctx)

		return answer(ctx)
	}
}

// Each step is stopped while it runs, and the last call is the one that was stopped.
func TestInterruptionWithACache(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		step, calls string
		// restored is what Restore answers all the same.
		restored Restored
		err      error
		unusable bool
		// verify is what Verify answers once it was stopped, if not that all is well.
		verify func(context.Context) ([]cleancopy.Change, error)
		// want is the Err of setup.
		want error
	}{
		{step: "versions", calls: "versions-1"},
		{step: "restore", calls: untilSetup + "setup"},
		{step: "restore", calls: "versions-1 restore", restored: Restored{Done: true}},
		{step: "restore", calls: "versions-1 restore", err: errCache, unusable: true, want: errCache},
		{step: "verify", calls: untilSetup + "verify", restored: Restored{Done: true}},
		{step: "verify", calls: untilSetup + "verify", restored: Restored{Done: true}, verify: func(ctx context.Context) ([]cleancopy.Change, error) { return nil, context.Cause(ctx) }},
		{
			step: "verify", calls: untilSetup + "verify", restored: Restored{Done: true}, unusable: true, want: ErrRestoreChanged,
			verify: func(context.Context) ([]cleancopy.Change, error) { return missing("x"), nil },
		},
		{
			step: "verify", calls: untilSetup + "verify", restored: Restored{Done: true}, unusable: true, want: errEnd,
			verify: func(context.Context) ([]cleancopy.Change, error) { return nil, errEnd },
		},
		{step: "setup", calls: untilSetup + "setup"},
		{step: "verify", calls: untilSetup + "setup verify"},
		{step: "save", calls: untilSetup + "setup verify save"},
	} {
		for _, atOnce := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s after %s, at once %t, want %v, answers %t", test.step, test.calls, atOnce, test.want, test.verify != nil), func(t *testing.T) {
				t.Parallel()

				f, cache, calls := withCache(t, "true")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				cache.restore = func(context.Context, []Result) (Restored, error) { return test.restored, test.err }
				f.stopIn(t, test.step, cache, func() {
					cancel()

					if atOnce {
						f.stop()
					}
				})

				f.thenAnswer(test.verify)

				record := f.run(ctx)

				want := nothing
				if test.step == "versions" {
					want = strings.Replace(nothing, "versions 1 passed", "versions 1 interrupted", 1)
				}

				expect(t, record, RunInterrupted, want)

				if got := strings.Join(*calls, " "); got != test.calls {
					t.Errorf("calls are\n%s, want\n%s", got, test.calls)
				}

				if record.Cache.Unusable != test.unusable || !errors.Is(record.Setup[0].Err, test.want) {
					t.Errorf("Unusable = %t, Err = %v", record.Cache.Unusable, record.Setup[0].Err)
				}

				if (len(record.Cache.Warnings) == 1) != (test.step == "save") || record.Err != nil || record.Changed != nil {
					t.Errorf("Warnings = %v, Err = %v, Changed = %q", record.Cache.Warnings, record.Err, record.Changed)
				}
			})
		}
	}
}

func TestProgressWithACache(t *testing.T) {
	t.Parallel()

	for want, answer := range map[string]Restored{
		"restoring running saving passed": {},
		"restoring restored":              {Done: true},
	} {
		f, cache, _ := withCache(t, "true")

		var told, asked time.Time

		cache.restore = func(context.Context, []Result) (Restored, error) {
			asked = time.Now()

			return answer, nil
		}
		progress := make(chan Result, 12)
		f.Progress = progress
		record := f.run(t.Context())
		close(progress)

		var got []string

		for result := range progress {
			if result.Command != record.Setup[0].Command {
				continue
			}

			if result.State == Restoring {
				told = result.Started
			}

			got = append(got, string(result.State))
			last := result.State.good()

			if last && result != record.Setup[0] || result.Started.IsZero() || (result.Log == "") != (result.State == Restoring || answer.Done) {
				t.Errorf("%+v, want it as in the record if it is the last, with a start and a log", result)
			}
		}

		if strings.Join(got, " ") != want {
			t.Errorf("progress of setup = %q, want %q", got, want)
		}

		if told.After(asked) || answer.Done && !record.Setup[0].Started.Equal(told) {
			t.Errorf("the restore began at %v, was told at %v, and is in the record at %v", asked, told, record.Setup[0].Started)
		}
	}
}

// Something that is still running has to be known, also when the stop was the reason.
func TestStillRunningAfterAStop(t *testing.T) {
	t.Parallel()

	for _, still := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		f := setUp(t, parallel(1, check("a", "true")))
		f.Verify = func(ctx context.Context) ([]cleancopy.Change, error) {
			cancel()

			if still {
				return nil, errors.Join(context.Cause(ctx), git.ErrStillRunning)
			}

			return nil, context.Cause(ctx)
		}

		if record := f.run(ctx); errors.Is(record.Err, git.ErrStillRunning) != still || (record.Err != nil) != still || !record.Interrupted {
			t.Errorf("still running: %t: Err = %v", still, record.Err)
		}
	}
}
