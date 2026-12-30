package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

func check(name, text string, needs ...string) config.Check {
	return config.Check{Name: name, Run: text, Needs: needs, Timeout: time.Hour}
}

func advisory(c config.Check) config.Check { //nolint:gocritic // the copy is what is returned
	c.Advisory = true

	return c
}

func parallel(limit int, checks ...config.Check) *config.Config {
	return &config.Config{Parallel: &limit, Checks: checks}
}

func TestNeeds(t *testing.T) {
	t.Parallel()

	const note = `printf %s "$0" >/dev/null; echo `

	f := setUp(t, parallel(4, check("c", note+"c >>order", "b"), check("b", note+"b >>order", "a"), check("a", note+"a >>order")))
	expect(t, f.run(t.Context()), RunPassed, "check c passed, check b passed, check a passed")

	if order, err := os.ReadFile(filepath.Join(f.Root, "order")); string(order) != "a\nb\nc\n" {
		t.Errorf("the checks ran in the order %q: %v", order, err)
	}

	f = setUp(t, parallel(4, check("a", "exit 3"), check("b", "true", "a"), check("c", "true", "d", "b"), check("d", "true")))
	expect(t, f.run(t.Context()), RunFailed, "check a failed, check b blocked by check a, check c blocked by check b, check d passed")

	// One for each check that ran, and the two that every run has.
	if f.looks != 4 {
		t.Errorf("%d verifications, want 4", f.looks)
	}
}

// No config that was parsed leads to this.
func TestLimitThatIsRefused(t *testing.T) {
	t.Parallel()

	c := parallel(0, check("a", "true"))
	c.After = []string{"true"}
	record := setUp(t, c).run(t.Context())
	expect(t, record, CouldNotRun, "check a not started, after 1 passed")

	if _, refused := errors.AsType[*schedule.InputError](record.Err); !refused {
		t.Errorf("Err = %v, want the scheduler's", record.Err)
	}
}

func TestLimit(t *testing.T) {
	t.Parallel()

	half := max(runtime.NumCPU()/2, 1)

	for _, test := range []struct {
		limit, checks, want int
	}{{1, 3, 1}, {2, 4, 2}, {5, 3, 3}, {0, 2 * half, half}} {
		// Its Wait returns when nothing more happens by itself.
		synctest.Test(t, func(t *testing.T) {
			var checks []config.Check
			for i := range test.checks {
				checks = append(checks, check("c"+strings.Repeat("c", i), "true"))
			}

			c := parallel(test.limit, checks...)
			if test.limit == 0 {
				c.Parallel = nil
			}

			f := setUp(t, c)
			end := make(chan struct{})

			var running atomic.Int32

			f.execute = func(context.Context, command.Command) command.Result {
				running.Add(1)
				defer running.Add(-1)

				<-end

				return command.Result{Outcome: command.Exited, Duration: 1}
			}

			records := make(chan *Record, 1)
			go func() { records <- f.run(t.Context()) }()

			for left := test.checks; left > 0; left-- {
				synctest.Wait()

				if got, want := int(running.Load()), min(test.want, left); got != want {
					t.Errorf("%d checks run at once, want %d", got, want)
				}

				end <- struct{}{}
			}

			if got := (<-records).Verdict(); got != RunPassed {
				t.Errorf("verdict = %q", got)
			}
		})
	}
}

func TestDefaultParallel(t *testing.T) {
	t.Parallel()

	for cores, want := range map[int]int{1: 1, 2: 1, 3: 1, 8: 4} {
		if got := defaultParallel(cores); got != want {
			t.Errorf("%d checks run at once with %d cores, want %d", got, cores, want)
		}
	}
}

func TestAdvisoryChecks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		checks  []config.Check
		verdict Verdict
		want    string
	}{
		{
			"fails",
			[]config.Check{check("a", "true"), advisory(check("b", "exit 3", "a")), advisory(check("c", "true", "b"))},
			RunPassed, "check a passed, check b failed, check c blocked by check b",
		},
		{
			"has no folder",
			[]config.Check{check("a", "true"), advisory(config.Check{Name: "b", Run: "true", Dir: "missing"})},
			RunPassed, "check a passed, check b failed",
		},
		{
			"changes files at the end",
			[]config.Check{check("a", "true"), advisory(check("b", "echo > x", "a"))},
			RunPassed, "check a passed, check b unverified",
		},
		{
			"changes files before a blocking check",
			[]config.Check{advisory(check("a", "echo > x")), check("b", "true")},
			RunFailed, "check a unverified, check b unverified",
		},
		{
			"needs a check that fails",
			[]config.Check{check("a", "exit 3"), advisory(check("b", "true", "a"))},
			RunFailed, "check a failed, check b blocked by check a",
		},
		{"alone", []config.Check{advisory(check("a", "true"))}, CouldNotRun, "check a passed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			f := setUp(t, parallel(1, test.checks...))
			f.changedOnce()
			expect(t, f.run(t.Context()), test.verdict, test.want)
		})
	}
}

func TestWhatACheckGets(t *testing.T) {
	t.Parallel()

	const show = `echo "${WOMM_COMMIT-none} ${PWD#"$WOMM_ROOT"}"`

	git, inside, linked := check("a", show), check("b", show), check("c", "echo > made")
	git.UsesGit = true
	inside.Dir = "sub"
	linked.Dir = "link"

	c := parallel(1, git, inside, linked)
	c.Before = []string{"mkdir sub; ln -s sub link"}
	f := setUp(t, c)
	record := f.run(t.Context())
	expect(t, record, RunPassed, "before 1 passed, check a passed, check b passed, check c passed")

	for i, want := range []string{commit + " \n", "none /sub\n"} {
		if log, err := os.ReadFile(record.Checks[i].Log); string(log) != want {
			t.Errorf("%s printed %q, want %q: %v", record.Checks[i].Command, log, want, err)
		}
	}

	if _, err := os.Stat(filepath.Join(f.Root, "sub", "made")); err != nil {
		t.Error(err)
	}

	c = parallel(1, git, check("b", "true", "a"))
	c.After = []string{"true"}
	f = setUp(t, c)
	f.Commit = "HEAD"
	record = f.run(t.Context())
	expect(t, record, CouldNotRun, "check a not started, check b blocked by check a, after 1 passed")

	if record.Checks[0].Err == nil {
		t.Error("there is no error for a commit that is not a full hash")
	}
}

func TestDir(t *testing.T) {
	t.Parallel()

	for _, dir := range []string{"missing", "file", "file/in", "..", "sub/../..", "/", "out", "up", "absolute", "loop", strings.Repeat("a", 300)} {
		t.Run(dir[:min(len(dir), 9)], func(t *testing.T) {
			t.Parallel()

			a := check("a", "true")
			a.Dir, a.UsesGit = dir, true
			c := parallel(1, a, check("b", "true", "a"), check("c", "true"))
			c.Before = []string{"mkdir sub; echo > file; ln -s / out; ln -s .. up; ln -s \"$PWD/sub\" absolute; ln -s ./loop loop"}
			f := setUp(t, c)
			progress := make(chan Result, 8)
			f.Progress = progress
			record := f.run(t.Context())
			expect(t, record, RunFailed, "before 1 passed, check a failed, check b blocked by check a, check c passed")

			if err := record.Checks[0].Err; err == nil || !strings.Contains(err.Error(), "must be a folder inside the repository") || !strings.Contains(err.Error(), "Correct dir in womm.yml") || !strings.Contains(err.Error(), "make it relative") {
				t.Errorf("Err = %v, want what is wrong and what to do", err)
			}

			<-progress
			<-progress

			if told := <-progress; told != record.Checks[0] {
				t.Errorf("told %+v, want the check that failed", told)
			}
		})
	}
}

// A fault of the machine does not say that the project is wrong.
func TestDirThatCannotBeLookedAt(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(1, check("a", "true")))
	f.Verify = func(context.Context) ([]cleancopy.Change, error) { return nil, os.RemoveAll(f.Root) }
	record := f.run(t.Context())
	expect(t, record, CouldNotRun, "check a not started")

	if !errors.Is(record.Checks[0].Err, os.ErrNotExist) {
		t.Errorf("Err = %v, want one for the folder that is gone", record.Checks[0].Err)
	}

	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}

	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("root may look into every folder")
	}

	a := check("a", "true")
	a.Dir = "locked/in"
	c := parallel(1, a)
	c.Before = []string{"mkdir -p locked/in; chmod 0 locked"}
	c.After = []string{"chmod 700 locked"}
	record = setUp(t, c).run(t.Context())
	expect(t, record, CouldNotRun, "before 1 passed, check a not started, after 1 passed")

	if !errors.Is(record.Checks[0].Err, os.ErrPermission) {
		t.Errorf("Err = %v, want one for the folder that is locked", record.Checks[0].Err)
	}
}

func TestVerificationThatIsNotClean(t *testing.T) {
	t.Parallel()

	broken := errors.New("disk")

	for _, test := range []struct {
		name    string
		changed []cleancopy.Change
		err     error
		verdict Verdict
	}{
		{"changed", missing("x"), nil, RunFailed},
		{"error", nil, broken, CouldNotRun},
		{"both", missing("x"), broken, RunFailed},
		{"panic", nil, nil, CouldNotRun},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			c := parallel(2, check("a", "true"), check("b", "true"), check("c", "true"), check("d", "true", "c"))
			c.After = []string{"true"}
			f := setUp(t, c)

			// The first of a and b to end is verified when the other one has ended too.
			ended := make(chan struct{}, 4)
			f.execute = func(ctx context.Context, c command.Command) command.Result {
				result := command.Run(context.WithoutCancel(ctx), c)
				ended <- struct{}{}

				return result
			}
			f.Verify = func(context.Context) ([]cleancopy.Change, error) {
				if f.looks == 1 {
					return nil, nil
				}

				receive(t, ended)
				receive(t, ended)

				if test.name == "panic" {
					panic("fault")
				}

				return test.changed, test.err
			}

			record := f.run(t.Context())
			expect(t, record, test.verdict, "check a unverified, check b unverified, check c unverified, check d unverified, after 1 passed")

			if !slices.Equal(record.Changed, test.changed) || record.ChangedBefore || (test.err != nil && !errors.Is(record.Err, test.err)) || f.looks != 2 {
				t.Errorf("%d looks, changed %q, before the checks %t, error %v", f.looks, record.Changed, record.ChangedBefore, record.Err)
			}

			if !record.Checks[2].Started.IsZero() || !record.Checks[3].Started.IsZero() {
				t.Error("a check started after the verification")
			}

			if fault, panicked := errors.AsType[*schedule.PanicError](record.Err); panicked != (test.name == "panic") || panicked && len(fault.Stack) == 0 || (record.Err != nil) != (test.verdict == CouldNotRun || test.err != nil) {
				t.Errorf("error = %v", record.Err)
			}
		})
	}
}

// The other check ends while the first is verified, and has to wait for its turn.
func TestVerificationsTakeTurns(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(2, check("a", "true"), check("b", "true")))
	ended := make(chan struct{}, 2)
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		result := command.Run(ctx, c)
		ended <- struct{}{}

		return result
	}
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		if f.looks == 2 {
			receive(t, ended)
			receive(t, ended)

			// This gives one that does not wait the time to show it.
			for range 1000 {
				runtime.Gosched()
			}
		}

		return nil, nil
	}
	expect(t, f.run(t.Context()), RunPassed, "check a passed, check b passed")

	if f.looks != 4 {
		t.Errorf("%d verifications, want 4", f.looks)
	}
}

// Nothing is recovered then, and the other check must still get its turn.
func TestVerificationThatEndsItsGoroutine(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(2, check("a", "true"), check("b", "true")))
	ended := make(chan struct{}, 2)
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		result := command.Run(context.WithoutCancel(ctx), c)
		ended <- struct{}{}

		return result
	}
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		if f.looks == 2 {
			receive(t, ended)
			receive(t, ended)
			runtime.Goexit()
		}

		return nil, nil
	}

	records := make(chan *Record, 1)
	go func() { records <- f.run(t.Context()) }()

	record := receive(t, records)
	if record == nil {
		return
	}

	expect(t, record, CouldNotRun, "check a unverified, check b unverified")

	if _, ended := errors.AsType[*schedule.PanicError](record.Err); !ended {
		t.Errorf("Err = %v, want the scheduler's", record.Err)
	}
}

// To send is a mistake, and only one look sees the value. The verification is then
// left out, and must not count as clean.
func TestVerificationThatIsLeftOutIsNoPass(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(1, check("a", "true"), check("b", "true")))
	stop := make(chan struct{}, 1)
	f.StopNow = stop
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		result := command.Run(ctx, c)
		stop <- struct{}{}

		return result
	}
	expect(t, f.run(t.Context()), CouldNotRun, "check a unverified, check b unverified")
}

// Check c starts when a has ended and its verification, which finds the change, has
// begun. Nothing tells the scheduler so.
func TestCheckThatStartsBeforeAChangeIsFound(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(2, check("a", "true"), check("b", "true"), check("c", "true", "b")))
	verified, started := make(chan struct{}), make(chan struct{})
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		switch filepath.Base(c.LogPath) {
		case "check-a.log":
			receive(t, verified)
		case "check-c.log":
			close(started)
		}

		return command.Run(context.WithoutCancel(ctx), c)
	}
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		switch f.looks {
		case 2:
			close(verified)
		case 3:
			receive(t, started)

			return missing("x"), nil
		}

		return nil, nil
	}
	expect(t, f.run(t.Context()), RunFailed, "check a unverified, check b passed, check c unverified")
}

func TestRunningCheckIsStoppedWhenFilesChange(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(2, check("a", waits), check("b", "exit 3")))
	pids := make(chan int, 1)
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		if f.looks == 1 {
			return nil, nil
		}

		pids <- f.waiting(t)

		return missing("x"), nil
	}

	record := f.run(t.Context())
	expect(t, record, RunFailed, "check a unverified, check b failed")

	if record.Checks[1].ExitCode != 3 || record.Interrupted {
		t.Errorf("record = %+v, want the exit code of b and no interruption", record)
	}

	expectGone(t, <-pids)
}

func TestVerificationAfterAFailure(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(1, check("a", "exit 3"), check("b", "true")))
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		if f.looks == 1 {
			return nil, nil
		}

		return nil, errors.New("disk")
	}

	record := f.run(t.Context())
	expect(t, record, RunFailed, "check a failed, check b unverified")

	if record.Err == nil || !strings.Contains(record.Err.Error(), "Run womm again: disk") {
		t.Errorf("Err = %v", record.Err)
	}
}

func TestFirstVerification(t *testing.T) {
	t.Parallel()

	f := setUp(t, whole("true", "true", "echo > x", "true"))
	f.changedOnce()

	const want = "versions 1 passed, versions 2 passed, setup passed, before 1 passed, before 2 passed, check a unverified, check b unverified, after 1 passed, after 2 passed"

	record := f.run(t.Context())
	expect(t, record, RunFailed, want)

	if !record.Checks[0].Started.IsZero() || !record.Checks[1].Started.IsZero() {
		t.Error("a check started although the files had changed")
	}

	if !slices.Equal(record.Changed, missing("x")) || !record.ChangedBefore || record.ChangedAtEnd != nil || f.looks != 1 {
		t.Errorf("%d looks, changed %q, before the checks %t, at the end %q", f.looks, record.Changed, record.ChangedBefore, record.ChangedAtEnd)
	}

	// Not even a blocking check that never ran makes an advisory one count.
	f = setUp(t, &config.Config{Before: []string{"echo > x"}, Checks: []config.Check{advisory(check("a", "true"))}})
	f.changedOnce()
	expect(t, f.run(t.Context()), CouldNotRun, "before 1 passed, check a unverified")

	for name, verify := range map[string]func(context.Context) ([]cleancopy.Change, error){
		"error": func(context.Context) ([]cleancopy.Change, error) { return nil, errors.New("disk") },
		"none":  nil,
	} {
		f = setUp(t, whole("true", "true", "true", "true"))
		f.Verify = verify
		record = f.run(t.Context())
		expect(t, record, CouldNotRun, want)

		if record.Err == nil || record.ChangedBefore {
			t.Errorf("%s: Err = %v, changed before the checks: %t", name, record.Err, record.ChangedBefore)
		}
	}
}

func TestLastVerification(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]func() ([]cleancopy.Change, error){
		"clean":   func() ([]cleancopy.Change, error) { return nil, nil },
		"changed": func() ([]cleancopy.Change, error) { return missing("x"), nil },
		"error":   func() ([]cleancopy.Change, error) { return nil, errors.New("disk") },
		"panic":   func() ([]cleancopy.Change, error) { panic("fault") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := setUp(t, &config.Config{Checks: []config.Check{check("a", "true")}, After: []string{"echo > x"}})
			f.Verify = func(context.Context) ([]cleancopy.Change, error) {
				if _, err := os.Stat(filepath.Join(f.Root, "x")); err == nil {
					return answer()
				}

				return nil, nil
			}

			record := f.run(t.Context())
			expect(t, record, RunPassed, "check a passed, after 1 passed")

			if (record.ChangedAtEnd != nil) != (name == "changed") || (record.Warning != nil) != (name == "error" || name == "panic") || record.Changed != nil || record.Err != nil || f.looks != 3 {
				t.Errorf("record = %+v after %d looks", record, f.looks)
			}

			if record.Warning != nil && !strings.Contains(record.Warning.Error(), "could not find out whether the project's files are still as they were. Run womm again: ") {
				t.Errorf("Warning = %v", record.Warning)
			}
		})
	}
}

func TestInterruptionDuringVerification(t *testing.T) {
	t.Parallel()

	const after = ", after 1 passed"

	for look, want := range map[int]string{
		1: "check a interrupted, check b interrupted" + after,
		2: "check a interrupted, check b interrupted" + after,
		3: "check a passed, check b interrupted" + after,
		4: "check a passed, check b passed" + after,
	} {
		for _, how := range []string{"told", "clean", "changed", "broken", "at once"} {
			c := parallel(1, check("a", "true"), check("b", "true", "a"))
			c.After = []string{"true"}
			f := setUp(t, c)
			ctx, cancel := context.WithCancelCause(t.Context())
			f.Verify = func(ctx context.Context) ([]cleancopy.Change, error) {
				if f.looks != look {
					return nil, nil
				}

				if how == "at once" {
					f.stop()

					return nil, nil
				}

				cancel(errors.New("a signal"))

				switch how {
				case "told":
					return nil, context.Cause(ctx)
				case "changed":
					return missing("x"), nil
				case "broken":
					return nil, errors.New("disk")
				default:
					return nil, nil
				}
			}

			record := f.run(ctx)

			if how == "at once" && look < 4 {
				expect(t, record, RunInterrupted, strings.Replace(want, "after 1 passed", "after 1 interrupted", 1))
			} else {
				expect(t, record, RunInterrupted, want)
			}

			if (record.Err != nil) != (how == "broken" && look < 4) || (record.Warning != nil) != (how == "broken" && look == 4) || f.looks != look {
				t.Errorf("%s at look %d: %d looks, Err = %v, Warning = %v", how, look, f.looks, record.Err, record.Warning)
			}
		}
	}
}

func TestAFailureBeforeAnInterruptedVerificationStays(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(1, check("a", "exit 3"), check("b", "true"), check("c", "true", "a")))
	ctx, cancel := context.WithCancel(t.Context())
	f.Verify = func(ctx context.Context) ([]cleancopy.Change, error) {
		if f.looks == 2 {
			cancel()
		}

		return nil, ctx.Err()
	}
	expect(t, f.run(ctx), RunInterrupted, "check a failed, check b interrupted, check c blocked by check a")
}

func TestAnInterruptionReachesVerify(t *testing.T) {
	t.Parallel()

	for look := 1; look <= 3; look++ {
		f := setUp(t, parallel(1, check("a", "true")))
		ctx, cancel := context.WithCancel(t.Context())
		f.Verify = func(ctx context.Context) ([]cleancopy.Change, error) {
			if f.looks == look {
				cancel()

				if ctx.Err() == nil {
					t.Errorf("verification %d does not hear of the interruption", look)
				}
			}

			return nil, ctx.Err()
		}

		if got := f.run(ctx).Verdict(); got != RunInterrupted || f.looks != look {
			t.Errorf("verdict = %q after %d verifications, want an interruption after %d", got, f.looks, look)
		}
	}
}

func TestTheContextOfACheck(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(1, check("a", "true")))
	ctx, cancel := context.WithCancel(t.Context())
	f.execute = func(got context.Context, _ command.Command) command.Result {
		if got == ctx {
			t.Error("the check has the context of the run, so a change of the files would not stop it")
		}

		cancel()

		if got.Err() == nil {
			t.Error("the check does not hear of the interruption")
		}

		return command.Result{Outcome: command.Cancelled, Duration: 1}
	}
	f.run(ctx)
}

func TestInterruptionOfRunningChecks(t *testing.T) {
	t.Parallel()

	for _, how := range []string{"cancelled", "stopped at once", "both"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()

			c := parallel(2, check("a", "true"), check("b", waits, "a"), check("c", waits, "a"), check("d", "true", "e"), check("e", "true", "b"), check("f", "true"))
			c.Checks[5].Needs = []string{"c"}
			c.After = []string{"true"}
			f := setUp(t, c)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			records := make(chan *Record, 1)
			go func() { records <- f.run(ctx) }()

			pids := []int{f.waiting(t), f.waiting(t)}

			if how != "cancelled" {
				f.stop()
			}

			if how != "stopped at once" {
				cancel()
			}

			after := "interrupted"
			if how == "cancelled" {
				after = "passed"
			}

			expect(t, <-records, RunInterrupted, "check a passed, check b interrupted, check c interrupted, check d interrupted, check e interrupted, check f interrupted, after 1 "+after)

			for _, pid := range pids {
				expectGone(t, pid)
			}
		})
	}
}

// A mistake of the caller's, which must not keep after from running.
func TestPanicWhileSomebodyIsTold(t *testing.T) {
	t.Parallel()

	c := parallel(1, check("a", "true"), check("b", "true"))
	c.After = []string{"true"}
	f := setUp(t, c)
	progress := make(chan Result, 10)
	f.Progress = progress
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		if f.looks == 2 {
			close(progress)
		}

		return nil, nil
	}

	record := f.run(t.Context())
	expect(t, record, CouldNotRun, "check a passed, check b not started, after 1 passed")

	if _, panicked := errors.AsType[*schedule.PanicError](record.Err); !panicked || f.looks != 2 {
		t.Errorf("Err = %v after %d looks, want a panic after 2", record.Err, f.looks)
	}

	// An error that was there before is kept.
	f = setUp(t, parallel(1, check("a", "true")))
	broken, told := errors.New("disk"), make(chan Result, 10)
	f.Progress = told
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		if f.looks == 1 {
			return nil, nil
		}

		close(told)

		return nil, broken
	}

	record = f.run(t.Context())
	if _, panicked := errors.AsType[*schedule.PanicError](record.Err); !panicked || !errors.Is(record.Err, broken) {
		t.Errorf("Err = %v, want both", record.Err)
	}
}

func TestProgressOfChecks(t *testing.T) {
	t.Parallel()

	f := setUp(t, parallel(1, check("a", "true"), check("b", "echo > x", "a"), check("c", "true", "b")))
	f.changedOnce()

	progress := make(chan Result, 6)
	f.Progress = progress
	record := f.run(t.Context())
	close(progress)

	var got []string

	for result := range progress {
		got = append(got, result.Command.String()+" "+string(result.State))

		if result.State != Running && !slices.Contains(record.Checks, result) {
			t.Errorf("%+v is not in the record", result)
		}
	}

	if want := []string{`check "a" running`, `check "a" passed`, `check "b" running`, `check "b" unverified`}; !slices.Equal(got, want) {
		t.Errorf("progress = %q, want %q", got, want)
	}
}

func TestACheckThatIsNotToStartIsNotAnnounced(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{})
	progress := make(chan Result, 2)
	f.Progress = progress

	halted, halt := context.WithCancel(t.Context())
	halt()

	result := Result{Command: runlog.Check("a"), State: NotStarted}
	newRun(&f.Input, f.execute).one(t.Context(), halted, &result, command.Command{Text: "true", Dir: f.Root}, nil)

	if told := <-progress; told.State != Interrupted {
		t.Errorf("told %+v, want only that it was stopped", told)
	}
}
