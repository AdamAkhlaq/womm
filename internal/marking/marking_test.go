package marking

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/run"
)

const testCommit = "3f9c2ab0123456789012345678901234567890ab"

var (
	named = github.Repository{Owner: "octo", Name: "app", Source: github.FromOrigin}
	known = github.KnownRepository{Repository: named, ID: 7}

	errTest = errors.New("test failure")
	errGone = errors.Join(run.ErrPassGone, errTest)
)

func apiError(reason github.Reason) error { return &github.APIError{Reason: reason} }

// hub is a GitHub that does what a test says, and otherwise all that it is asked.
type hub struct {
	// asked has every call but Status in short, and that too if it is wanted.
	asked []string

	account    func(ctx context.Context) error
	repository func(ctx context.Context, times int) (github.KnownRepository, error)
	status     func(ctx context.Context) (*github.Status, error)
	// post is what happens to a status, once the run has confirmed it.
	post func(ctx context.Context) error
	// tries is how often womm sends a tick, or zero for once.
	tries int
}

func (h *hub) Account(ctx context.Context) (string, error) {
	h.asked = append(h.asked, "account")

	if h.account != nil {
		if err := h.account(ctx); err != nil {
			return "", err
		}
	}

	return "octo-cat", nil
}

func (h *hub) Repository(ctx context.Context, asked github.Repository) (github.KnownRepository, error) {
	h.asked = append(h.asked, "repository")

	if asked != named {
		return github.KnownRepository{}, errors.New("another repository")
	}

	if h.repository != nil {
		times := 0

		for _, one := range h.asked {
			if one == "repository" {
				times++
			}
		}

		return h.repository(ctx, times)
	}

	return known, nil
}

func (h *hub) Status(ctx context.Context, repository github.KnownRepository, commit string) (*github.Status, error) {
	h.asked = append(h.asked, "status")

	if repository.ID != known.ID || commit != testCommit {
		return nil, errors.New("another repository or commit")
	}

	if h.status == nil {
		return nil, nil //nolint:nilnil // As GitHub for a commit without one.
	}

	return h.status(ctx)
}

// Pass does as the real one: it asks before every try, and wraps what it gets.
func (h *hub) Pass(ctx context.Context, repository github.KnownRepository, commit, description string, confirm func(context.Context) error) error {
	h.asked = append(h.asked, "pass "+repository.String()+" "+description)

	if commit != testCommit {
		return errors.New("another commit")
	}

	var last error

	for range max(h.tries, 1) {
		if err := confirm(ctx); err != nil {
			return errors.Join(err, last)
		}

		h.asked = append(h.asked, "sent")

		if h.post != nil {
			last = h.post(ctx)
		}
	}

	return last
}

func (h *hub) Fail(ctx context.Context, repository github.KnownRepository, commit, description string) error {
	h.asked = append(h.asked, "fail "+repository.String()+" "+description)

	if commit != testCommit {
		return errors.New("another commit")
	}

	if h.post != nil {
		return h.post(ctx)
	}

	return nil
}

// tested is a run that says yes until a test says otherwise.
type tested struct {
	asked   int
	confirm func(ctx context.Context, times int) error
}

func (r *tested) ConfirmPass(ctx context.Context, commit string) error {
	r.asked++

	if commit != testCommit {
		return errors.New("another commit")
	}

	if r.confirm != nil {
		return r.confirm(ctx, r.asked)
	}

	return nil
}

func job(passed bool) *Job {
	return &Job{Repository: named, Commit: testCommit, Exact: true, Passed: passed, Description: "in short"}
}

// posted calls Post and notes in the list of the hub when womm says where it posts.
func posted(ctx context.Context, stopNow <-chan struct{}, h *hub, r *tested, what *Job) *Result {
	return Post(ctx, stopNow, h, r, what, func(account string, repository github.KnownRepository) {
		h.asked = append(h.asked, "say "+account+" "+repository.String())
	})
}

const beforePosting = "account, repository, say octo-cat octo/app, repository"

func assertAsked(t *testing.T, h *hub, want string) {
	t.Helper()

	if got := strings.Join(h.asked, ", "); got != want {
		t.Errorf("womm asked %q, want %q", got, want)
	}
}

func assertResult(t *testing.T, got *Result, mark Mark, code int, text string) {
	t.Helper()

	if got.Mark != mark || got.Code() != code {
		t.Errorf("the result is %q with exit code %d, want %q and %d: %+v", got.Mark, got.Code(), mark, code, got)
	}

	if text == "" && got.Err != nil {
		t.Errorf("unexpected error: %v", got.Err)
	} else if text != "" && (got.Err == nil || !strings.Contains(got.Err.Error(), text)) {
		t.Errorf("the error is %v, want %q", got.Err, text)
	}
}

func TestMarked(t *testing.T) {
	t.Parallel()

	h, r := &hub{}, &tested{}
	result := posted(t.Context(), nil, h, r, job(true))
	assertResult(t, result, Marked, 0, "")
	assertAsked(t, h, beforePosting+", pass octo/app in short, sent")

	if r.asked != 1 || result.Account != "octo-cat" || result.Repository != known || result.Renamed || result.MaybeDone || result.Stopped != nil {
		t.Errorf("%d questions to the run, and %+v", r.asked, result)
	}

	// Nobody asks a run that did not pass whether it did.
	h, r = &hub{}, &tested{}
	result = posted(t.Context(), nil, h, r, job(false))
	assertResult(t, result, MarkedFailed, 1, "")
	assertAsked(t, h, beforePosting+", fail octo/app in short")

	if r.asked != 0 || result.Older != nil || result.OlderErr != nil {
		t.Errorf("%d questions to the run, and %+v", r.asked, result)
	}
}

func TestNothingIsAskedFor(t *testing.T) {
	t.Parallel()

	for passed, code := range map[bool]int{true: 0, false: 1} {
		h, r, what := &hub{}, &tested{}, job(passed)
		what.Exact = false
		assertResult(t, posted(t.Context(), nil, h, r, what), Behind, code, "")

		what = job(passed)
		what.Commit = strings.Repeat("0", 64)
		assertResult(t, posted(t.Context(), nil, h, r, what), Refused, map[bool]int{true: 3, false: 1}[passed], "SHA-256")

		if len(h.asked) != 0 || r.asked != 0 {
			t.Errorf("womm asked %q and the run %d times", h.asked, r.asked)
		}
	}
}

// Each step goes wrong alone, for a run that passed and for one that failed.
func TestSteps(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		hub       func() *hub
		mark      Mark
		text      string
		asked     string
		maybeDone bool
		// posts is set if womm came as far as posting.
		posts bool
		// twice is set if the name leads to two repositories, so that womm asks neither.
		twice bool
	}{
		"no login": {
			hub:  func() *hub { return &hub{account: func(context.Context) error { return errTest }} },
			mark: Refused, text: "test failure", asked: "account",
		},
		"bad token": {
			hub:  func() *hub { return &hub{account: func(context.Context) error { return apiError(github.BadToken) }} },
			mark: Refused, text: "does not accept the token", asked: "account",
		},
		"no answer": {
			hub:  func() *hub { return &hub{account: func(context.Context) error { return apiError(github.Unreachable) }} },
			mark: Unreachable, text: "could not be reached", asked: "account",
		},
		"no repository": {
			hub: func() *hub {
				return &hub{repository: func(context.Context, int) (github.KnownRepository, error) {
					return github.KnownRepository{}, apiError(github.NotFound)
				}}
			},
			mark: Refused, text: "cannot find", asked: "account, repository",
		},
		"no repository the second time": {
			hub: func() *hub {
				return &hub{repository: func(_ context.Context, times int) (github.KnownRepository, error) {
					if times == 1 {
						return known, nil
					}

					return github.KnownRepository{}, apiError(github.RateLimited)
				}}
			},
			mark: Unreachable, text: "no more requests", asked: beforePosting,
		},
		"another repository the second time": {
			hub: func() *hub {
				return &hub{repository: func(_ context.Context, times int) (github.KnownRepository, error) {
					return github.KnownRepository{Repository: named, ID: int64(6 + times)}, nil
				}}
			},
			mark: Refused, text: "led to two repositories", asked: beforePosting, twice: true,
		},
		"not posted": {
			hub:  func() *hub { return &hub{post: func(context.Context) error { return apiError(github.Refused) }} },
			mark: Refused, text: "GitHub refused", posts: true,
		},
		"not reached": {
			hub:  func() *hub { return &hub{post: func(context.Context) error { return apiError(github.Unreachable) }} },
			mark: Unreachable, text: "could not be reached", posts: true,
		},
		"answer lost": {
			hub: func() *hub {
				return &hub{post: func(context.Context) error { return errors.Join(apiError(github.Unreachable), github.ErrMaybeDone) }}
			},
			mark: Unknown, text: "look there", posts: true, maybeDone: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			asked, failed := test.asked, test.asked
			if test.posts {
				asked, failed = beforePosting+", pass octo/app in short, sent", beforePosting+", fail octo/app in short"
			}

			h := test.hub()
			result := posted(t.Context(), nil, h, &tested{}, job(true))
			assertResult(t, result, test.mark, 3, test.text)
			assertAsked(t, h, asked)

			if result.MaybeDone != test.maybeDone || result.Older != nil || result.OlderErr != nil || result.Renamed {
				t.Errorf("for a run that passed: %+v", result)
			}

			// After a failure womm looks for an older tick, once it knows the repository.
			known := strings.Contains(failed, "say") && !test.twice
			if account := result.Account; (account == "octo-cat") != (failed != "account") || account != "" && account != "octo-cat" || (result.Repository.ID != 0) != known {
				t.Errorf("posted by %q to %v", account, result.Repository)
			}

			if known {
				failed += ", status"
			}

			h = test.hub()
			result = posted(t.Context(), nil, h, &tested{}, job(false))
			assertResult(t, result, test.mark, 1, test.text)
			assertAsked(t, h, failed)

			if result.MaybeDone != test.maybeDone || result.Older != nil || (result.OlderErr == nil) != known {
				t.Errorf("for a run that failed: %+v", result)
			}
		})
	}
}

func TestRenamed(t *testing.T) {
	t.Parallel()

	for name, renamed := range map[string]bool{"Octo/App": false, "octo/other": true} {
		owner, short, _ := strings.Cut(name, "/")
		h := &hub{repository: func(context.Context, int) (github.KnownRepository, error) {
			return github.KnownRepository{Owner: owner, Name: short, ID: 7}, nil
		}}

		result := posted(t.Context(), nil, h, &tested{}, job(true))
		assertResult(t, result, Marked, 0, "")
		assertAsked(t, h, strings.ReplaceAll(beforePosting+", pass octo/app in short, sent", "octo/app", name))

		if result.Renamed != renamed {
			t.Errorf("%s: renamed is %t", name, result.Renamed)
		}
	}
}

// The name that womm posts to is the one that it got last.
func TestRenamedMeanwhile(t *testing.T) {
	t.Parallel()

	h := &hub{repository: func(_ context.Context, times int) (github.KnownRepository, error) {
		if times == 1 {
			return known, nil
		}

		return github.KnownRepository{Owner: "octo", Name: "other", ID: known.ID}, nil
	}}

	result := posted(t.Context(), nil, h, &tested{}, job(true))
	assertResult(t, result, Marked, 0, "")
	assertAsked(t, h, beforePosting+", pass octo/other in short, sent")

	if !result.Renamed {
		t.Error("the new name is not in the result")
	}
}

// The run is asked before every try, and its no ends the matter.
func TestNoFromTheRun(t *testing.T) {
	t.Parallel()

	lost := func(context.Context) error { return github.ErrMaybeDone }

	for name, test := range map[string]struct {
		no    error
		tries int
		mark  Mark
		asked string
	}{
		"pass gone at once":        {errGone, 1, PassGone, ", pass octo/app in short"},
		"another reason":           {errTest, 1, Refused, ", pass octo/app in short"},
		"pass gone after a try":    {errGone, 2, PassGone, ", pass octo/app in short, sent"},
		"another reason after one": {errTest, 2, Refused, ", pass octo/app in short, sent"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := &hub{post: lost, tries: test.tries}
			r := &tested{confirm: func(_ context.Context, times int) error {
				if times == test.tries {
					return test.no
				}

				return nil
			}}

			result := posted(t.Context(), nil, h, r, job(true))
			assertResult(t, result, test.mark, 3, "test failure")
			assertAsked(t, h, beforePosting+test.asked)

			// What the run says counts, and that GitHub may have it stands beside that.
			if result.MaybeDone != (test.tries > 1) || strings.Contains(result.Err.Error(), "look there") {
				t.Errorf("%+v", result)
			}
		})
	}
}

// Once womm is told to stop, that GitHub may have the tick counts for more than the no.
func TestStopAfterANo(t *testing.T) {
	t.Parallel()

	for _, no := range []error{errGone, errTest} {
		ctx, cancel := context.WithCancel(t.Context())
		h := &hub{post: func(context.Context) error { return github.ErrMaybeDone }, tries: 2}
		r := &tested{confirm: func(_ context.Context, times int) error {
			if times == 1 {
				return nil
			}

			cancel()

			return no
		}}

		result := posted(ctx, nil, h, r, job(true))
		assertResult(t, result, Unknown, 130, "")
		assertAsked(t, h, beforePosting+", pass octo/app in short, sent")

		if !result.MaybeDone || result.Stopped == nil {
			t.Errorf("%+v", result)
		}
	}
}

// A run that failed and could not say so looks for a tick that contradicts it.
func TestOlderTick(t *testing.T) {
	t.Parallel()

	for state, stands := range map[github.State]bool{
		github.StateSuccess: true, github.StateFailure: false, github.StatePending: false, github.StateError: false,
	} {
		older := &github.Status{ID: 5, State: state, Creator: "other", Description: "4 checks passed"}
		h := &hub{
			post:   func(context.Context) error { return apiError(github.NotAllowed) },
			status: func(context.Context) (*github.Status, error) { return older, nil },
		}

		result := posted(t.Context(), nil, h, &tested{}, job(false))
		assertResult(t, result, Refused, 1, "does not allow")

		if (result.Older == older) != stands || (result.Older != nil) != stands || result.OlderErr != nil {
			t.Errorf("%s: %+v", state, result)
		}
	}

	h := &hub{
		post:   func(context.Context) error { return apiError(github.Refused) },
		status: func(context.Context) (*github.Status, error) { return nil, errTest },
	}

	if result := posted(t.Context(), nil, h, &tested{}, job(false)); !errors.Is(result.OlderErr, errTest) || result.Older != nil || result.Code() != 1 {
		t.Errorf("%+v", result)
	}
}

// untilEnd is a request that ends only with the context, and then as the client says it.
func untilEnd(ctx context.Context) error {
	<-ctx.Done()

	return errors.Join(apiError(github.Unreachable), errors.New("womm was stopped while it asked GitHub"), context.Cause(ctx))
}

// The first signal comes at each step.
func TestStop(t *testing.T) {
	t.Parallel()

	reason := errors.New("test signal")

	for name, test := range map[string]struct {
		set   func(h *hub, r *tested, stop func())
		mark  Mark
		maybe bool
	}{
		"account": {func(h *hub, _ *tested, stop func()) {
			h.account = func(ctx context.Context) error { stop(); return untilEnd(ctx) }
		}, NotPosted, false},
		"repository": {func(h *hub, _ *tested, stop func()) {
			h.repository = func(ctx context.Context, _ int) (github.KnownRepository, error) {
				stop()

				return github.KnownRepository{}, untilEnd(ctx)
			}
		}, NotPosted, false},
		"a finished request": {func(h *hub, _ *tested, stop func()) {
			h.post = func(context.Context) error { stop(); return nil }
		}, Marked, false},
		"a refused request": {func(h *hub, _ *tested, stop func()) {
			h.post = func(context.Context) error { stop(); return apiError(github.Refused) }
		}, NotPosted, false},
		"a lost request": {func(h *hub, _ *tested, stop func()) {
			h.post = func(context.Context) error { stop(); return github.ErrMaybeDone }
		}, Unknown, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, passed := range []bool{true, false} {
				ctx, cancel := context.WithCancelCause(t.Context())
				h, r, want := &hub{}, &tested{}, test.mark
				test.set(h, r, func() { cancel(reason) })

				if want == Marked && !passed {
					want = MarkedFailed
				}

				result := posted(ctx, nil, h, r, job(passed))
				assertResult(t, result, want, 130, "")

				if !errors.Is(result.Stopped, reason) || result.MaybeDone != test.maybe || result.OlderErr != nil || slices.Contains(h.asked, "status") && result.Older != nil {
					t.Errorf("for a run that passed (%t): %+v", passed, result)
				}
			}
		})
	}

	// In the middle of a confirmation, whose error then says that womm was stopped.
	ctx, cancel := context.WithCancelCause(t.Context())
	r := &tested{confirm: func(context.Context, int) error {
		cancel(reason)

		return errors.Join(git.ErrStopped, reason)
	}}
	h := &hub{}
	assertResult(t, posted(ctx, nil, h, r, job(true)), NotPosted, 130, "")
	assertAsked(t, h, beforePosting+", pass octo/app in short")

	// Nothing is asked for here, but womm was stopped all the same.
	what := job(true)
	what.Exact = false
	assertResult(t, posted(ctx, nil, &hub{}, &tested{}, what), Behind, 130, "")
}

// A time that is over is no stop, neither womm's own nor that of the caller.
func TestTimeIsOver(t *testing.T) {
	t.Parallel()

	for name, set := range map[string]func(h *hub, r *tested){
		"account": func(h *hub, _ *tested) { h.account = untilEnd },
		"posting": func(h *hub, _ *tested) { h.post = untilEnd },
		"confirmation": func(_ *hub, r *tested) {
			r.confirm = func(ctx context.Context, _ int) error { <-ctx.Done(); return errors.Join(git.ErrStopped, ctx.Err()) }
		},
	} {
		for _, own := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				synctest.Test(t, func(t *testing.T) {
					ctx, want := t.Context(), limit

					if !own {
						want = time.Minute

						var cancel context.CancelFunc

						ctx, cancel = context.WithTimeout(ctx, want)
						defer cancel()
					}

					h, r, start := &hub{}, &tested{}, time.Now()
					set(h, r)

					result := posted(ctx, nil, h, r, job(true))
					assertResult(t, result, Unreachable, 3, "did not answer in time")

					if took := time.Since(start); took != want {
						t.Errorf("womm waited for %s, want %s", took, want)
					}

					if result.Stopped != nil || strings.Contains(result.Err.Error(), "stopped") || run.ExitCode(result.Err) == run.ExitInterrupted {
						t.Errorf("the end of the time reads as a stop: %v", result.Err)
					}
				})
			})
		}
	}

	synctest.Test(t, func(t *testing.T) {
		// What GitHub said last is part of the message.
		h := &hub{post: func(ctx context.Context) error { <-ctx.Done(); return apiError(github.RateLimited) }}
		assertResult(t, posted(t.Context(), nil, h, &tested{}, job(true)), Unreachable, 3, "no more requests")
	})

	synctest.Test(t, func(t *testing.T) {
		// Without time left, womm asks for nothing more.
		h := &hub{post: func(ctx context.Context) error { return errors.Join(untilEnd(ctx), github.ErrMaybeDone) }}
		result := posted(t.Context(), nil, h, &tested{}, job(false))
		assertResult(t, result, Unknown, 1, "did not answer in time")
		assertAsked(t, h, beforePosting+", fail octo/app in short")

		if !result.MaybeDone || !errors.Is(result.OlderErr, errLate) {
			t.Errorf("%+v", result)
		}

		h = &hub{
			post:   func(context.Context) error { return apiError(github.Refused) },
			status: func(ctx context.Context) (*github.Status, error) { return nil, untilEnd(ctx) },
		}

		result = posted(t.Context(), nil, h, &tested{}, job(false))
		assertResult(t, result, Refused, 1, "GitHub refused")

		if !errors.Is(result.OlderErr, errLate) || strings.Contains(result.OlderErr.Error(), "stopped") {
			t.Errorf("%+v", result)
		}

		// What the run has said counts more than the time.
		r := &tested{confirm: func(ctx context.Context, _ int) error { <-ctx.Done(); return errGone }}
		assertResult(t, posted(t.Context(), nil, &hub{}, r, job(true)), PassGone, 3, "test failure")
	})
}

// After the second signal Post is back at once, even if GitHub never answers.
func TestStopNow(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		set    func(h *hub, wait func())
		mark   Mark
		passed bool
	}{
		"account": {func(h *hub, wait func()) { h.account = func(context.Context) error { wait(); return nil } }, NotPosted, true},
		"repository": {func(h *hub, wait func()) {
			h.repository = func(_ context.Context, times int) (github.KnownRepository, error) {
				if times == 2 {
					wait()
				}

				return known, nil
			}
		}, NotPosted, false},
		"posting":      {func(h *hub, wait func()) { h.post = func(context.Context) error { wait(); return nil } }, Unknown, true},
		"posting that": {func(h *hub, wait func()) { h.post = func(context.Context) error { wait(); return nil } }, Unknown, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				stopNow, answer, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
				h, r := &hub{tries: 2}, &tested{}

				test.set(h, func() { <-answer })

				var result *Result

				go func() {
					defer close(over)

					result = posted(ctx, stopNow, h, r, job(test.passed))
				}()

				synctest.Wait()
				cancel()
				synctest.Wait()

				select {
				case <-over:
					t.Fatal("the first signal alone ended the wait")
				default:
				}

				close(stopNow)
				<-over
				assertResult(t, result, test.mark, 130, "")

				if result.MaybeDone != (test.mark == Unknown) || result.Stopped == nil {
					t.Errorf("%+v", result)
				}

				// GitHub answers after all, and neither say nor the run hears of it.
				asked, before := r.asked, strings.Join(h.asked, ", ")
				close(answer)
				synctest.Wait()

				after := strings.Join(h.asked, ", ")
				if more := strings.TrimPrefix(after, before); r.asked != asked || strings.Contains(more, "say") || strings.Contains(more, "sent") || strings.Contains(more, "fail") {
					t.Errorf("womm went on from %q to %q, with %d questions to the run", before, after, r.asked-asked)
				}
			})
		})
	}
}

// The run gives its lock back after Post, so no confirmation may still go on then.
func TestStopNowWaitsForAConfirmation(t *testing.T) {
	t.Parallel()

	// The last confirmation says no. After an earlier try GitHub may have the tick.
	for tries, mark := range map[int]Mark{1: NotPosted, 2: Unknown} {
		synctest.Test(t, func(t *testing.T) { stopWhileConfirming(t, tries, mark) })
	}
}

func stopWhileConfirming(t *testing.T, tries int, mark Mark) {
	t.Helper()

	stopNow, confirmed, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
	h, r := &hub{tries: tries}, &tested{confirm: func(_ context.Context, times int) error {
		if times < tries {
			return nil
		}

		<-confirmed

		return errTest
	}}

	var result *Result

	go func() {
		defer close(over)

		result = posted(t.Context(), stopNow, h, r, job(true))
	}()

	synctest.Wait()
	close(stopNow)
	synctest.Wait()

	select {
	case <-over:
		t.Fatal("Post did not wait for the confirmation")
	default:
	}

	close(confirmed)
	<-over
	assertResult(t, result, mark, 130, "")
}

// The channel alone is closed, and the confirmation hears of it.
func TestStopNowEndsAConfirmation(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		stopNow := make(chan struct{})
		r := &tested{confirm: func(ctx context.Context, _ int) error {
			close(stopNow)
			<-ctx.Done()

			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Errorf("the confirmation ended only with %v", ctx.Err())
			}

			return errTest
		}}

		assertResult(t, posted(t.Context(), stopNow, &hub{}, r, job(true)), NotPosted, 130, "")
	})
}
