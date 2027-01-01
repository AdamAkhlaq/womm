package marking

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AdamAkhlaq/womm/internal/comment"
	"github.com/AdamAkhlaq/womm/internal/github"
)

// talk is a GitHub with pull requests 42, 57 and 60, and the words of a run.
type talk struct {
	// hub answers and notes the questions that Post has too.
	hub

	pulls   func(ctx context.Context) ([]int64, bool, error)
	comment func(ctx context.Context, number int64) error
	prepare func() error
	write   func() (string, error)
	// texts has what womm sent, by number.
	texts map[int64]string
}

func (h *talk) PullRequests(ctx context.Context, repository github.KnownRepository, commit string) (numbers []int64, all bool, err error) {
	h.asked = append(h.asked, "pulls")

	if repository.ID != known.ID || commit != testCommit {
		return nil, false, errors.New("another repository or commit")
	}

	if h.pulls != nil {
		return h.pulls(ctx)
	}

	return []int64{60, 57, 42}, true, nil
}

func (h *talk) Comment(ctx context.Context, repository github.KnownRepository, number int64, text string) error {
	h.asked = append(h.asked, fmt.Sprintf("comment %s %d", repository, number))

	if h.texts == nil {
		h.texts = map[int64]string{}
	}

	h.texts[number] = text

	if h.comment != nil {
		return h.comment(ctx, number)
	}

	return nil
}

// commented calls Comment and notes in the list of the hub what it calls.
func commented(ctx context.Context, stopNow <-chan struct{}, h *talk, marked *Result) *Comments {
	what := job(true)
	what.Exact = marked == nil || marked.Mark != Behind

	return Comment(ctx, stopNow, h, what, marked, &Words{
		Prepare: func(account string) (func() (string, error), error) {
			h.asked = append(h.asked, "prepare "+account)

			if h.prepare != nil {
				if err := h.prepare(); err != nil {
					return nil, err
				}
			}

			return func() (string, error) {
				if h.write != nil {
					return h.write()
				}

				return "the text", nil
			}, nil
		},
		Say: func(account string, repository github.KnownRepository) {
			h.asked = append(h.asked, "say "+account+" "+repository.String())
		},
	})
}

func marked() *Result { return &Result{Mark: Marked, Account: "octo-cat", Repository: known} }

// inShort gives each pull request with what became of it.
func inShort(result *Comments) string {
	var all []string
	for _, one := range result.PullRequests {
		all = append(all, fmt.Sprintf("%d %s", one.Number, one.State))
	}

	return strings.Join(all, ", ")
}

func assertComments(t *testing.T, got *Comments, want, text string) {
	t.Helper()

	if inShort(got) != want {
		t.Errorf("the comments are %q, want %q", inShort(got), want)
	}

	for _, one := range got.PullRequests {
		if (one.State == Commented || one.State == NotTried) && one.Err != nil {
			t.Errorf("the pull request %d is %s with the error %v", one.Number, one.State, one.Err)
		}
	}

	if text == "" && got.Err != nil {
		t.Errorf("unexpected error: %v", got.Err)
	} else if text != "" && (got.Err == nil || !strings.Contains(got.Err.Error(), text)) {
		t.Errorf("the error is %v, want %q", got.Err, text)
	}
}

const (
	beforeCommenting = "account, pulls, prepare octo-cat, repository"
	allCommented     = ", comment octo/app 60, comment octo/app 57, comment octo/app 42"
	noneTried        = "60 not tried, 57 not tried, 42 not tried"
)

func assertWhere(t *testing.T, got *Comments, account string, repository github.KnownRepository, renamed bool) {
	t.Helper()

	if got.Account != account || got.Repository != repository || got.Renamed != renamed {
		t.Errorf("%q writes to %+v (renamed: %t), want %q and %+v (%t)", got.Account, got.Repository, got.Renamed, account, repository, renamed)
	}
}

func TestComments(t *testing.T) {
	t.Parallel()

	const all = "60 commented, 57 commented, 42 commented"

	h := &talk{}
	result := commented(t.Context(), nil, h, marked())
	assertComments(t, result, all, "")
	assertAsked(t, &h.hub, beforeCommenting+allCommented)

	if h.texts[42] != "the text" || result.Incomplete || result.TextErr != nil || result.Stopped != nil {
		t.Errorf("%+v with %v", result, h.texts)
	}

	// Nobody has said yet who posts.
	h = &talk{}
	result = commented(t.Context(), nil, h, &Result{Mark: Behind})
	assertComments(t, result, all, "")
	assertWhere(t, result, "octo-cat", known, false)
	assertAsked(t, &h.hub, "account, repository, pulls, prepare octo-cat, say octo-cat octo/app, repository"+allCommented)

	h = &talk{pulls: func(context.Context) ([]int64, bool, error) { return []int64{42}, false, nil }}
	if result = commented(t.Context(), nil, h, marked()); !result.Incomplete {
		t.Error("nobody hears that the list is not complete")
	}

	assertComments(t, result, "42 commented", "")

	h = &talk{pulls: func(context.Context) ([]int64, bool, error) { return nil, true, nil }}
	result = commented(t.Context(), nil, h, &Result{Mark: Behind})
	assertComments(t, result, "", "")
	assertAsked(t, &h.hub, "account, repository, pulls")

	if result.PullRequests == nil {
		t.Error("that there are none reads as if womm had not looked")
	}
}

// What became of the mark says whether there is any use in a comment.
func TestCommentAfterTheMark(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(*Result)
		want   string
	}{
		"failed":    {func(r *Result) { r.Mark = MarkedFailed }, ""},
		"pass gone": {func(r *Result) { r.Mark, r.Err = PassGone, errGone }, ""},
		"refused":   {func(r *Result) { r.Mark, r.Err = Refused, apiError(github.NotAllowed) }, ""},
		"unknown":   {func(r *Result) { r.Mark, r.Err, r.MaybeDone = Unknown, apiError(github.BadAnswer), true }, ""},
		"unknown, and lost": {func(r *Result) {
			r.Mark, r.Err = Unknown, errors.Join(apiError(github.Unreachable), github.ErrMaybeDone)
		}, "takes no requests from it now or does not answer"},
		"unknown, and late": {func(r *Result) { r.Mark, r.Err = Unknown, errLate }, "takes no requests from it now or does not answer"},
		"bad token":         {func(r *Result) { r.Mark, r.Err = Refused, apiError(github.BadToken) }, "takes no requests from it now or does not answer"},
		"rate limited":      {func(r *Result) { r.Mark, r.Err = Refused, apiError(github.RateLimited) }, "takes no requests from it now or does not answer"},
		"unreachable":       {func(r *Result) { r.Mark = Unreachable }, "takes no requests from it now or does not answer"},
		"no login":          {func(r *Result) { r.Mark, r.Account, r.Repository = Refused, "", github.KnownRepository{} }, "could not find out which account"},
		"no account":        {func(r *Result) { r.Mark, r.Account = Refused, "" }, "could not find out which account"},
		"two repositories":  {func(r *Result) { r.Mark, r.Repository = Refused, github.KnownRepository{} }, "does not know which repository"},
		"no older tick seen": {func(r *Result) {
			r.Mark, r.Err, r.OlderErr = Refused, apiError(github.Refused), apiError(github.RateLimited)
		}, "takes no requests from it now or does not answer"},
	} {
		h, before := &talk{}, marked()
		test.change(before)

		result := commented(t.Context(), nil, h, before)
		if test.want == "" {
			assertComments(t, result, "60 commented, 57 commented, 42 commented", "")
		} else {
			assertComments(t, result, "", test.want)
			assertAsked(t, &h.hub, "")
		}

		if t.Failed() {
			t.Fatal(name)
		}
	}

	assertComments(t, commented(t.Context(), nil, &talk{}, nil), "", "fault in womm")

	h, before := &talk{}, marked()
	before.Stopped = errTest

	if result := commented(t.Context(), nil, h, before); !errors.Is(result.Stopped, errTest) || result.Err != nil || len(h.asked) != 0 {
		t.Errorf("after a stop: %+v, and womm asked %q", result, h.asked)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if result := commented(ctx, nil, h, marked()); result.Stopped == nil || result.Err != nil || len(h.asked) != 0 {
		t.Errorf("stopped before it: %+v, and womm asked %q", result, h.asked)
	}

	what := &Job{Repository: named, Commit: testCommit + "012345678901234567890123"}
	assertComments(t, Comment(t.Context(), nil, h, what, &Result{Mark: Behind}, nil), "", "SHA-256")
	assertAsked(t, &h.hub, "")
}

// Each step fails alone, and no step after it is done.
func TestCommentSteps(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		set               func(h *talk)
		asked, want, text string
	}{
		"account": {func(h *talk) { h.account = func(context.Context) error { return errTest } }, "account", "", "test failure"},
		"list": {func(h *talk) {
			h.pulls = func(context.Context) ([]int64, bool, error) { return nil, false, errTest }
		}, "account, pulls", "", "test failure"},
		"repository": {func(h *talk) {
			h.repository = func(context.Context, int) (github.KnownRepository, error) { return github.KnownRepository{}, errTest }
		}, beforeCommenting, noneTried, "test failure"},
		"another repository": {func(h *talk) {
			h.repository = func(context.Context, int) (github.KnownRepository, error) {
				return github.KnownRepository{Repository: named, ID: 8}, nil
			}
		}, beforeCommenting, noneTried, "two repositories"},
	} {
		h := &talk{}
		test.set(h)
		result := commented(t.Context(), nil, h, marked())
		assertComments(t, result, test.want, test.text)
		assertAsked(t, &h.hub, test.asked)

		if t.Failed() {
			t.Fatal(name)
		}

		if result.PullRequests == nil != (test.want == "") {
			t.Errorf("%s: whether womm looked is not clear: %+v", name, result)
		}
	}

	// The mark has neither behind the base, so the user hears of them from here.
	nowhere := github.KnownRepository{}
	moved := github.KnownRepository{Owner: "octo", Name: "new", ID: known.ID}

	for name, test := range map[string]struct {
		account    error
		repository func(times int) (github.KnownRepository, error)
		who        string
		want       github.KnownRepository
		renamed    bool
	}{
		"no account":    {errTest, nil, "", nowhere, false},
		"no repository": {nil, func(int) (github.KnownRepository, error) { return nowhere, errTest }, "octo-cat", nowhere, false},
		"renamed":       {nil, func(int) (github.KnownRepository, error) { return moved, nil }, "octo-cat", moved, true},
		"renamed meanwhile": {nil, func(times int) (github.KnownRepository, error) {
			return []github.KnownRepository{known, moved}[times-1], nil
		}, "octo-cat", moved, true},
		"two repositories": {nil, func(times int) (github.KnownRepository, error) {
			return github.KnownRepository{Owner: "octo", Name: "app", ID: known.ID + int64(times) - 1}, nil
		}, "octo-cat", nowhere, false},
	} {
		h := &talk{pulls: func(context.Context) ([]int64, bool, error) { return []int64{42}, true, nil }}
		h.account = func(context.Context) error { return test.account }

		if test.repository != nil {
			h.repository = func(_ context.Context, times int) (github.KnownRepository, error) { return test.repository(times) }
		}

		t.Log(name)
		assertWhere(t, commented(t.Context(), nil, h, &Result{Mark: Behind}), test.who, test.want, test.renamed)
	}

	// The name has changed, and it is the same repository.
	h := &talk{}
	h.repository = func(context.Context, int) (github.KnownRepository, error) {
		return github.KnownRepository{Owner: "octo", Name: "new", ID: 7}, nil
	}

	commented(t.Context(), nil, h, marked())
	assertAsked(t, &h.hub, beforeCommenting+strings.ReplaceAll(allCommented, "octo/app", "octo/new"))
}

// One that fails keeps womm from the others only if they would fail too.
func TestCommentThatFails(t *testing.T) {
	t.Parallel()

	for err, want := range map[error]string{
		apiError(github.NotAllowed): "60 commented, 57 failed, 42 commented",
		apiError(github.NotFound):   "60 commented, 57 failed, 42 commented",
		apiError(github.Refused):    "60 commented, 57 failed, 42 commented",
		errTest:                     "60 commented, 57 failed, 42 commented",
		errors.Join(apiError(github.BadAnswer), github.ErrMaybeDone):           "60 commented, 57 unknown, 42 commented",
		apiError(github.BadToken):                                              "60 commented, 57 failed, 42 not tried",
		apiError(github.RateLimited):                                           "60 commented, 57 failed, 42 not tried",
		apiError(github.Unreachable):                                           "60 commented, 57 failed, 42 not tried",
		fmt.Errorf("%w %w", apiError(github.Unreachable), github.ErrMaybeDone): "60 commented, 57 unknown, 42 not tried",
	} {
		h := &talk{comment: func(_ context.Context, number int64) error {
			if number == 57 {
				return err
			}

			return nil
		}}

		result := commented(t.Context(), nil, h, marked())
		assertComments(t, result, want, "")

		if !errors.Is(result.PullRequests[1].Err, err) || result.PullRequests[0].Err != nil || result.PullRequests[2].Err != nil {
			t.Errorf("%v: %+v", err, result.PullRequests)
		}
	}
}

// An older comment must not go on as if it were about this run.
func TestCommentWithoutAText(t *testing.T) {
	t.Parallel()

	for name, h := range map[string]*talk{
		"prepare": {prepare: func() error { return errTest }},
		"write":   {write: func() (string, error) { return "half of it", errTest }},
		// Without these, Go would end womm with an exit code of its own.
		"prepare panics": {prepare: func() error { panic(errTest) }},
		"write panics":   {write: func() (string, error) { panic(errTest) }},
	} {
		before := marked()
		result := commented(t.Context(), nil, h, before)
		assertComments(t, result, "60 commented, 57 commented, 42 commented", "")

		if *before != *marked() {
			t.Errorf("%s: the mark is now %+v", name, before)
		}

		if result.TextErr == nil || !strings.Contains(result.TextErr.Error(), errTest.Error()) || h.texts[42] != comment.Missing(testCommit) {
			t.Errorf("%s: %v, and womm wrote %q", name, result.TextErr, h.texts[42])
		}
	}
}

// steps waits at each step in turn until GitHub, or the run, goes on.
var steps = map[string]struct {
	set func(h *talk, wait func(ctx context.Context) error)
	// The first is after a first signal, and the second after a second one.
	stopped, left string
}{
	"account": {func(h *talk, wait func(context.Context) error) { h.account = wait }, "", ""},
	"first repository": {func(h *talk, wait func(context.Context) error) {
		h.repository = func(ctx context.Context, times int) (github.KnownRepository, error) {
			if times == 1 {
				return known, wait(ctx)
			}

			return known, nil
		}
	}, "", ""},
	"list": {func(h *talk, wait func(context.Context) error) {
		h.pulls = func(ctx context.Context) ([]int64, bool, error) { return []int64{60, 57, 42}, true, wait(ctx) }
	}, "", ""},
	"text": {func(h *talk, wait func(context.Context) error) {
		h.write = func() (string, error) { return "the text", wait(context.Background()) }
	}, noneTried, noneTried},
	"repository": {func(h *talk, wait func(context.Context) error) {
		h.repository = func(ctx context.Context, times int) (github.KnownRepository, error) {
			if times == 2 {
				return known, wait(ctx)
			}

			return known, nil
		}
	}, noneTried, noneTried},
	"comment": {func(h *talk, wait func(context.Context) error) {
		h.comment = func(ctx context.Context, number int64) error {
			if number == 57 {
				return wait(ctx)
			}

			return nil
		}
	}, "60 commented, 57 not tried, 42 not tried", "60 commented, 57 unknown, 42 not tried"},
}

// The first signal comes at each step, and then the time is over at each.
func TestCommentIsStopped(t *testing.T) {
	t.Parallel()

	for name, step := range steps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				answer := make(chan struct{})
				h := &talk{}

				step.set(h, func(ctx context.Context) error {
					cancel(errTest)

					select {
					case <-ctx.Done():
						return context.Cause(ctx)
					case <-answer:
						return nil
					}
				})

				result := commented(ctx, nil, h, &Result{Mark: Behind})
				assertComments(t, result, step.stopped, "")

				if !errors.Is(result.Stopped, errTest) {
					t.Errorf("the stop is %v", result.Stopped)
				}

				close(answer)

				start := time.Now()
				h = &talk{}
				again := make(chan struct{})

				step.set(h, func(ctx context.Context) error {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-again:
						return nil
					}
				})

				result = commented(t.Context(), nil, h, &Result{Mark: Behind})
				assertComments(t, result, step.stopped, "did not answer in time")

				if result.Stopped != nil || time.Since(start) != commentLimit {
					t.Errorf("after %s: %+v", time.Since(start), result)
				}

				close(again)
			})
		})
	}
}

// A second signal can come just when GitHub answers. The race detector notices it if Comment
// reads what is still being written.
func TestCommentEndsWithAnAnswer(t *testing.T) {
	t.Parallel()

	for range 50 {
		for _, last := range []string{"account", "first repository", "repository", "comment"} {
			h, stopNow := &talk{}, make(chan struct{})

			steps[last].set(h, func(context.Context) error { close(stopNow); return nil })

			if result := commented(t.Context(), stopNow, h, &Result{Mark: Behind}); result.Stopped == nil {
				t.Errorf("%s: %+v", last, result)
			}
		}
	}
}

// The signal comes just when the text is ready, and then nobody may hear who posts.
func TestStopWithTheText(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	h := &talk{write: func() (string, error) { cancel(); return "the text", nil }}
	assertComments(t, commented(ctx, nil, h, &Result{Mark: Behind}), noneTried, "")
	assertAsked(t, &h.hub, "account, repository, pulls, prepare octo-cat")

	synctest.Test(t, func(t *testing.T) {
		// The time is over at the last of them, before anything was sent.
		h := &talk{
			pulls:   func(context.Context) ([]int64, bool, error) { return []int64{42}, true, nil },
			comment: func(ctx context.Context, _ int64) error { return untilEnd(ctx) },
		}
		assertComments(t, commented(t.Context(), nil, h, marked()), "42 not tried", "did not answer in time")
	})
}

// The client says that womm was stopped, also if only the time was over.
func TestCommentIsLate(t *testing.T) {
	t.Parallel()

	const late = "GitHub did not answer in time, so womm gave up. Run womm again"

	refused := &github.APIError{Reason: github.BadAnswer, Status: 502}
	broken := func(ctx context.Context) error {
		return fmt.Errorf("could not look: womm was stopped while it asked GitHub: %w", context.Cause(ctx))
	}

	for name, test := range map[string]struct {
		answer      func(ctx context.Context) error
		state, text string
		unknown     bool
	}{
		"an answer was lost": {func(ctx context.Context) error { return fmt.Errorf("%w. %w", broken(ctx), github.ErrMaybeDone) }, "42 unknown", late + ". " + github.ErrMaybeDone.Error(), true},
		"refused, and late":  {func(ctx context.Context) error { return fmt.Errorf("%w. %w", refused, broken(ctx)) }, "42 failed", late + ". The last answer was: " + refused.Error(), false},
		"refused at the end": {func(context.Context) error { return refused }, "42 failed", refused.Error(), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				result := commented(t.Context(), nil, &talk{
					pulls:   func(context.Context) ([]int64, bool, error) { return []int64{42}, true, nil },
					comment: func(ctx context.Context, _ int64) error { <-ctx.Done(); return test.answer(ctx) },
				}, marked())
				assertComments(t, result, test.state, "")

				if err := result.PullRequests[0].Err; err == nil || err.Error() != test.text || errors.Is(err, github.ErrMaybeDone) != test.unknown || result.Stopped != nil {
					t.Errorf("the error is %v and the stop %v, want %q", err, result.Stopped, test.text)
				}
			})
		})
	}

	t.Log("a stop")

	ctx, cancel := context.WithCancelCause(t.Context())
	result := commented(ctx, nil, &talk{comment: func(ctx context.Context, _ int64) error {
		cancel(errTest)

		return fmt.Errorf("%w. %w", broken(ctx), github.ErrMaybeDone)
	}}, marked())

	if err := result.PullRequests[0].Err; !errors.Is(err, errTest) || !errors.Is(err, github.ErrMaybeDone) {
		t.Errorf("the error is %v, want the one of the client", err)
	}
}

// A request that writes is finished after the first signal, and no other begins.
func TestCommentIsFinished(t *testing.T) {
	t.Parallel()

	for err, want := range map[error]string{
		nil:                 "60 commented, 57 not tried, 42 not tried",
		github.ErrMaybeDone: "60 unknown, 57 not tried, 42 not tried",
		&github.APIError{Reason: github.NotFound, Status: 404}: "60 failed, 57 not tried, 42 not tried",
		// Nothing was sent.
		apiError(github.Unreachable): noneTried,
	} {
		ctx, cancel := context.WithCancelCause(t.Context())
		h := &talk{comment: func(context.Context, int64) error { cancel(errTest); return err }}

		result := commented(ctx, nil, h, marked())
		assertComments(t, result, want, "")
		assertAsked(t, &h.hub, beforeCommenting+", comment octo/app 60")

		if !errors.Is(result.Stopped, errTest) {
			t.Errorf("the stop is %v", result.Stopped)
		}
	}

	// All was done before the signal came.
	ctx, cancel := context.WithCancel(t.Context())
	h := &talk{comment: func(_ context.Context, number int64) error {
		if number == 42 {
			cancel()
		}

		return nil
	}}
	result := commented(ctx, nil, h, marked())
	assertComments(t, result, "60 commented, 57 commented, 42 commented", "")

	if result.Stopped == nil {
		t.Error("nobody hears of the stop")
	}
}

// After the second signal Comment is back at once, and what goes on behind it does nothing.
func TestCommentIsLeft(t *testing.T) {
	t.Parallel()

	for name, step := range steps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				stopNow, answer := make(chan struct{}), make(chan struct{})
				h := &talk{}

				step.set(h, func(context.Context) error {
					close(stopNow)
					<-answer

					return nil
				})

				result := commented(t.Context(), stopNow, h, &Result{Mark: Behind})
				assertComments(t, result, step.left, "")

				if result.Stopped == nil {
					t.Error("nobody hears of the stop")
				}

				synctest.Wait()

				before := slices.Clone(h.asked)

				close(answer)
				synctest.Wait()

				more := strings.Join(h.asked[len(before):], ", ")
				if strings.Contains(more, "comment") || strings.Contains(more, "say") || strings.Contains(more, "prepare") || inShort(result) != step.left {
					t.Errorf("womm went on with %q, and the result is now %q", more, inShort(result))
				}
			})
		})
	}
}

// The run lets go of its secrets after Comment, so Prepare may not go on then.
func TestStopWaitsForPrepare(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		stopNow, prepared, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
		h := &talk{prepare: func() error { <-prepared; return nil }}

		go func() {
			defer close(over)

			assertComments(t, commented(t.Context(), stopNow, h, marked()), noneTried, "")
		}()

		synctest.Wait()
		close(stopNow)
		synctest.Wait()

		select {
		case <-over:
			t.Error("Comment did not wait")
		default:
		}

		close(prepared)
		<-over
	})
}
