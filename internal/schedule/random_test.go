package schedule

import (
	"context"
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

func TestThousandsOfTasks(t *testing.T) {
	t.Parallel()

	random := rand.New(rand.NewPCG(1, 0)) //nolint:gosec // A fixed seed makes a failure repeatable.
	checkRandom(t, random, 5000, 16)
	checkRandom(t, random, 5000, 5000)
}
