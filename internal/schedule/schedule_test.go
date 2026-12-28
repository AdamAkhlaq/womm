package schedule

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestChain(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Given in reverse, so that the needs alone decide the order.
		s := begin(t, 4, task("c", "b"), task("b", "a"), task("a"))

		s.expectStarts("a")
		s.end("a", pass)
		s.expectStarts("b")
		s.end("b", pass)
		s.expectStarts("c")
		s.expectWaiting()
		s.end("c", pass)
		s.expectStarts()
		s.expectOutcomes(Outcome{"c", Passed, ""}, Outcome{"b", Passed, ""}, Outcome{"a", Passed, ""})
	})
}

func TestDiamond(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := begin(t, 4, task("top"), task("left", "top"), task("right", "top"), task("bottom", "left", "right"))

		s.expectStarts("top")
		s.end("top", pass)
		s.expectStarts("left", "right")
		s.end("right", pass)
		s.expectStarts()
		s.end("left", pass)
		s.expectStarts("bottom")
		s.end("bottom", pass)
		s.expectOutcomes(Outcome{"top", Passed, ""}, Outcome{"left", Passed, ""}, Outcome{"right", Passed, ""}, Outcome{"bottom", Passed, ""})
	})
}

func TestReadyTasksStartInTheOrderGiven(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := begin(t, 2, task("a"), task("b", "a"), task("c"), task("d"), task("e", "c"), task("f"))

		s.expectStarts("a", "c")
		s.end("c", pass)
		s.expectStarts("d")
		// Both b and e are ready now, and b is before f and e although it became
		// ready last.
		s.end("a", pass)
		s.expectStarts("b")
		s.end("d", pass)
		s.expectStarts("e")
		s.end("b", pass)
		s.expectStarts("f")
		s.end("e", pass)
		s.end("f", pass)
		s.expectOutcomes(
			Outcome{"a", Passed, ""}, Outcome{"b", Passed, ""}, Outcome{"c", Passed, ""},
			Outcome{"d", Passed, ""}, Outcome{"e", Passed, ""}, Outcome{"f", Passed, ""},
		)

		if s.most != 2 {
			t.Errorf("at most %d tasks ran at once, want 2", s.most)
		}
	})
}

func TestLimits(t *testing.T) {
	t.Parallel()

	tasks := []Task{task("a", "c"), task("b"), task("c"), task("d", "a"), task("e")}

	tests := []struct {
		limit int
		// starts are the tasks that start at once, and most is how many ran
		// together when they are ended in the order they started.
		starts []string
		most   int
	}{
		{1, []string{"b"}, 1},
		{2, []string{"b", "c"}, 2},
		{3, []string{"b", "c", "e"}, 3},
		{6, []string{"b", "c", "e"}, 3},
		{math.MaxInt, []string{"b", "c", "e"}, 3},
	}

	for _, test := range tests {
		t.Run(fmt.Sprint(test.limit), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				s := begin(t, test.limit, tasks...)
				s.expectStarts(test.starts...)

				// Needs come before their dependants in this order, and each task
				// has started by the time its turn comes, whatever the limit.
				for _, name := range []string{"b", "c", "a", "d", "e"} {
					s.end(name, pass)
				}

				if s.most != test.most {
					t.Errorf("at most %d tasks ran at once, want %d", s.most, test.most)
				}

				s.expectOutcomes(Outcome{"a", Passed, ""}, Outcome{"b", Passed, ""}, Outcome{"c", Passed, ""}, Outcome{"d", Passed, ""}, Outcome{"e", Passed, ""})
			})
		})
	}
}

func TestLimitOfOneIsSerial(t *testing.T) {
	t.Parallel()

	tasks := []Task{task("a", "c"), task("b"), task("c"), task("d", "a"), task("e")}

	// Without synctest, so that run itself shows the order.
	var order []string

	outcomes, err := Run(t.Context(), tasks, Options{Limit: 1}, func(_ context.Context, name string) Verdict {
		order = append(order, name)

		return pass
	})
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"b", "c", "a", "d", "e"}; !slices.Equal(order, want) {
		t.Errorf("ran %q, want %q", order, want)
	}

	for i := range outcomes {
		if outcomes[i] != (Outcome{tasks[i].Name, Passed, ""}) {
			t.Errorf("outcome %d is %v", i, outcomes[i])
		}
	}
}

func TestFailureBlocksDependantsOnly(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := begin(t, 2, task("lint"), task("build"), task("e2e", "lint", "build"), task("deploy", "e2e"), task("unit", "lint"), task("docs"))

		s.expectStarts("lint", "build")
		s.end("build", fail)
		s.expectStarts("docs")
		s.expectCancelled(false, "lint")
		s.end("lint", pass)
		s.expectStarts("unit")
		s.end("unit", pass)
		s.end("docs", pass)
		s.expectStarts()
		s.expectOutcomes(
			Outcome{"lint", Passed, ""}, Outcome{"build", Failed, ""}, Outcome{"e2e", Blocked, "build"},
			Outcome{"deploy", Blocked, "e2e"}, Outcome{"unit", Passed, ""}, Outcome{"docs", Passed, ""},
		)
	})
}

func TestBlockedNamesTheFirstNeed(t *testing.T) {
	t.Parallel()

	for _, order := range [][]string{{"a", "b"}, {"b", "a"}} {
		t.Run(strings.Join(order, " then "), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				s := begin(t, 2, task("a"), task("b"), task("c", "b", "a"))

				for _, name := range order {
					synctest.Wait()
					s.end(name, fail)
				}
				s.expectOutcomes(Outcome{"a", Failed, ""}, Outcome{"b", Failed, ""}, Outcome{"c", Blocked, "b"})
			})
		})
	}
}

func TestHalt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		verdict Verdict
		want    []Outcome
	}{
		{"failed", failHalt, []Outcome{
			{"a", Failed, ""},
			{"b", Passed, ""},
			{"c", Failed, ""},
			{"needs a", Blocked, "a"},
			{"needs b", NotStarted, ""},
			{"needs c", Blocked, "c"},
			{"free", NotStarted, ""},
			{"last", NotStarted, ""},
			{"mixed", Blocked, "c"},
		}},
		{"passed", passHalt, []Outcome{
			{"a", Passed, ""},
			{"b", Passed, ""},
			{"c", Failed, ""},
			{"needs a", NotStarted, ""},
			{"needs b", NotStarted, ""},
			{"needs c", Blocked, "c"},
			{"free", NotStarted, ""},
			{"last", NotStarted, ""},
			{"mixed", Blocked, "c"},
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				s := begin(t, 3, task("a"), task("b"), task("c"), task("needs a", "a"), task("needs b", "b"), task("needs c", "c"), task("free"), task("last", "free"), task("mixed", "free", "c"))

				s.expectStarts("a", "b", "c")
				s.expectCancelled(false, "b", "c")
				s.end("a", test.verdict)
				s.expectCancelled(true, "b", "c")
				s.expectWaiting()
				s.end("b", pass)
				s.expectWaiting()
				s.end("c", fail)
				s.expectStarts()
				s.expectOutcomes(test.want...)
			})
		})
	}
}

// The scheduler is held in OnStart for c. Meanwhile a task passes and waits to be
// received, then another halts, or the caller cancels. When the scheduler goes on
// c must not reach run. The pass is received first, which frees a place for d and
// makes "needs a" ready. Neither may start, although the halt was not received.
func TestStopDuringAStart(t *testing.T) {
	t.Parallel()

	for _, outside := range []bool{false, true} {
		t.Run(fmt.Sprintf("from outside %t", outside), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				tasks := []Task{task("a"), task("b"), task("c"), task("needs a", "a"), task("d")}
				s := newSession(t, tasks)
				s.hold["c"] = make(chan struct{})
				s.begin(4, tasks)

				s.expectStarts("a", "b", "c")
				s.end("a", pass)

				if outside {
					s.cancel()
					s.end("b", fail)
				} else {
					s.end("b", failHalt)
				}

				close(s.hold["c"])
				s.expectStarts()
				s.expectOutcomes(Outcome{"a", Passed, ""}, Outcome{"b", Failed, ""}, Outcome{"c", NotStarted, ""}, Outcome{"needs a", NotStarted, ""}, Outcome{"d", NotStarted, ""})
			})
		})
	}
}

// The goroutine of a task may get its turn long after the start, which no test
// can bring about through Run at will.
func TestCancelledBeforeTheGoroutineRuns(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	finished := make(chan ending, 1)

	execute(ctx, cancel, 3, "a", func(_ context.Context, name string) Verdict {
		t.Errorf("%s ran", name)

		return pass
	}, finished)

	if end := <-finished; end != (ending{index: 3, skipped: true}) {
		t.Errorf("the ending is %+v, want task 3 skipped", end)
	}
}

// Many tasks end and start while one halts, or the caller cancels. The scheduler
// checks the context just before each start, so the halt can slip in between that
// check and OnStart once, and never twice.
func TestHaltRace(t *testing.T) {
	t.Parallel()

	const count = 40

	tasks := make([]Task, count)
	for i := range tasks {
		tasks[i] = task(strconv.Itoa(i))
		if i >= count/2 {
			tasks[i].Needs = []string{strconv.Itoa(i - count/2)}
		}
	}

	for round := range 2000 {
		haltOnce(t, tasks, strconv.Itoa(round%count), 1+round%7, round%2 == 1)

		if t.Failed() {
			t.Fatalf("failed in round %d", round)
		}
	}
}

func haltOnce(t *testing.T, tasks []Task, halting string, limit int, outside bool) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var (
		// stopped is set by the first task that runs. All tasks share a context.
		stopped atomic.Pointer[func() error]
		started = map[string]bool{}
		late    int
	)

	onStart := func(name string) {
		if err := stopped.Load(); err != nil && (*err)() != nil {
			late++
		}

		started[name] = true
	}

	// The counts are unsynchronised on purpose: the race detector reports a
	// second call, or one that outlives Run.
	calls := make([]int, len(tasks))

	outcomes, err := Run(ctx, tasks, Options{Limit: limit, OnStart: onStart}, func(ctx context.Context, name string) Verdict {
		stopped.CompareAndSwap(nil, new(ctx.Err))

		calls[slices.IndexFunc(tasks, func(task Task) bool { return task.Name == name })]++

		if name == halting && outside {
			cancel()
		}

		return Verdict{Passed: true, Halt: name == halting && !outside}
	})
	if err != nil {
		t.Fatal(err)
	}

	if late > 1 {
		t.Errorf("%d tasks started after the halt, want at most 1", late)
	}

	for i, outcome := range outcomes {
		want := NotStarted
		if calls[i] > 0 {
			want = Passed
		}

		if outcome.State != want || calls[i] > 1 {
			t.Errorf("%v was run %d times", outcome, calls[i])
		}

		if calls[i] > 0 && !started[outcome.Name] {
			t.Errorf("%s was run without OnStart", outcome.Name)
		}
	}
}

func TestCancelledBeforeTheFirstStart(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	outcomes, err := Run(ctx, []Task{task("a"), task("b", "a")}, Options{Limit: 2, OnStart: func(name string) {
		t.Errorf("%s started", name)
	}}, func(_ context.Context, name string) Verdict {
		t.Errorf("%s ran", name)

		return pass
	})
	if err != nil {
		t.Fatal(err)
	}

	if want := []Outcome{{"a", NotStarted, ""}, {"b", NotStarted, ""}}; !slices.Equal(outcomes, want) {
		t.Errorf("outcomes are %v, want %v", outcomes, want)
	}
}

func TestCancelledWhileTasksRun(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := begin(t, 2, task("a"), task("b"), task("c"), task("d", "b"), task("e", "c"))

		s.expectStarts("a", "b")
		s.end("a", pass)
		s.expectStarts("c")
		s.cancel()
		s.expectCancelled(true, "b", "c")
		s.expectWaiting()
		s.end("c", pass)
		s.expectWaiting()
		s.end("b", fail)
		s.expectStarts()
		s.expectOutcomes(Outcome{"a", Passed, ""}, Outcome{"b", Failed, ""}, Outcome{"c", Passed, ""}, Outcome{"d", Blocked, "b"}, Outcome{"e", NotStarted, ""})
	})
}

func TestCancelledWhileTheLastTaskRuns(t *testing.T) {
	t.Parallel()

	for _, state := range []State{Passed, Failed} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				s := begin(t, 1, task("a"), task("b", "a"))

				s.expectStarts("a")
				s.end("a", pass)
				s.cancel()
				s.expectCancelled(true, "b")
				s.expectWaiting()
				s.end("b", Verdict{Passed: state == Passed})
				s.expectOutcomes(Outcome{"a", Passed, ""}, Outcome{"b", state, ""})
			})
		})
	}
}

func TestInvalidInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		limit   int
		tasks   []Task
		problem string
	}{
		{"zero limit", 0, []Task{task("a")}, "the limit is 0 and must be at least 1"},
		{"negative limit", -1, []Task{task("a")}, "the limit is -1 and must be at least 1"},
		{"zero limit and no tasks", 0, nil, "the limit is 0 and must be at least 1"},
		{"unknown need", 1, []Task{task("a"), task("b", "a", "x")}, `the task "b" needs "x", which is not one of the tasks`},
		{"needs itself", 1, []Task{task("a"), task("b", "b")}, `the task "b" needs itself, directly or through other tasks`},
		{"cycle", 1, []Task{task("a"), task("b", "c"), task("c", "b")}, `the task "c" needs itself, directly or through other tasks`},
		{"behind a cycle", 1, []Task{task("a", "ok", "b"), task("b", "c"), task("c", "d"), task("d", "c"), task("ok")}, `the task "d" needs itself, directly or through other tasks`},
		{"duplicate name", 1, []Task{task("a"), task("b"), task("a", "b")}, `the name "a" is used by two tasks`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			outcomes, err := Run(t.Context(), test.tasks, Options{Limit: test.limit}, func(_ context.Context, name string) Verdict {
				t.Errorf("%s ran", name)

				return pass
			})

			invalidInput, ok := errors.AsType[*InputError](err)
			if !ok {
				t.Fatalf("the error is %v, want an InputError", err)
			}

			if invalidInput.Problem != test.problem {
				t.Errorf("the problem is %q, want %q", invalidInput.Problem, test.problem)
			}

			if outcomes != nil {
				t.Errorf("outcomes are %v, want none", outcomes)
			}

			if want := "could not schedule the tasks: " + test.problem + ". This is a bug in womm: please report it at https://github.com/AdamAkhlaq/womm/issues"; err.Error() != want {
				t.Errorf("the message is %q, want %q", err, want)
			}
		})
	}
}

func TestNoRunFunction(t *testing.T) {
	t.Parallel()

	for _, tasks := range [][]Task{{task("a")}, nil} {
		outcomes, err := Run(t.Context(), tasks, Options{Limit: 1, OnStart: func(name string) {
			t.Errorf("%s started", name)
		}}, nil)

		if invalidInput, ok := errors.AsType[*InputError](err); !ok || invalidInput.Problem != "there is no function to run them" {
			t.Errorf("with %d tasks, the error is %v, want an InputError about the function", len(tasks), err)
		}

		if outcomes != nil {
			t.Errorf("with %d tasks, outcomes are %v, want none", len(tasks), outcomes)
		}
	}
}

func TestNeedListedTwice(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := begin(t, 2, task("a"), task("b", "a", "a"))

		s.expectStarts("a")
		s.end("a", pass)
		s.expectStarts("b")
		s.end("b", pass)
		s.expectOutcomes(Outcome{"a", Passed, ""}, Outcome{"b", Passed, ""})
	})
}

func TestNoTasks(t *testing.T) {
	t.Parallel()

	outcomes, err := Run(t.Context(), nil, Options{Limit: 1}, func(_ context.Context, name string) Verdict {
		t.Errorf("%q ran", name)

		return pass
	})
	if err != nil || len(outcomes) != 0 {
		t.Errorf("got %v and the error %v, want neither", outcomes, err)
	}
}

func TestPanicInRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		crash   func()
		message string
		stack   string
	}{
		{"panic", func() { panic("boom") }, "boom", "TestPanicInRun"},
		{"goexit", runtime.Goexit, "it ended its goroutine without returning", ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				tasks := []Task{task("a"), task("b"), task("c", "a"), task("d")}
				s := newSession(t, tasks)
				s.crash = map[string]func(){
					"a": test.crash,
					// A panic after the first one must not replace it.
					"b": func() { panic("later") },
				}
				s.begin(2, tasks)

				s.expectStarts("a", "b")
				s.end("a", pass)
				s.expectCancelled(true, "b")
				s.expectWaiting()
				s.end("b", pass)
				s.expectStarts()

				crash, ok := errors.AsType[*PanicError](s.err)
				if !ok {
					t.Fatalf("the error is %v, want a PanicError", s.err)
				}

				if crash.Task != "a" || !strings.Contains(string(crash.Stack), test.stack) {
					t.Errorf("the panic is in %q with the stack\n%s", crash.Task, crash.Stack)
				}

				if want := `running "a" stopped unexpectedly: ` + test.message + ". This is a bug in womm: please report it at https://github.com/AdamAkhlaq/womm/issues"; crash.Error() != want {
					t.Errorf("the message is %q, want %q", crash, want)
				}

				s.err = nil
				s.expectOutcomes(Outcome{"a", Failed, ""}, Outcome{"b", Failed, ""}, Outcome{"c", Blocked, "a"}, Outcome{"d", NotStarted, ""})
			})
		})
	}
}

func TestPanicInOnStart(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		running := make(chan struct{})
		stopped := false

		defer func() {
			if value := recover(); value != "boom" {
				t.Errorf("recovered %v, want boom", value)
			}

			if !stopped {
				t.Error("the panic went on before the running task had ended")
			}
		}()

		onStart := func(name string) {
			if name == "b" {
				<-running
				panic("boom")
			}
		}

		outcomes, err := Run(t.Context(), []Task{task("a"), task("b")}, Options{Limit: 2, OnStart: onStart}, func(ctx context.Context, _ string) Verdict {
			close(running)
			<-ctx.Done()

			stopped = true

			return fail
		})
		t.Errorf("Run returned %v and %v, want a panic", outcomes, err)
	})
}
