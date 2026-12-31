package github

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

// limited is a context with a deadline on the clock of a test. It ends when over is
// closed, and not by itself.
type limited struct {
	context.Context //nolint:containedctx // It is one.

	deadline time.Time
	over     chan struct{}
}

func (l *limited) Deadline() (time.Time, bool) { return l.deadline, true }
func (l *limited) Done() <-chan struct{}       { return l.over }

func (l *limited) Err() error {
	select {
	case <-l.over:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// within returns a context that has some time left on a clock. Go looks at a deadline
// too, so the clock is set to a time that is far ahead.
func within(t *testing.T, fake *clock, left time.Duration) *limited {
	t.Helper()

	fake.time = time.Now().Add(24 * time.Hour)

	return &limited{t.Context(), fake.time.Add(left), make(chan struct{})}
}

// readers are the calls that only read, with the path that each asks for.
var readers = map[string]struct {
	path string
	ask  func(ctx context.Context, client *Client) error
}{
	"Account": {"/user", func(ctx context.Context, client *Client) error {
		_, err := client.Account(ctx)

		return err
	}},
	"Repository": {"/repos/octo/app", func(ctx context.Context, client *Client) error {
		_, err := client.Repository(ctx, testRepository.Repository)

		return err
	}},
	"Status": {statusesPath, func(ctx context.Context, client *Client) error {
		_, err := client.Status(ctx, testRepository, testCommit)

		return err
	}},
	"PullRequests": {"/repos/octo/app/pulls", func(ctx context.Context, client *Client) error {
		_, _, err := client.PullRequests(ctx, testRepository, testCommit)

		return err
	}},
}

func TestReadWithDeadline(t *testing.T) {
	t.Parallel()

	for name, reader := range readers {
		for _, test := range []struct {
			name   string
			left   time.Duration
			answer http.HandlerFunc
			waits  []time.Duration
			reason Reason
			says   string
		}{
			{"no time for the next wait", 20 * time.Second, githubtest.Gone, seconds(1, 2, 4, 8), Unreachable, "GitHub could not be reached. Try again later, and see https://www.githubstatus.com (the connection ended too early)"},
			{"no time for one wait", time.Second, githubtest.Answer(500, ""), nil, Unreachable, "GitHub has a fault"},
			{"a rate limit that ends later", 20 * time.Second, githubtest.Answer(429, "", "Retry-After", "30"), nil, RateLimited, "GitHub takes no more requests"},
			{"a deadline after the minute", 2 * time.Minute, githubtest.Gone, seconds(1, 2, 4, 8, 16), Unreachable, "GitHub could not be reached"},
		} {
			t.Run(name+", "+test.name, func(t *testing.T) {
				t.Parallel()

				server := githubtest.New(t)
				server.Handle(http.MethodGet, reader.path, test.answer)
				client, fake := testClient(t, server.Address)

				err := reader.ask(within(t, fake, test.left), client)
				assertFailure(t, err, test.reason, test.says)

				if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "no more time") {
					t.Errorf("%v says that the time was over", err)
				}

				if !slices.Equal(fake.waits, test.waits) || len(server.Requests()) != len(test.waits)+1 {
					t.Errorf("%d requests and waits of %v, want waits of %v", len(server.Requests()), fake.waits, test.waits)
				}
			})
		}

		t.Run(name+", the time is over during a request", func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			client, fake := testClient(t, server.Address)
			ctx := within(t, fake, 20*time.Second)

			server.Handle(http.MethodGet, reader.path, func(writer http.ResponseWriter, request *http.Request) {
				close(ctx.over)
				githubtest.Hang(writer, request)
			})

			err := reader.ask(ctx, client)
			assertFailure(t, err, Unreachable, "(it took too long to answer). womm had no more time to ask GitHub: context deadline exceeded")

			if !errors.Is(err, context.DeadlineExceeded) || len(server.Requests()) != 1 {
				t.Errorf("%v after %d requests", err, len(server.Requests()))
			}
		})

		t.Run(name+", the time is over before a request", func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			client, fake := testClient(t, server.Address)
			ctx := within(t, fake, 20*time.Second)
			close(ctx.over)

			err := reader.ask(ctx, client)
			if _, blamed := errors.AsType[*APIError](err); blamed || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "womm had no more time to ask GitHub") || len(server.Requests()) != 0 {
				t.Errorf("%v after %d requests", err, len(server.Requests()))
			}
		})
	}
}

func TestAnswerAtTheDeadline(t *testing.T) {
	t.Parallel()

	for name, reader := range readers {
		// What GitHub said before the end is not lost, although it never says all of it.
		t.Run(name+", a refusal without an end", func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			client, fake := testClient(t, server.Address)
			ctx := within(t, fake, 20*time.Second)

			server.Handle(http.MethodGet, reader.path, func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(http.StatusNotFound)

				if err := http.NewResponseController(writer).Flush(); err != nil {
					t.Error(err)
				}

				githubtest.Hang(writer, request)
			})

			next := client.http.Transport
			client.http.Transport = roundTrip(func(request *http.Request) (*http.Response, error) {
				defer close(ctx.over)

				return next.RoundTrip(request)
			})

			err := reader.ask(ctx, client)
			assertFailure(t, err, NotFound, "(HTTP status 404). womm had no more time to ask GitHub: context deadline exceeded")

			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%v does not wrap the reason of the context", err)
			}
		})

		t.Run(name+", a good answer", func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			server.SetAccount(*octo)
			server.AddRepository(7, "octo/app")
			server.AddCommit(7, testCommit)
			client, fake := testClient(t, server.Address)
			ctx := within(t, fake, 20*time.Second)

			next := client.http.Transport
			client.http.Transport = roundTrip(func(request *http.Request) (*http.Response, error) {
				response, err := next.RoundTrip(request)
				if err != nil {
					return nil, err
				}

				whole, err := io.ReadAll(response.Body)
				response.Body = io.NopCloser(bytes.NewReader(whole))

				close(ctx.over)

				return response, err
			})

			err := reader.ask(ctx, client)
			if _, blamed := errors.AsType[*APIError](err); blamed || !errors.Is(err, context.DeadlineExceeded) || len(server.Requests()) != 1 {
				t.Errorf("%v after %d requests, want that the time is over", err, len(server.Requests()))
			}
		})
	}
}

// What writes keeps its minute, and so do the looks and the search of a comment.
func TestWriteWithDeadline(t *testing.T) {
	t.Parallel()

	const left = 10 * time.Second

	fault := githubtest.Answer(500, "")

	for _, state := range []State{StateSuccess, StateFailure} {
		server, client, fake := posting(t)
		server.Handle(http.MethodPost, postPath, fault)

		var err error
		if state == StateSuccess {
			err = client.Pass(within(t, fake, left), testRepository, testCommit, "", func(context.Context) error { return nil })
		} else {
			err = client.Fail(within(t, fake, left), testRepository, testCommit, "")
		}

		assertFailure(t, err, Unreachable, maybeDone)

		if got := asked(t, server); !slices.Equal(got, slices.Repeat([]string{"look", "post"}, 6)) || !slices.Equal(fake.waits, seconds(1, 2, 4, 8, 16)) {
			t.Errorf("%s: asked %q after waiting %v", state, got, fake.waits)
		}
	}

	// The look waits for longer than the caller has.
	server, client, fake := posting(t)
	server.Handle(http.MethodPost, postPath, githubtest.Gone, server.Known)
	server.Handle(http.MethodGet, statusesPath, []http.HandlerFunc{server.Known, githubtest.Answer(429, "", "Retry-After", "30"), server.Known}...)

	if err := client.Fail(within(t, fake, left), testRepository, testCommit, ""); err != nil || !slices.Equal(fake.waits, seconds(1, 30)) {
		t.Errorf("%v after waiting %v", err, fake.waits)
	}

	for _, test := range []struct {
		name          string
		method, path  string
		answers       []http.HandlerFunc
		before        []githubtest.Comment
		asked         []string
		waits         []time.Duration
		mayStillExist bool
	}{
		{"search", http.MethodGet, commentsPath, []http.HandlerFunc{fault}, nil, slices.Repeat([]string{"find"}, 6), seconds(1, 2, 4, 8, 16), false},
		{"create", http.MethodPost, commentsPath, []http.HandlerFunc{githubtest.Answer(429, "", "Retry-After", "30"), fault}, nil, []string{"find", "create", "find", "create", "find", "create"}, seconds(30, 2), true},
		{"update", http.MethodPatch, oneCommentPath + "1", []http.HandlerFunc{fault}, []githubtest.Comment{{Body: oldText, User: octo}}, append([]string{"find"}, slices.Repeat([]string{"update 1"}, 6)...), seconds(1, 2, 4, 8, 16), true},
	} {
		server, client, fake := commenting(t, test.before...)
		server.Handle(test.method, test.path, test.answers...)

		err := client.Comment(within(t, fake, left), testRepository, 12, "new")
		assertFailure(t, err, Unreachable, "GitHub has a fault")

		if errors.Is(err, ErrMaybeDone) != test.mayStillExist {
			t.Errorf("%s: %v", test.name, err)
		}

		if got := askedAbout(t, server); !slices.Equal(got, test.asked) || !slices.Equal(fake.waits, test.waits) {
			t.Errorf("%s: asked %q after waiting %v", test.name, got, fake.waits)
		}
	}
}

// The first look at the status is an ordinary one.
func TestPostWithDeadlineBefore(t *testing.T) {
	t.Parallel()

	server, client, fake := posting(t)
	server.Handle(http.MethodGet, statusesPath, githubtest.Answer(500, ""))

	err := client.Fail(within(t, fake, 10*time.Second), testRepository, testCommit, "")
	assertFailure(t, err, Unreachable, postProblem+"could not read the statuses")

	if got := asked(t, server); errors.Is(err, ErrMaybeDone) || slices.Contains(got, "post") || !slices.Equal(fake.waits, seconds(1, 2, 4)) {
		t.Errorf("%v: asked %q after waiting %v", err, got, fake.waits)
	}
}
