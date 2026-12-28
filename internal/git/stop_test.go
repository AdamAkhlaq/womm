package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const (
	// endless is a grace period that no test can wait for, so what was killed was
	// killed because the StopNow channel said so.
	endless = time.Hour
	// brokenTest ends a test that would otherwise wait for ever.
	brokenTest = time.Minute
)

// watchedGroup passes signals on to the system and says how far the stopping of
// a process group is.
type watchedGroup struct {
	// waiting is closed when the grace period is under way.
	waiting       chan struct{}
	once          sync.Once
	asked, killed atomic.Bool
	// giveUp turns every signal into a kill, which ends a broken test.
	giveUp atomic.Bool
}

func (w *watchedGroup) kill(pid int, signal syscall.Signal) error {
	switch signal {
	case syscall.SIGTERM:
		w.asked.Store(true)
	case syscall.SIGKILL:
		w.killed.Store(true)
	default:
		w.once.Do(func() { close(w.waiting) })
	}

	if w.giveUp.Load() {
		signal = syscall.SIGKILL
	}

	return syscall.Kill(pid, signal)
}

// standIn is a script that takes the place of git, and what a test needs to
// follow it.
type standIn struct {
	*Git

	group *watchedGroup
	// marker is a file that the script writes if it is ever let go.
	marker string
	pids   *bufio.Reader
}

// newStandIn makes a git from a shell script. The script can use $forever, which
// waits for as long as the test runs and then writes the marker, and prints
// process ids to descriptor 3 for the test.
func newStandIn(t *testing.T, body string, options ...Option) *standIn {
	t.Helper()

	release, _ := fifo(t, "release")
	started, _, reader := scriptOutput(t, "started")
	marker := filepath.Join(t.TempDir(), "marker")

	program := script(t, "git", `case "$*" in *" version") echo "git version 2.99.0"; exit;; esac
exec 4<'`+release+`' 3>'`+started+`'
forever() { read -r line <&4; echo written >'`+marker+`'; }
`+body)

	environ := append(gittest.Environ(t), "PATH="+filepath.Dir(program)+":"+os.Getenv("PATH"))

	git, err := Find(t.Context(), environ, options...)
	if err != nil {
		t.Fatal(err)
	}

	group := &watchedGroup{waiting: make(chan struct{})}
	git.stopDelay = endless
	git.group.kill = group.kill

	return &standIn{Git: git, group: group, marker: marker, pids: bufio.NewReader(reader)}
}

type answer struct {
	output []byte
	err    error
}

// background runs the script while the test goes on, and returns the ids of the
// processes it said it has. However the test ends, the script is stopped.
func (s *standIn) background(ctx context.Context, t *testing.T, network bool) (answers <-chan answer, pids []int) {
	t.Helper()

	ctx, cancel := context.WithCancel(ctx)
	dir := t.TempDir()
	results := make(chan answer, 1)
	done := make(chan struct{})

	go func() {
		defer close(done)

		// No script reads this input, which is more than a pipe holds.
		output, err := s.Run(ctx, &Command{Dir: dir, Args: []string{"work"}, Stdin: make([]byte, 1<<20), Network: network})
		results <- answer{output, err}
	}()

	t.Cleanup(func() {
		s.group.giveUp.Store(true)
		cancel()
		<-done
	})

	return results, s.started(t)
}

func (s *standIn) started(t *testing.T) []int {
	t.Helper()

	line, err := s.pids.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}

	fields := strings.Fields(line)
	pids := make([]int, len(fields))

	for i, field := range fields {
		if pids[i], err = strconv.Atoi(field); err != nil {
			t.Fatal(err)
		}
	}

	return pids
}

func (s *standIn) waitForGrace(t *testing.T) {
	t.Helper()

	select {
	case <-s.group.waiting:
	case <-time.After(brokenTest):
		t.Fatal("git was not asked to end")
	}
}

func wait(t *testing.T, answers <-chan answer) answer {
	t.Helper()

	select {
	case got := <-answers:
		return got
	case <-time.After(brokenTest):
		t.Fatal("git was not stopped at once")

		return answer{}
	}
}

// assertGone needs no waiting: Run returns only once the group is empty. What is
// gone can never write the marker.
func (s *standIn) assertGone(t *testing.T, pids []int) {
	t.Helper()

	for _, pid := range pids {
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("process %d is still there: %v", pid, err)
		}
	}

	assertMissing(t, s.marker, "the script was let go")
}

const (
	ignoring = "trap '' TERM\n"
	child    = "forever >/dev/null 2>&1 &\necho $$ $! >&3\n"
	// stubborn starts a child that ignores the request to end, in a git that does
	// not.
	stubborn = ignoring + "forever >/dev/null 2>&1 &\ntrap - TERM\necho $$ $! >&3\n"
)

func TestStopNow(t *testing.T) {
	t.Parallel()

	reason := errors.New("the test cancelled it")

	for name, test := range map[string]struct {
		script string
		cancel bool
		// grace says that the channel is closed once the grace period is under way.
		grace   bool
		network bool
		stopped bool
		code    int
	}{
		"while it runs":                    {ignoring + child + "forever", false, false, false, true, 0},
		"while it contacts a remote":       {ignoring + child + "forever", false, false, true, true, 0},
		"after a cancellation":             {ignoring + child + "forever", true, true, false, true, 0},
		"after git ended when cancelled":   {stubborn + "forever", true, true, false, true, 0},
		"while a leftover of a success is": {ignoring + child + "echo done", false, true, false, false, 0},
		"while a leftover of a failure is": {ignoring + child + "echo done; exit 3", false, true, false, false, 3},
	} {
		for _, sent := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, value sent: %t", name, sent), func(t *testing.T) {
				t.Parallel()

				stopNow := make(chan struct{}, 1)
				git := newStandIn(t, test.script, StopNow(stopNow))

				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)

				answers, pids := git.background(ctx, t, test.network)

				if test.cancel {
					cancel(reason)
				}

				if test.grace {
					git.waitForGrace(t)
				}

				if sent {
					stopNow <- struct{}{}
				} else {
					close(stopNow)
				}

				got := wait(t, answers)
				git.assertGone(t, pids)

				if !git.group.asked.Load() || !git.group.killed.Load() {
					t.Error("the group was not both asked to end and killed")
				}

				if errors.Is(got.err, ErrStopped) != test.stopped || errors.Is(got.err, reason) != test.cancel || errors.Is(got.err, ErrStillRunning) {
					t.Errorf("error = %v", got.err)
				}

				if !test.stopped {
					assertDone(t, got, test.code)
				}
			})
		}
	}
}

// assertDone checks what Run returned for a script that printed "done" and ended
// by itself.
func assertDone(t *testing.T, got answer, code int) {
	t.Helper()

	succeeded := got.err == nil
	if string(got.output) != "done\n" || succeeded != (code == 0) || !succeeded && !exitedWith(got.err, code) {
		t.Errorf("got %q and %v, want the output and exit code %d", got.output, got.err, code)
	}
}

func TestStopBeforeGitStarts(t *testing.T) {
	t.Parallel()

	stopNow := make(chan struct{}, 1)
	git := newStandIn(t, "echo ran", StopNow(stopNow))
	command := &Command{Dir: t.TempDir(), Args: []string{"work"}}

	reason := errors.New("the test cancelled it")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(reason)

	if output, err := git.Run(ctx, command); !errors.Is(err, ErrStopped) || !errors.Is(err, reason) || len(output) != 0 {
		t.Errorf("with an ended context: %q, %v", output, err)
	}

	stopNow <- struct{}{}

	if output, err := git.Run(t.Context(), command); !errors.Is(err, ErrStopped) || len(output) != 0 {
		t.Errorf("with a value in the channel: %q, %v", output, err)
	}

	// The value is gone, and it never closed the channel.
	if output, err := git.Run(t.Context(), command); err != nil || string(output) != "ran\n" {
		t.Errorf("after the value was taken: %q, %v, want success", output, err)
	}

	close(stopNow)

	for range 2 {
		if output, err := git.Run(t.Context(), command); !errors.Is(err, ErrStopped) || len(output) != 0 {
			t.Errorf("with a closed channel: %q, %v", output, err)
		}
	}
}

func TestStopNowHoldsForEverythingFromOneGit(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	stopNow := make(chan struct{})

	git, err := Find(t.Context(), repo.Environ(), StopNow(stopNow))
	if err != nil {
		t.Fatal(err)
	}

	repository, err := git.Discover(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	bare := git.Bare(repository.GitDir)

	close(stopNow)

	for name, one := range map[string]*Repository{"discovered": repository, "bare": bare} {
		if _, err := one.Run(t.Context(), &Command{Args: []string{"rev-parse", "HEAD"}}); !errors.Is(err, ErrStopped) {
			t.Errorf("%s: error = %v, want ErrStopped", name, err)
		}
	}

	if _, err := Find(t.Context(), repo.Environ(), StopNow(stopNow)); !errors.Is(err, ErrStopped) {
		t.Errorf("Find: error = %v, want ErrStopped", err)
	}

	// Nothing is there, which would be fine had git been able to say so.
	if err := repository.checkOwnFolder(t.Context(), filepath.Join(repo.Dir(), "missing")); !errors.Is(err, ErrStopped) {
		t.Errorf("checkOwnFolder: error = %v, want ErrStopped", err)
	}
}

func TestStopNowIsShared(t *testing.T) {
	t.Parallel()

	stopNow, stop := context.WithCancel(t.Context())
	defer stop()

	git := newStandIn(t, ignoring+child+"forever", StopNow(stopNow.Done()))
	answers := make([]<-chan answer, 20)
	pids := make([]int, 0, 2*len(answers))

	for i := range answers {
		var own []int

		answers[i], own = git.background(t.Context(), t, i%2 == 0)
		pids = append(pids, own...)
	}

	stop()

	for _, one := range answers {
		if got := wait(t, one); !errors.Is(got.err, ErrStopped) {
			t.Errorf("error = %v, want ErrStopped", got.err)
		}
	}

	git.assertGone(t, pids)
}

// lateContext calls a function just before womm begins to wait for git.
type lateContext struct {
	context.Context //nolint:containedctx // This is a context.

	before func()
}

func (c lateContext) Done() <-chan struct{} {
	c.before()

	return c.Context.Done()
}

// Git has ended with success and has been asked to stop before womm looks.
func TestSuccessDoesNotHideRequestToStop(t *testing.T) {
	t.Parallel()

	for _, withContext := range []bool{false, true} {
		t.Run(fmt.Sprintf("context: %t", withContext), func(t *testing.T) {
			t.Parallel()

			// Which of the two womm sees first is up to chance, so it is tried often.
			for range 30 {
				stopNow, stop := context.WithCancel(t.Context())
				git := newStandIn(t, "echo $$ >&3", StopNow(stopNow.Done()))

				ctx, cancel := context.WithCancel(t.Context())
				late := lateContext{ctx, func() {
					pid := git.started(t)[0]
					for syscall.Kill(pid, 0) == nil {
						<-time.After(time.Millisecond)
					}

					if withContext {
						cancel()
					} else {
						stop()
					}
				}}

				if _, err := git.Run(late, &Command{Dir: t.TempDir(), Args: []string{"work"}}); !errors.Is(err, ErrStopped) {
					t.Errorf("error = %v, want ErrStopped", err)
				}

				stop()
				cancel()
			}
		})
	}
}

// Git may clean up and exit with success when it is asked to end.
func TestSuccessWhileBeingStoppedIsNotSuccess(t *testing.T) {
	t.Parallel()

	// The trap comes after the child is started. A signal that reached the child
	// before the shell had taken the trap out of it would be lost.
	git := newStandIn(t, "forever >/dev/null 2>&1 &\ntrap 'echo cleaned; exit 0' TERM\necho $$ $! >&3\nwait")
	ctx, cancel := context.WithCancel(t.Context())
	answers, pids := git.background(ctx, t, false)

	cancel()

	got := wait(t, answers)
	if !errors.Is(got.err, ErrStopped) || !errors.Is(got.err, context.Canceled) || string(got.output) != "cleaned\n" {
		t.Errorf("got %q and %v, want what git printed and ErrStopped", got.output, got.err)
	}

	if git.group.killed.Load() {
		t.Error("git was killed within its grace period")
	}

	git.assertGone(t, pids)
}

func TestLeftoverIsStopped(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		script string
		grace  time.Duration
		killed bool
	}{
		"ends when asked":     {child + "echo done", endless, false},
		"ignores the request": {ignoring + child + "echo done", 10 * time.Millisecond, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			git := newStandIn(t, test.script)
			git.stopDelay = test.grace

			answers, pids := git.background(t.Context(), t, false)

			if got := wait(t, answers); got.err != nil || string(got.output) != "done\n" {
				t.Errorf("got %q and %v, want success", got.output, got.err)
			}

			if killed := git.group.killed.Load(); killed != test.killed {
				t.Errorf("killed = %t, want %t", killed, test.killed)
			}

			git.assertGone(t, pids)
		})
	}
}

// The output is what was printed until git ended.
func TestLeftoverAddsNothingToOutput(t *testing.T) {
	t.Parallel()

	git := newStandIn(t, `mkfifo ready
(forever & trap 'echo late; exit 0' TERM; echo ready >ready; wait) &
read -r line <ready
echo $$ $! >&3
echo done
`)
	answers, pids := git.background(t.Context(), t, false)

	assertDone(t, wait(t, answers), 0)
	git.assertGone(t, pids)
}

// A filter can leave a process that would go on writing into a checkout.
func TestLeftoverOfFilterIsStopped(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write(".gitattributes", "*.txt filter=leave\n")
	repo.Write("a.txt", "one\n")
	repo.Commit("first")

	release, _ := fifo(t, "release")
	started, _, reader := scriptOutput(t, "started")
	late := filepath.Join(repo.Dir(), "late.txt")

	repo.Git("config", "filter.leave.smudge", script(t, "smudge",
		"exec 4<'"+release+"' 3>'"+started+"'\n(read -r line <&4; echo late >'"+late+"') >/dev/null 2>&1 &\necho $! >&3\ncat\n"))

	if err := os.Remove(filepath.Join(repo.Dir(), "a.txt")); err != nil {
		t.Fatal(err)
	}

	if _, err := discover(t, repo).Run(t.Context(), &Command{Args: []string{"checkout", "--", "a.txt"}}); err != nil {
		t.Fatal(err)
	}

	stopped := &standIn{marker: late, pids: bufio.NewReader(reader)}
	stopped.assertGone(t, stopped.started(t))
}

// No signal reaches the group here, as with a process that cannot be ended.
func TestRunReportsWhatItCouldNotStop(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		script   string
		cancel   bool
		output   string
		contains string
	}{
		"after a success":  {"echo $$ >&3; echo done", false, "done\n", "was not empty"},
		"after a failure":  {"echo $$ >&3; echo done; echo the reason >&2; exit 3", false, "done\n", "the reason"},
		"git itself":       {"echo $$ >&3; echo done; forever", true, "", "was not empty"},
		"what git started": {child + "trap 'exit 0' TERM; echo done; forever", true, "", "was not empty"},
	} {
		for _, refusal := range []error{nil, syscall.EPERM} {
			t.Run(fmt.Sprintf("%s, answer: %v", name, refusal), func(t *testing.T) {
				t.Parallel()

				git := newStandIn(t, test.script)
				git.stopDelay = time.Millisecond
				git.Git.group = grouper{kill: func(int, syscall.Signal) error { return refusal }, limit: time.Millisecond}

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				answers, pids := git.background(ctx, t, false)

				if test.cancel {
					killInTheEnd(t, pids[0])
					cancel()
				}

				got := wait(t, answers)
				if !errors.Is(got.err, ErrStillRunning) || errors.Is(got.err, ErrStopped) != test.cancel || refusal != nil && !errors.Is(got.err, refusal) {
					t.Errorf("error = %v", got.err)
				}

				if _, ok := errors.AsType[*CommandError](got.err); ok {
					t.Errorf("error = %v, which gives an exit code as an answer", got.err)
				}

				if test.output != "" && string(got.output) != test.output {
					t.Errorf("output = %q, want %q", got.output, test.output)
				}

				if !strings.Contains(got.err.Error(), test.contains) {
					t.Errorf("error = %v, want it to contain %q", got.err, test.contains)
				}
			})
		}
	}
}

// killInTheEnd kills a process group when the test is over, and expects it to
// have been there until then.
func killInTheEnd(t *testing.T, group int) {
	t.Helper()
	t.Cleanup(func() {
		if err := syscall.Kill(-group, syscall.SIGKILL); err != nil {
			t.Errorf("the group was not there until now: %v", err)
		}
	})
}

func TestStoppingGroup(t *testing.T) {
	t.Parallel()

	const (
		ask  = syscall.SIGTERM
		look = syscall.Signal(0)
		kill = syscall.SIGKILL
	)

	for name, test := range map[string]struct {
		// answers are what the system says to one signal after the other. The last
		// one is repeated.
		answers []error
		grace   time.Duration
		// signals are the first ones that are sent.
		signals []syscall.Signal
		all     bool
		want    error
	}{
		"empty":                       {[]error{syscall.ESRCH}, endless, []syscall.Signal{ask}, true, nil},
		"empty after a while":         {[]error{nil, nil, syscall.EPERM, syscall.ESRCH}, endless, []syscall.Signal{ask, look, look, look}, true, nil},
		"empty after a few kills":     {[]error{nil, nil, nil, syscall.EPERM, syscall.ESRCH}, 0, []syscall.Signal{ask, look}, false, nil},
		"never empty":                 {[]error{nil}, 0, []syscall.Signal{ask, look}, false, ErrStillRunning},
		"never allowed to look at it": {[]error{syscall.EPERM}, 0, []syscall.Signal{ask, look}, false, syscall.EPERM},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var sent []syscall.Signal

			limit := brokenTest
			if test.want != nil {
				limit = 5 * groupPoll
			}

			group := grouper{limit: limit, kill: func(id int, signal syscall.Signal) error {
				if id != -7 {
					t.Errorf("signal sent to %d, want the group", id)
				}

				sent = append(sent, signal)

				return test.answers[min(len(sent), len(test.answers))-1]
			}}

			err := group.stop(7, test.grace, nil)
			if !errors.Is(err, test.want) || test.want != nil && !errors.Is(err, ErrStillRunning) {
				t.Errorf("error = %v, want %v", err, test.want)
			}

			if test.all && !slices.Equal(sent, test.signals) || !test.all && (!slices.Equal(sent[:len(test.signals)], test.signals) || sent[len(sent)-1] != kill) {
				t.Errorf("signals = %v", sent)
			}
		})
	}
}

// A process that has ended keeps its place in the group until its parent waits
// for it. Linux and macOS answer differently for such a group, and neither
// answer may count as an empty one.
func TestGroupOfZombiesIsNotSeenEmpty(t *testing.T) {
	t.Parallel()

	process, err := os.StartProcess("/bin/sh", []string{"sh", "-c", "exit 0"}, &os.ProcAttr{Sys: &syscall.SysProcAttr{Setsid: true}})
	if err != nil {
		t.Fatal(err)
	}

	group := grouper{kill: syscall.Kill, limit: 50 * time.Millisecond}

	if err := group.stop(process.Pid, time.Millisecond, nil); !errors.Is(err, ErrStillRunning) || !strings.Contains(err.Error(), "--init") {
		t.Errorf("error = %v, want ErrStillRunning with an explanation of --init", err)
	}

	if _, err := process.Wait(); err != nil {
		t.Fatal(err)
	}

	if err := group.stop(process.Pid, time.Millisecond, nil); err != nil {
		t.Errorf("error = %v, want none for an empty group", err)
	}
}
