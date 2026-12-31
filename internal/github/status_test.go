package github

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

const testCommit = "3f9c2ab0123456789abcdef0123456789abcdef0"

var testRepository = KnownRepository{Repository{"octo", "app", FromOrigin}, 7, PushNotSaid, false}

func TestStatus(t *testing.T) {
	t.Parallel()

	octo := &githubtest.User{Login: "octocat", ID: 1}
	womm := githubtest.Status{ID: 5000, State: "success", Context: "womm", Description: "4 checks passed", Creator: octo}
	found := &Status{ID: 5000, State: StateSuccess, Description: "4 checks passed", Creator: "octocat"}

	others := func(number int) []githubtest.Status {
		return slices.Repeat([]githubtest.Status{{State: "failure", Context: "womm/other", Creator: octo}}, number)
	}

	for _, test := range []struct {
		name string
		// posted has the oldest first.
		posted []githubtest.Status
		want   *Status
		pages  int
	}{
		{"none", nil, nil, 1},
		{"only others", others(3), nil, 1},
		{"a full page of others", others(100), nil, 1},
		{"two pages of others", others(101), nil, 2},
		{"ours", []githubtest.Status{womm}, found, 1},
		{"the newest of ours", []githubtest.Status{{State: "failure", Context: "womm"}, womm, others(1)[0]}, found, 1},
		{"other letter case", []githubtest.Status{womm, {ID: 6000, State: "failure", Context: "WoMM"}}, &Status{ID: 6000, State: StateFailure}, 1},
		{"a space after the name", []githubtest.Status{womm, {State: "failure", Context: "womm "}, {State: "failure"}}, found, 1},
		{"on the second page", append([]githubtest.Status{womm}, others(100)...), found, 2},
		{"on the first page of three", append(others(250), womm), found, 1},
		{"pending", []githubtest.Status{{ID: 9, State: "pending", Context: "womm"}}, &Status{ID: 9, State: StatePending}, 1},
		{"error", []githubtest.Status{{ID: 9, State: "error", Context: "womm"}}, &Status{ID: 9, State: StateError}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			server.AddRepository(7, "octo/app")
			server.AddCommit(7, testCommit, test.posted...)
			client, _ := testClient(t, server.Address)

			got, err := client.Status(t.Context(), testRepository, testCommit)
			if err != nil || (got == nil) != (test.want == nil) || got != nil && *got != *test.want {
				t.Errorf("%+v, %v, want %+v", got, err, test.want)
			}

			requests := server.Requests()
			if len(requests) != test.pages {
				t.Errorf("%d requests, want %d", len(requests), test.pages)
			}

			for i, request := range requests {
				if want := "/repos/octo/app/commits/" + testCommit + "/statuses?per_page=100&page=" + string(rune('1'+i)); request.Path != want {
					t.Errorf("asked %s, want %s", request.Path, want)
				}
			}
		})
	}
}

func TestStatusFailures(t *testing.T) {
	t.Parallel()

	const (
		path  = "/repos/octo/app/commits/" + testCommit + "/statuses"
		start = "could not read the statuses of the commit 3f9c2ab in octo/app: "
		no    = "a womm status without an id or without a state that womm knows) (HTTP status 200)"

		nameless = "the answer is not a list of statuses that each have a name) (HTTP status 200)"
		older    = `{"id": 4, "state": "success", "context": "womm"}]`
	)

	next := githubtest.Answer(200, "[]", "Link", `<http://127.0.0.1:1/a>; rel="next"`)

	for _, test := range []struct {
		name    string
		answers []http.HandlerFunc
		reason  Reason
		says    string
	}{
		{"not found", []http.HandlerFunc{githubtest.Answer(404, "")}, NotFound, start + "GitHub cannot find this, or the token may not see it (HTTP status 404). Check that the commit is pushed, and that the account of the token from WOMM_GITHUB_TOKEN may see the repository"},
		{"null", []http.HandlerFunc{githubtest.Answer(200, "null")}, BadAnswer, start + "GitHub gave an answer that womm cannot use. Try again, and look for a newer womm if it stays like this (" + nameless},
		{"null on the second page", []http.HandlerFunc{next, githubtest.Answer(200, "null")}, BadAnswer, nameless},
		{"null in the list", []http.HandlerFunc{githubtest.Answer(200, "[null]")}, BadAnswer, nameless},
		{"nothing in it", []http.HandlerFunc{githubtest.Answer(200, "[{}]")}, BadAnswer, nameless},
		{"no name", []http.HandlerFunc{githubtest.Answer(200, `[{"id": 9, "state": "failure"},`+older)}, BadAnswer, nameless},
		{"the name null", []http.HandlerFunc{githubtest.Answer(200, `[{"id": 9, "state": "failure", "context": null},`+older)}, BadAnswer, nameless},
		{"null before an older one", []http.HandlerFunc{githubtest.Answer(200, "[null,"+older)}, BadAnswer, nameless},
		{"no list", []http.HandlerFunc{githubtest.Answer(200, "{}")}, BadAnswer, "not what womm expects"},
		{"no state", []http.HandlerFunc{githubtest.Answer(200, `[{"id": 1, "context": "womm"}]`)}, BadAnswer, no},
		{"a new state", []http.HandlerFunc{githubtest.Answer(200, `[{"id": 1, "context": "womm", "state": "Success"}]`)}, BadAnswer, no},
		{"no id", []http.HandlerFunc{githubtest.Answer(200, `[{"context": "womm", "state": "success"}]`)}, BadAnswer, no},
		{"an id below zero", []http.HandlerFunc{githubtest.Answer(200, `[{"id": -1, "context": "womm", "state": "success"}]`)}, BadAnswer, no},
		{"second page refused", []http.HandlerFunc{next, githubtest.Answer(422, "")}, Refused, "(HTTP status 422)"},
		{"no list on the second page", []http.HandlerFunc{next, githubtest.Answer(200, "{}")}, BadAnswer, "not what womm expects"},
		{"second page", []http.HandlerFunc{next, githubtest.Answer(403, "")}, NotAllowed, "(HTTP status 403). Check that the token may read the commit statuses of this repository, and whether its organisation has to approve the token first"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			server.Handle(http.MethodGet, path, test.answers...)
			client, _ := testClient(t, server.Address)

			got, err := client.Status(t.Context(), testRepository, testCommit)
			assertFailure(t, err, test.reason, test.says)

			if advice := strings.Contains(err.Error(), ". Check that"); advice != (test.reason != BadAnswer && test.reason != Refused) {
				t.Errorf("%v: advice: %t", err, advice)
			}

			if got != nil {
				t.Errorf("%+v comes with the error", got)
			}
		})
	}
}

func TestStatusBeforeOneWithoutName(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/repos/octo/app/commits/"+testCommit+"/statuses", githubtest.Answer(200, `[{"id": 4, "state": "success", "context": "womm"}, {}, null]`))
	client, _ := testClient(t, server.Address)

	if got, err := client.Status(t.Context(), testRepository, testCommit); err != nil || got == nil || got.ID != 4 {
		t.Errorf("%+v, %v, want the status 4", got, err)
	}
}

func TestNextPage(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		links []string
		pages int
	}{
		{[]string{`<https://a/?page=1>; rel="prev"`, `<https://a/?page=3>; rel="next"`}, 2},
		{[]string{`<https://a/next?rel=next>; rel="last"`}, 1},
	} {
		server := githubtest.New(t)
		server.Handle(http.MethodGet, "/repos/octo/app/commits/"+testCommit+"/statuses", func(writer http.ResponseWriter, request *http.Request) {
			writer.Header()["Link"] = test.links
			githubtest.Answer(200, "[]")(writer, request)
		}, githubtest.Answer(200, "[]"))
		client, _ := testClient(t, server.Address)

		if got, err := client.Status(t.Context(), testRepository, testCommit); got != nil || err != nil {
			t.Errorf("%q: %+v, %v", test.links, got, err)
		}

		if requests := server.Requests(); len(requests) != test.pages {
			t.Errorf("%q: %d requests, want %d", test.links, len(requests), test.pages)
		}
	}
}

// The minute in which womm tries again is for all pages together.
func TestStatusHasOneMinute(t *testing.T) {
	t.Parallel()

	fault, next := githubtest.Answer(500, ""), githubtest.Answer(200, "[]", "Link", `<a>; rel="next"`)

	answers := slices.Concat(slices.Repeat([]http.HandlerFunc{fault}, 5), []http.HandlerFunc{next}, slices.Repeat([]http.HandlerFunc{fault}, 4), []http.HandlerFunc{next, fault})

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/repos/octo/app/commits/"+testCommit+"/statuses", answers...)
	client, fake := testClient(t, server.Address)

	_, err := client.Status(t.Context(), testRepository, testCommit)
	assertFailure(t, err, Unreachable, "(HTTP status 500)")

	// 31 seconds for the first page, 15 for the second, and 7 for the third.
	if want := seconds(1, 2, 4, 8, 16, 1, 2, 4, 8, 1, 2, 4); !slices.Equal(fake.waits, want) {
		t.Errorf("waited %v, want %v", fake.waits, want)
	}
}

func TestStatusGivesUp(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/repos/octo/app/commits/"+testCommit+"/statuses", githubtest.Answer(200, `[{"context": "other"}]`, "Link", `<a>; rel="next"`))
	client, _ := testClient(t, server.Address)

	got, err := client.Status(t.Context(), testRepository, testCommit)
	if got != nil || err == nil || !strings.Contains(err.Error(), "more than 10000, and womm found none of its own") {
		t.Errorf("%+v, %v", got, err)
	}

	if requests := server.Requests(); len(requests) != 100 {
		t.Errorf("%d requests, want 100", len(requests))
	}
}

// Anything but a full hash could be the name of a branch, which moves.
func TestStatusOfNoCommit(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	client, _ := testClient(t, server.Address)

	for _, commit := range []string{"", "main", testCommit[:39], testCommit + "0", strings.ToUpper(testCommit), "g" + testCommit[1:], testCommit + "\n", testCommit + testCommit[:24]} {
		if _, err := client.Status(t.Context(), testRepository, commit); err == nil || !strings.Contains(err.Error(), "not a full SHA-1 hash") {
			t.Errorf("%q: %v", commit, err)
		}
	}

	if requests := server.Requests(); len(requests) != 0 {
		t.Errorf("%d requests for what is no commit", len(requests))
	}
}
