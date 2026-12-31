package githubtest

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestRepositories(t *testing.T) {
	t.Parallel()

	server := New(t)
	server.AddRepository(7, "octo/app", "octo/old", "cat/app", "octo/other")
	server.AddRepository(8, "octo/other")
	server.AddRepository(9, "octo/broken")
	server.Handle(http.MethodGet, "/repos/octo/broken", Answer(http.StatusBadGateway, "chosen"))

	const (
		app     = `{"id": 7, "name": "another field", "full_name": "octo/app"}`
		moved   = `{"message": "Moved Permanently"}`
		missing = `{"message": "Not Found"}`
	)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	for _, test := range []struct {
		method, path string
		status       int
		body         string
	}{
		{http.MethodGet, "/repos/octo/app", http.StatusOK, app},
		{http.MethodGet, "/repos/Octo/APP", http.StatusOK, app},
		{http.MethodGet, "/repositories/7", http.StatusOK, app},
		{http.MethodGet, "/repos/octo/other", http.StatusOK, `{"id": 8, "name": "another field", "full_name": "octo/other"}`},
		{http.MethodGet, "/repos/octo/old", http.StatusMovedPermanently, moved},
		{http.MethodGet, "/repos/Cat/App", http.StatusMovedPermanently, moved},
		{http.MethodGet, "/repos/octo/broken", http.StatusBadGateway, "chosen"},
		{http.MethodGet, "/repos/octo/missing", http.StatusNotFound, missing},
		{http.MethodGet, "/repos/octo/app/other", http.StatusNotFound, missing},
		{http.MethodGet, "/repos/octo/app/pulls/1", http.StatusNotFound, missing},
		{http.MethodGet, "/repos/octo/apps", http.StatusNotFound, missing},
		{http.MethodGet, "/repositories/70", http.StatusNotFound, missing},
		{http.MethodGet, "/octo/app", http.StatusNotFound, missing},
		{http.MethodPost, "/repos/octo/app", http.StatusNotFound, missing},
		{http.MethodPost, "/repos/octo/old", http.StatusNotFound, missing},
	} {
		request, err := http.NewRequestWithContext(t.Context(), test.method, server.Address+test.path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}

		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if err != nil || response.StatusCode != test.status || string(body) != test.body {
			t.Errorf("%s %s: %d %q, %v", test.method, test.path, response.StatusCode, body, err)
		}

		want := ""
		if test.status == http.StatusMovedPermanently {
			want = server.Address + "/repositories/7"
		}

		if got := response.Header.Get("Location"); got != want {
			t.Errorf("%s %s leads to %q, want %q", test.method, test.path, got, want)
		}
	}
}

func TestStatuses(t *testing.T) {
	t.Parallel()

	const commit = "3f9c2ab0123456789abcdef0123456789abcdef0"

	server := New(t)
	server.AddRepository(7, "octo/app", "octo/old")
	server.AddCommit(7, commit, Status{Context: "a"}, Status{Context: "b", ID: 50, Creator: &User{"octocat", 1}})
	server.AddCommit(7, commit, slices.Repeat([]Status{{Context: "c"}}, 33)...)
	server.AddCommit(7, "many", slices.Repeat([]Status{{Context: "d"}}, 101)...)

	link := func(name, number string) string {
		return "<" + server.Address + "/repositories/7/commits/" + commit + "/statuses?per_page=" + number + `>; rel="` + name + `"`
	}

	for _, test := range []struct {
		path        string
		status      int
		first, size int
		link        string
	}{
		{"/repos/octo/app/commits/" + commit + "/statuses", 200, 34, 30, link("next", "30&page=2") + ", " + link("last", "30&page=2")},
		{"/repos/Octo/App/commits/" + commit + "/statuses?page=2", 200, 4, 5, link("prev", "30&page=1") + ", " + link("first", "30&page=1")},
		{"/repos/octo/old/commits/" + commit + "/statuses?per_page=2&page=2", 200, 32, 2, link("prev", "2&page=1") + ", " + link("first", "2&page=1") + ", " + link("next", "2&page=3") + ", " + link("last", "2&page=18")},
		{"/repositories/7/commits/" + commit + "/statuses?per_page=1000", 200, 34, 35, ""},
		{"/repositories/7/commits/many/statuses?per_page=1000", 200, 135, 100, strings.ReplaceAll(link("next", "100&page=2")+", "+link("last", "100&page=2"), commit, "many")},
		{"/repos/octo/app/commits/" + commit + "/statuses?per_page=35", 200, 34, 35, ""},
		{"/repos/octo/app/commits/" + commit + "/statuses?per_page=100&page=9", 200, 0, 0, link("prev", "100&page=8") + ", " + link("first", "100&page=1")},
		{"/repos/octo/app/commits/" + commit[1:] + "/statuses", 404, 0, 0, ""},
		{"/repos/octo/app/commits/" + commit, 404, 0, 0, ""},
		{"/repos/octo/app/" + commit + "/statuses", 404, 0, 0, ""},
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.Address+test.path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}

		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if err != nil || response.StatusCode != test.status || response.Header.Get("Link") != test.link {
			t.Errorf("%s: %d, link %q, %v, want %q", test.path, response.StatusCode, response.Header.Get("Link"), err, test.link)
		}

		if _, sent := response.Header["Link"]; sent && test.link == "" {
			t.Errorf("%s: the header Link is there, and empty", test.path)
		}

		if test.status != http.StatusOK {
			continue
		}

		var got []Status
		if err := json.Unmarshal(body, &got); err != nil || got == nil || len(got) != test.size || len(got) > 0 && got[0].ID != int64(test.first) {
			t.Errorf("%s: %s, %v", test.path, body, err)
		}

		// The one that was given an ID stands where it was posted.
		if test.size == 35 && (got[33].ID != 50 || got[33].Creator.Login != "octocat" || got[34].ID != 1 || got[34].Creator != nil) {
			t.Errorf("%s: the oldest are %+v", test.path, got[33:])
		}
	}
}

func TestPullRequests(t *testing.T) {
	t.Parallel()

	server := New(t)
	server.AddRepository(7, "octo/app", "octo/old")
	server.AddPullRequests(7, PullRequest{Number: 1, Commit: "a", Fork: 7}, PullRequest{Number: 2, Commit: "b", Closed: true})
	server.AddPullRequests(7, PullRequest{Number: 3, Commit: "c"})

	const (
		first  = `{"base":{"repo":{"id":7}},"head":{"repo":{"id":7},"sha":"a"},"number":1,"state":"open"}`
		second = `{"base":{"repo":{"id":7}},"head":{"repo":null,"sha":"b"},"number":2,"state":"closed"}`
		third  = `{"base":{"repo":{"id":7}},"head":{"repo":null,"sha":"c"},"number":3,"state":"open"}`
	)

	assert := func(path, want string) {
		t.Helper()

		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.Address+path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}

		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if err != nil || response.StatusCode != http.StatusOK || string(body) != want {
			t.Errorf("%s: %d %s, %v, want %s", path, response.StatusCode, body, err, want)
		}
	}

	assert("/repos/octo/app/pulls", "["+third+","+first+"]")
	assert("/repos/octo/old/pulls?state=open", "["+third+","+first+"]")
	assert("/repos/octo/app/pulls?state=closed", "["+second+"]")
	assert("/repos/octo/app/pulls?state=all", "["+third+","+second+","+first+"]")
	assert("/repos/octo/app/pulls?state=all&per_page=2&page=2", "["+first+"]")

	server.IgnoreState()
	assert("/repos/octo/app/pulls?state=open", "["+third+","+second+","+first+"]")
}

func TestPostStatus(t *testing.T) {
	t.Parallel()

	server := New(t)
	server.AddRepository(6, "octo/other", "octo/app")
	server.AddRepository(7, "octo/app")
	server.AddCommit(7, "full", slices.Repeat([]Status{{State: "success", Context: "full"}}, 999)...)

	post := func(path, body string) string {
		t.Helper()

		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.Address+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return "gone"
		}

		answer, err := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if err != nil {
			t.Fatal(err)
		}

		return response.Status[:4] + string(answer)
	}

	assert := func(path, body, want string) {
		t.Helper()

		if got := post(path, body); !strings.Contains(got, want) {
			t.Errorf("%s with %.200s: %s, want %s", path, body, got, want)
		}
	}

	const (
		path = "/repos/octo/app/statuses/full"
		good = `{"state": "failure", "context": "FULL", "description": "d"}`
	)

	assert(path, good, "404 ")
	server.SetAccount(User{"octocat", 1})
	assert("/user", "", "404 ")
	assert("/repos/octo/app/statuses/other", good, "No commit found")
	assert("/repos/octo/other/statuses/full", good, "No commit found")
	assert("/repos/octo/app/status/full", good, "404 ")
	assert(path, `{"state": "passed"}`, "this is no status")
	assert(path, `{"state": "success", "target": "a"}`, "this is no status")
	assert(path, `{"state": "success", "description": "`+strings.Repeat("é", 141)+`"}`, "too long")
	assert(path, `{"state": "success", "context": "a", "description": "`+strings.Repeat("é", 140)+`"}`, "201 ")
	assert(path, good, `201 {"id":1001,"state":"failure","context":"FULL","description":"d","creator":{"login":"octocat","id":1}}`)
	assert(path, good, "maximum number of statuses")

	server.Handle(http.MethodPost, path, server.Lost(Gone), server.Known)
	assert(path, `{"state": "success", "context": "b"}`, "gone")
	assert(path, `{"state": "success", "context": "b"}`, `201 {"id":1003,`)
}

func TestComments(t *testing.T) {
	t.Parallel()

	server := New(t)
	server.SetAccount(User{"octocat", 1})
	server.AddRepository(7, "octo/app")
	server.AddPullRequests(7, PullRequest{Number: 3})
	server.AddComments(7, 3, Comment{Body: "a"}, Comment{ID: 5, Body: "b", User: &User{"other", 2}}, Comment{Body: "c"})

	assert := func(method, path, body, want string) {
		t.Helper()

		request, err := http.NewRequestWithContext(t.Context(), method, server.Address+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}

		answer, err := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if got := response.Status[:4] + string(answer); err != nil || !strings.Contains(got, want) {
			t.Errorf("%s %s with %.200s: %s, %v, want %s", method, path, body, got, err, want)
		}
	}

	const (
		list = "/repos/octo/app/issues/3/comments"
		one  = "/repos/octo/app/issues/comments/"
	)

	assert(http.MethodGet, list, "", `200 [{"id":1,"body":"a","user":null},{"id":5,"body":"b","user":{"login":"other","id":2}},{"id":6,"body":"c","user":null}]`)
	assert(http.MethodGet, list+"?per_page=1&page=3", "", `200 [{"id":6,`)
	assert(http.MethodGet, "/repos/octo/app/issues/4/comments", "", "404 ")
	assert(http.MethodPost, "/repos/octo/app/issues/4/comments", `{"body": "d"}`, "404 ")
	assert(http.MethodPost, list, `{"body": ""}`, "this is no comment")
	assert(http.MethodPost, list, `{"body": "d", "user": 1}`, "this is no comment")
	assert(http.MethodPost, list, `{"body": "`+strings.Repeat("é", 65537)+`"}`, "too long")
	assert(http.MethodPost, list, `{"body": "d"}`, `201 {"id":7,"body":"d","user":{"login":"octocat","id":1}}`)
	assert(http.MethodPatch, one+"5", `{"body": "e"}`, `200 {"id":5,"body":"e","user":{"login":"other","id":2}}`)
	assert(http.MethodPatch, one+"4", `{"body": "e"}`, "404 ")
	assert(http.MethodPost, one+"5", `{"body": "e"}`, "404 ")
	assert(http.MethodPatch, list, `{"body": "e"}`, "404 ")

	if got := server.Comments(7, 3); len(got) != 4 || got[1].Body != "e" {
		t.Errorf("%+v", got)
	}

	server.DeleteComments(7, 3)
	assert(http.MethodPatch, one+"5", `{"body": "e"}`, "404 ")
	assert(http.MethodGet, list, "", "200 []")
}
