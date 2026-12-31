package githubtest

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestServer(t *testing.T) {
	t.Parallel()

	server := New(t)
	server.Handle(http.MethodPost, "/a", Answer(http.StatusCreated, "one", "X-Kind", "first"), Answer(http.StatusOK, "two"))

	for _, test := range []struct {
		method, path string
		status       int
		body, kind   string
	}{
		{http.MethodPost, "/a?b=c", http.StatusCreated, "one", "first"},
		{http.MethodPost, "/a", http.StatusOK, "two", ""},
		{http.MethodPost, "/a", http.StatusOK, "two", ""},
		{http.MethodGet, "/a", http.StatusNotFound, `{"message": "Not Found"}`, ""},
	} {
		request, err := http.NewRequestWithContext(t.Context(), test.method, server.Address+test.path, strings.NewReader("sent"))
		if err != nil {
			t.Fatal(err)
		}

		request.Header.Set("X-Asked", "yes")

		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}

		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if err != nil || response.StatusCode != test.status || string(body) != test.body || response.Header.Get("X-Kind") != test.kind {
			t.Errorf("%s %s: %d %q, %v", test.method, test.path, response.StatusCode, body, err)
		}
	}

	requests := server.Requests()
	if len(requests) != 4 || requests[0].Method != http.MethodPost || requests[0].Path != "/a?b=c" ||
		requests[0].Body != "sent" || requests[0].Header.Get("X-Asked") != "yes" || requests[3].Method != http.MethodGet {
		t.Errorf("recorded %+v", requests)
	}
}
