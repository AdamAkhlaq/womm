package schedule

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

var (
	pass     = Verdict{Passed: true}
	fail     = Verdict{}
	failHalt = Verdict{Halt: true}
	passHalt = Verdict{Passed: true, Halt: true}
)

func task(name string, needs ...string) Task {
	return Task{Name: name, Needs: needs}
}

// session is a call of Run in which the test decides when each task ends, and
// how. It must be used inside synctest.Test, which also fails a test that leaves
// a goroutine behind.
type session struct {
	tb testing.TB
	// cancel cancels the context given to Run.
	cancel   context.CancelFunc
	verdicts map[string]chan Verdict
	// hold keeps OnStart from returning, for the tasks in it, until it is closed.
	hold map[string]chan struct{}
	// crash is called instead of returning a verdict, for the tasks in it.
	crash map[string]func()

	mu      sync.Mutex
	started []string
	calls   map[string]int
	stopped map[string]func() error
	running int
	most    int

	returned bool
	outcomes []Outcome
	err      error
}

func newSession(tb testing.TB, tasks []Task) *session {
	tb.Helper()

	s := &session{
		tb:       tb,
		verdicts: map[string]chan Verdict{},
		hold:     map[string]chan struct{}{},
		calls:    map[string]int{},
		stopped:  map[string]func() error{},
	}

	for i := range tasks {
		s.verdicts[tasks[i].Name] = make(chan Verdict)
	}

	return s
}

func begin(tb testing.TB, limit int, tasks ...Task) *session {
	tb.Helper()

	s := newSession(tb, tasks)
	s.begin(limit, tasks)

	return s
}

func (s *session) begin(limit int, tasks []Task) {
	ctx, cancel := context.WithCancel(s.tb.Context())
	s.cancel = cancel

	go func() {
		outcomes, err := Run(ctx, tasks, Options{Limit: limit, OnStart: s.onStart}, s.run)

		s.mu.Lock()
		defer s.mu.Unlock()

		s.returned, s.outcomes, s.err = true, outcomes, err
	}()
}

// onStart stops the scheduler in the middle of a start if the test asked for it.
func (s *session) onStart(name string) {
	s.mu.Lock()
	s.started = append(s.started, name)
	s.mu.Unlock()

	if held, found := s.hold[name]; found {
		<-held
	}
}

func (s *session) run(ctx context.Context, name string) Verdict {
	s.mu.Lock()
	s.calls[name]++
	s.stopped[name] = ctx.Err
	s.running++
	s.most = max(s.most, s.running)
	s.mu.Unlock()

	// A cancelled context is ignored on purpose, to see that Run waits.
	verdict := <-s.verdicts[name]

	s.mu.Lock()
	s.running--
	s.mu.Unlock()

	if crash, found := s.crash[name]; found {
		crash()
	}

	return verdict
}

// expectStarts waits until nothing more happens by itself, and checks which
// tasks have started since the last call, in order.
func (s *session) expectStarts(want ...string) {
	s.tb.Helper()
	synctest.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()

	if !slices.Equal(s.started, want) {
		s.tb.Errorf("started %q, want %q", s.started, want)
	}

	s.started = nil
}

// end makes a running task return its verdict, and waits for the consequences.
func (s *session) end(name string, verdict Verdict) {
	s.tb.Helper()

	select {
	case s.verdicts[name] <- verdict:
	default:
		s.tb.Fatalf("%s is not running", name)
	}

	synctest.Wait()
}

func (s *session) expectCancelled(want bool, names ...string) {
	s.tb.Helper()
	synctest.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, name := range names {
		if stopped := s.stopped[name]; stopped == nil {
			s.tb.Errorf("%s did not reach run", name)
		} else if got := stopped() != nil; got != want {
			s.tb.Errorf("the context of %s is cancelled: %t, want %t", name, got, want)
		}
	}
}

func (s *session) expectWaiting() {
	s.tb.Helper()
	synctest.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.returned {
		s.tb.Error("Run returned while a task was running")
	}
}

// expectOutcomes checks that Run has returned, without an error, and that the
// tasks that ran are exactly those that Passed or Failed, once each.
func (s *session) expectOutcomes(want ...Outcome) {
	s.tb.Helper()
	synctest.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.returned {
		s.tb.Fatal("Run has not returned")
	}

	if s.err != nil {
		s.tb.Errorf("Run failed: %v", s.err)
	}

	if !slices.Equal(s.outcomes, want) {
		s.tb.Errorf("outcomes are\n%v, want\n%v", s.outcomes, want)
	}

	for _, outcome := range s.outcomes {
		calls := 0
		if outcome.State == Passed || outcome.State == Failed {
			calls = 1
		}

		if s.calls[outcome.Name] != calls {
			s.tb.Errorf("%s is %q and was run %d times, want %d", outcome.Name, outcome.State, s.calls[outcome.Name], calls)
		}
	}
}
