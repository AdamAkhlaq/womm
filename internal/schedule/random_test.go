package schedule

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"
	"testing"
)

// randomTasks returns tasks in a random order that need a few others each.
func randomTasks(random *rand.Rand, count int) []Task {
	tasks := make([]Task, count)
	for i := range tasks {
		tasks[i].Name = fmt.Sprint(i)

		for range min(i, random.IntN(4)) {
			if need := fmt.Sprint(random.IntN(i)); !slices.Contains(tasks[i].Needs, need) {
				tasks[i].Needs = append(tasks[i].Needs, need)
			}
		}
	}

	random.Shuffle(count, func(i, j int) { tasks[i], tasks[j] = tasks[j], tasks[i] })

	return tasks
}

// reference works out the outcomes of a run that nothing halts, from the rule
// alone: a task runs if all its needs passed.
func reference(tasks []Task, failing map[string]bool) []Outcome {
	known := map[string]Outcome{}

	for len(known) < len(tasks) {
		for _, task := range tasks {
			outcome := Outcome{Name: task.Name, State: Passed}
			if failing[task.Name] {
				outcome.State = Failed
			}

			decided := true

			for _, need := range slices.Backward(task.Needs) {
				before, found := known[need]
				decided = decided && found

				if before.State != Passed {
					outcome.State, outcome.Need = Blocked, need
				}
			}

			if decided {
				known[task.Name] = outcome
			}
		}
	}

	outcomes := make([]Outcome, len(tasks))
	for i := range tasks {
		outcomes[i] = known[tasks[i].Name]
	}

	return outcomes
}

func checkRandom(tb testing.TB, random *rand.Rand, count, limit int) {
	tb.Helper()

	tasks := randomTasks(random, count)
	needs := map[string][]string{}
	failing := map[string]bool{}

	for _, task := range tasks {
		needs[task.Name] = task.Needs
		failing[task.Name] = random.IntN(10) == 0
	}

	var (
		mu      sync.Mutex
		running int
		passed  = map[string]bool{}
	)

	outcomes, err := Run(tb.Context(), tasks, Options{Limit: limit}, func(_ context.Context, name string) Verdict {
		mu.Lock()
		running++

		if running > limit {
			tb.Errorf("%d tasks are running, want at most %d", running, limit)
		}

		for _, need := range needs[name] {
			if !passed[need] {
				tb.Errorf("%s started before %s had passed", name, need)
			}
		}
		mu.Unlock()

		// Let others run now, so that a limit that is not kept shows.
		runtime.Gosched()

		mu.Lock()
		defer mu.Unlock()

		running--
		passed[name] = !failing[name]

		return Verdict{Passed: !failing[name]}
	})
	if err != nil {
		tb.Fatal(err)
	}

	if want := reference(tasks, failing); !slices.Equal(outcomes, want) {
		tb.Errorf("with the tasks %v, outcomes are\n%v, want\n%v", tasks, outcomes, want)
	}
}

func TestRandomTasks(t *testing.T) {
	t.Parallel()

	for seed := range uint64(300) {
		random := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // A fixed seed makes a failure repeatable.
		checkRandom(t, random, 1+random.IntN(30), 1+random.IntN(8))

		if t.Failed() {
			t.Fatalf("failed with seed %d", seed)
		}
	}
}

// history is what the run function saw, in the order in which it happened.
type history struct {
	mu     sync.Mutex
	events []event
}

type event struct {
	task string
	// kind is "begin", "stop", "crash", or how the task ended.
	kind string
}

func (h *history) add(task, kind string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.events = append(h.events, event{task, kind})
}

// perform plays the part of a task that ends in the given way.
func (h *history) perform(name, action string, cancel context.CancelFunc) Verdict {
	h.add(name, "begin")

	// Let others run, so that a Run that does not wait returns too early.
	for range 3 {
		runtime.Gosched()
	}

	verdict := Verdict{Passed: true}

	switch action {
	case "fail":
		verdict = Verdict{}
	case "halt":
		h.add(name, "stop")

		verdict = Verdict{Halt: true}
	case "cancel":
		h.add(name, "stop")
		cancel()
	case "panic", "goexit":
		h.add(name, "stop")
		h.add(name, "crash")
		h.add(name, string(Failed))

		if action == "goexit" {
			runtime.Goexit()
		}

		panic(action)
	}

	if verdict.Passed {
		h.add(name, string(Passed))
	} else {
		h.add(name, string(Failed))
	}

	return verdict
}

// replay checks the events against the rules and returns the outcomes they lead
// to, and which tasks crashed. It is called after Run has returned.
func (h *history) replay(tb testing.TB, tasks []Task, limit int) (outcomes []Outcome, crashed map[string]bool) {
	tb.Helper()

	states := map[string]State{}
	crashed = map[string]bool{}
	running, stopped := 0, false

	// No lock on purpose: the race detector reports a task that outlives Run.
	for _, event := range h.events {
		switch event.kind {
		case "begin":
			running++

			if running > limit {
				tb.Errorf("%d tasks were running, want at most %d", running, limit)
			}

			at := slices.IndexFunc(tasks, func(task Task) bool { return task.Name == event.task })
			for _, need := range tasks[at].Needs {
				if states[need] != Passed {
					tb.Errorf("%s started before %s had passed", event.task, need)
				}
			}
		case "stop":
			stopped = true
		case "crash":
			crashed[event.task] = true
		default:
			running--
			states[event.task] = State(event.kind)
		}
	}

	if running != 0 {
		tb.Errorf("Run returned while %d tasks were running", running)
	}

	return conclude(tb, tasks, states, stopped), crashed
}

// conclude adds the tasks that did not run to the states of those that did.
func conclude(tb testing.TB, tasks []Task, states map[string]State, stopped bool) []Outcome {
	tb.Helper()

	var stateOf func(name string) Outcome

	stateOf = func(name string) Outcome {
		if state, ran := states[name]; ran {
			return Outcome{Name: name, State: state}
		}

		at := slices.IndexFunc(tasks, func(task Task) bool { return task.Name == name })
		for _, need := range tasks[at].Needs {
			if state := stateOf(need).State; state == Failed || state == Blocked {
				return Outcome{Name: name, State: Blocked, Need: need}
			}
		}

		if !stopped {
			tb.Errorf("%s did not run, although nothing stopped it", name)
		}

		return Outcome{Name: name, State: NotStarted}
	}

	outcomes := make([]Outcome, len(tasks))
	for i := range tasks {
		outcomes[i] = stateOf(tasks[i].Name)
	}

	return outcomes
}

// TestRandomStops uses real goroutines, unlike the tests that decide when each
// task ends.
func TestRandomStops(t *testing.T) {
	t.Parallel()

	for seed := range uint64(1000) {
		random := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // A fixed seed makes the tasks repeatable.
		tasks := randomTasks(random, 1+random.IntN(20))
		limit := 1 + random.IntN(8)
		actions := map[string]string{}

		for i := range tasks {
			actions[tasks[i].Name] = "pass"
			if random.IntN(6) == 0 {
				actions[tasks[i].Name] = []string{"fail", "halt", "cancel", "panic", "goexit"}[random.IntN(5)]
			}
		}

		ctx, cancel := context.WithCancel(t.Context())
		seen := &history{}

		outcomes, err := Run(ctx, tasks, Options{Limit: limit}, func(_ context.Context, name string) Verdict {
			return seen.perform(name, actions[name], cancel)
		})

		cancel()

		want, crashed := seen.replay(t, tasks, limit)
		if !slices.Equal(outcomes, want) {
			t.Errorf("outcomes are\n%v, want\n%v", outcomes, want)
		}

		crash, isPanic := errors.AsType[*PanicError](err)
		if isPanic != (len(crashed) > 0) || isPanic && !crashed[crash.Task] || !isPanic && err != nil {
			t.Errorf("the error is %v, and these tasks crashed: %v", err, crashed)
		}

		if t.Failed() {
			t.Fatalf("failed with seed %d, limit %d, tasks %v and actions %v", seed, limit, tasks, actions)
		}
	}
}

func TestThousandsOfTasks(t *testing.T) {
	t.Parallel()

	random := rand.New(rand.NewPCG(1, 0)) //nolint:gosec // A fixed seed makes a failure repeatable.
	checkRandom(t, random, 5000, 16)
	checkRandom(t, random, 5000, 5000)
}
