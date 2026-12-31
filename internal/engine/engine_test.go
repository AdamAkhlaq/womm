package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// whole returns a config with every step. The second command of a list passes.
func whole(versions, setup, before, after string) *config.Config {
	return &config.Config{
		Versions: []string{versions, "true"},
		Setup:    &config.Setup{Run: setup, Timeout: time.Hour},
		Before:   []string{before, "true"},
		Checks:   []config.Check{{Name: "a", Run: "true"}, {Name: "b", Run: "true", Advisory: true}},
		After:    []string{after, "true"},
	}
}

func TestFailureAtEachStep(t *testing.T) {
	t.Parallel()

	const (
		first = "versions 1 passed, versions 2 passed, "
		ready = first + "setup passed, before 1 passed, before 2 passed, check a passed, check b passed, "
	)

	tests := []struct {
		name    string
		config  *config.Config
		verdict Verdict
		want    string
	}{
		{"none", whole("true", "true", "true", "true"), RunPassed, ready + "after 1 passed, after 2 passed"},
		{
			"versions", whole("exit 3", "true", "true", "true"), CouldNotRun,
			"versions 1 failed, versions 2 blocked by versions 1, setup blocked by versions 1, before 1 blocked by versions 1, before 2 blocked by versions 1, check a blocked by versions 1, check b blocked by versions 1, after 1 blocked by versions 1, after 2 blocked by versions 1",
		},
		{
			"setup", whole("true", "exit 3", "true", "true"), RunFailed,
			first + "setup failed, before 1 blocked by setup, before 2 blocked by setup, check a blocked by setup, check b blocked by setup, after 1 blocked by setup, after 2 blocked by setup",
		},
		{
			"before", whole("true", "true", "exit 3", "true"), RunFailed,
			first + "setup passed, before 1 failed, before 2 blocked by before 1, check a blocked by before 1, check b blocked by before 1, after 1 passed, after 2 passed",
		},
		{"after", whole("true", "true", "true", "exit 3"), RunPassed, ready + "after 1 failed, after 2 passed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			record := setUp(t, test.config).run(t.Context())
			expect(t, record, test.verdict, test.want)

			versions := 0

			for _, result := range all(record) {
				if want := map[State]int{Passed: 0, Failed: 3}[result.State]; result.State != Blocked && result.State != NotStarted && result.ExitCode != want {
					t.Errorf("%s has exit code %d, want %d", result.Command, result.ExitCode, want)
				}

				if (result.State == Blocked || result.State == NotStarted) && result.ExitCode != -1 {
					t.Errorf("%s never ran and has exit code %d", result.Command, result.ExitCode)
				}

				if result.Output != "" {
					versions++
				}
			}

			// Only a versions command that passed has its output kept.
			if want := strings.Count(test.want, "versions 1 passed") + strings.Count(test.want, "versions 2 passed"); versions != want {
				t.Errorf("%d outputs were kept, want %d", versions, want)
			}

			if record.Checks[0].Advisory || !record.Checks[1].Advisory {
				t.Error("the record does not say which check is advisory")
			}
		})
	}
}

func TestInterruptionAtEachStep(t *testing.T) {
	t.Parallel()

	const (
		first  = "versions 1 passed, versions 2 passed, "
		checks = "before 1 interrupted, before 2 interrupted, check a interrupted, check b interrupted, "
		never  = "after 1 interrupted, after 2 interrupted"
	)

	tests := []struct {
		name                    string
		versions, setup, before string
		want                    string
		// clearedUp is set when after runs, unless everything is stopped at once.
		clearedUp bool
	}{
		{"versions", waits, "true", "true", "versions 1 interrupted, versions 2 interrupted, setup interrupted, " + checks, false},
		{"setup", "true", waits, "true", first + "setup interrupted, " + checks, false},
		{"before", "true", "true", waits, first + "setup passed, " + checks, true},
	}
	for _, test := range tests {
		for _, how := range []string{"cancelled", "stopped at once", "both"} {
			t.Run(test.name+" "+how, func(t *testing.T) {
				t.Parallel()

				f := setUp(t, whole(test.versions, test.setup, test.before, "true"))
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				records := make(chan *Record, 1)
				go func() { records <- f.run(ctx) }()

				pid := f.waiting(t)

				// Closed first when both come, or after might run before it is.
				if how != "cancelled" {
					f.stop()
				}

				if how != "stopped at once" {
					cancel()
				}

				want := test.want + never
				if test.clearedUp && how == "cancelled" {
					want = test.want + "after 1 passed, after 2 passed"
				}

				record := <-records
				expect(t, record, RunInterrupted, want)
				expectGone(t, pid)

				stopped := 0

				for _, result := range all(record) {
					if result.State == Interrupted && !result.Started.IsZero() {
						stopped++
					}
				}

				if stopped != 1 {
					t.Errorf("%d interrupted commands had started, want 1", stopped)
				}
			})
		}
	}
}

func expectGone(t *testing.T, pid int) {
	t.Helper()

	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("process %d is still there: %v", pid, err)
	}
}

func TestInterruptionDuringAfter(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{After: []string{waits, "true"}})
	ctx, cancel := context.WithCancel(t.Context())

	records := make(chan *Record, 1)
	go func() { records <- f.run(ctx) }()

	pid := f.waiting(t)
	cancel()

	f.stop()
	expect(t, <-records, RunInterrupted, "after 1 interrupted, after 2 interrupted")
	expectGone(t, pid)
}

// The first signal comes while the first after command runs, and both still pass.
func TestAfterOutlivesAnInterruption(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{After: []string{"true", "true"}})
	ctx, cancel := context.WithCancel(t.Context())
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		cancel()

		return command.Run(ctx, c)
	}

	expect(t, f.run(ctx), RunInterrupted, "after 1 passed, after 2 passed")
}

// Nothing of before has begun, so there is nothing to clear up.
func TestInterruptionBeforeAnythingStarts(t *testing.T) {
	t.Parallel()

	for _, atOnce := range []bool{false, true} {
		f := setUp(t, &config.Config{Before: []string{"true"}, After: []string{"true"}})
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)

		if atOnce {
			f.stop()
		} else {
			cancel()
		}

		f.execute = func(context.Context, command.Command) command.Result {
			t.Error("a command was run")

			return command.Result{}
		}

		expect(t, f.run(ctx), RunInterrupted, "before 1 interrupted, after 1 interrupted")
	}
}

// The request comes when the command has passed, as while leftovers are stopped.
func TestAPassDuringAnInterruptionIsNone(t *testing.T) {
	t.Parallel()

	for _, atOnce := range []bool{false, true} {
		for want, c := range map[string]*config.Config{
			"versions 1 interrupted": {Versions: []string{"true"}},
			"setup interrupted":      {Setup: &config.Setup{Run: "true"}},
			"before 1 interrupted":   {Before: []string{"true"}},
		} {
			f := setUp(t, c)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			f.execute = func(ctx context.Context, c command.Command) command.Result {
				result := command.Run(ctx, c)

				if atOnce {
					f.stop()
				} else {
					cancel()
				}

				return result
			}

			record := f.run(ctx)
			expect(t, record, RunInterrupted, want)

			if len(record.Versions) > 0 && record.Versions[0].Output != "" {
				t.Error("the output of an interrupted command was kept")
			}
		}
	}
}

func TestAFailureDuringAnInterruptionStays(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{Before: []string{"exit 3", "true"}})
	ctx, cancel := context.WithCancel(t.Context())
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		defer cancel()

		return command.Run(ctx, c)
	}

	expect(t, f.run(ctx), RunInterrupted, "before 1 failed, before 2 blocked by before 1")
}

func TestInterruptionDuringFinish(t *testing.T) {
	t.Parallel()

	for _, atOnce := range []bool{false, true} {
		f := setUp(t, &config.Config{})
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)

		progress := make(chan Result, 2)
		f.Progress = progress
		result := Result{Command: runlog.Setup(), State: NotStarted}
		newRun(&f.Input, f.execute).one(ctx, ctx, &result, command.Command{Text: "true", Dir: f.Root}, func(_ context.Context, result *Result) {
			result.Output = "kept"

			if atOnce {
				f.stop()
			} else {
				cancel()
			}
		})

		close(progress)
		<-progress

		if told := <-progress; result.State != Interrupted || result.Output != "" || told != result {
			t.Errorf("result = %+v, told %+v, want an interruption", result, told)
		}
	}
}

// countdown is a context that ends when it has been asked a number of times.
type countdown struct {
	context.Context //nolint:containedctx // it is one itself

	left int
}

func (c *countdown) Err() error {
	c.left--
	if c.left < 0 {
		return context.Canceled
	}

	return nil
}

func TestHashingCanBeStopped(t *testing.T) {
	t.Parallel()

	const blocks = 4

	// Every block of a megabyte that is read needs a look of its own.
	stops := 0

	for ; ; stops++ {
		ctx := &countdown{Context: t.Context(), left: 1 << 20}
		f := setUp(t, &config.Config{})
		result := Result{Command: runlog.Versions(1), State: NotStarted}
		r := newRun(&f.Input, func(_ context.Context, c command.Command) command.Result {
			if err := os.WriteFile(c.LogPath, make([]byte, blocks<<20), 0o600); err != nil {
				t.Error(err)
			}

			ctx.left = stops

			return command.Result{Outcome: command.Exited}
		})
		r.one(ctx, ctx, &result, command.Command{}, r.keepOutput)

		if result.State == Passed {
			break
		}

		if result.State != Interrupted || result.Output != "" || result.Err != nil {
			t.Fatalf("after %d looks the result is %+v, want an interruption", stops, result)
		}
	}

	if stops <= blocks {
		t.Errorf("the run was looked at %d times while %d megabytes were hashed", stops, blocks)
	}
}

// What is counted here is how often the context is looked at, which is never once
// the channel is closed.
func TestHashingStopsAtOnce(t *testing.T) {
	t.Parallel()

	const looks = 100

	ctx := &countdown{Context: t.Context(), left: looks}
	f := setUp(t, &config.Config{})
	result := Result{Command: runlog.Versions(1), State: NotStarted}
	r := newRun(&f.Input, func(_ context.Context, c command.Command) command.Result {
		if err := os.WriteFile(c.LogPath, []byte("1.0"), 0o600); err != nil {
			t.Error(err)
		}

		f.stop()

		ctx.left = looks

		return command.Result{Outcome: command.Exited}
	})
	r.one(ctx, ctx, &result, command.Command{}, r.keepOutput)

	if result.State != Interrupted || result.Output != "" || ctx.left != looks {
		t.Errorf("result = %+v after %d looks at the context, want an interruption after none", result, looks-ctx.left)
	}
}

// To send is a mistake, and only one look sees the value. The hash is then of a
// part of the output, and must not be kept.
func TestHashingThatEndsEarlyIsNoPass(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{})
	stop := make(chan struct{}, 1)
	f.StopNow = stop
	result := Result{Command: runlog.Versions(1), State: NotStarted}
	r := newRun(&f.Input, func(ctx context.Context, c command.Command) command.Result {
		ended := command.Run(ctx, c)
		stop <- struct{}{}

		return ended
	})
	r.one(t.Context(), t.Context(), &result, command.Command{Text: "echo 1.0", Dir: f.Root}, r.keepOutput)

	if result.State != Interrupted || result.Output != "" {
		t.Errorf("result = %+v, want an interruption without a hash", result)
	}
}

func TestFilesAreClosed(t *testing.T) {
	t.Parallel()

	const open = "/proc/self/fd"
	if _, err := os.Stat(open); err != nil {
		t.Skip("only Linux lists the open files in this way")
	}

	f := setUp(t, &config.Config{Versions: []string{"true"}, Checks: []config.Check{check("a", "true")}})
	record := f.run(t.Context())

	files, err := os.ReadDir(open)
	if err != nil {
		t.Fatal(err)
	}

	for _, file := range files {
		if path, err := os.Readlink(filepath.Join(open, file.Name())); err == nil && (path == record.Versions[0].Log || path == f.Root) {
			t.Errorf("%s is still open", path)
		}
	}
}

func TestTimes(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{Setup: &config.Setup{Run: "true"}, Before: []string{"true"}, After: []string{"true"}})
	progress := make(chan Result, 6)
	f.Progress = progress

	var starts, ends []time.Time

	f.execute = func(context.Context, command.Command) command.Result {
		starts = append(starts, time.Now())
		defer func() { ends = append(ends, time.Now()) }()

		return command.Result{Outcome: command.Exited, Duration: time.Hour}
	}

	began := time.Now()
	record := f.run(t.Context())
	took := time.Since(began)

	close(progress)

	previous := record.Started

	if previous.Before(began) || record.Duration > took || record.Duration < ends[2].Sub(record.Started) {
		t.Errorf("the run took %v from %v, but %v from %v by the test's clock", record.Duration, previous, took, began)
	}

	for i, result := range all(record) {
		if result.Started.Before(previous) || result.Started.After(starts[i]) || result.Duration != time.Hour {
			t.Errorf("%s ran for %v from %v, want an hour, from between %v and %v", result.Command, result.Duration, result.Started, previous, starts[i])
		}

		if announced := <-progress; announced.State != Running || announced.Started != result.Started {
			t.Errorf("%s was %s from %v, and started at %v", result.Command, announced.State, announced.Started, result.Started)
		}

		<-progress

		previous = ends[i]
	}
}

func TestHowACommandEnds(t *testing.T) {
	t.Parallel()

	leftover := errors.New("something is still running")

	tests := []struct {
		name    string
		ended   command.Result
		want    State
		verdict Verdict
		ran     bool
	}{
		{"exit code", command.Result{Outcome: command.Exited, ExitCode: 3}, Failed, RunFailed, true},
		{"signal", command.Result{Outcome: command.Signalled, ExitCode: -1, Signal: 9}, Failed, RunFailed, true},
		{"timeout", command.Result{Outcome: command.TimedOut, ExitCode: -1}, TimedOut, RunFailed, true},
		{"not known", command.Result{Outcome: command.Unknown, ExitCode: -1, Err: leftover}, Failed, RunFailed, true},
		{"success with something left", command.Result{Outcome: command.Exited, Err: leftover}, Failed, RunFailed, true},
		{"not started", command.Result{Outcome: command.NotStarted, ExitCode: -1, Err: leftover}, NotStarted, CouldNotRun, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			f := setUp(t, &config.Config{Setup: &config.Setup{Run: "true"}, Before: []string{"true"}})
			f.execute = func(context.Context, command.Command) command.Result {
				ended := test.ended
				ended.Duration = 1

				return ended
			}

			record := f.run(t.Context())
			result := &record.Setup[0]

			if got, want := states(record), "setup "+string(test.want)+", before 1 blocked by setup"; got != want {
				t.Errorf("states are %s, want %s", got, want)
			}

			if record.Verdict() != test.verdict {
				t.Errorf("verdict = %q, want %q", record.Verdict(), test.verdict)
			}

			if result.ExitCode != test.ended.ExitCode || result.Signal != test.ended.Signal || !errors.Is(result.Err, test.ended.Err) {
				t.Errorf("result = %+v, want what the command returned: %+v", result, test.ended)
			}

			if result.Started.IsZero() == test.ran || (result.Log == "") == test.ran || (result.Duration > 0) != test.ran {
				t.Errorf("result = %+v, want a start, a duration and a log: %t", result, test.ran)
			}
		})
	}
}

func TestACommandThatCannotStart(t *testing.T) {
	t.Parallel()

	f := setUp(t, whole("true", "true", "true", "true"))
	f.Config.Versions = nil
	f.Root += "/missing"

	record := f.run(t.Context())
	expect(t, record, CouldNotRun, "setup not started, before 1 blocked by setup, before 2 blocked by setup, check a blocked by setup, check b blocked by setup, after 1 blocked by setup, after 2 blocked by setup")

	if record.Setup[0].Err == nil {
		t.Error("the record does not say why setup did not start")
	}
}

// No command of a config leads to this.
func TestACommandWithoutALog(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{})
	result := Result{State: NotStarted}
	newRun(&f.Input, f.execute).one(t.Context(), t.Context(), &result, command.Command{Text: "true", Dir: f.Root}, nil)

	if result.State != NotStarted || result.Err == nil || !strings.Contains(result.Err.Error(), "there can be no log") {
		t.Errorf("result = %+v, want one that did not start for want of a log", result)
	}
}

func TestTimeouts(t *testing.T) {
	t.Parallel()

	// Any command has run for longer than a nanosecond.
	record := setUp(t, &config.Config{Setup: &config.Setup{Run: "true", Timeout: 1}, After: []string{"true"}}).run(t.Context())
	expect(t, record, RunFailed, "setup timed out, after 1 blocked by setup")

	f := setUp(t, &config.Config{Versions: []string{"v"}, Setup: &config.Setup{Run: "s", Timeout: time.Hour}, Before: []string{"b"}, Checks: []config.Check{{Name: "c", Run: "c", Timeout: 2 * time.Hour}}, After: []string{"a"}})
	got := map[string]time.Duration{}
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		got[c.Text] = c.Timeout
		c.Text = "true"

		return command.Run(ctx, c)
	}
	f.run(t.Context())

	for text, want := range map[string]time.Duration{"v": 5 * time.Minute, "s": time.Hour, "b": 5 * time.Minute, "c": 2 * time.Hour, "a": 5 * time.Minute} {
		if got[text] != want {
			t.Errorf("%s may take %v, want %v", text, got[text], want)
		}
	}
}

func TestWhatACommandGets(t *testing.T) {
	t.Parallel()

	const show = `echo "$WOMM_RUN_ID ${WOMM_COMMIT-none} ${PWD#"$WOMM_ROOT"}."; echo "$0" >&2`

	record := setUp(t, &config.Config{Versions: []string{show}, Setup: &config.Setup{Run: show, Timeout: time.Hour}, Before: []string{show}, After: []string{show}}).run(t.Context())

	var output []byte

	for _, result := range all(record) {
		log, err := os.ReadFile(result.Log)
		if err != nil {
			t.Fatal(err)
		}

		if lines := strings.Split(string(log), "\n"); lines[0] != runID+" none ." || len(lines) != 3 {
			t.Errorf("%s printed %q", result.Command, log)
		}

		if result.State != Passed || result.Duration <= 0 {
			t.Errorf("result = %+v, want a pass that took some time", result)
		}

		if result.Command == runlog.Versions(1) {
			output = log
		}
	}

	if sum := sha256.Sum256(output); record.Versions[0].Output != hex.EncodeToString(sum[:]) {
		t.Errorf("the output of versions is %q, want the hash of %q", record.Versions[0].Output, output)
	}
}

func TestVersionsOutputThatIsGone(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{Versions: []string{"true"}, Before: []string{"true"}})
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		result := command.Run(ctx, c)

		if err := os.Remove(c.LogPath); err != nil {
			t.Error(err)
		}

		return result
	}

	record := f.run(t.Context())
	if got := states(record); got != "versions 1 failed, before 1 blocked by versions 1" || record.Verdict() != CouldNotRun {
		t.Errorf("states are %s, verdict %q", got, record.Verdict())
	}

	if _, missing := errors.AsType[*runlog.NoLogError](record.Versions[0].Err); !missing || record.Versions[0].Output != "" {
		t.Errorf("Err = %v, Output = %q", record.Versions[0].Err, record.Versions[0].Output)
	}
}

func TestProgress(t *testing.T) {
	t.Parallel()

	c := &config.Config{Versions: []string{"true"}, Setup: &config.Setup{Run: "exit 3", Timeout: time.Hour}, Before: []string{"true"}}
	f := setUp(t, c)
	progress := make(chan Result, 6)
	f.Progress = progress
	record := f.run(t.Context())
	close(progress)

	var got []string

	for result := range progress {
		got = append(got, result.Command.String()+" "+string(result.State))

		switch {
		case result.State != Running && result != record.Versions[0] && result != record.Setup[0]:
			t.Errorf("%+v is not in the record", result)
		case result.State == Running && (result.Started.IsZero() || result.Log == ""):
			t.Errorf("%+v does not say when it started and where its log is", result)
		}
	}

	if want := []string{"versions command 1 running", "versions command 1 passed", "setup running", "setup failed"}; !slices.Equal(got, want) {
		t.Errorf("progress = %q, want %q", got, want)
	}

	// Nobody receives here, and the run ends all the same.
	f = setUp(t, c)
	f.Progress = make(chan Result)
	records := make(chan *Record, 1)

	go func() { records <- f.run(t.Context()) }()

	select {
	case record = <-records:
		expect(t, record, RunFailed, "versions 1 passed, setup failed, before 1 blocked by setup")
	case <-time.After(20 * time.Second): // Only ends a broken test.
		t.Error("the run waits for somebody to receive its progress")
	}
}

func TestProgressDuringAnInterruption(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{Before: []string{"true"}, After: []string{"true"}})
	progress := make(chan Result, 4)
	f.Progress = progress
	run := f.execute
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		defer f.stop()

		return run(ctx, c)
	}
	f.run(t.Context())
	close(progress)

	var got []string
	for result := range progress {
		got = append(got, result.Command.String()+" "+string(result.State))
	}

	// The after command is never run, so it is not announced.
	if want := []string{"before command 1 running", "before command 1 interrupted", "after command 1 interrupted"}; !slices.Equal(got, want) {
		t.Errorf("progress = %q, want %q", got, want)
	}
}

func TestRunItself(t *testing.T) {
	t.Parallel()

	record := Run(t.Context(), setUp(t, &config.Config{Before: []string{"true", "exit 3"}, After: []string{"true"}}).Input)
	expect(t, record, RunFailed, "before 1 passed, before 2 failed, after 1 passed")

	record = Run(t.Context(), setUp(t, &config.Config{Checks: []config.Check{check("a", "true")}}).Input)
	expect(t, record, RunPassed, "check a passed")
}

func TestVerdict(t *testing.T) {
	t.Parallel()

	one := func(state State) []Result { return []Result{{State: state}} }
	advisory := []Result{{State: Failed, Advisory: true}}
	reused := func(passed bool) []Result { return []Result{{State: Reused, Reused: &passes.Record{Passed: passed}}} }

	verdicts := map[State]Verdict{
		Passed: RunPassed, Failed: RunFailed, TimedOut: RunFailed,
		Unverified: CouldNotRun, NotStarted: CouldNotRun, Blocked: CouldNotRun, Interrupted: CouldNotRun, Running: CouldNotRun, "": CouldNotRun,
	}
	for state, want := range verdicts {
		for name, record := range map[string]*Record{
			"setup":  {Setup: one(state), Checks: one(Passed)},
			"before": {Before: one(state), Checks: one(Passed)},
			"check":  {Checks: slices.Concat(one(Passed), one(state), one(Passed))},
		} {
			if got := record.Verdict(); got != want {
				t.Errorf("%s %q gives %q, want %q", name, state, got, want)
			}

			// womm failed itself, but what it saw fail has failed.
			record.Err = errors.New("fault")
			if got := record.Verdict(); (got == RunFailed) != (want == RunFailed) || got == RunPassed {
				t.Errorf("%s %q gives %q with an error", name, state, got)
			}

			record.Interrupted = true
			if got := record.Verdict(); got != RunInterrupted {
				t.Errorf("%s %q gives %q when interrupted", name, state, got)
			}
		}

		// A versions command never makes a check fail.
		record := &Record{Versions: slices.Concat(one(state), one(Passed)), Checks: one(Passed)}
		if got := record.Verdict(); (got == RunPassed) != (state == Passed) || got == RunFailed {
			t.Errorf("versions %q gives %q", state, got)
		}
	}

	for name, test := range map[string]struct {
		record *Record
		want   Verdict
	}{
		"empty":                         {&Record{}, CouldNotRun},
		"no check":                      {&Record{Setup: one(Passed), Before: one(Passed)}, CouldNotRun},
		"only advisory checks":          {&Record{Setup: one(Passed), Checks: []Result{{State: Passed, Advisory: true}}}, CouldNotRun},
		"an advisory check that failed": {&Record{Checks: slices.Concat(one(Passed), advisory)}, RunPassed},
		"after that failed":             {&Record{Checks: one(Passed), After: one(Failed)}, RunPassed},
		"changed files":                 {&Record{Checks: one(Unverified), Changed: missing("x")}, RunFailed},
		"changed files and an error":    {&Record{Checks: one(Unverified), Changed: missing("x"), Err: errors.New("disk")}, RunFailed},
		"changed by an advisory check":  {&Record{Checks: slices.Concat(one(Passed), advisory), Changed: missing("x")}, RunPassed},
		"a reused check":                {&Record{Setup: one(Passed), Checks: slices.Concat(reused(true), one(Passed))}, RunPassed},
		"nothing but reused checks":     {&Record{Checks: reused(true)}, RunPassed},
		"a reused check and a failure":  {&Record{Checks: slices.Concat(reused(true), one(Failed))}, RunFailed},
		"reused without a pass":         {&Record{Checks: slices.Concat(one(Reused), one(Passed))}, CouldNotRun},
		"reused after a failure":        {&Record{Checks: slices.Concat(reused(false), one(Passed))}, CouldNotRun},
		"warnings":                      {&Record{Checks: one(Passed), ChangedAtEnd: missing("x"), Warning: errors.New("disk")}, RunPassed},
		"a failure and an unknown":      {&Record{Checks: slices.Concat(one(Failed), one(NotStarted))}, RunFailed},
	} {
		if got := test.record.Verdict(); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}
