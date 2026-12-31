package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

const (
	statusesPath = "/repos/octo/app/commits/" + testCommit + "/statuses"
	postPath     = "/repos/octo/app/statuses/" + testCommit
	postProblem  = "could not post the status of the commit 3f9c2ab to octo/app: "
	lookPath     = statusesPath + "?per_page=100&page=1"
	maybeDone    = "GitHub may have done it all the same, so look there"
)

var octo = &githubtest.User{Login: "Octo-Cat", ID: 1}

// posting returns a stand-in with a commit that has one status, by somebody else, and a
// client that has asked for the account.
func posting(t *testing.T) (*githubtest.Server, *Client, *clock) {
	t.Helper()

	server := githubtest.New(t)
	server.SetAccount(*octo)
	server.AddRepository(7, "octo/app")
	server.AddCommit(7, testCommit, githubtest.Status{State: "success", Context: "womm", Creator: &githubtest.User{Login: "other"}})

	client, fake := testClient(t, server.Address)

	return server, client, fake
}

// asked returns the requests to post or to read a status, in short.
func asked(t *testing.T, server *githubtest.Server) []string {
	t.Helper()

	var short []string

	for _, request := range server.Requests() {
		switch request.Method + " " + request.Path {
		case "POST " + postPath:
			short = append(short, "post")
		case "GET " + lookPath:
			short = append(short, "look")
		case "GET /user":
		default:
			t.Errorf("a request to %s %s", request.Method, request.Path)
		}
	}

	return short
}

func TestPost(t *testing.T) {
	t.Parallel()

	for _, state := range []State{StateSuccess, StateFailure} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()

			server, client, _ := posting(t)
			confirmed := 0

			var err error
			if state == StateSuccess {
				err = client.Pass(t.Context(), testRepository, testCommit, "4 checks passed", func(context.Context) error {
					confirmed++

					return nil
				})
			} else {
				err = client.Fail(t.Context(), testRepository, testCommit, "4 checks passed")
			}

			if err != nil || (confirmed == 1) != (state == StateSuccess) {
				t.Errorf("%v, and %d times confirmed", err, confirmed)
			}

			if got := asked(t, server); !slices.Equal(got, []string{"look", "post"}) {
				t.Errorf("asked %q", got)
			}

			requests := server.Requests()
			request := requests[len(requests)-1]

			var sent map[string]string
			if err := json.Unmarshal([]byte(request.Body), &sent); err != nil || len(sent) != 3 || sent["state"] != string(state) || sent["context"] != "womm" || sent["description"] != "4 checks passed" {
				t.Errorf("sent %s, %v", request.Body, err)
			}

			if request.Header.Get("Content-Type") != "application/json" || request.Header.Get("Authorization") != "Bearer "+madeUp {
				t.Error("the headers are not what they should be")
			}

			if got, err := client.Status(t.Context(), testRepository, testCommit); err != nil || got.State != state || got.Creator != "Octo-Cat" {
				t.Errorf("GitHub has %+v, %v", got, err)
			}
		})
	}
}

func TestPassAgain(t *testing.T) {
	t.Parallel()

	errGone := errors.New("the pass of the check unit is gone")
	answer := githubtest.Answer
	many := func(name string, number int) []string { return slices.Repeat([]string{name}, number) }
	written := func(state, name, by string) string {
		return fmt.Sprintf(`{"id": 2, "state": %q, "context": %q, "creator": {"login": %q}}`, state, name, by)
	}

	for _, test := range []struct {
		name string
		// posts and looks answer in turn. The first look is the one before any post.
		posts, looks func(server *githubtest.Server) []http.HandlerFunc
		// gone is the time at which confirm finds that a pass is gone, if any.
		gone  int
		asked []string
		waits []time.Duration
		// reason is empty for one that does not matter, and says when it is posted.
		reason Reason
		says   string
		maybe  bool
	}{
		{name: "lost, but carried out", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Lost(githubtest.Gone), s.Known}
		}, asked: []string{"look", "post", "look", "post"}, waits: seconds(1)},
		{name: "cut off, but carried out", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Lost(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Length", "1000000")
				writer.WriteHeader(http.StatusCreated)
				githubtest.Cut("{")(writer, request)
			}), s.Known}
		}, asked: []string{"look", "post", "look", "post"}, waits: seconds(1)},
		{name: "server error, but carried out", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Lost(answer(502, "")), s.Known}
		}, asked: []string{"look", "post", "look", "post"}, waits: seconds(1)},
		{name: "carried out each time, but never confirmed", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Lost(answer(502, ""))}
		}, asked: slices.Repeat([]string{"look", "post"}, 6), waits: seconds(1, 2, 4, 8, 16), reason: Unreachable, says: "(HTTP status 502). " + maybeDone, maybe: true},
		{name: "server errors, then well", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(500, ""), githubtest.Gone, s.Known}
		}, asked: []string{"look", "post", "look", "post", "look", "post"}, waits: seconds(1, 2)},
		{name: "server errors for good", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(500, "")}
		}, asked: slices.Repeat([]string{"look", "post"}, 6), waits: seconds(1, 2, 4, 8, 16), reason: Unreachable, says: "(HTTP status 500). " + maybeDone, maybe: true},
		{name: "the look fails", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{githubtest.Gone}
		}, looks: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(404, "")}
		}, asked: []string{"look", "post", "look"}, waits: seconds(1), reason: NotFound, says: "could not read the statuses of the commit", maybe: true},
		{name: "the look takes too long", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{githubtest.Gone}
		}, looks: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(503, "")}
		}, asked: append([]string{"look", "post"}, many("look", 6)...), waits: seconds(1, 1, 2, 4, 8, 16), reason: Unreachable, says: "could not read the statuses of the commit", maybe: true},
		{name: "time is up after the look", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{githubtest.Gone}
		}, looks: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(429, "", "Retry-After", "58"), s.Known}
		}, asked: []string{"look", "post", "look", "look", "post"}, waits: seconds(1, 58), reason: Unreachable, says: "too early). " + maybeDone, maybe: true},
		{name: "somebody else was faster", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{func(writer http.ResponseWriter, request *http.Request) {
				s.AddCommit(7, testCommit, githubtest.Status{State: "success", Context: "womm", Creator: &githubtest.User{Login: "ot\u202eher" + strings.Repeat("a", 200)}})
				githubtest.Gone(writer, request)
			}}
		}, asked: []string{"look", "post", "look"}, waits: seconds(1), says: `another womm status was posted meanwhile, success by "ot\u202eher` + strings.Repeat("a", 94) + `", and womm does not replace it. Run womm again. ` + maybeDone, maybe: true},
		{name: "the same account was faster", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{func(writer http.ResponseWriter, request *http.Request) {
				s.AddCommit(7, testCommit, githubtest.Status{State: "success", Context: "womm", Creator: &githubtest.User{Login: "octo-cat"}})
				githubtest.Gone(writer, request)
			}, s.Known}
		}, asked: []string{"look", "post", "look", "post"}, waits: seconds(1)},
		{name: "the look has to wait too long", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{githubtest.Gone}
		}, looks: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(429, "", "Retry-After", "59")}
		}, asked: []string{"look", "post", "look"}, waits: seconds(1), reason: RateLimited, says: "could not read the statuses of the commit", maybe: true},
		{name: "a failure by the same account was faster", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{func(writer http.ResponseWriter, request *http.Request) {
				s.AddCommit(7, testCommit, githubtest.Status{State: "failure", Context: "womm", Creator: octo})
				githubtest.Gone(writer, request)
			}}
		}, asked: []string{"look", "post", "look"}, waits: seconds(1), says: `meanwhile, failure by "Octo-Cat"`, maybe: true},

		{name: "a pass is gone at once", gone: 1, asked: []string{"look"}, says: errGone.Error()},
		{name: "a pass is gone after a lost answer", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{githubtest.Gone}
		}, gone: 2, asked: []string{"look", "post", "look"}, waits: seconds(1), says: errGone.Error() + ". " + maybeDone, maybe: true},
		{name: "refused after a lost answer", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{githubtest.Gone, answer(422, "")}
		}, asked: []string{"look", "post", "look", "post"}, waits: seconds(1), reason: Refused, says: "(HTTP status 422). " + maybeDone, maybe: true},
		{name: "a pass is gone after a rate limit", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(429, "", "Retry-After", "7")}
		}, gone: 2, asked: []string{"look", "post", "look"}, waits: seconds(7), says: errGone.Error()},

		{name: "rate limit, then well", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(429, "", "Retry-After", "7"), s.Known}
		}, asked: []string{"look", "post", "look", "post"}, waits: seconds(7)},
		{name: "somebody else was faster during a rate limit", posts: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{func(writer http.ResponseWriter, request *http.Request) {
				s.AddCommit(7, testCommit, githubtest.Status{State: "failure", Context: "womm", Creator: &githubtest.User{Login: "other"}})
				answer(429, "", "Retry-After", "5")(writer, request)
			}}
		}, asked: []string{"look", "post", "look"}, waits: seconds(5), says: `meanwhile, failure by "other", and womm does not replace it`},
		{name: "the look fails after a rate limit", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(429, "", "Retry-After", "5")}
		}, looks: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(403, "")}
		}, asked: []string{"look", "post", "look"}, waits: seconds(5), reason: NotAllowed, says: "could not read the statuses of the commit"},
		{name: "rate limit for long", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(429, "", "Retry-After", "60")}
		}, asked: []string{"look", "post"}, reason: RateLimited, says: postProblem + "GitHub takes no more requests"},
		{name: "refused", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(422, `{"message": "Validation Failed", "errors": ["a", {"code": "a"}, {"message": "b"}, {"message": "c"}]}`)}
		}, asked: []string{"look", "post"}, reason: Refused, says: postProblem + `GitHub refused this (HTTP status 422, and GitHub said "Validation Failed: b: c"). Check that the commit is pushed. GitHub also takes no more than 1,000 womm statuses for one commit, and after that only a new commit can get one`},
		{name: "refused with a piece of the token", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(422, `{"message": "Validation Failed", "errors": [{"message": "`+madeUp+`"}]}`)}
		}, asked: []string{"look", "post"}, reason: Refused, says: "GitHub refused this (HTTP status 422). Check"},
		{name: "not found", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(404, "")}
		}, asked: []string{"look", "post"}, reason: NotFound, says: "(HTTP status 404). Check that the commit is pushed, and that the account of the token from WOMM_GITHUB_TOKEN may write to the repository"},
		{name: "not allowed", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(403, "")}
		}, asked: []string{"look", "post"}, reason: NotAllowed, says: "(HTTP status 403). Check that the token may write the commit statuses of this repository, and whether its organisation has to approve the token first"},
		{name: "bad token", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(401, "")}
		}, asked: []string{"look", "post"}, reason: BadToken, says: postProblem},
		{name: "no look before", looks: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(403, "")}
		}, asked: []string{"look"}, reason: NotAllowed, says: postProblem + "could not read the statuses"},

		{name: "200", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(200, written("success", "womm", "octo-cat"))}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "(HTTP status 200). " + maybeDone, maybe: true},
		{name: "proof in other letter case", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, written("success", "WOMM", "octo-cat"))}
		}, asked: []string{"look", "post"}},
		{name: "no id", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, strings.Replace(written("success", "womm", "octo-cat"), `"id": 2`, `"id": 0`, 1))}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "the one from before", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, strings.Replace(written("success", "womm", "octo-cat"), `"id": 2`, `"id": 1`, 1))}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "one that is older than the one from before", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, written("success", "womm", "octo-cat"))}
		}, looks: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(200, `[{"id": 3, "state": "failure", "context": "womm"}]`)}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "creator is null", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, `{"id": 2, "state": "success", "context": "womm", "creator": null}`)}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "no creator", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, `{"id": 2, "state": "success", "context": "womm"}`)}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "not modified", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(304, "")}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "if it stays like this (HTTP status 304)"},
		{name: "nothing in the answer", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, `{"id": 2, "state": "success"}`)}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "another state", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, written("failure", "womm", "octo-cat"))}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "(the answer does not say that it was done) (HTTP status 201). " + maybeDone, maybe: true},
		{name: "another name", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, written("success", "default", "octo-cat"))}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "another account", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, written("success", "womm", "other"))}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "no JSON", posts: func(*githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(201, written("success", "womm", "octo-cat")+"x")}
		}, asked: []string{"look", "post"}, reason: BadAnswer, says: "does not say", maybe: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server, client, fake := posting(t)
			if test.posts != nil {
				server.Handle(http.MethodPost, postPath, test.posts(server)...)
			}

			if test.looks != nil {
				server.Handle(http.MethodGet, statusesPath, test.looks(server)...)
			}

			confirmed := 0
			err := client.Pass(t.Context(), testRepository, testCommit, "4 checks passed", func(context.Context) error {
				confirmed++
				if confirmed == test.gone {
					return errGone
				}

				return nil
			})

			assertPosted(t, err, test.reason, test.says)

			if errors.Is(err, ErrMaybeDone) != test.maybe || errors.Is(err, errGone) != (test.gone != 0) {
				t.Errorf("%v: may be done: %t", err, !test.maybe)
			}

			if test.maybe && !strings.HasSuffix(err.Error(), ". "+maybeDone) {
				t.Errorf("%v goes on after it says where to look", err)
			}

			got := asked(t, server)
			if !slices.Equal(got, test.asked) {
				t.Errorf("asked %q, want %q", got, test.asked)
			}

			posts := len(slices.DeleteFunc(got, func(one string) bool { return one != "post" }))
			if want := max(posts, test.gone); confirmed != want && test.name != "no look before" {
				t.Errorf("confirmed %d times, want %d", confirmed, want)
			}

			if !slices.Equal(fake.waits, test.waits) {
				t.Errorf("waited %v, want %v", fake.waits, test.waits)
			}
		})
	}
}

// GitHub can be late to list a status. One that womm then finds is no sign that its own
// arrived.
func TestPostWithLateList(t *testing.T) {
	t.Parallel()

	for _, wanted := range []State{StateSuccess, StateFailure} {
		other := StateSuccess
		if wanted == StateSuccess {
			other = StateFailure
		}

		first := githubtest.Status{ID: 1, State: "success", Context: "womm", Creator: &githubtest.User{Login: "other"}}
		second := githubtest.Status{ID: 2, State: string(wanted), Context: "womm", Creator: octo}
		third := githubtest.Status{ID: 3, State: string(other), Context: "womm", Creator: octo}

		late := func(statuses ...githubtest.Status) http.HandlerFunc {
			list, err := json.Marshal(statuses)
			if err != nil {
				t.Fatal(err)
			}

			return githubtest.Answer(http.StatusOK, string(list))
		}

		for name, reads := range map[string][]http.HandlerFunc{
			"after the lost answer": {late(third, second, first), late(second, first)},
			"both times":            {late(first), late(second, first)},
		} {
			t.Run(string(wanted)+", late "+name, func(t *testing.T) {
				t.Parallel()

				server := githubtest.New(t)
				server.SetAccount(*octo)
				server.AddRepository(7, "octo/app")

				for _, status := range []githubtest.Status{first, second, third} {
					status.ID = 0
					server.AddCommit(7, testCommit, status)
				}

				server.Handle(http.MethodGet, statusesPath, append(reads, server.Known)...)
				server.Handle(http.MethodPost, postPath, githubtest.Gone, server.Known)
				client, _ := testClient(t, server.Address)

				var err error
				if wanted == StateSuccess {
					err = client.Pass(t.Context(), testRepository, testCommit, "", func(context.Context) error { return nil })
				} else {
					err = client.Fail(t.Context(), testRepository, testCommit, "")
				}

				if err != nil {
					t.Error(err)
				}

				if got := asked(t, server); !slices.Equal(got, []string{"look", "post", "look", "post"}) {
					t.Errorf("asked %q", got)
				}

				if got, err := client.Status(t.Context(), testRepository, testCommit); err != nil || got.State != wanted || got.ID != 4 {
					t.Errorf("GitHub shows %+v, %v", got, err)
				}
			})
		}
	}
}

// deadlines notes until when each request that writes may take.
type deadlines struct {
	http.RoundTripper
	seen []time.Time
}

func (d *deadlines) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodPost {
		deadline, _ := request.Context().Deadline()
		d.seen = append(d.seen, deadline)
	}

	return d.RoundTripper.RoundTrip(request)
}

func TestPostMinute(t *testing.T) {
	t.Parallel()

	server, client, fake := posting(t)
	server.Handle(http.MethodPost, postPath, githubtest.Answer(429, "", "Retry-After", "59"), server.Known)

	noted := &deadlines{RoundTripper: client.http.Transport}
	client.http.Transport = noted
	start := time.Now()

	// The time of the first look at the passes does not count.
	err := client.Pass(t.Context(), testRepository, testCommit, "", func(context.Context) error {
		if len(fake.waits) == 0 {
			fake.time = fake.time.Add(61 * time.Second)
		}

		return nil
	})
	if err != nil || !slices.Equal(fake.waits, seconds(59)) {
		t.Errorf("%v, after waiting %v", err, fake.waits)
	}

	if len(noted.seen) != 2 || noted.seen[1].Before(start.Add(tryLimit)) {
		t.Errorf("a try to write had to end before its time: %v, all began after %v", noted.seen, start)
	}
}

// assertPosted checks that a status was posted, or why not if there is something to say.
func assertPosted(t *testing.T, err error, reason Reason, says string) {
	t.Helper()

	switch {
	case (says == "") != (err == nil):
		t.Fatalf("%v, want %q", err, says)
	case err == nil:
		return
	case reason != "":
		assertFailure(t, err, reason, says)
	case !strings.Contains(err.Error(), says):
		t.Errorf("%v, want %q", err, says)
	}

	if !strings.HasPrefix(err.Error(), postProblem) {
		t.Errorf("%v does not say what womm wanted to do", err)
	}
}

// Go would repeat the POST at the new place as a GET, or as it is.
func TestPostFollowsNoRedirect(t *testing.T) {
	t.Parallel()

	for _, status := range []int{301, 302, 303, 307, 308} {
		server, client, _ := posting(t)
		server.Handle(http.MethodPost, postPath, githubtest.Answer(status, "", "Location", server.Address+"/moved"))

		err := client.Fail(t.Context(), testRepository, testCommit, "")
		assertFailure(t, err, BadAnswer, fmt.Sprintf("(GitHub sent womm on to another place) (HTTP status %d)", status))

		if errors.Is(err, ErrMaybeDone) {
			t.Errorf("%v: womm does not know that it was not done", err)
		}

		if got := asked(t, server); !slices.Equal(got, []string{"look", "post"}) {
			t.Errorf("%d: asked %q", status, got)
		}
	}
}

func TestPostWhenStopped(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		// answer comes after the end of the context.
		answer func(server *githubtest.Server) http.HandlerFunc
		posted bool
		maybe  bool
	}{
		{"carried out", func(s *githubtest.Server) http.HandlerFunc { return s.Known }, true, false},
		{"refused for now", func(*githubtest.Server) http.HandlerFunc { return githubtest.Answer(429, "", "Retry-After", "1") }, false, false},
		{"lost", func(*githubtest.Server) http.HandlerFunc { return githubtest.Gone }, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			server, client, _ := posting(t)
			server.Handle(http.MethodPost, postPath, func(writer http.ResponseWriter, request *http.Request) {
				cancel()
				test.answer(server)(writer, request)
			})

			err := client.Fail(ctx, testRepository, testCommit, "")
			if (err == nil) != test.posted || errors.Is(err, ErrMaybeDone) != test.maybe || err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("%v, want posted: %t, may be done: %t", err, test.posted, test.maybe)
			}

			if got := asked(t, server); !slices.Equal(got, []string{"look", "post"}) {
				t.Errorf("asked %q", got)
			}
		})
	}

	t.Run("before the first try", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		server, client, _ := posting(t)

		err := client.Pass(ctx, testRepository, testCommit, "", func(context.Context) error {
			cancel()

			return nil
		})
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrMaybeDone) || slices.Contains(asked(t, server), "post") {
			t.Errorf("%v, asked %q", err, asked(t, server))
		}
	})
}

func TestPostWhenStoppedAfterLostAnswer(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	server, client, _ := posting(t)
	server.Handle(http.MethodPost, postPath, githubtest.Gone)

	confirmed := 0

	err := client.Pass(ctx, testRepository, testCommit, "", func(context.Context) error {
		confirmed++
		if confirmed == 2 {
			cancel()
		}

		return nil
	})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrMaybeDone) {
		t.Errorf("%v, want that womm was stopped, and that it may be done", err)
	}

	if got := asked(t, server); !slices.Equal(got, []string{"look", "post", "look"}) {
		t.Errorf("asked %q", got)
	}
}

// Without a connection nothing was sent, so nothing can have been carried out.
func TestPostWithoutConnection(t *testing.T) {
	t.Parallel()

	server, client, fake := posting(t)

	err := client.Pass(t.Context(), testRepository, testCommit, "", func(context.Context) error {
		client.http = &http.Client{Transport: &http.Transport{
			Proxy: quietProxy(func(*http.Request) (*url.URL, error) { return nil, errors.New("no address") }),
		}}

		return nil
	})
	assertFailure(t, err, Unreachable, errProxy.Error())

	if errors.Is(err, ErrMaybeDone) || len(fake.waits) != 0 || slices.Contains(asked(t, server), "post") {
		t.Errorf("%v, after waiting %v", err, fake.waits)
	}
}

func TestPostNothing(t *testing.T) {
	t.Parallel()

	server, client, _ := posting(t)
	confirm := func(context.Context) error { return nil }

	if err := client.Pass(t.Context(), testRepository, testCommit, "", nil); err == nil || !strings.Contains(err.Error(), "This is a fault in womm") {
		t.Errorf("without confirm: %v", err)
	}

	if err := client.Pass(t.Context(), testRepository, testCommit[:7], "", confirm); err == nil || !strings.Contains(err.Error(), "not a full SHA-1 hash") {
		t.Errorf("a short hash: %v", err)
	}

	if requests := server.Requests(); len(requests) != 0 {
		t.Errorf("%d requests", len(requests))
	}

	server.Handle(http.MethodGet, "/user", githubtest.Answer(401, ""))

	err := client.Pass(t.Context(), testRepository, testCommit, "", confirm)
	assertFailure(t, err, BadToken, postProblem+"could not find out which GitHub account")
}

func TestFirstStatusAfterLostAnswer(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.SetAccount(*octo)
	server.AddRepository(7, "octo/app")
	server.AddRepository(8, "octo/new", "octo/old")
	server.AddCommit(7, testCommit)
	server.Handle(http.MethodPost, postPath, githubtest.Gone, server.Known)
	client, _ := testClient(t, server.Address)

	if err := client.Fail(t.Context(), testRepository, testCommit, ""); err != nil {
		t.Error(err)
	}

	if got := asked(t, server); !slices.Equal(got, []string{"look", "post", "look", "post"}) {
		t.Errorf("asked %q", got)
	}

	// A request that reads still follows a redirect after one that wrote.
	if known, err := client.Repository(t.Context(), Repository{"octo", "old", FromOrigin}); err != nil || known.Name != "new" {
		t.Errorf("%+v, %v", known, err)
	}
}

func TestFirstStatusWithoutID(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"", `"id": 0, `, `"id": -1, `} {
		server := githubtest.New(t)
		server.SetAccount(*octo)
		server.AddRepository(7, "octo/app")
		server.AddCommit(7, testCommit)
		server.Handle(http.MethodPost, postPath, githubtest.Answer(http.StatusCreated, "{"+id+`"state": "failure", "context": "womm", "creator": {"login": "Octo-Cat"}}`))
		client, _ := testClient(t, server.Address)

		err := client.Fail(t.Context(), testRepository, testCommit, "")
		assertFailure(t, err, BadAnswer, "does not say that it was done")

		if !errors.Is(err, ErrMaybeDone) {
			t.Errorf("%v, want that it may be done", err)
		}
	}
}

func TestThousandStatuses(t *testing.T) {
	t.Parallel()

	server, client, _ := posting(t)
	server.AddCommit(7, testCommit, slices.Repeat([]githubtest.Status{{State: "failure", Context: "WOMM", Creator: octo}}, 999)...)

	assertFailure(t, client.Fail(t.Context(), testRepository, testCommit, ""), Refused, "no more than 1,000 womm statuses for one commit")
}

func TestDescribe(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"":                               "",
		"4 checks passed, 1 reused":      "4 checks passed, 1 reused",
		" a\n\tb\x00c  \x1b[1md\u202ee ": "a b c [1md e",
		"a\xffb":                         "a?b",
		strings.Repeat("é", 140):         strings.Repeat("é", 140),
		strings.Repeat("é", 141):         strings.Repeat("é", 137) + "...",
	} {
		if got := describe(text); got != want {
			t.Errorf("%q becomes %q, want %q", text, got, want)
		}
	}

	server, client, _ := posting(t)
	if err := client.Fail(t.Context(), testRepository, testCommit, strings.Repeat("é", 200)); err != nil {
		t.Fatal(err)
	}

	if got, err := client.Status(t.Context(), testRepository, testCommit); err != nil || got.Description != strings.Repeat("é", 137)+"..." {
		t.Errorf("%+v, %v, after %d requests", got, err, len(server.Requests()))
	}
}
