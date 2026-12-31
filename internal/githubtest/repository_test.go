package githubtest

import (
	"io"
	"net/http"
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
