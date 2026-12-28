package command

import (
	"context"
	"errors"
	"fmt"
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
	if !strings.Contains(string(output), "passed=true terminal=refused") {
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

	// Only what this process was itself started with can reach the command.
	want := inheritedFiles()
	c := newCommand(t, standInCommand(t, "print-files"))
	lock, err := os.Create(filepath.Join(c.Dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck // nothing is written to it

	if result := Run(t.Context(), c); !result.Passed() {
		t.Fatalf("Run() = %+v", result)
	}
	if got := strings.TrimSpace(readLog(t, &c)); got != fmt.Sprint(want) {
		t.Errorf("open files = %s, want %v", got, want)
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
		{"one that ends when asked", "sleep 1000 & echo $! > %s", time.Hour, 0},
		{"one that ignores the request", "trap '' TERM; sleep 1000 & echo $! > %s", 10 * time.Millisecond, 0},
		{"after a failure", "sleep 1000 & echo $! > %s; exit 3", time.Hour, 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			started := newPipe(t)
			c := newCommand(t, fmt.Sprintf(test.text, started.path))
			c.Grace = test.grace
			result := Run(t.Context(), c)
			if result.Outcome != Exited || result.ExitCode != test.code || result.Err != nil {
				t.Errorf("Run() = %+v, want exit code %d", result, test.code)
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

func (c *jumpingClock) now() time.Time {
	return time.Now().Add(time.Duration(c.ahead.Load()))
}

func (c *jumpingClock) jump(by time.Duration) { c.ahead.Add(int64(by)) }

func TestStopping(t *testing.T) {
	t.Parallel()

	const stubborn = "trap '' TERM; echo $$ > %[1]s; sleep 1000"
	const stubbornChild = "sh -c 'trap \"\" TERM; echo $$ > %[1]s; exec sleep 1000' & wait"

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

	ready := newPipe(t)
	c := newCommand(t, "exec "+standInCommand(t, "finish-when-asked", ready.path))
	c.Grace = time.Hour
	cancel, results := background(t, newRunner(), &c)
	ready.next(t)
	cancel()

	if result := <-results; result.Outcome != Cancelled || result.Passed() {
		t.Errorf("result = %+v, want cancelled", result)
	}
	if log := readLog(t, &c); log != "tidied up\n" {
		t.Errorf("log = %q, want the command to have ended by itself", log)
	}
}

// The clock is read for the second time once the command has ended, which is the
// moment these tests need.
func TestExitCodeZeroSeenTooLateIsNotAPass(t *testing.T) {
	t.Parallel()

	for _, want := range []Outcome{TimedOut, Cancelled} {
		t.Run(string(want), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			c := newCommand(t, "true")
			clock := &jumpingClock{}
			r := newRunner()
			r.clockCheck = time.Hour
			reads := 0
			r.wall = func() time.Time {
				reads++
				if reads > 1 && want == Cancelled {
					cancel()
				}
				if reads > 1 && want == TimedOut {
					clock.jump(time.Hour)
				}

				return clock.now()
			}
			if want == TimedOut {
				c.Timeout = time.Hour
			}
			if result := r.run(ctx, &c); result.Outcome != want || result.Passed() {
				t.Errorf("result = %+v, want %s", result, want)
			}
		})
	}
}

func TestTimeoutOnTheRealClock(t *testing.T) {
	t.Parallel()

	c := newCommand(t, "sleep 1000")
	c.Timeout = 20 * time.Millisecond
	result := Run(t.Context(), c)
	if result.Outcome != TimedOut || result.Duration < c.Timeout || result.Err != nil {
		t.Errorf("Run() = %+v, want timed out", result)
	}
}

func TestWallClockSetBackDoesNotExtendATimeout(t *testing.T) {
	t.Parallel()

	c := newCommand(t, "sleep 1000")
	c.Timeout = 20 * time.Millisecond
	clock := &jumpingClock{}
	r := newRunner()
	r.wall = func() time.Time {
		defer clock.jump(-time.Hour)

		return clock.now()
	}
	if result := r.run(t.Context(), &c); result.Outcome != TimedOut {
		t.Errorf("result = %+v, want timed out", result)
	}
}

func TestCancelledBeforeItStarts(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := newCommand(t, "echo ran")
	if result := Run(ctx, c); result.Outcome != Cancelled || result.Passed() {
		t.Errorf("Run() = %+v, want cancelled", result)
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
		{"relative folder", func(_ *runner, c *Command) { c.Dir = "" }, `the working folder "" is not an absolute path`},
		{"relative log", func(_ *runner, c *Command) { c.LogPath = "log" }, `the log file "log" is not an absolute path`},
		{"missing folder", func(_ *runner, c *Command) { c.Dir = missing }, "the working folder " + missing + " does not exist"},
		{"folder is a file", func(_ *runner, c *Command) { c.Dir = "/bin/sh" }, "the working folder /bin/sh is not a folder"},
		{"log cannot be written", func(_ *runner, c *Command) { c.LogPath = c.Dir }, "could not open the log file"},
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
			if result.Err == nil || !strings.Contains(result.Err.Error(), test.want) {
				t.Errorf("error = %v, want it to contain %q", result.Err, test.want)
			}
		})
	}
}

// A process of another user cannot be created without that user's rights, so this
// is the one test that replaces the system call.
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
		if result.Outcome != Exited || result.Passed() || !errors.Is(result.Err, syscall.EPERM) {
			t.Errorf("result = %+v, want an exit that does not pass", result)
		}
	})

	t.Run("main process", func(t *testing.T) {
		t.Parallel()
		started := newPipe(t)
		c := newCommand(t, fmt.Sprintf("echo $$ > %s; exec sleep 1000", started.path))
		c.Grace = time.Millisecond
		r := newRunner()
		r.group = refuse
		cancel, results := background(t, r, &c)
		pid, err := strconv.Atoi(started.next(t))
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		result := <-results
		if result.Outcome != Cancelled || result.Err == nil || !strings.Contains(result.Err.Error(), "by hand") {
			t.Errorf("result = %+v, want an error that says to stop it by hand", result)
		}
		if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
			t.Error(err)
		}
	})
}

func TestManyAtOnce(t *testing.T) {
	t.Parallel()

	var all sync.WaitGroup
	for i := range 60 {
		c := newCommand(t, fmt.Sprintf("echo out %[1]d; sleep 1000 & exit %[1]d", i))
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

func TestNothingIsLeftInWomm(t *testing.T) {
	t.Parallel()

	c := newCommand(t, standInCommand(t, "run-many", t.TempDir()))
	if result := Run(t.Context(), c); !result.Passed() {
		t.Errorf("Run() = %+v: %s", result, readLog(t, &c))
	}
}
