// Package schedule runs tasks in parallel, up to a limit, each one only after
// the tasks it needs have passed. It knows nothing about what a task does.
package schedule

import (
	"context"
	"runtime/debug"
	"slices"
)

// Task is one thing to run.
type Task struct {
	// Name is used once in a list of tasks.
	Name string
	// Needs holds the names of the tasks that must pass before this one starts.
	Needs []string
}

// Verdict is how a task ended, as told by the function that ran it. The zero
// value is a task that did not pass.
type Verdict struct {
	Passed bool
	// Halt starts nothing more and cancels the context of the tasks that are
	// still running. It does not change whether this task passed.
	Halt bool
}

// State says what happened to a task.
type State string

// The states of a task when Run has returned.
const (
	// Passed and Failed are for a task that ran, and repeat its Verdict. A task
	// that panicked is Failed.
	Passed State = "passed"
	Failed State = "failed"
	// Blocked is for a task that did not run because one that it needs is Failed
	// or Blocked itself.
	Blocked State = "blocked"
	// NotStarted is for any other task that did not run: the run was halted or
	// cancelled first.
	NotStarted State = "not started"
)

// Outcome is what happened to one task.
type Outcome struct {
	Name  string
	State State
	// Need is set for a Blocked task only. It is the first name in the task's
	// Needs that is Failed or Blocked.
	Need string
}

// Options changes how Run works.
type Options struct {
	// Limit is how many tasks may run at once. It must be at least 1.
	Limit int
	// OnStart, if set, is called with the name of each task as the task starts,
	// before run is called for it. The calls come one at a time, in the order in
	// which tasks start, from the goroutine that called Run. Calls to run overlap,
	// so they cannot show that order. Nothing else starts until OnStart returns.
	// When the run is halted or cancelled just then, run is not called for the
	// task after all, and the task ends as NotStarted.
	OnStart func(name string)
}

// ending is what the goroutine of a task reports when the task is over.
type ending struct {
	index int
	// skipped is set when run was not called.
	skipped bool
	verdict Verdict
	crash   *PanicError
}

// Run runs the tasks and returns when every task it started has ended. The
// outcomes are in the order of the tasks. Whenever a task may start, the first
// one in that order whose needs have all passed is started.
//
// It calls run at most once for each task, on a goroutine of its own. When a
// verdict asks to halt, or ctx is cancelled, the context given to run is
// cancelled and no further task starts. That context is checked before each
// start and again immediately before run is called, and a verdict that asks to
// halt cancels it before anything else is done with the verdict. Only a
// cancellation between that last check and the first instruction of run goes
// unseen, so run must pass its context to whatever it starts. Run then waits for
// the running tasks and reports their verdicts as they are, so a task can be
// Passed although the run was halted.
//
// Being halted or cancelled is not an error. When the tasks or the limit are
// invalid, or run is nil, nothing runs and the error is an *InputError. When run
// panics, the task is Failed, the run is halted, and the first panic is returned
// as a *PanicError together with the outcomes. A panic in OnStart is not
// recovered, but the running tasks are cancelled and waited for before it goes
// on.
func Run(ctx context.Context, tasks []Task, options Options, run func(ctx context.Context, name string) Verdict) ([]Outcome, error) {
	if options.Limit < 1 {
		return nil, invalid("the limit is %d and must be at least 1", options.Limit)
	}

	if run == nil {
		return nil, invalid("there is no function to run them")
	}

	graph, err := newGraph(tasks)
	if err != nil {
		return nil, err
	}

	ctx, halt := context.WithCancel(ctx)
	finished := make(chan ending)
	running := 0

	// Tasks are still running here only when OnStart panicked.
	defer func() {
		halt()

		for ; running > 0; running-- {
			<-finished
		}
	}()

	outcomes := make([]Outcome, len(tasks))
	for i := range tasks {
		outcomes[i] = Outcome{Name: tasks[i].Name, State: NotStarted}
	}

	waiting := graph.needCounts()
	ready := graph.withoutNeeds()

	var crash *PanicError

	for {
		for len(ready) > 0 && running < options.Limit && ctx.Err() == nil {
			index := ready[0]
			ready = ready[1:]

			if options.OnStart != nil {
				options.OnStart(tasks[index].Name)
			}

			running++

			go execute(ctx, halt, index, tasks[index].Name, run, finished)
		}

		if running == 0 {
			break
		}

		end := <-finished
		running--

		if end.skipped {
			continue
		}

		if crash == nil {
			crash = end.crash
		}

		if !end.verdict.Passed {
			outcomes[end.index].State = Failed

			continue
		}

		outcomes[end.index].State = Passed

		for _, dependant := range graph.dependants[end.index] {
			waiting[dependant]--

			if waiting[dependant] == 0 {
				position, _ := slices.BinarySearch(ready, dependant)
				ready = slices.Insert(ready, position, dependant)
			}
		}
	}

	graph.markBlocked(outcomes)

	if crash != nil {
		return outcomes, crash
	}

	return outcomes, nil
}

// execute calls run for one task, unless the context is cancelled by then. It
// always sends one ending, whatever run does.
func execute(ctx context.Context, halt context.CancelFunc, index int, name string, run func(ctx context.Context, name string) Verdict, finished chan<- ending) {
	// This stands if run neither returns nor panics, but ends the goroutine.
	end := ending{index: index, crash: &PanicError{Task: name, Value: errGoexit}}

	defer func() {
		if value := recover(); value != nil {
			end.crash = &PanicError{Task: name, Value: value, Stack: debug.Stack()}
		}

		// Halting here, and not when the ending is received, leaves no time in
		// which another ending could be received first and start a task.
		if end.crash != nil || end.verdict.Halt {
			halt()
		}

		finished <- end
	}()

	// Starting this goroutine takes time, and so does OnStart.
	if ctx.Err() != nil {
		end.skipped, end.crash = true, nil

		return
	}

	end.verdict = run(ctx, name)
	end.crash = nil
}
