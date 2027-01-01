package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

const (
	commentsPath   = "/repos/octo/app/issues/12/comments"
	oneCommentPath = "/repos/octo/app/issues/comments/"
	commentProblem = "could not post the comment on the pull request 12 of octo/app: "
	oldText        = "<!-- womm -->\nold"
	newText        = "<!-- womm -->\nnew\n\n- a `b`"
)

var somebody = &githubtest.User{Login: "Octo-Cat", ID: 2}

// commenting returns a stand-in with the pull request 12, which has some comments.
func commenting(t *testing.T, comments ...githubtest.Comment) (*githubtest.Server, *Client, *clock) {
	t.Helper()

	server := githubtest.New(t)
	server.SetAccount(*octo)
	server.AddRepository(7, "octo/app")
	server.AddPullRequests(7, githubtest.PullRequest{Number: 12, Commit: testCommit})
	server.AddComments(7, 12, comments...)

	client, fake := testClient(t, server.Address)

	return server, client, fake
}

// askedAbout returns the requests about comments, in short.
func askedAbout(t *testing.T, server *githubtest.Server) []string {
	t.Helper()

	var short []string

	for _, request := range server.Requests() {
		id, one := strings.CutPrefix(request.Path, oneCommentPath)

		switch {
		case request.Method == http.MethodPost && request.Path == commentsPath:
			short = append(short, "create")
		case request.Method == http.MethodPatch && one:
			short = append(short, "update "+id)
		case request.Method == http.MethodGet && strings.HasPrefix(request.Path, commentsPath+"?per_page=100&page="):
			short = append(short, "find")
		case request.Path == "/user":
		default:
			t.Errorf("a request to %s %s", request.Method, request.Path)
		}
	}

	return short
}

func TestComment(t *testing.T) {
	t.Parallel()

	type comment = githubtest.Comment

	many := slices.Repeat([]comment{{Body: oldText, User: somebody}}, 100)

	for _, test := range []struct {
		name   string
		before []comment
		asked  []string
		// updated is the place of the comment that has the new text, or -1 for one more.
		updated int
	}{
		{"none", nil, []string{"find", "create"}, -1},
		{"own", []comment{{Body: "a", User: octo}, {Body: oldText, User: octo}}, []string{"find", "update 2"}, 1},
		{"own under a new name", []comment{{Body: oldText, User: &githubtest.User{Login: "renamed", ID: 1}}}, []string{"find", "update 1"}, 0},
		{"own with the line ends of a browser", []comment{{Body: "<!-- womm -->\r\nold", User: octo}}, []string{"find", "update 1"}, 0},
		{"own with nothing but the marker", []comment{{Body: "<!-- womm -->", User: octo}}, []string{"find", "update 1"}, 0},
		{"the oldest of several", []comment{{Body: oldText, User: somebody}, {Body: oldText, User: octo}, {Body: oldText, User: octo}}, []string{"find", "update 2"}, 1},
		{"own on the second page", append(slices.Clone(many), comment{Body: oldText, User: octo}), []string{"find", "find", "update 101"}, 100},
		{"a planted marker", many, []string{"find", "create"}, -1},
		{"by an account that is gone", []comment{{Body: oldText}}, []string{"find", "create"}, -1},
		{"no marker on the first line", []comment{
			{Body: "\n" + oldText, User: octo},
			{Body: " " + oldText, User: octo},
			{Body: "<!-- womm --> a\nold", User: octo},
			{Body: "<!-- WOMM -->\nold", User: octo},
			{Body: "> " + oldText, User: octo},
			{Body: "<!-- womm --> \nold", User: octo},
			{Body: "<!-- womm -->\t\nold", User: octo},
			{Body: "", User: octo},
		}, []string{"find", "create"}, -1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server, client, _ := commenting(t, test.before...)
			want := server.Comments(7, 12)

			if err := client.Comment(t.Context(), testRepository, 12, "new\n\n- a `b`"); err != nil {
				t.Fatal(err)
			}

			if got := askedAbout(t, server); !slices.Equal(got, test.asked) {
				t.Errorf("asked %q, want %q", got, test.asked)
			}

			if test.updated >= 0 {
				want[test.updated].Body = newText
			} else {
				want = append(want, comment{ID: int64(len(want)) + 1, Body: newText, User: octo})
			}

			if got := server.Comments(7, 12); !slices.EqualFunc(got, want, func(one, other comment) bool {
				return one.ID == other.ID && one.Body == other.Body && (one.User == nil) == (other.User == nil) && (one.User == nil || *one.User == *other.User)
			}) {
				t.Errorf("GitHub has %+v, want %+v", got, want)
			}

			requests := server.Requests()
			last := requests[len(requests)-1]

			var sent map[string]string
			if err := json.Unmarshal([]byte(last.Body), &sent); err != nil || len(sent) != 1 || sent["body"] != newText {
				t.Errorf("sent %s, %v", last.Body, err)
			}
		})
	}
}

func TestCommentAgain(t *testing.T) {
	t.Parallel()

	type (
		comment  = githubtest.Comment
		handlers = func(server *githubtest.Server) []http.HandlerFunc
	)

	answer := githubtest.Answer
	always := func(answers ...http.HandlerFunc) handlers {
		return func(*githubtest.Server) []http.HandlerFunc { return answers }
	}
	then := func(answers ...http.HandlerFunc) handlers {
		return func(s *githubtest.Server) []http.HandlerFunc { return append(slices.Clone(answers), s.Known) }
	}
	written := func(id, user int, body string) string {
		return fmt.Sprintf(`{"id": %d, "body": %q, "user": {"login": "Octo-Cat", "id": %d}}`, id, body, user)
	}
	// meanwhile adds a comment that another run posted, and loses the answer.
	meanwhile := func(s *githubtest.Server) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			s.AddComments(7, 12, comment{Body: "<!-- womm -->\nanother run", User: octo})
			githubtest.Gone(writer, request)
		}
	}
	// deleted deletes all comments, and answers as if the test had set nothing.
	deleted := func(s *githubtest.Server) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			s.DeleteComments(7, 12)
			s.Known(writer, request)
		}
	}
	own := []comment{{Body: oldText, User: octo}}
	two := slices.Repeat(own, 2)

	for _, test := range []struct {
		name                   string
		before                 []comment
		finds, creates, update handlers
		asked                  []string
		waits                  []time.Duration
		// left is how many comments GitHub has with the new text at the end.
		left   int
		reason Reason
		says   string
		maybe  bool
	}{
		{name: "lost, but added", creates: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Lost(githubtest.Gone)}
		}, asked: []string{"find", "create", "find"}, waits: seconds(1), left: 1},
		{name: "server error, but added", creates: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Lost(answer(502, ""))}
		}, asked: []string{"find", "create", "find"}, waits: seconds(1), left: 1},
		{
			name: "server errors, then added", creates: then(answer(500, "")),
			asked: []string{"find", "create", "find", "create"}, waits: seconds(1), left: 1,
		},
		{
			name: "server errors for good", creates: always(answer(500, "")),
			asked: []string{"find", "create", "find", "create"}, waits: seconds(1), reason: Unreachable, says: "(HTTP status 500). " + maybeDone, maybe: true,
		},
		{name: "added each time, but never in the list", creates: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Lost(answer(500, ""))}
		}, finds: always(answer(200, "[]")), asked: []string{"find", "create", "find", "create"}, waits: seconds(1), left: 2, reason: Unreachable, says: "(HTTP status 500). " + maybeDone, maybe: true},
		{
			name: "rate limit after a lost answer", creates: then(githubtest.Gone, answer(429, "", "Retry-After", "1")),
			asked: []string{"find", "create", "find", "create"}, waits: seconds(1), reason: RateLimited, says: "GitHub takes no more requests", maybe: true,
		},
		{
			name: "lost after rate limits", creates: then(answer(429, "", "Retry-After", "1"), answer(429, "", "Retry-After", "2"), githubtest.Gone),
			asked: []string{"find", "create", "find", "create", "find", "create", "find", "create"}, waits: seconds(1, 2, 4), left: 1,
		},
		{name: "cannot look after a lost answer", creates: always(githubtest.Gone), finds: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(403, "")}
		}, asked: []string{"find", "create", "find"}, waits: seconds(1), reason: NotAllowed, says: commentProblem + "could not look for an earlier comment", maybe: true},
		{name: "another run was faster", creates: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{meanwhile(s)}
		}, asked: []string{"find", "create", "find", "update 1"}, waits: seconds(1), left: 1},
		{name: "another run was faster, and its comment is gone", creates: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{meanwhile(s)}
		}, update: always(answer(404, "")), asked: []string{"find", "create", "find", "update 1"}, waits: seconds(1), reason: NotFound, says: "(HTTP status 404). " + maybeDone, maybe: true},
		{name: "another run was faster, and GitHub is down", creates: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{meanwhile(s)}
		}, update: always(answer(500, "")), asked: append([]string{"find", "create", "find"}, slices.Repeat([]string{"update 1"}, 6)...), waits: seconds(1, 1, 2, 4, 8, 16), reason: Unreachable, says: "(HTTP status 500). " + maybeDone, maybe: true},

		{name: "update lost, but done", before: own, update: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Lost(githubtest.Gone), s.Known}
		}, asked: []string{"find", "update 1", "update 1"}, waits: seconds(1), left: 1},
		{
			name: "update server errors", before: own, update: always(answer(500, "")),
			asked: append([]string{"find"}, slices.Repeat([]string{"update 1"}, 6)...), waits: seconds(1, 2, 4, 8, 16), reason: Unreachable, says: maybeDone, maybe: true,
		},
		{name: "deleted meanwhile", before: own, update: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{deleted(s)}
		}, asked: []string{"find", "update 1", "find", "create"}, left: 1},
		{name: "deleted meanwhile, with 410", before: own, update: always(answer(410, "")), asked: []string{"find", "update 1", "find", "create"}, left: 1},
		{name: "deleted, and another one is there", before: two, update: always(answer(404, "")), asked: []string{"find", "update 1", "find", "update 2"}, left: 1},
		{name: "deleted, and the second one gone too", before: two, update: func(s *githubtest.Server) []http.HandlerFunc {
			s.Handle(http.MethodPatch, oneCommentPath+"2", answer(404, ""))

			return []http.HandlerFunc{answer(404, "")}
		}, asked: []string{"find", "update 1", "find", "update 2"}, reason: NotFound, says: "Check that the pull request is still there"},
		{name: "deleted, and cannot look again", before: own, update: always(answer(404, "")), finds: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(403, "")}
		}, asked: []string{"find", "update 1", "find"}, reason: NotAllowed, says: "could not look for an earlier comment"},
		{
			name: "deleted, but still in the list after a lost answer", before: own, update: always(answer(404, "")), creates: then(githubtest.Gone),
			asked: []string{"find", "update 1", "find", "create", "find", "create"}, waits: seconds(1), left: 1,
		},
		{
			name: "deleted, and no other can be added", before: own, update: always(answer(404, "")), creates: always(answer(404, "")),
			asked: []string{"find", "update 1", "find", "create"}, reason: NotFound, says: "Check that the pull request is still there",
		},
		{name: "one minute for both, with the update last", creates: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{answer(429, "", "Retry-After", "50"), meanwhile(s)}
		}, update: always(answer(429, "", "Retry-After", "9")), asked: []string{"find", "create", "find", "create", "find", "update 1"}, waits: seconds(50, 2), reason: RateLimited, says: "GitHub takes no more requests", maybe: true},
		{
			name: "one minute for both", before: own, update: then(answer(429, "", "Retry-After", "50"), answer(404, "")), creates: always(answer(429, "", "Retry-After", "10")),
			asked: []string{"find", "update 1", "update 1", "find", "create"}, waits: seconds(50), reason: RateLimited, says: "GitHub takes no more requests",
		},
		{
			name: "the whole minute for both", before: own, update: then(answer(429, "", "Retry-After", "50"), answer(404, "")), creates: then(answer(429, "", "Retry-After", "9")),
			asked: []string{"find", "update 1", "update 1", "find", "create", "find", "create"}, waits: seconds(50, 9), left: 1,
		},
		{name: "one minute for both updates", before: two, update: func(s *githubtest.Server) []http.HandlerFunc {
			s.Handle(http.MethodPatch, oneCommentPath+"2", answer(429, "", "Retry-After", "10"))

			return []http.HandlerFunc{answer(429, "", "Retry-After", "50"), answer(404, "")}
		}, asked: []string{"find", "update 1", "update 1", "find", "update 2"}, waits: seconds(50), reason: RateLimited, says: "GitHub takes no more requests"},

		{
			name: "the whole minute for a search", finds: then(answer(429, "", "Retry-After", "50"), answer(200, "[]", "Link", `<a>; rel="next"`), answer(429, "", "Retry-After", "9")),
			asked: []string{"find", "find", "find", "find", "create"}, waits: seconds(50, 9), left: 1,
		},
		{
			name: "one minute for the pages of a search", finds: always(answer(429, "", "Retry-After", "50"), answer(200, "[]", "Link", `<a>; rel="next"`), answer(429, "", "Retry-After", "10")),
			asked: []string{"find", "find", "find"}, waits: seconds(50), reason: RateLimited, says: "could not look for an earlier comment",
		},
		{
			name: "another minute for all that writes", finds: then(answer(429, "", "Retry-After", "50")), creates: then(answer(429, "", "Retry-After", "50")),
			asked: []string{"find", "find", "create", "find", "create"}, waits: seconds(50, 50), left: 1,
		},
		{name: "a look has no minute of its own", creates: always(answer(429, "", "Retry-After", "50")), finds: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(429, "", "Retry-After", "10")}
		}, asked: []string{"find", "create", "find"}, waits: seconds(50), reason: RateLimited, says: "could not look for an earlier comment"},
		{name: "a second search has no minute of its own", before: own, update: always(answer(429, "", "Retry-After", "50"), answer(404, "")), finds: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{s.Known, answer(429, "", "Retry-After", "10")}
		}, asked: []string{"find", "update 1", "update 1", "find"}, waits: seconds(50), reason: RateLimited, says: "could not look for an earlier comment"},

		{name: "rate limit, then added", creates: then(answer(429, "", "Retry-After", "7")), asked: []string{"find", "create", "find", "create"}, waits: seconds(7), left: 1},
		{name: "another run was faster during a rate limit", creates: func(s *githubtest.Server) []http.HandlerFunc {
			return []http.HandlerFunc{func(writer http.ResponseWriter, request *http.Request) {
				s.AddComments(7, 12, comment{Body: "<!-- womm -->\nanother run", User: octo})
				answer(429, "", "Retry-After", "7")(writer, request)
			}}
		}, asked: []string{"find", "create", "find", "update 1"}, waits: seconds(7), left: 1},
		{
			name: "not allowed", creates: always(answer(403, "")), asked: []string{"find", "create"}, reason: NotAllowed,
			says: "(HTTP status 403). Check that the token may write to the pull requests of this repository, that the conversation is not locked, and whether its organisation has to approve the token first",
		},
		{name: "update not allowed", before: own, update: always(answer(403, "")), asked: []string{"find", "update 1"}, reason: NotAllowed, says: "Check that the token may write to the pull requests"},
		{
			name: "refused", creates: always(answer(422, `{"message": "Validation Failed", "errors": [{"message": "a"}]}`)), asked: []string{"find", "create"}, reason: Refused,
			says: commentProblem + `GitHub refused this (HTTP status 422, and GitHub said "Validation Failed: a"). Check that the pull request is still there and that its conversation is not locked`,
		},
		{name: "refused with a piece of the token", before: own, update: always(answer(422, `{"message": "`+madeUp+`"}`)), asked: []string{"find", "update 1"}, reason: Refused, says: "GitHub refused this (HTTP status 422). Check"},
		{
			name: "no pull request", finds: always(answer(404, "")), asked: []string{"find"}, reason: NotFound,
			says: commentProblem + "could not look for an earlier comment of womm: GitHub cannot find this, or the token may not see it (HTTP status 404). Check that the pull request is still there, and that the account of the token from WOMM_GITHUB_TOKEN may see and comment on it",
		},
		{name: "bad token", finds: always(answer(401, "")), asked: []string{"find"}, reason: BadToken, says: commentProblem},
		{name: "a redirect", creates: always(answer(307, "", "Location", "/moved")), asked: []string{"find", "create"}, reason: BadAnswer, says: "sent womm on to another place"},

		{name: "a list that is null", finds: always(answer(200, "null")), asked: []string{"find"}, reason: BadAnswer, says: "not a list of comments"},
		{name: "a comment that is null", finds: always(answer(200, "[null]")), asked: []string{"find"}, reason: BadAnswer, says: "not a list of comments"},
		{name: "a comment without an id", finds: always(answer(200, `[{"body": "a", "user": null}]`)), asked: []string{"find"}, reason: BadAnswer, says: "not a list of comments"},
		{name: "a comment with a negative id", finds: always(answer(200, `[{"id": -1, "body": "a", "user": null}]`)), asked: []string{"find"}, reason: BadAnswer, says: "not a list of comments"},
		{name: "own without a text", finds: always(answer(200, `[{"id": 1, "user": {"id": 1}}]`)), asked: []string{"find"}, reason: BadAnswer, says: "not a list of comments"},
		{name: "another without a text", finds: always(answer(200, `[{"id": 1, "user": {"id": 2}}]`)), asked: []string{"find", "create"}, left: 1},

		{name: "proof with other line ends", creates: always(answer(201, written(5, 1, strings.ReplaceAll(newText, "\n", "\r\n")+"\r\n"))), asked: []string{"find", "create"}},
		{name: "added with 200", creates: always(answer(200, written(5, 1, newText))), asked: []string{"find", "create"}, reason: BadAnswer, says: "(HTTP status 200). " + maybeDone, maybe: true},
		{name: "added without an id", creates: always(answer(201, written(0, 1, newText))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added for another account", creates: always(answer(201, written(5, 2, newText))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added for nobody", creates: always(answer(201, `{"id": 5, "user": null}`)), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added without a text", creates: always(answer(201, `{"id": 5, "user": {"id": 1}}`)), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added in capitals", creates: always(answer(201, written(5, 1, strings.ToUpper(newText)))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added with more after it", creates: always(answer(201, written(5, 1, newText+"\nmore"))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added without its last character", creates: always(answer(201, written(5, 1, newText[:len(newText)-1]))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added with fewer blanks inside", creates: always(answer(201, written(5, 1, strings.ReplaceAll(newText, "- a", "-a")))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added with a blank line before it", creates: always(answer(201, written(5, 1, "\n"+newText))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added with a negative id", creates: always(answer(201, written(-5, 1, newText))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added with another text", creates: always(answer(201, written(5, 1, oldText))), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "added, and no JSON", creates: always(answer(201, written(5, 1, newText)+"x")), asked: []string{"find", "create"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "another one updated", before: own, update: always(answer(200, written(5, 1, newText))), asked: []string{"find", "update 1"}, reason: BadAnswer, says: "does not say", maybe: true},
		{name: "updated with 201", before: own, update: always(answer(201, written(1, 1, newText))), asked: []string{"find", "update 1"}, reason: BadAnswer, says: "(HTTP status 201)", maybe: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server, client, fake := commenting(t, test.before...)

			if test.finds != nil {
				server.Handle(http.MethodGet, commentsPath, test.finds(server)...)
			}

			if test.creates != nil {
				server.Handle(http.MethodPost, commentsPath, test.creates(server)...)
			}

			if test.update != nil {
				server.Handle(http.MethodPatch, oneCommentPath+"1", test.update(server)...)
			}

			err := client.Comment(t.Context(), testRepository, 12, strings.TrimPrefix(newText, "<!-- womm -->\n"))

			switch {
			case (err == nil) != (test.reason == ""):
				t.Fatalf("%v, want %q", err, test.says)
			case err != nil:
				assertFailure(t, err, test.reason, test.says)

				if !strings.HasPrefix(err.Error(), commentProblem) || errors.Is(err, ErrMaybeDone) != test.maybe || strings.HasSuffix(err.Error(), ". "+maybeDone) != test.maybe || strings.Count(err.Error(), maybeDone) > 1 {
					t.Errorf("%v, want that it may be done: %t", err, test.maybe)
				}
			}

			if got := askedAbout(t, server); !slices.Equal(got, test.asked) {
				t.Errorf("asked %q, want %q", got, test.asked)
			}

			if !slices.Equal(fake.waits, test.waits) {
				t.Errorf("waited %v, want %v", fake.waits, test.waits)
			}

			left := slices.DeleteFunc(server.Comments(7, 12), func(one comment) bool { return one.Body != newText })
			if len(left) != test.left {
				t.Errorf("GitHub has %+v, want %d", left, test.left)
			}
		})
	}
}

// To give up is better than to add a second comment.
func TestCommentAmongTooMany(t *testing.T) {
	t.Parallel()

	server, client, _ := commenting(t, slices.Repeat([]githubtest.Comment{{Body: "a", User: octo}}, 10_001)...)

	err := client.Comment(t.Context(), testRepository, 12, "new")
	if err == nil || err.Error() != commentProblem+"could not look for an earlier comment of womm: the pull request has more than 10000 comments, and none of the oldest is womm's. It adds none, because there could be one already" {
		t.Errorf("%v", err)
	}

	if got := askedAbout(t, server); !slices.Equal(got, slices.Repeat([]string{"find"}, 100)) {
		t.Errorf("asked %d times, %q at the end", len(got), got[len(got)-1])
	}
}

func TestCommentLength(t *testing.T) {
	t.Parallel()

	longest := strings.Repeat("a", 60_000-len("<!-- womm -->\n")-1)

	for _, test := range []struct {
		number int64
		text   string
		fault  string
	}{
		{12, longest, ""},
		{12, longest + "a", "post a comment of 60000 bytes, its first line included, and one has to stay under 60000"},
		{12, strings.Repeat("é", 30_000), "post a comment of 60014 bytes"},
		{12, "", "post a comment without a text"},
		{12, " \n", "post a comment without a text"},
		{0, "a", "comment on the pull request 0, and no pull request has that number"},
		{-1, "a", "comment on the pull request -1"},
	} {
		server, client, _ := commenting(t)

		err := client.Comment(t.Context(), testRepository, test.number, test.text)
		if (err == nil) != (test.fault == "") || err != nil && (!strings.HasPrefix(err.Error(), "womm was to "+test.fault) || !strings.Contains(err.Error(), ". This is a fault in womm")) {
			t.Errorf("%d bytes on %d: %v", len(test.text), test.number, err)
		}

		if test.fault != "" && len(server.Requests()) != 0 {
			t.Errorf("%d bytes on %d: %d requests", len(test.text), test.number, len(server.Requests()))
		}
	}

	server, client, _ := commenting(t)
	if err := client.Comment(t.Context(), testRepository, 12, "a\xffb"); err != nil || server.Comments(7, 12)[0].Body != "<!-- womm -->\na?b" {
		t.Errorf("%v, GitHub has %+v", err, server.Comments(7, 12))
	}
}

func TestCommentWhenStopped(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		answer func(server *githubtest.Server) http.HandlerFunc
		done   bool
	}{
		"added": {func(s *githubtest.Server) http.HandlerFunc { return s.Known }, true},
		"lost":  {func(*githubtest.Server) http.HandlerFunc { return githubtest.Gone }, false},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		server, client, _ := commenting(t)
		server.Handle(http.MethodPost, commentsPath, func(writer http.ResponseWriter, request *http.Request) {
			cancel()
			test.answer(server)(writer, request)
		})

		err := client.Comment(ctx, testRepository, 12, "new")
		if (err == nil) != test.done || err != nil && (!errors.Is(err, context.Canceled) || !errors.Is(err, ErrMaybeDone)) {
			t.Errorf("%s: %v", name, err)
		}

		if got := askedAbout(t, server); !slices.Equal(got, []string{"find", "create"}) {
			t.Errorf("%s: asked %q", name, got)
		}
	}

	server, client, _ := commenting(t)
	server.Handle(http.MethodGet, "/user", githubtest.Answer(401, ""))
	assertFailure(t, client.Comment(t.Context(), testRepository, 12, "new"), BadToken, commentProblem+"could not find out which GitHub account")
}

func TestCommentWithoutAccount(t *testing.T) {
	t.Parallel()

	server, client, _ := commenting(t)
	server.Handle(http.MethodGet, "/user", githubtest.Answer(403, ""))

	err := client.Comment(t.Context(), testRepository, 12, "new")
	assertFailure(t, err, NotAllowed, "It has to be the token of a person")

	if strings.Contains(err.Error(), "Check that") {
		t.Errorf("%v gives advice for a comment", err)
	}
}

// The header Link says whether there is another page, and not the number of comments.
func TestCommentAfterShortPage(t *testing.T) {
	t.Parallel()

	server, client, _ := commenting(t, githubtest.Comment{Body: "a"}, githubtest.Comment{Body: oldText, User: octo})
	first := githubtest.Answer(200, `[{"id": 1, "body": "a", "user": null}]`, "Link", `<a>; rel="next"`)
	second := githubtest.Answer(200, `[{"id": 2, "body": "<!-- womm -->", "user": {"id": 1}}]`)
	server.Handle(http.MethodGet, commentsPath, first, second)

	if err := client.Comment(t.Context(), testRepository, 12, "new"); err != nil {
		t.Error(err)
	}

	if got := askedAbout(t, server); !slices.Equal(got, []string{"find", "find", "update 2"}) {
		t.Errorf("asked %q", got)
	}
}

// A deleted comment that stays in the list must not lead to a new one in each run.
func TestCommentFourTimes(t *testing.T) {
	t.Parallel()

	server, client, _ := commenting(t, githubtest.Comment{Body: oldText, User: octo})
	server.Handle(http.MethodPatch, oneCommentPath+"1", githubtest.Answer(404, ""))

	for range 4 {
		if err := client.Comment(t.Context(), testRepository, 12, "new"); err != nil {
			t.Error(err)
		}
	}

	if got := server.Comments(7, 12); len(got) != 2 || got[1].Body != "<!-- womm -->\nnew" {
		t.Errorf("GitHub has %+v, want the deleted one and one more", got)
	}
}

// Without time for another search, womm must not say that GitHub cannot be reached.
func TestCommentDeletedTooLate(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		updates []http.HandlerFunc
		// passed is how long the last update and the second search take.
		passed []time.Duration
		find   http.HandlerFunc
		asked  []string
		stop   bool
	}{
		"before the search":   {[]http.HandlerFunc{githubtest.Answer(429, "", "Retry-After", "59"), githubtest.Answer(404, "")}, seconds(1, 0), githubtest.Answer(200, "[]"), []string{"find", "update 1", "update 1"}, false},
		"after a lost answer": {[]http.HandlerFunc{githubtest.Gone, githubtest.Answer(404, "")}, seconds(59, 0), githubtest.Answer(200, "[]"), []string{"find", "update 1", "update 1"}, false},
		"during the search":   {[]http.HandlerFunc{githubtest.Answer(429, "", "Retry-After", "58"), githubtest.Answer(404, "")}, seconds(1, 1), githubtest.Gone, []string{"find", "update 1", "update 1", "find"}, false},
		"stopped":             {[]http.HandlerFunc{githubtest.Answer(429, "", "Retry-After", "59"), githubtest.Answer(404, "")}, seconds(1, 0), githubtest.Answer(200, "[]"), []string{"find", "update 1", "update 1"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			server, client, fake := commenting(t, githubtest.Comment{Body: oldText, User: octo})
			server.Handle(http.MethodPatch, oneCommentPath+"1", test.updates...)
			server.Handle(http.MethodGet, commentsPath, server.Known, test.find)

			updates := 0
			next := client.http.Transport
			client.http.Transport = roundTrip(func(request *http.Request) (*http.Response, error) {
				response, err := next.RoundTrip(request)

				switch {
				case request.Method == http.MethodPatch:
					updates++
					if updates == 2 {
						fake.time = fake.time.Add(test.passed[0])

						if test.stop {
							cancel()
						}
					}
				case updates == 2:
					fake.time = fake.time.Add(test.passed[1])
				}

				return response, err
			})

			err := client.Comment(ctx, testRepository, 12, "new")
			if test.stop {
				if !errors.Is(err, context.Canceled) {
					t.Errorf("%v, want that womm was stopped", err)
				}
			} else if want := commentProblem + "GitHub does not find the earlier comment of womm any more, and no time was left to look for another. Run womm again: if the comment was deleted, that adds a new one. If this comes back, check that the pull request is still there, and that the token may write to the pull requests of this repository"; err == nil || err.Error() != want || errors.Is(err, ErrMaybeDone) {
				t.Errorf("%v, want %s", err, want)
			}

			if got := askedAbout(t, server); !slices.Equal(got, test.asked) {
				t.Errorf("asked %q, want %q", got, test.asked)
			}
		})
	}
}

// What GitHub itself reports is worth more, and so is any reason before the end.
func TestCommentDeletedAndNoSearch(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		find   http.HandlerFunc
		passed time.Duration
		says   string
	}{
		{githubtest.Answer(500, ""), time.Minute, "GitHub has a fault"},
		{githubtest.Gone, 59*time.Second + 500*time.Millisecond, "GitHub could not be reached"},
	} {
		server, client, fake := commenting(t, githubtest.Comment{Body: oldText, User: octo})
		server.Handle(http.MethodPatch, oneCommentPath+"1", githubtest.Answer(404, ""))
		server.Handle(http.MethodGet, commentsPath, server.Known, test.find)

		next, looks := client.http.Transport, 0
		client.http.Transport = roundTrip(func(request *http.Request) (*http.Response, error) {
			if request.Method == http.MethodGet && strings.HasPrefix(request.URL.Path, commentsPath) {
				looks++
				if looks == 2 {
					fake.time = fake.time.Add(test.passed)
				}
			}

			return next.RoundTrip(request)
		})

		assertFailure(t, client.Comment(t.Context(), testRepository, 12, "new"), Unreachable, test.says)
	}
}

// If the time of the caller is over as well, the error says that too.
func TestCommentDeletedAtTheDeadline(t *testing.T) {
	t.Parallel()

	server, client, fake := commenting(t, githubtest.Comment{Body: oldText, User: octo})
	ctx := within(t, fake, time.Hour)

	server.Handle(http.MethodPatch, oneCommentPath+"1", githubtest.Answer(404, ""))
	server.Handle(http.MethodGet, commentsPath, server.Known, githubtest.Hang)

	next, looks := client.http.Transport, 0
	client.http.Transport = roundTrip(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodGet && strings.HasPrefix(request.URL.Path, commentsPath) {
			looks++
			if looks == 2 {
				fake.time = fake.time.Add(time.Minute)
				close(ctx.over)
			}
		}

		return next.RoundTrip(request)
	})

	err := client.Comment(ctx, testRepository, 12, "new")
	assertFailure(t, err, Unreachable, "womm had no more time to ask GitHub")

	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrMaybeDone) {
		t.Errorf("%v, want that the time is over, and that nothing is open", err)
	}
}
