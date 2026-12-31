package command

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// endless is a grace period that no test can wait for, so a command that is
// killed was killed because StopNow was closed.
const endless = time.Hour

// watchedGroup passes signals on to the system and says how far the stopping of
// a process group is.
type watchedGroup struct {
	// waiting is closed when the grace period is under way.
	waiting chan struct{}
	once    sync.Once
	asked   atomic.Bool
	killed  atomic.Bool
	// unasked is set when the group was killed before it was asked to end.
	unasked atomic.Bool
	// giveUp turns every signal into a kill, which ends a broken test.
	giveUp atomic.Bool
}

func newWatchedRunner() (runner, *watchedGroup) {
	group := &watchedGroup{waiting: make(chan struct{})}
	r := newRunner()
	r.group.kill = group.kill

	return r, group
}

func (g *watchedGroup) kill(pid int, signal syscall.Signal) error {
	if signal == 0 {
		g.once.Do(func() { close(g.waiting) })
	}
	if signal == syscall.SIGTERM {
		g.asked.Store(true)
	}
	if signal == syscall.SIGKILL {
		g.killed.Store(true)
		g.unasked.Store(g.unasked.Load() || !g.asked.Load())
	}
	if g.giveUp.Load() {
		signal = syscall.SIGKILL
	}

	return syscall.Kill(pid, signal)
}

// watched is a command that runs while the test goes on.
type watched struct {
	group   *watchedGroup
	cancel  context.CancelFunc
	results <-chan Result
}

func watch(t *testing.T, r runner, group *watchedGroup, c *Command) *watched {
	t.Helper()
	cancel, results := background(t, r, c)
	// Runs before the cleanup of background, which waits for the command.
	t.Cleanup(func() { group.giveUp.Store(true) })

	return &watched{group: group, cancel: cancel, results: results}
}

// waitForGrace returns when the grace period is under way. The limit only ends a
// broken test.
func (w *watched) waitForGrace(t *testing.T) {
	t.Helper()
	select {
	case <-w.group.waiting:
	case <-time.After(time.Minute):
		t.Fatal("the command was not asked to end")
	}
}

// killedResult returns the result of a command that must have been asked to end
// and then killed. The limit only ends a broken test.
func (w *watched) killedResult(t *testing.T) Result {
	t.Helper()
	select {
	case result := <-w.results:
		if !w.group.killed.Load() {
			t.Error("the group was not killed")
		}
		if w.group.unasked.Load() {
			t.Error("the group was killed without being asked to end")
		}

		return result
	case <-time.After(time.Minute):
		t.Fatal("the command was not stopped at once")

		return Result{}
	}
}

func TestStopNow(t *testing.T) {
	t.Parallel()

	// Both processes of each command ignore the request to end.
	const (
		runs = "trap '' TERM; " + forever + " & echo $$ $! 1<> %s; wait"
		ends = "trap '' TERM; " + forever + " & echo $$ $! 1<> %s; exit "
	)
	cancel := func(w *watched, _ *jumpingClock) { w.cancel() }
	timeOut := func(_ *watched, clock *jumpingClock) { clock.jump(2 * time.Hour) }

	tests := []struct {
		name string
		text string
		// before starts the grace period. Without it there is none, unless the
		// command ends by itself.
		before func(*watched, *jumpingClock)
		want   Result
	}{
		{"while it runs", runs, nil, Result{Outcome: Cancelled, ExitCode: -1}},
		{"after a cancellation", runs, cancel, Result{Outcome: Cancelled, ExitCode: -1}},
		{"after a timeout", runs, timeOut, Result{Outcome: TimedOut, ExitCode: -1}},
		{"after a success", ends + "0", nil, Result{Outcome: Exited}},
		{"after a failure", ends + "3", nil, Result{Outcome: Exited, ExitCode: 3}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			started := newPipe(t)
			stopNow := make(chan struct{})
			c := newCommand(t, fmt.Sprintf(test.text, started.path))
			c.Timeout = time.Hour
			c.Grace = endless
			c.StopNow = stopNow

			clock := &jumpingClock{}
			r, group := newWatchedRunner()
			r.wall = clock.now
			r.clockCheck = time.Millisecond
			w := watch(t, r, group, &c)

			pids := strings.Fields(started.next(t))
			if test.before != nil {
				test.before(w, clock)
			}
			if test.before != nil || test.want.Outcome == Exited {
				w.waitForGrace(t)
			}
			close(stopNow)

			result := w.killedResult(t)
			result.Duration = 0
			if result != test.want {
				t.Errorf("result = %+v, want %+v", result, test.want)
			}
			for _, pid := range pids {
				expectGone(t, pid)
			}
		})
	}
}

// The channel must be closed and not sent on, but a command that takes a value
// from it stops as if it had been closed.
func TestStopNowReceivesAValue(t *testing.T) {
	t.Parallel()

	for _, ends := range []bool{false, true} {
		t.Run(fmt.Sprintf("command ended first: %t", ends), func(t *testing.T) {
			t.Parallel()
			started := newPipe(t)
			stopNow := make(chan struct{}, 1)
			text := "trap '' TERM; " + forever + " & echo $! 1<> " + started.path
			if !ends {
				text += "; wait"
			}
			c := newCommand(t, text)
			c.Grace = endless
			c.StopNow = stopNow

			r, group := newWatchedRunner()
			wall := r.wall
			reads := 0
			r.wall = func() int64 {
				reads++
				// The second look at the clock comes once the command has ended.
				if ends && reads == 2 {
					stopNow <- struct{}{}
				}

				return wall()
			}
			w := watch(t, r, group, &c)
			pid := started.next(t)
			if !ends {
				stopNow <- struct{}{}
			}

			if result := w.killedResult(t); result.Outcome != Cancelled || result.Err != nil {
				t.Errorf("result = %+v, want cancelled", result)
			}
			expectGone(t, pid)
		})
	}
}

// Only the grace period is cut. The group here needs a few kills to go, and one
// that never goes is still an error.
func TestStopNowStillWaitsForTheGroup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		limit time.Duration
		gone  bool
	}{
		{"goes in the end", patient, true},
		{"never goes", 10 * time.Millisecond, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			stopNow := make(chan struct{})
			var once sync.Once
			kills := 0
			r := newRunner()
			r.group.limit = test.limit
			r.group.kill = func(_ int, signal syscall.Signal) error {
				if signal == 0 {
					once.Do(func() { close(stopNow) })
				}
				if signal == syscall.SIGKILL {
					kills++
				}
				if test.gone && kills == 3 {
					return syscall.ESRCH
				}

				return nil
			}
			c := newCommand(t, "true")
			c.Grace = patient
			c.StopNow = stopNow
			result := r.run(t.Context(), &c)
			if result.Outcome != Exited || result.Passed() != test.gone {
				t.Errorf("result = %+v, want an exit, and a pass only if the group went", result)
			}
			if !test.gone && (!errors.Is(result.Err, ErrStillRunning) || !strings.Contains(result.Err.Error(), "was not empty")) {
				t.Errorf("error = %v, want one about the group", result.Err)
			}
			if kills == 0 {
				t.Error("the group was not killed")
			}
		})
	}
}

func TestStopNowIsShared(t *testing.T) {
	t.Parallel()

	stopNow, stop := context.WithCancel(t.Context())
	defer stop()

	type command struct {
		*watched
		pid  string
		want Outcome
	}
	commands := make([]command, 0, 45)
	for i := range cap(commands) {
		started := newPipe(t)
		text := "trap '' TERM; " + forever + " & echo $! 1<> " + started.path
		want := Cancelled
		if i%3 == 0 {
			want = Exited
		} else {
			text += "; wait"
		}
		c := newCommand(t, text)
		c.Grace = endless
		c.StopNow = stopNow.Done()
		r, group := newWatchedRunner()
		one := command{watch(t, r, group, &c), started.next(t), want}
		if i%3 == 1 {
			one.cancel()
		}
		if i%3 != 2 {
			one.waitForGrace(t)
		}
		commands = append(commands, one)
	}
	stop()

	for i, one := range commands {
		if result := one.killedResult(t); result.Outcome != one.want || result.Err != nil {
			t.Errorf("command %d: %+v, want %s", i, result, one.want)
		}
		expectGone(t, one.pid)
	}

	late := newCommand(t, "echo ran")
	late.StopNow = stopNow.Done()
	expectNotRun(t, Run(t.Context(), late), &late)
}
