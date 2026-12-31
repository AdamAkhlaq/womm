package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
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

// endless is a grace period that no test can wait for, so what was killed was
// killed because the StopNow channel said so.
const endless = time.Hour

// watchedGroup passes signals on to the system and says how far the stopping of
// a process group is.
type watchedGroup struct {
	// waiting is closed when the grace period is under way.
	waiting       chan struct{}
	once          sync.Once
	asked, killed atomic.Bool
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

	return syscall.Kill(pid, signal)
}

// manySignals is far more than a group gets within the few milliseconds that
// these tests allow for stopping one that never goes.
const manySignals = 1000

// neverGone stands in for kill, accepts every signal and delivers none. After
// very many it says that the group is gone, which a test then finds wrong.
func neverGone() func(int, syscall.Signal) error {
	return neverGoneAnswering(func(int, syscall.Signal) error { return nil })
}

func neverGoneAnswering(answer func(int, syscall.Signal) error) func(int, syscall.Signal) error {
	signals := 0

	return func(pid int, signal syscall.Signal) error {
		signals++
		if signals > manySignals {
			return syscall.ESRCH
		}

		return answer(pid, signal)
	}
}

// standIn is a script that takes the place of git, and what a test needs to
// follow it.
type standIn struct {
	*Git

	group *watchedGroup
	// marker is a file that the script writes if it is ever let go.
	marker string
	// letGo ends the waiting of every process of the script.
	letGo func()
	pids  *bufio.Reader
	// untilGone waits until no process of the script is left. All of them hold the
	// pipe for the ids open for as long as they live.
	untilGone func()
}

// newStandIn makes a git from a shell script. The script can use forever, which
// waits for as long as the test runs and then writes the marker, and prints
// process ids to descriptor 3 for the test.
func newStandIn(t *testing.T, body string, options ...Option) *standIn {
	t.Helper()

	release, releaseWriter := fifo(t, "release")
	started, startedWriter, reader := scriptOutput(t, "started")
	marker := filepath.Join(t.TempDir(), "marker")

	program := script(t, "git", `case "$*" in *" version") echo "git version 2.99.0"; exit;; esac
exec 4<'`+release+`' 3>'`+started+`'
marker='`+marker+`'
forever() { read -r line <&4; echo written >"$marker"; }
`+body)

	environ := append(gittest.Environ(t), "PATH="+filepath.Dir(program)+":"+os.Getenv("PATH"))

	git, err := Find(t.Context(), environ, options...)
	if err != nil {
		t.Fatal(err)
	}

	group := &watchedGroup{waiting: make(chan struct{})}
	git.stopDelay = endless
	git.group.kill = group.kill

	pids := bufio.NewReader(reader)

	return &standIn{
		Git: git, group: group, marker: marker, letGo: func() { _ = releaseWriter.Close() },
		pids: pids,
		untilGone: func() {
			_ = startedWriter.Close()
			_, _ = io.Copy(io.Discard, pids)
		},
	}
}

// answer is what Run returns, once done is closed.
type answer struct {
	done   chan struct{}
	output []byte
	err    error
}

// background runs the script while the test goes on, and returns the ids of the
// processes it said it has. However the test ends, the script is let go. It then
// writes the marker, so it has to be gone before the test's folders are removed.
func (s *standIn) background(ctx context.Context, t *testing.T, network bool) (got *answer, pids []int) {
	t.Helper()

	ctx, cancel := context.WithCancel(ctx)
	dir := t.TempDir()
	got = &answer{done: make(chan struct{})}

	go func() {
		defer close(got.done)

		// No script reads this input, which is more than a pipe holds.
		got.output, got.err = s.Run(ctx, &Command{Dir: dir, Args: []string{"work"}, Stdin: make([]byte, 1<<20), Network: network})
	}()

	t.Cleanup(func() {
		s.letGo()
		cancel()
		<-got.done
		s.untilGone()
	})

	return got, s.started(t)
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

// waitForGrace returns once the grace period is under way.
func (s *standIn) waitForGrace(t *testing.T, got *answer) {
	t.Helper()

	either := make(chan struct{})

	go func() {
		defer close(either)

		select {
		case <-s.group.waiting:
		case <-got.done:
		}
	}()

	waitOrLetGo(either, s.letGo)

	select {
	case <-s.group.waiting:
	default:
		t.Fatalf("there was no grace period, and Run returned %v", got.err)
	}
}

// wait returns once Run has. The script writes the marker if it had to be let go.
func (s *standIn) wait(got *answer) {
	waitOrLetGo(got.done, s.letGo)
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

				got, pids := git.background(ctx, t, test.network)

				if test.cancel {
					cancel(reason)
				}

				if test.grace {
					git.waitForGrace(t, got)
				}

				if sent {
					stopNow <- struct{}{}
				} else {
					close(stopNow)
				}

				git.wait(got)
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
func assertDone(t *testing.T, got *answer, code int) {
	t.Helper()

	succeeded := got.err == nil
	if string(got.output) != "done\n" || succeeded != (code == 0) || !succeeded && !exitedWith(got.err, code) {
		t.Errorf("got %q and %v, want the output and exit code %d", got.output, got.err, code)
	}
}

func TestStopBeforeGitStarts(t *testing.T) {
	t.Parallel()

	stopNow := make(chan struct{}, 1)
	git := newStandIn(t, "echo written >\"$marker\"; echo ran", StopNow(stopNow))
	command := &Command{Dir: t.TempDir(), Args: []string{"work"}}

	// No signal is delivered, so a script that starts in spite of everything gets
	// to its end and leaves its marker.
	git.Git.group.kill = func(pid int, _ syscall.Signal) error { return syscall.Kill(pid, 0) }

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

	assertMissing(t, git.marker, "git was started")

	// The value is gone, and it never closed the channel.
	if output, err := git.Run(t.Context(), command); err != nil || string(output) != "ran\n" {
		t.Errorf("after the value was taken: %q, %v, want success", output, err)
	}

	if err := os.Remove(git.marker); err != nil {
		t.Errorf("git left no marker where it should have run: %v", err)
	}

	close(stopNow)

	for range 2 {
		if output, err := git.Run(t.Context(), command); !errors.Is(err, ErrStopped) || len(output) != 0 {
			t.Errorf("with a closed channel: %q, %v", output, err)
		}
	}

	assertMissing(t, git.marker, "git was started")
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
}

func TestStopNowIsShared(t *testing.T) {
	t.Parallel()

	stopNow, stop := context.WithCancel(t.Context())
	defer stop()

	git := newStandIn(t, ignoring+child+"forever", StopNow(stopNow.Done()))
	answers := make([]*answer, 20)
	pids := make([]int, 0, 2*len(answers))

	for i := range answers {
		var own []int

		answers[i], own = git.background(t.Context(), t, i%2 == 0)
		pids = append(pids, own...)
	}

	stop()

	for _, one := range answers {
		git.wait(one)

		if !errors.Is(one.err, ErrStopped) {
			t.Errorf("error = %v, want ErrStopped", one.err)
		}
	}

	git.assertGone(t, pids)
}

// lateContext ends, or closes a channel, just as womm asks for the second time.
// It asks for the first time before git starts, and then once it has seen git
// end. Until then nothing but the end of git can be seen.
type lateContext struct {
	context.Context //nolint:containedctx // This is a context.

	asked int
	late  func() error
}

func (c *lateContext) Err() error {
	c.asked++
	if c.asked < 2 {
		return nil
	}

	return c.late()
}

// Git has ended with success and has been asked to stop before womm looks.
func TestSuccessDoesNotHideRequestToStop(t *testing.T) {
	t.Parallel()

	stopNow := make(chan struct{})
	git := newStandIn(t, "echo done", StopNow(stopNow))
	command := &Command{Dir: t.TempDir(), Args: []string{"work"}}

	ending := &lateContext{Context: t.Context(), late: func() error { return context.Canceled }}
	if output, err := git.Run(ending, command); !errors.Is(err, ErrStopped) || !errors.Is(err, context.Canceled) || string(output) != "done\n" {
		t.Errorf("context: got %q and %v, want the output and ErrStopped", output, err)
	}

	closeOnce := sync.OnceFunc(func() { close(stopNow) })
	closing := &lateContext{Context: t.Context(), late: func() error {
		closeOnce()

		return nil
	}}
	if output, err := git.Run(closing, command); !errors.Is(err, ErrStopped) || string(output) != "done\n" {
		t.Errorf("channel: got %q and %v, want the output and ErrStopped", output, err)
	} else if want := "git work: " + ErrStopped.Error(); err.Error() != want {
		t.Errorf("channel: the message is %q, want %q, as the context has no cause to give", err, want)
	}
}

// Both happen just after womm has asked for the context.
func TestCauseIsThereWhenChannelIsSeenFirst(t *testing.T) {
	t.Parallel()

	stopNow := make(chan struct{})
	git := newStandIn(t, "echo done", StopNow(stopNow))

	var cause error

	both := &lateContext{Context: t.Context(), late: func() error {
		before := cause
		if cause == nil {
			cause = context.Canceled

			close(stopNow)
		}

		return before
	}}

	_, err := git.Run(both, &Command{Dir: t.TempDir(), Args: []string{"work"}})
	if !errors.Is(err, ErrStopped) || !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want ErrStopped with the context's cause", err)
	}
}

// Git may clean up and exit with success when it is asked to end.
func TestSuccessWhileBeingStoppedIsNotSuccess(t *testing.T) {
	t.Parallel()

	// Only the child ends when it is asked, and that lets git go on. A trap that
	// prints would depend on who gets the signal first: when the child is gone
	// before the shell has got its own, the shell stops waiting and leaves at once.
	// The child is started first, because it would ignore the request too.
	git := newStandIn(t, "forever >/dev/null 2>&1 &\ntrap '' TERM\necho $$ $! >&3\nwait\necho cleaned")
	ctx, cancel := context.WithCancel(t.Context())
	got, pids := git.background(ctx, t, false)

	cancel()
	git.wait(got)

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

			got, pids := git.background(t.Context(), t, false)
			git.wait(got)

			if got.err != nil || string(got.output) != "done\n" {
				t.Errorf("got %q and %v, want success", got.output, got.err)
			}

			if killed := git.group.killed.Load(); killed != test.killed {
				t.Errorf("killed = %t, want %t", killed, test.killed)
			}

			git.assertGone(t, pids)
		})
	}
}

// What a leftover prints while it is being stopped is not part of the output.
func TestLeftoverAddsNothingToOutput(t *testing.T) {
	t.Parallel()

	git := newStandIn(t, `mkfifo ready
(forever & trap '' TERM; echo ready >ready; wait; echo late) &
read -r line <ready
echo $$ $! >&3
echo done
`)
	got, pids := git.background(t.Context(), t, false)

	git.wait(got)
	assertDone(t, got, 0)
	git.assertGone(t, pids)
}

// Something other than womm killed git, which then could not see to its children.
func TestLeftoverOfKilledGitIsStopped(t *testing.T) {
	t.Parallel()

	git := newStandIn(t, child+"kill -KILL $$")
	got, pids := git.background(t.Context(), t, true)

	git.wait(got)
	git.assertGone(t, pids)

	if !exitedWith(got.err, -1) || errors.Is(got.err, ErrStopped) {
		t.Errorf("error = %v, want a CommandError about a signal", got.err)
	}
}

// A fetch that fails can have started the developer's credential cache.
func TestLeftoverOfFailedNetworkCommandLivesOn(t *testing.T) {
	t.Parallel()

	for _, code := range []int{1, 128} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			t.Parallel()

			start, letGo := background(t)
			git := newStandIn(t, fmt.Sprintf("%s\nexit %d", start, code))

			if _, err := git.Run(t.Context(), &Command{Dir: t.TempDir(), Args: []string{"work"}, Network: true}); !exitedWith(err, code) {
				t.Errorf("error = %v, want exit code %d", err, code)
			}

			if git.group.asked.Load() || git.group.killed.Load() {
				t.Error("womm sent a signal to what git left behind")
			}

			letGo()
		})
	}
}

// brokenPipe takes nothing, for a reason that is not git's.
type brokenPipe struct {
	io.WriteCloser

	err error
}

func (p brokenPipe) Write([]byte) (int, error) { return 0, p.err }

func TestInputError(t *testing.T) {
	t.Parallel()

	problem := errors.New("the test broke the input")
	git := newStandIn(t, "echo done; exit \"$(($# - 5))\"")
	git.feed = func(pipe io.WriteCloser, input []byte) func() error {
		return feed(brokenPipe{pipe, problem}, input)
	}

	run := func(args ...string) error {
		_, err := git.Run(t.Context(), &Command{Dir: t.TempDir(), Args: args, Stdin: []byte("input")})

		return err
	}

	if err := run("work"); !errors.Is(err, problem) {
		t.Errorf("error = %v, want the one about the input", err)
	}

	// Git's own failure says more.
	if err := run("work", "and", "fail"); !exitedWith(err, 2) {
		t.Errorf("error = %v, want exit code 2", err)
	}
}

// The decision note states both.
func TestTimeToStop(t *testing.T) {
	t.Parallel()

	git := find(t, gittest.Environ(t))
	if git.stopDelay != 5*time.Second || git.group.limit != 5*time.Second {
		t.Errorf("git has %v to end and %v to be gone once killed, want 5 seconds each", git.stopDelay, git.group.limit)
	}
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
				git.Git.group = grouper{limit: time.Millisecond, kill: neverGoneAnswering(func(int, syscall.Signal) error { return refusal })}

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				got, pids := git.background(ctx, t, false)

				if test.cancel {
					killInTheEnd(t, pids[0])
					cancel()
				}

				git.wait(got)
				assertMissing(t, git.marker, "Run waited for what cannot be stopped")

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
		if err := killGroup(syscall.Kill, group); err != nil {
			t.Errorf("could not kill process group %d: %v", group, err)
		}
	})
}

// killGroup has a check of its own, so that a fault in womm's cannot make a test
// signal anything but a group that the test made.
func killGroup(kill func(int, syscall.Signal) error, group int) error {
	if own := syscall.Getpgrp(); group <= 1 || group > math.MaxInt32 || group == own {
		return fmt.Errorf("%d cannot be the group of a program that the test started, and the test's own is %d", group, own)
	}

	return kill(-group, syscall.SIGKILL)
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

			limit := endless
			if test.want != nil {
				limit = 5 * groupPoll
			}

			group := grouper{limit: limit, own: func() int { return 99 }, kill: func(id int, signal syscall.Signal) error {
				if id != -7 {
					t.Errorf("signal sent to %d, want the group", id)
				}

				sent = append(sent, signal)
				if len(sent) > manySignals {
					return syscall.ESRCH
				}

				return test.answers[min(len(sent), len(test.answers))-1]
			}}

			err := group.stop(7, test.grace, nil)
			if !errors.Is(err, test.want) || test.want != nil && !errors.Is(err, ErrStillRunning) {
				t.Errorf("error = %v, want %v", err, test.want)
			}

			first := sent[:min(len(sent), len(test.signals))]
			if !slices.Equal(first, test.signals) || test.all && len(sent) > len(first) || !test.all && sent[len(sent)-1] != kill {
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

	group := grouper{kill: neverGoneAnswering(syscall.Kill), limit: 50 * time.Millisecond}

	if err := group.stop(process.Pid, time.Millisecond, nil); !errors.Is(err, ErrStillRunning) || !strings.Contains(err.Error(), "--init") {
		t.Errorf("error = %v, want ErrStillRunning with an explanation of --init", err)
	}

	if _, err := process.Wait(); err != nil {
		t.Fatal(err)
	}

	group.kill = syscall.Kill

	if err := group.stop(process.Pid, time.Millisecond, nil); err != nil {
		t.Errorf("error = %v, want none for an empty group", err)
	}
}
