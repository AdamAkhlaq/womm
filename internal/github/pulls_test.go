package github

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

func TestPullRequests(t *testing.T) {
	t.Parallel()

	const other = "0123456789abcdef0123456789abcdef01234567"

	ours := func(number int64) githubtest.PullRequest {
		return githubtest.PullRequest{Number: number, Commit: testCommit, Fork: 7}
	}

	// others have the numbers from 1001 on.
	others := func(count int) []githubtest.PullRequest {
		var all []githubtest.PullRequest
		for i := range count {
			all = append(all, githubtest.PullRequest{Number: int64(1001 + i), Commit: other, Fork: 7})
		}

		return all
	}

	for _, test := range []struct {
		name string
		// opened has the oldest first.
		opened []githubtest.PullRequest
		want   []int64
		pages  int
	}{
		{"none", nil, nil, 1},
		{"only others", others(100), nil, 1},
		{"ours", append(others(3), ours(42)), []int64{42}, 1},
		{"two of ours", []githubtest.PullRequest{ours(41), others(1)[0], ours(42)}, []int64{42, 41}, 1},
		{"from a fork", []githubtest.PullRequest{{Number: 42, Commit: testCommit, Fork: 8}}, []int64{42}, 1},
		{"from a fork that is gone", []githubtest.PullRequest{{Number: 42, Commit: testCommit}}, []int64{42}, 1},
		{"closed", []githubtest.PullRequest{{Number: 42, Commit: testCommit, Closed: true}}, nil, 1},
		{"on the third page", append([]githubtest.PullRequest{ours(42)}, others(200)...), []int64{42}, 3},
		{"on two pages", append(append([]githubtest.PullRequest{ours(41)}, others(100)...), ours(42)), []int64{42, 41}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			server.AddRepository(8, "cat/app")
			server.AddPullRequests(8, ours(5))
			server.AddRepository(7, "octo/app")
			server.AddPullRequests(7, test.opened...)
			client, _ := testClient(t, server.Address)

			got, all, err := client.PullRequests(t.Context(), testRepository, testCommit)
			if err != nil || !all || !slices.Equal(got, test.want) {
				t.Errorf("%d, %t, %v, want %d", got, all, err, test.want)
			}

			requests := server.Requests()
			if len(requests) != test.pages {
				t.Errorf("%d requests, want %d", len(requests), test.pages)
			}

			for i, request := range requests {
				if want := fmt.Sprintf("/repos/octo/app/pulls?state=open&per_page=100&page=%d", i+1); request.Path != want {
					t.Errorf("asked %s, want %s", request.Path, want)
				}
			}
		})
	}
}

// pull is a pull request in an answer, as JSON.
func pull(number int, state, commit, base string) string {
	return fmt.Sprintf(`{"number": %d, "state": %q, "head": {"sha": %q, "repo": null}, "base": {"repo": %s}}`, number, state, commit, base)
}

// One that is opened between two requests moves the last of a page to the next one.
func TestPullRequestsOnTwoPages(t *testing.T) {
	t.Parallel()

	first := "[" + pull(42, "open", testCommit, `{"id": 7}`) + "]"
	second := "[" + pull(42, "open", testCommit, `{"id": 7}`) + "," + pull(41, "open", testCommit, `{"id": 7}`) + "]"

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/repos/octo/app/pulls", githubtest.Answer(200, first, "Link", `<a>; rel="next"`), githubtest.Answer(200, second))
	client, _ := testClient(t, server.Address)

	if got, all, err := client.PullRequests(t.Context(), testRepository, testCommit); err != nil || !all || !slices.Equal(got, []int64{42, 41}) {
		t.Errorf("%d, %t, %v, want 42 once, and 41", got, all, err)
	}
}

func TestPullRequestsFailures(t *testing.T) {
	t.Parallel()

	const (
		start     = "could not look for the open pull requests of the commit 3f9c2ab in octo/app: "
		no        = "a pull request that is not open, or has no number or head) (HTTP status 200)"
		elsewhere = "Try again, and look for a newer womm if it stays like this (the answer has the pull request 41, which is into another repository or does not say into which) (HTTP status 200). If a newer womm says this too, report it at https://github.com/AdamAkhlaq/womm/issues"
	)

	answer := func(content string) []http.HandlerFunc {
		return []http.HandlerFunc{githubtest.Answer(200, content)}
	}

	for _, test := range []struct {
		name    string
		answers []http.HandlerFunc
		reason  Reason
		says    string
	}{
		{"not found", []http.HandlerFunc{githubtest.Answer(404, "")}, NotFound, start + "GitHub cannot find this, or the token may not see it (HTTP status 404). Check that the account of the token from WOMM_GITHUB_TOKEN may see the repository"},
		{"second page", []http.HandlerFunc{githubtest.Answer(200, "["+pull(42, "open", testCommit, `{"id": 7}`)+"]", "Link", `<http://127.0.0.1:1/a>; rel="next"`), githubtest.Answer(403, "")}, NotAllowed, "(HTTP status 403). Check that the token may read the pull requests of this repository, and whether its organisation has to approve the token first"},
		{"no list", answer("{}"), BadAnswer, start + "GitHub gave an answer that womm cannot use"},
		{"null", answer("null"), BadAnswer, "(the answer is not a list) (HTTP status 200)"},
		{"null on the second page", []http.HandlerFunc{githubtest.Answer(200, "[]", "Link", `<a>; rel="next"`), githubtest.Answer(200, "null")}, BadAnswer, "not a list"},
		{"null in the list", answer("[null]"), BadAnswer, no},
		{"nothing in it", answer("[{}]"), BadAnswer, no},
		{"no number", answer("[" + pull(0, "open", testCommit, `{"id": 7}`) + "]"), BadAnswer, no},
		{"closed", answer("[" + pull(42, "closed", testCommit, `{"id": 7}`) + "]"), BadAnswer, no},
		{"no state", answer("[" + pull(42, "", testCommit, `{"id": 7}`) + "]"), BadAnswer, no},
		{"no commit", answer("[" + pull(42, "open", "", `{"id": 7}`) + "]"), BadAnswer, no},
		{"a short commit", answer("[" + pull(42, "open", testCommit[:7], `{"id": 7}`) + "]"), BadAnswer, no},
		{"no base repository", answer("[" + pull(41, "open", testCommit, "null") + "]"), BadAnswer, elsewhere},
		{"into another repository", answer("[" + pull(42, "open", testCommit, `{"id": 7}`) + "," + pull(41, "open", testCommit, `{"id": 70}`) + "]"), BadAnswer, start + "GitHub gave an answer that womm cannot use. " + elsewhere},
		{"into another repository, with another head", answer("[" + pull(41, "open", strings.Repeat("0", 40), `{"id": 70}`) + "]"), BadAnswer, elsewhere},
		{"into another repository, on the second page", []http.HandlerFunc{githubtest.Answer(200, "["+pull(42, "open", testCommit, `{"id": 7}`)+"]", "Link", `<a>; rel="next"`), githubtest.Answer(200, "["+pull(41, "open", testCommit, `{"id": 70}`)+"]")}, BadAnswer, elsewhere},
		{"a good one before", answer("[" + pull(42, "open", testCommit, `{"id": 7}`) + "," + pull(41, "", testCommit, `{"id": 7}`) + "]"), BadAnswer, no},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			server.Handle(http.MethodGet, "/repos/octo/app/pulls", test.answers...)
			client, _ := testClient(t, server.Address)

			got, all, err := client.PullRequests(t.Context(), testRepository, testCommit)
			assertFailure(t, err, test.reason, test.says)

			if advice := strings.Contains(err.Error(), ". Check that"); advice != (test.reason != BadAnswer) {
				t.Errorf("%v: advice: %t", err, advice)
			}

			if got != nil || all {
				t.Errorf("%d and %t come with the error", got, all)
			}
		})
	}
}

func TestPullRequestsOfAnUnknownRepository(t *testing.T) {
	t.Parallel()

	for name, repository := range map[string]KnownRepository{
		"nothing": {}, "no id": {Repository: testRepository.Repository}, "an id below zero": {Repository: testRepository.Repository, ID: -7},
	} {
		server := githubtest.New(t)
		server.AddRepository(7, "octo/app")
		client, _ := testClient(t, server.Address)

		_, all, err := client.PullRequests(t.Context(), repository, testCommit)
		if err == nil || all || !strings.Contains(err.Error(), "has not looked up on GitHub. This is a fault in womm") {
			t.Errorf("%s: %t, %v", name, all, err)
		}

		if requests := server.Requests(); len(requests) != 0 {
			t.Errorf("%s: %d requests, want none", name, len(requests))
		}
	}
}

// Without this, a GitHub that sends closed ones too would get comments on them.
func TestPullRequestsOfAnyState(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.AddRepository(7, "octo/app")
	server.AddPullRequests(7, githubtest.PullRequest{Number: 42, Commit: testCommit, Closed: true})
	server.IgnoreState()
	client, _ := testClient(t, server.Address)

	_, _, err := client.PullRequests(t.Context(), testRepository, testCommit)
	assertFailure(t, err, BadAnswer, "a pull request that is not open")
}

func TestPullRequestsBeyondTheLastPage(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/repos/octo/app/pulls", githubtest.Answer(200, "["+pull(42, "open", testCommit, `{"id": 7}`)+"]", "Link", `<a>; rel="next"`))
	client, _ := testClient(t, server.Address)

	if got, all, err := client.PullRequests(t.Context(), testRepository, testCommit); err != nil || all || !slices.Equal(got, []int64{42}) {
		t.Errorf("%d, %t, %v, want 42, and that there can be others", got, all, err)
	}

	if requests := server.Requests(); len(requests) != 100 {
		t.Errorf("%d requests, want 100", len(requests))
	}
}

// The minute in which womm tries again is for all pages together.
func TestPullRequestsHaveOneMinute(t *testing.T) {
	t.Parallel()

	fault, next := githubtest.Answer(500, ""), githubtest.Answer(200, "[]", "Link", `<a>; rel="next"`)
	answers := slices.Concat(slices.Repeat([]http.HandlerFunc{fault}, 5), []http.HandlerFunc{next, fault})

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/repos/octo/app/pulls", answers...)
	client, fake := testClient(t, server.Address)

	_, _, err := client.PullRequests(t.Context(), testRepository, testCommit)
	assertFailure(t, err, Unreachable, "(HTTP status 500)")

	// 31 seconds for the first page and 15 for the second.
	if want := seconds(1, 2, 4, 8, 16, 1, 2, 4, 8); !slices.Equal(fake.waits, want) {
		t.Errorf("waited %v, want %v", fake.waits, want)
	}
}

func TestPullRequestsOfNoCommit(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	client, _ := testClient(t, server.Address)

	if _, _, err := client.PullRequests(t.Context(), testRepository, testCommit[:7]); err == nil || !strings.Contains(err.Error(), "not a full SHA-1 hash") {
		t.Errorf("%v, want that this is no full hash", err)
	}

	if requests := server.Requests(); len(requests) != 0 {
		t.Errorf("%d requests for what is no commit", len(requests))
	}
}
