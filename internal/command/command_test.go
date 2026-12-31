package command

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestHowACommandEnds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		text string
		want Result
		log  string
	}{
		{"success", "echo fine", Result{Outcome: Exited}, "fine\n"},
		{"exit code", "exit 7", Result{Outcome: Exited, ExitCode: 7}, ""},
		{"unknown program", "no-such-program 2> /dev/null", Result{Outcome: Exited, ExitCode: 127}, ""},
		{"starts with a dash", "-e 2> /dev/null", Result{Outcome: Exited, ExitCode: 127}, ""},
		{"first line fails", "false\necho second", Result{Outcome: Exited, ExitCode: 1}, ""},
		{"first of two on a line fails", "false; echo second", Result{Outcome: Exited, ExitCode: 1}, ""},
		{"failure that is allowed", "false || true\necho second", Result{Outcome: Exited}, "second\n"},
		{"last stage of a pipeline fails", "true | false", Result{Outcome: Exited, ExitCode: 1}, ""},
		// The plan accepts this limit of sh, and the documentation warns about it.
		{"first stage of a pipeline fails", "false | cat", Result{Outcome: Exited}, ""},
		{"own signal", "kill -KILL $$", Result{Outcome: Signalled, ExitCode: -1, Signal: 9}, ""},
		{"own request to end", "kill -TERM $$", Result{Outcome: Signalled, ExitCode: -1, Signal: 15}, ""},
		{"reads its input", "cat; echo done", Result{Outcome: Exited}, "done\n"},
		{
			"both streams in order, with a grandchild",
			"echo 1; echo 2 >&2; sh -c 'echo 3; echo 4 >&2'; echo 5",
			Result{Outcome: Exited},
			"1\n2\n3\n4\n5\n",
		},
		{
			"output reopened by name",
			"echo 1 >&2; echo 2 >> /dev/stdout; echo 3",
			Result{Outcome: Exited},
			"1\n2\n3\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			c := newCommand(t, test.text)
			got := Run(t.Context(), c)
			if got.Duration <= 0 {
				t.Errorf("Duration = %v, want more than 0", got.Duration)
			}
			got.Duration = 0
			if got != test.want {
				t.Errorf("Run() = %+v, want %+v", got, test.want)
			}
			if passed := test.want == (Result{Outcome: Exited}); got.Passed() != passed {
				t.Errorf("Passed() = %t, want %t", got.Passed(), passed)
			}
			if log := readLog(t, &c); log != test.log {
				t.Errorf("log = %q, want %q", log, test.log)
			}
		})
	}
}

func TestOnlyAPlainSuccessPasses(t *testing.T) {
	t.Parallel()

	results := []Result{
		{},
		{Outcome: NotStarted},
		{Outcome: TimedOut},
		{Outcome: Cancelled},
		{Outcome: Signalled},
		{Outcome: Exited, ExitCode: 1},
		{Outcome: Exited, Err: errors.New("something is still running")},
	}
	for _, result := range results {
		if result.Passed() {
			t.Errorf("%+v passed", result)
		}
	}
}

func TestLogIsAppendedToAndPrivate(t *testing.T) {
	t.Parallel()

	c := newCommand(t, "echo line")
	Run(t.Context(), c)
	Run(t.Context(), c)
	if log := readLog(t, &c); log != strings.Repeat("line\n", 2) {
		t.Errorf("log = %q", log)
	}
	info, err := os.Stat(c.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %o, want 600", mode)
	}
}

func TestWorkingFolder(t *testing.T) {
	t.Parallel()

	c := newCommand(t, "echo here > file")
	Run(t.Context(), c)
	if _, err := os.Stat(filepath.Join(c.Dir, "file")); err != nil {
		t.Error(err)
	}
}

func TestCommandHasNoTerminal(t *testing.T) {
	t.Parallel()

	script, err := exec.LookPath("script")
	if err != nil {
		t.Fatalf("this test needs the script program, to give it a terminal: %v", err)
	}
	inner := standInCommand(t, "run-from-terminal", t.TempDir())
	args := []string{"-q", "/dev/null", "/bin/sh", "-c", inner}
	if runtime.GOOS == "linux" {
		args = []string{"-q", "-e", "-c", inner, "/dev/null"}
	}
	output, err := exec.CommandContext(t.Context(), script, args...).CombinedOutput() //nolint:gosec // the test chose the program
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if !strings.Contains(string(output), "passed=true output=refused") {
		t.Errorf("output = %q", output)
	}
}

// The program that runs the tests may have given them an empty input, so the
// command is started from a process whose input is not.
func TestInputOfWommIsNotInherited(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stand := exec.CommandContext(t.Context(), self, standIn, "run-with-input", t.TempDir()) //nolint:gosec // the test binary itself
	stand.Stdin = strings.NewReader("meant for womm\n")
	output, err := stand.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if string(output) != "passed=true output=end of input\n" {
		t.Errorf("output = %q", output)
	}
}

func TestEnvironmentIsExactlyWhatWasGiven(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "secret")

	// The shell sets these for the programs it starts.
	own := []string{"PWD=", "OLDPWD=", "SHLVL=", "_="}

	for _, given := range [][]string{nil, {"GIVEN=a b", "GORACE=atexit_sleep_ms=0"}} {
		c := newCommand(t, standInCommand(t, "print-env"))
		c.Env = given
		if result := Run(t.Context(), c); !result.Passed() {
			t.Fatalf("Run() = %+v", result)
		}
		got := slices.DeleteFunc(strings.Fields(strings.ReplaceAll(readLog(t, &c), "a b", "a+b")), func(variable string) bool {
			return slices.ContainsFunc(own, func(name string) bool { return strings.HasPrefix(variable, name) })
		})
		var want []string
		for _, variable := range given {
			want = append(want, strings.ReplaceAll(variable, "a b", "a+b"))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("environment = %q, want %q", got, want)
		}
	}
}

func TestNoOpenFileIsInherited(t *testing.T) {
	t.Parallel()

	c := newCommand(t, standInCommand(t, "print-files"))
	lock, err := os.Create(filepath.Join(c.Dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck // nothing is written to it

	if result := Run(t.Context(), c); !result.Passed() {
		t.Fatalf("Run() = %+v", result)
	}
	// Only what this process was itself started with can reach the command.
	if got := strings.TrimSpace(readLog(t, &c)); got != fmt.Sprint(handedToTests) {
		t.Errorf("open files = %s, want %v", got, handedToTests)
	}
}

func TestLeftoverIsStopped(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		text  string
		grace time.Duration
		code  int
	}{
		{"one that ends when asked", forever + " & echo $! 1<> %s", patient, 0},
		{"one that ignores the request", "trap '' TERM; " + forever + " & echo $! 1<> %s", 10 * time.Millisecond, 0},
		{"after a failure", forever + " & echo $! 1<> %s; exit 3", patient, 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			started := newPipe(t)
			c := newCommand(t, fmt.Sprintf(test.text, started.path))
			c.Grace = test.grace
			killed := false
			r := newRunner()
			r.group.kill = func(pid int, signal syscall.Signal) error {
				killed = killed || signal == syscall.SIGKILL

				return syscall.Kill(pid, signal)
			}
			result := r.run(t.Context(), &c)
			if result.Outcome != Exited || result.ExitCode != test.code || result.Err != nil {
				t.Errorf("Run() = %+v, want exit code %d", result, test.code)
			}
			if want := test.grace != patient; killed != want {
				t.Errorf("killed = %t, want %t", killed, want)
			}
			expectGone(t, started.next(t))
		})
	}
}

// expectGone needs no waiting: Run returns only once the group is empty.
func expectGone(t *testing.T, pid string) {
	t.Helper()
	number, err := strconv.Atoi(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(number, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("process %d is still there: %v", number, err)
	}
}

// jumpingClock is a wall clock that can be moved, as sleep or its owner moves it.
type jumpingClock struct{ ahead atomic.Int64 }

func (c *jumpingClock) now() int64 {
	return time.Now().UnixNano() + c.ahead.Load()
}

func (c *jumpingClock) jump(by time.Duration) { c.ahead.Add(int64(by)) }

func TestStopping(t *testing.T) {
	t.Parallel()

	const stubborn = "trap '' TERM; echo $$ 1<> %s; " + forever
	const stubbornChild = "sh -c 'trap \"\" TERM; echo $$ 1<> %s; " + forever + "' & wait"

	commands := []struct {
		name string
		text string
	}{
		{"main process ignores the request", stubborn},
		{"grandchild ignores the request", stubbornChild},
	}
	for _, command := range commands {
		for _, want := range []Outcome{TimedOut, Cancelled} {
			t.Run(command.name+", "+string(want), func(t *testing.T) {
				t.Parallel()
				started := newPipe(t)
				c := newCommand(t, fmt.Sprintf(command.text, started.path))
				c.Timeout = time.Hour
				c.Grace = 10 * time.Millisecond

				clock := &jumpingClock{}
				r := newRunner()
				r.wall = clock.now
				r.clockCheck = time.Millisecond
				cancel, results := background(t, r, &c)

				pid := started.next(t)
				if want == Cancelled {
					cancel()
				} else {
					clock.jump(time.Hour)
				}
				result := <-results
				if result.Outcome != want || result.ExitCode != -1 || result.Err != nil || result.Passed() {
					t.Errorf("result = %+v, want %s", result, want)
				}
				expectGone(t, pid)
			})
		}
	}
}

func TestExitCodeZeroWhileBeingStoppedIsNotAPass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		stopNow chan struct{}
	}{
		{"never to be stopped at once", nil},
		{"not told to stop at once", make(chan struct{})},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ready := newPipe(t)
			c := newCommand(t, "exec "+standInCommand(t, "finish-when-asked", ready.path))
			c.Grace = patient
			c.StopNow = test.stopNow
			cancel, results := background(t, newRunner(), &c)
			ready.next(t)
			cancel()

			if result := <-results; result.Outcome != Cancelled || result.Passed() {
				t.Errorf("result = %+v, want cancelled", result)
			}
			if log := readLog(t, &c); log != "tidied up\n" {
				t.Errorf("log = %q, want the command to have ended by itself", log)
			}
		})
	}
}

// The clock is read for the second time once the command has ended, which is the
// moment these tests need.
func TestExitCodeZeroSeenTooLateIsNotAPass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		cancels, stops, sleeps bool
		want                   Outcome
	}{
		{"timed out", false, false, true, TimedOut},
		{"cancelled", true, false, false, Cancelled},
		{"cancelled and timed out", true, false, true, Cancelled},
		{"stopped at once", false, true, false, Cancelled},
		{"stopped at once and timed out", false, true, true, Cancelled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			stopNow := make(chan struct{})
			c := newCommand(t, "true")
			c.Timeout = time.Hour
			c.StopNow = stopNow
			clock := &jumpingClock{}
			r := newRunner()
			r.clockCheck = time.Hour
			reads := 0
			r.wall = func() int64 {
				reads++
				if reads > 1 && test.cancels {
					cancel()
				}
				if reads == 2 && test.stops {
					close(stopNow)
				}
				if reads > 1 && test.sleeps {
					clock.jump(time.Hour)
				}

				return clock.now()
			}
			if result := r.run(ctx, &c); result.Outcome != test.want || result.Passed() {
				t.Errorf("result = %+v, want %s", result, test.want)
			}
		})
	}
}

func TestTimeoutOnTheRealClock(t *testing.T) {
	t.Parallel()

	c := newCommand(t, forever)
	c.Timeout = 20 * time.Millisecond
	result := Run(t.Context(), c)
	if result.Outcome != TimedOut || result.Duration < c.Timeout || result.Err != nil {
		t.Errorf("Run() = %+v, want timed out", result)
	}
}

func TestWallClockSetBackDoesNotExtendATimeout(t *testing.T) {
	t.Parallel()

	c := newCommand(t, forever)
	c.Timeout = 20 * time.Millisecond
	clock := &jumpingClock{}
	r := newRunner()
	r.wall = func() int64 {
		defer clock.jump(-time.Hour)

		return clock.now()
	}
	if result := r.run(t.Context(), &c); result.Outcome != TimedOut {
		t.Errorf("result = %+v, want timed out", result)
	}
}

func TestCancelledBeforeItStarts(t *testing.T) {
	t.Parallel()

	ended, end := context.WithCancel(t.Context())
	end()
	tests := []struct {
		name    string
		ctx     context.Context //nolint:containedctx // each case has one of its own
		stopNow <-chan struct{}
	}{
		{"by its context", ended, nil},
		{"at once", t.Context(), ended.Done()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			c := newCommand(t, "echo ran")
			c.StopNow = test.stopNow
			expectNotRun(t, Run(test.ctx, c), &c)
		})
	}
}

func expectNotRun(t *testing.T, result Result, c *Command) {
	t.Helper()
	if result != (Result{Outcome: Cancelled, ExitCode: -1}) {
		t.Errorf("result = %+v, want cancelled", result)
	}
	if _, err := os.Stat(c.LogPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command ran: %v", err)
	}
}

func TestCouldNotStart(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")
	tests := []struct {
		name   string
		change func(*runner, *Command)
		want   string
	}{
		{"no command", func(_ *runner, c *Command) { c.Text = " \n" }, "there is no command to run"},
		{"NUL byte", func(_ *runner, c *Command) { c.Text = "true\x00" }, "the command contains a NUL byte"},
		{"relative folder", func(_ *runner, c *Command) { c.Dir = "" }, `the working folder "" is not an absolute path`},
		{"relative log", func(_ *runner, c *Command) { c.LogPath = "log" }, `the log file "log" is not an absolute path`},
		{"missing folder", func(_ *runner, c *Command) { c.Dir = missing }, "the working folder " + missing + " does not exist"},
		{"folder is a file", func(_ *runner, c *Command) { c.Dir = "/bin/sh" }, "the working folder /bin/sh is not a folder"},
		{"log cannot be written", func(_ *runner, c *Command) { c.LogPath = filepath.Join(missing, "log") }, "could not open the log file"},
		{"log is a folder", func(_ *runner, c *Command) { c.LogPath = c.Dir }, "exists and is not a regular file"},
		{"missing shell", func(r *runner, _ *Command) { r.shell = missing }, "could not start the shell " + missing},
		{"command too long", func(_ *runner, c *Command) { c.Text = strings.Repeat("true\n", 1<<20) }, "too long for the system"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			c := newCommand(t, "true")
			r := newRunner()
			test.change(&r, &c)
			result := r.run(t.Context(), &c)
			if result.Outcome != NotStarted || result.ExitCode != -1 || result.Passed() {
				t.Errorf("result = %+v, want not started", result)
			}
			if result.Err == nil || errors.Is(result.Err, ErrStillRunning) || !strings.Contains(result.Err.Error(), test.want) {
				t.Errorf("error = %v, want it to contain %q", result.Err, test.want)
			}
		})
	}
}

// Opening a pipe that nobody reads would wait for ever, before any timeout runs.
func TestLogThatIsAPipeIsRefused(t *testing.T) {
	t.Parallel()

	c := newCommand(t, "true")
	if err := syscall.Mkfifo(c.LogPath, 0o600); err != nil {
		t.Fatal(err)
	}
	_, results := background(t, newRunner(), &c)

	var result Result
	select {
	case result = <-results:
	case <-time.After(10 * time.Second):
		t.Error("womm waits for a reader of the log")
		reader, err := os.OpenFile(c.LogPath, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close() //nolint:errcheck // it only lets womm go on
		result = <-results
	}
	if result.Outcome != NotStarted || result.Err == nil || !strings.Contains(result.Err.Error(), "is not a regular file") {
		t.Errorf("result = %+v, want not started", result)
	}
}

func TestDefaults(t *testing.T) {
	t.Parallel()

	if DefaultGrace != 5*time.Second {
		t.Errorf("DefaultGrace = %v, and the plan says 5 seconds", DefaultGrace)
	}
	r := newRunner()
	if r.shell != "/bin/sh" || r.clockCheck != time.Second || r.group.limit != 5*time.Second {
		t.Errorf("shell = %s, clockCheck = %v, limit = %v", r.shell, r.clockCheck, r.group.limit)
	}
	if off := time.Since(time.Unix(0, r.wall())).Abs(); off > time.Hour {
		t.Errorf("the wall clock is off by %v", off)
	}
}

// The group here takes a few looks to become empty, which is far less than the
// default grace period and more than none.
func TestNoGraceMeansTheDefault(t *testing.T) {
	t.Parallel()

	looks := 0
	r := newRunner()
	r.group.kill = func(_ int, signal syscall.Signal) error {
		if signal == syscall.SIGKILL {
			t.Error("the group was killed without a grace period")
		}
		looks++
		if looks > 5 {
			return syscall.ESRCH
		}

		return nil
	}
	c := newCommand(t, "true")
	if result := r.run(t.Context(), &c); !result.Passed() {
		t.Errorf("result = %+v, want a pass", result)
	}
}

func TestDurationLeavesOutTheStopping(t *testing.T) {
	t.Parallel()

	clock := &jumpingClock{}
	r := newRunner()
	r.wall = clock.now
	r.group.kill = func(int, syscall.Signal) error {
		clock.jump(time.Hour)

		return syscall.ESRCH
	}
	c := newCommand(t, "true")
	if result := r.run(t.Context(), &c); result.Duration <= 0 || result.Duration >= time.Hour {
		t.Errorf("Duration = %v, want it to end before the hour that stopping took", result.Duration)
	}
}

type fakeState struct{ status any }

func (s fakeState) Sys() any     { return s.status }
func (fakeState) String() string { return "strange" }

func TestUnknownEndingIsNotAPass(t *testing.T) {
	t.Parallel()

	const stopped = syscall.WaitStatus(0x137f)
	if !stopped.Stopped() {
		t.Fatal("the status does not say that the process was suspended")
	}
	tests := []struct {
		name string
		end  ending
		want string
	}{
		{"failed wait", ending{err: syscall.ECHILD}, syscall.ECHILD.Error()},
		{"neither exited nor signalled", ending{state: fakeState{stopped}}, "strange"},
		{"no status of this system", ending{state: fakeState{nil}}, "strange"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result := test.end.result()
			if result.Outcome != Unknown || result.ExitCode != -1 || result.Passed() {
				t.Errorf("result = %+v, want unknown", result)
			}
			if result.Err == nil || errors.Is(result.Err, ErrStillRunning) || !strings.Contains(result.Err.Error(), test.want) {
				t.Errorf("error = %v, want it to contain %q", result.Err, test.want)
			}
		})
	}
}

// A process that no signal can end cannot be made to order, so the signals are
// accepted here and not delivered.
func TestLeftoverThatSurvivesIsNotAPass(t *testing.T) {
	t.Parallel()

	started := newPipe(t)
	c := newCommand(t, forever+" & echo $$ 1<> "+started.path)
	c.Grace = time.Millisecond
	r := newRunner()
	r.group = grouper{
		kill:  func(int, syscall.Signal) error { return nil },
		limit: time.Millisecond,
	}
	result := r.run(t.Context(), &c)
	group := killInTheEnd(t, started.next(t))
	if result.Outcome != Exited || result.ExitCode != 0 || result.Passed() {
		t.Errorf("result = %+v, want an exit that does not pass", result)
	}
	if want := fmt.Sprintf("Process group %d was not empty", group); !errors.Is(result.Err, ErrStillRunning) || !strings.Contains(result.Err.Error(), want) {
		t.Errorf("error = %v, want it to contain %q", result.Err, want)
	}
}

// A process that has ended keeps its place in the group until its parent waits
// for it. What the system answers for such a group differs between Linux and
// macOS, and neither answer may count as an empty group.
func TestGroupOfZombiesIsNotSeenEmpty(t *testing.T) {
	t.Parallel()

	process, err := os.StartProcess("/bin/sh", []string{"sh", "-c", "exit 0"}, &os.ProcAttr{
		Sys: &syscall.SysProcAttr{Setpgid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	group := newRunner().group
	group.limit = 50 * time.Millisecond
	if err := group.stop(process.Pid, time.Millisecond, nil); !errors.Is(err, ErrStillRunning) || !strings.Contains(err.Error(), "--init") {
		t.Errorf("stop() = %v, want an error that explains --init", err)
	}
	if _, err := process.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := group.stop(process.Pid, time.Millisecond, nil); err != nil {
		t.Errorf("stop() = %v, want none for an empty group", err)
	}
}

// killInTheEnd kills a process group when the test is over, and expects it to
// have been there until then.
func killInTheEnd(t *testing.T, id string) int {
	t.Helper()
	group, err := strconv.Atoi(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := killGroup(syscall.Kill, group); err != nil {
			t.Errorf("could not kill process group %d: %v", group, err)
		}
	})

	return group
}

// killGroup has a check of its own, so that a fault in womm's cannot make a test
// signal anything but a group that the test made.
func killGroup(kill func(int, syscall.Signal) error, group int) error {
	if own := syscall.Getpgrp(); group <= 1 || group > math.MaxInt32 || group == own {
		return fmt.Errorf("%d cannot be the group of a program that the test started, and the test's own is %d", group, own)
	}

	return kill(-group, syscall.SIGKILL)
}

// A process of another user cannot be created without that user's rights, so the
// refusal is made up here.
func TestProcessThatMayNotBeStopped(t *testing.T) {
	t.Parallel()

	refuse := grouper{
		kill:  func(int, syscall.Signal) error { return syscall.EPERM },
		limit: time.Millisecond,
	}

	t.Run("left behind by a success", func(t *testing.T) {
		t.Parallel()
		c := newCommand(t, "true")
		c.Grace = time.Millisecond
		r := newRunner()
		r.group = refuse
		result := r.run(t.Context(), &c)
		if result.Outcome != Exited || result.Passed() || !errors.Is(result.Err, syscall.EPERM) || !errors.Is(result.Err, ErrStillRunning) {
			t.Errorf("result = %+v, want an exit that does not pass", result)
		}
	})

	t.Run("main process", func(t *testing.T) {
		t.Parallel()
		started := newPipe(t)
		c := newCommand(t, fmt.Sprintf("echo $$ 1<> %s; %s", started.path, forever))
		c.Grace = time.Millisecond
		r := newRunner()
		r.group = refuse
		cancel, results := background(t, r, &c)
		pid := killInTheEnd(t, started.next(t))
		cancel()
		result := <-results
		if result.Outcome != Cancelled || !errors.Is(result.Err, ErrStillRunning) {
			t.Fatalf("result = %+v, want cancelled with an error", result)
		}
		for _, want := range []string{
			fmt.Sprintf("Process group %d was not empty", pid),
			fmt.Sprintf("Process %d did not end when it was killed", pid),
		} {
			if !strings.Contains(result.Err.Error(), want) {
				t.Errorf("error = %v, want it to contain %q", result.Err, want)
			}
		}
	})
}

// The system says here that the group has gone, or keeps the signal from it, while its
// main process goes on.
func TestMainProcessThatDoesNotEnd(t *testing.T) {
	t.Parallel()

	for answer, group := range map[error]string{syscall.ESRCH: "", syscall.EPERM: "was not empty"} {
		t.Run(answer.Error(), func(t *testing.T) {
			t.Parallel()
			started := newPipe(t)
			c := newCommand(t, fmt.Sprintf("echo $$ 1<> %s; %s", started.path, forever))
			c.Grace = time.Millisecond
			r := newRunner()
			r.group = grouper{
				kill:  func(int, syscall.Signal) error { return answer },
				limit: time.Millisecond,
			}
			cancel, results := background(t, r, &c)
			pid := killInTheEnd(t, started.next(t))
			cancel()
			result := <-results
			if result.Outcome != Cancelled || !errors.Is(result.Err, ErrStillRunning) {
				t.Fatalf("result = %+v, want cancelled and ErrStillRunning", result)
			}
			said := result.Err.Error()
			if want := fmt.Sprintf("Process %d did not end when it was killed", pid); !strings.Contains(said, want) || !strings.Contains(said, group) {
				t.Errorf("error = %q, want %q and %q", said, want, group)
			}
			if count := strings.Count(said, ErrStillRunning.Error()); count != 1 {
				t.Errorf("error = %q, which says %d times that something may still be running, want once", said, count)
			}
		})
	}
}

func TestManyAtOnce(t *testing.T) {
	t.Parallel()

	var all sync.WaitGroup
	for i := range 60 {
		c := newCommand(t, fmt.Sprintf("echo out %[1]d; %[2]s & exit %[1]d", i, forever))
		all.Go(func() {
			result := Run(t.Context(), c)
			if result.Outcome != Exited || result.ExitCode != i || result.Err != nil {
				t.Errorf("command %d: %+v", i, result)
			}
			if log := readLog(t, &c); log != fmt.Sprintf("out %d\n", i) {
				t.Errorf("command %d: log = %q", i, log)
			}
		})
	}
	all.Wait()
}

func TestNothingIsLeftBehind(t *testing.T) {
	t.Parallel()

	c := newCommand(t, standInCommand(t, "run-many", t.TempDir()))
	if result := Run(t.Context(), c); !result.Passed() {
		t.Errorf("Run() = %+v: %s", result, readLog(t, &c))
	}
}
