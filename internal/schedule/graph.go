package schedule

// graph holds the needs of a list of tasks by position in the list. It has no
// cycles.
type graph struct {
	needs      [][]int
	dependants [][]int
	// order holds every task after all the tasks it needs.
	order []int
}

func newGraph(tasks []Task) (*graph, error) {
	positions := make(map[string]int, len(tasks))

	for i := range tasks {
		if _, found := positions[tasks[i].Name]; found {
			return nil, invalid("the name %q is used by two tasks", tasks[i].Name)
		}

		positions[tasks[i].Name] = i
	}

	g := &graph{needs: make([][]int, len(tasks)), dependants: make([][]int, len(tasks))}

	for i := range tasks {
		for _, name := range tasks[i].Needs {
			need, found := positions[name]
			if !found {
				return nil, invalid("the task %q needs %q, which is not one of the tasks", tasks[i].Name, name)
			}

			g.needs[i] = append(g.needs[i], need)
			g.dependants[need] = append(g.dependants[need], i)
		}
	}

	waiting := g.sort()

	if len(g.order) < len(tasks) {
		return nil, invalid("the task %q needs itself, directly or through other tasks", tasks[g.onCycle(waiting)].Name)
	}

	return g, nil
}

// sort fills order with every task that can be reached without a cycle. It
// returns how many needs each task was left waiting for.
func (g *graph) sort() []int {
	waiting := g.needCounts()
	g.order = g.withoutNeeds()

	for next := 0; next < len(g.order); next++ {
		for _, dependant := range g.dependants[g.order[next]] {
			waiting[dependant]--

			if waiting[dependant] == 0 {
				g.order = append(g.order, dependant)
			}
		}
	}

	return waiting
}

// onCycle returns a task that is part of a cycle, given what sort returned. A
// task left waiting may only depend on a cycle, but following needs that are
// left waiting too must end up on one.
func (g *graph) onCycle(waiting []int) int {
	current := 0
	for waiting[current] == 0 {
		current++
	}

	for range waiting {
		for _, need := range g.needs[current] {
			if waiting[need] > 0 {
				current = need

				break
			}
		}
	}

	return current
}

func (g *graph) needCounts() []int {
	counts := make([]int, len(g.needs))
	for i := range g.needs {
		counts[i] = len(g.needs[i])
	}

	return counts
}

func (g *graph) withoutNeeds() []int {
	var free []int

	for i := range g.needs {
		if len(g.needs[i]) == 0 {
			free = append(free, i)
		}
	}

	return free
}

// markBlocked finds the tasks that did not start because of a task they need. It
// works from the final states, so that the need it names does not depend on
// which of several failed first.
func (g *graph) markBlocked(outcomes []Outcome) {
	for _, i := range g.order {
		if outcomes[i].State != NotStarted {
			continue
		}

		for _, need := range g.needs[i] {
			if state := outcomes[need].State; state == Failed || state == Blocked {
				outcomes[i].State = Blocked
				outcomes[i].Need = outcomes[need].Name

				break
			}
		}
	}
}
