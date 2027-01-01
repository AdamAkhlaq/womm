package github

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const (
	development = "(devel)"
	octocat     = `{"login": "octo-cat_1", "id": 1}`
)

// clock stands still until something waits.
type clock struct {
	time  time.Time
	waits []time.Duration
}

func (c *clock) wait(_ context.Context, duration time.Duration) {
	c.waits = append(c.waits, duration)
	c.time = c.time.Add(duration)

	if len(c.waits) > 100 {
		panic("womm goes on for ever")
	}
}

func testClient(t *testing.T, address string) (*Client, *clock) {
	t.Helper()

	environ := []string{"WOMM_GITHUB_TOKEN=" + madeUp, "WOMM_TEST_API_URL=" + address}

	client, err := NewClient(NewLogin(environ), environ, development)
	if err != nil {
		t.Fatal(err)
	}

	fake := &clock{time: time.Date(2027, time.January, 2, 3, 4, 5, 0, time.UTC)}
	client.wait = fake.wait
	client.now = func() time.Time { return fake.time }

	return client, fake
}

func TestAccount(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/user", githubtest.Answer(http.StatusOK, octocat))
	client, _ := testClient(t, server.Address)

	for range 2 {
		if account, err := client.Account(t.Context()); err != nil || account != "octo-cat_1" {
			t.Fatalf("%q, %v", account, err)
		}
	}

	requests := server.Requests()
	if len(requests) != 1 {
		t.Fatalf("%d requests, want one", len(requests))
	}

	for name, want := range map[string]string{
		"Authorization": "Bearer " + madeUp, "Accept": "application/vnd.github+json",
		"X-Github-Api-Version": "2022-11-28", "User-Agent": "womm/(devel)",
	} {
		if got := requests[0].Header.Get(name); got != want {
			t.Errorf("the header %s is not what it should be", name)
		}
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()

	const reset = 1798859105 // One minute after the clock starts.

	answer := githubtest.Answer
	message := func(text string) string { return fmt.Sprintf(`{"message": %q}`, text) }

	for _, test := range []struct {
		name    string
		answers []http.HandlerFunc
		// reason is empty when the account is found.
		reason Reason
		says   string
		waits  []time.Duration
	}{
		{"bad token", []http.HandlerFunc{answer(401, message("Bad credentials"))}, BadToken, `the token from WOMM_GITHUB_TOKEN. It may have expired or been withdrawn. Set it to one that works, or unset it to use the login of the GitHub CLI (HTTP status 401, and GitHub said "Bad credentials")`, nil},
		{"not allowed", []http.HandlerFunc{answer(403, message("Resource not accessible"))}, NotAllowed, `(HTTP status 403, and GitHub said "Resource not accessible"). It has to be the token of a person`, nil},
		{"not found", []http.HandlerFunc{answer(404, "")}, NotFound, "or the token may not see it (HTTP status 404)", nil},
		{"another status", []http.HandlerFunc{answer(418, "")}, BadAnswer, "cannot use", nil},
		{"not modified", []http.HandlerFunc{answer(304, "")}, BadAnswer, "if it stays like this (HTTP status 304)", nil},
		{"no content", []http.HandlerFunc{answer(204, "")}, BadAnswer, "status 204", nil},
		{"not found, with the limit used up", []http.HandlerFunc{answer(404, "", "X-RateLimit-Remaining", "0")}, NotFound, "", nil},
		{"control characters in a message", []http.HandlerFunc{answer(401, `{"message": "a\u001b[1m\nb"}`)}, BadToken, `"a\x1b[1m\nb"`, nil},
		{"a long message", []http.HandlerFunc{answer(401, message(strings.Repeat("a", 300)))}, BadToken, `"` + strings.Repeat("a", 200) + `"`, nil},

		{"server error, then well", []http.HandlerFunc{answer(500, ""), answer(503, ""), answer(200, octocat)}, "", "", seconds(1, 2)},
		{"server error for good", []http.HandlerFunc{answer(502, message("Bad gateway"))}, Unreachable, "GitHub has a fault at the moment. Try again later", seconds(1, 2, 4, 8, 16)},
		{"cut off, then well", []http.HandlerFunc{githubtest.Cut(`{"login": "x"`), answer(200, octocat)}, "", "", seconds(1)},
		{"cut off for good", []http.HandlerFunc{githubtest.Cut(octocat)}, Unreachable, "GitHub could not be reached. Try again later, and see https://www.githubstatus.com (the connection ended too early", seconds(1, 2, 4, 8, 16)},

		{"gone, then well", []http.HandlerFunc{githubtest.Gone, answer(200, octocat)}, "", "", seconds(1)},
		{"gone for good", []http.HandlerFunc{githubtest.Gone}, Unreachable, "(the connection ended too early)", seconds(1, 2, 4, 8, 16)},

		{"asked to wait", []http.HandlerFunc{answer(429, "", "Retry-After", "7"), answer(200, octocat)}, "", "", seconds(7)},
		{"asked to wait less than womm would", []http.HandlerFunc{answer(403, "", "Retry-After", "0"), answer(200, octocat)}, "", "", seconds(1)},
		{"asked not to wait, for good", []http.HandlerFunc{answer(429, "", "Retry-After", "0")}, RateLimited, "for a while", seconds(1, 2, 4, 8, 16)},
		{"asked to wait too long", []http.HandlerFunc{answer(403, message("Slow down"), "Retry-After", "60")}, RateLimited, "until 03:05:05 on 2 January 2027 UTC. Run womm again after that", nil},
		{"asked to wait in all too long", []http.HandlerFunc{answer(429, "", "Retry-After", "59"), answer(429, "", "Retry-After", "1")}, RateLimited, "until 03:05:05", seconds(59)},
		{"limit is used up", []http.HandlerFunc{answer(403, "", "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", strconv.Itoa(reset-30)), answer(200, octocat)}, "", "", seconds(30)},
		{"limit is used up for long", []http.HandlerFunc{answer(403, "", "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", strconv.Itoa(reset))}, RateLimited, "until ", nil},
		{"limit is not used up", []http.HandlerFunc{answer(403, "", "X-RateLimit-Remaining", "9", "X-RateLimit-Reset", strconv.Itoa(reset-30))}, NotAllowed, "", nil},
		{"limit until a time that has passed", []http.HandlerFunc{answer(403, "", "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "1")}, RateLimited, "from this account for a while. Run womm again later (", seconds(1, 2, 4, 8, 16)},
		{"limit for a day", []http.HandlerFunc{answer(429, "", "Retry-After", "86400")}, RateLimited, "until 03:04:05 on 3 January 2027 UTC", nil},
		{"limit for more than a day", []http.HandlerFunc{answer(429, "", "Retry-After", "86401")}, RateLimited, "for a while", nil},
		{"limit without a time", []http.HandlerFunc{answer(429, "", "X-RateLimit-Remaining", "9", "X-RateLimit-Reset", strconv.Itoa(reset-30))}, RateLimited, "until 03:05:05", nil},
		{"limit only in the message", []http.HandlerFunc{answer(403, message("You have exceeded a secondary Rate Limit"))}, RateLimited, "until 03:05:05", nil},

		{"no JSON", []http.HandlerFunc{answer(200, "<html>")}, BadAnswer, "not what womm expects", nil},
		{"no name", []http.HandlerFunc{answer(200, "{}")}, BadAnswer, "no name or no id of an account", nil},
		{"no id", []http.HandlerFunc{answer(200, `{"login": "octo-cat_1"}`)}, BadAnswer, "no name or no id of an account", nil},
		{"a strange name", []http.HandlerFunc{answer(200, `{"login": "a\u001bb", "id": 1}`)}, BadAnswer, "no name or no id of an account", nil},
		{"a space in the name", []http.HandlerFunc{answer(200, `{"login": "a b", "id": 1}`)}, BadAnswer, "no name or no id of an account", nil},
		{"a name that is too long", []http.HandlerFunc{answer(200, `{"login": "`+strings.Repeat("a", 101)+`", "id": 1}`)}, BadAnswer, "no name or no id of an account", nil},
		{"endless", []http.HandlerFunc{githubtest.Endless(strings.Repeat(" ", 1<<16))}, BadAnswer, "too long", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			server.Handle(http.MethodGet, "/user", test.answers...)
			client, fake := testClient(t, server.Address)

			account, err := client.Account(t.Context())
			if test.reason == "" {
				if err != nil || account != "octo-cat_1" {
					t.Errorf("%q, %v", account, err)
				}
			} else {
				assertFailure(t, err, test.reason, test.says)

				if advice := strings.Contains(err.Error(), "token of a person"); advice != (test.reason == NotAllowed) {
					t.Errorf("%v: advice about the kind of token: %t", err, advice)
				}
			}

			if !slices.Equal(fake.waits, test.waits) {
				t.Errorf("waited %v, want %v", fake.waits, test.waits)
			}

			if _, again := client.Account(t.Context()); again != err { //nolint:errorlint // It has to be the very same.
				t.Errorf("the second answer is %v", again)
			}
		})
	}
}

func TestMessageWithToken(t *testing.T) {
	t.Parallel()

	const (
		// mixed has no piece that an ordinary word holds.
		mixed = "Zq7-Xv9_Kw3.Jb5"
		word  = "MADEUP"
	)

	type row struct {
		name, token, message string
		kept                 bool
	}

	rows := []row{
		{"no piece", mixed, "Bad credentials", true},
		{"all of it", mixed, "no " + mixed + " here", false},
		{"its first piece", mixed, "no Zq7- here", false},
		{"a piece from the middle", mixed, "no v9_K here", false},
		{"its last piece", mixed, "no .Jb5 here", false},
		{"in other capitals", mixed, "no zQ7-x here", false},
		{"three characters", mixed, "no Zq7 and no Jb5 here", true},
		{"a short token", "Zq7", "no zq7 here", false},
		{"a part of a short token", "Zq7", "no Zq here", true},
		{"at the end of what is kept", mixed, strings.Repeat("a", 996) + "Zq7-", false},
		{"across the end of what is kept", mixed, strings.Repeat("a", 997) + "Zq7-", true},
		{"a prefix that the token does not begin with", "x-ghp_" + word, "Use one with ghp_", false},
		{"what stands before such a prefix", "x-ghp_" + word, "no x-gh here", false},
		{"a prefix in other capitals", "GHP_" + word, "Use one with ghp_", false},
	}

	for _, prefix := range []string{"github_pat_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_"} {
		rows = append(rows,
			row{prefix, prefix + word, "Use one that begins with " + prefix, true},
			row{prefix + " and one character more", prefix + word, "Use one that begins with " + prefix + word[:1], false},
			row{prefix + " and the word after it", prefix + word, "no " + word + " here", false},
		)
	}

	ask := func(t *testing.T, status int, token, message string) *APIError {
		t.Helper()

		body, err := json.Marshal(map[string]string{"message": message})
		if err != nil {
			t.Fatal(err)
		}

		server := githubtest.New(t)
		server.Handle(http.MethodGet, "/user", githubtest.Answer(status, string(body)))
		client, _ := testClient(t, server.Address)
		client.login = NewLogin([]string{"WOMM_GITHUB_TOKEN=" + token})

		_, err = client.Account(t.Context())

		failure, ok := errors.AsType[*APIError](err)
		if !ok || failure.Status != status {
			t.Fatalf("%v, want the status %d", err, status)
		}

		return failure
	}

	for _, test := range rows {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			want := ""
			if test.kept {
				want = test.message[:min(len(test.message), 1000)]
			}

			if failure := ask(t, http.StatusUnauthorized, test.token, test.message); failure.Message != want {
				t.Errorf("the message is %q, want %q", failure.Message, want)
			}
		})
	}

	for _, status := range []int{201, 302, 401, 403, 404, 422, 429, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			t.Parallel()

			failure := ask(t, status, mixed, "no "+mixed[:6]+" here")

			encoded, err := json.Marshal(failure)
			if err != nil {
				t.Error(err)
			}

			if all := failure.Error() + fmt.Sprintf("%+v %#v", *failure, *failure) + string(encoded); strings.Contains(all, mixed[:4]) {
				t.Errorf("a piece of the token is in %s", all)
			}
		})
	}

	for name, message := range map[string]string{
		"rate limit beside a piece":     "Rate limit of " + mixed,
		"rate limit after what is kept": strings.Repeat("a", 1000) + " rate limit",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if failure := ask(t, http.StatusForbidden, mixed, message); failure.Reason != RateLimited {
				t.Errorf("the reason is %q", failure.Reason)
			}
		})
	}
}

func seconds(numbers ...int) []time.Duration {
	durations := make([]time.Duration, len(numbers))
	for i, number := range numbers {
		durations[i] = time.Duration(number) * time.Second
	}

	return durations
}

// assertFailure checks an error, also as JSON and in every form that prints what is
// inside it.
func assertFailure(t *testing.T, err error, reason Reason, says string) {
	t.Helper()

	failure, ok := errors.AsType[*APIError](err)
	if !ok || failure.Reason != reason || !strings.Contains(err.Error(), says) {
		t.Fatalf("%v, want %q as the reason and %q", err, reason, says)
	}

	encoded, encodeErr := json.Marshal(failure)
	if encodeErr != nil {
		t.Error(encodeErr)
	}

	if strings.Contains(err.Error()+fmt.Sprintf("%+v %#v", *failure, *failure)+string(encoded), madeUp) {
		t.Error("the error holds the token")
	}
}

func TestBadTokenOfGh(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/user", githubtest.Answer(http.StatusUnauthorized, ""))

	client, _ := testClient(t, server.Address)
	client.login = NewLogin([]string{path(standIn(t, "echo "+madeUp))})

	_, err := client.Account(t.Context())
	assertFailure(t, err, BadToken, `the token from the GitHub CLI. It may have expired or been withdrawn. It is the one in GH_TOKEN or GITHUB_TOKEN if one of them is set, and otherwise the login that "gh auth login" stored`)
}

func TestTokenSource(t *testing.T) {
	t.Parallel()

	for source, environ := range map[TokenSource][]string{
		FromTokenVariable: {"WOMM_GITHUB_TOKEN=" + madeUp},
		FromGh:            {path(standIn(t, "echo "+madeUp))},
	} {
		if token, err := NewLogin(environ).Token(t.Context()); err != nil || token.Source() != source {
			t.Errorf("%s, %v, want %s", token.Source(), err, source)
		}
	}
}

func TestTokenIsReadForTheFirstRequest(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	folder := standIn(t, "echo ran >\"${0%/*}/ran\"; exit 1")
	environ := []string{path(folder), "WOMM_TEST_API_URL=" + server.Address}

	client, err := NewClient(NewLogin(environ), environ, development)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(folder, "ran")); err == nil {
		t.Error("gh ran before there was a request")
	}

	if _, err := client.Account(t.Context()); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Errorf("%v, want that there is no login", err)
	}

	if requests := server.Requests(); len(requests) != 0 {
		t.Errorf("%d requests without a token", len(requests))
	}
}

func TestRedirects(t *testing.T) {
	t.Parallel()

	other := githubtest.New(t)
	other.Handle(http.MethodGet, "/user", githubtest.Answer(http.StatusOK, octocat))

	to := func(address string) http.HandlerFunc {
		return githubtest.Answer(http.StatusFound, "", "Location", address)
	}

	for _, test := range []struct {
		name, target string
		// more are the further places that the first one leads to.
		more []string
		ok   bool
	}{
		{"same server", "/a", nil, true},
		{"three times", "/a", []string{"/b", "/c"}, true},
		{"four times", "/a", []string{"/b", "/c", "/d"}, false},
		{"another server", other.Address + "/user", nil, false},
		{"another server later", "/a", []string{other.Address + "/user"}, false},
		{"another scheme", "https://HOST/a", nil, false},
		{"with a user", "http://user@HOST/a", nil, false},
		{"no address at all", "http://[" + hidden, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			client, fake := testClient(t, server.Address)

			from := "/user"
			for _, target := range append([]string{test.target}, test.more...) {
				target = strings.Replace(target, "HOST", strings.TrimPrefix(server.Address, "http://"), 1)
				server.Handle(http.MethodGet, from, to(target))
				from = target
			}

			if strings.HasPrefix(from, "/") {
				server.Handle(http.MethodGet, from, githubtest.Answer(http.StatusOK, octocat))
			}

			account, err := client.Account(t.Context())
			if test.ok {
				if err != nil || account != "octo-cat_1" {
					t.Errorf("%q, %v", account, err)
				}

				return
			}

			assertFailure(t, err, BadAnswer, "sent womm on to another place")

			if strings.Contains(err.Error(), hidden) {
				t.Error("the error holds a header of the answer")
			}

			if len(fake.waits) != 0 {
				t.Errorf("womm tried again: %v", fake.waits)
			}
		})
	}

	t.Cleanup(func() {
		if requests := other.Requests(); len(requests) != 0 {
			t.Errorf("another server got %d requests", len(requests))
		}
	})
}

func TestNobodyListens(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	client, fake := testClient(t, server.Address)
	client.address = "http://127.0.0.1:1"

	_, err := client.Account(t.Context())
	assertFailure(t, err, Unreachable, "refused")

	if want := seconds(1, 2, 4, 8, 16); !slices.Equal(fake.waits, want) {
		t.Errorf("waited %v, want %v", fake.waits, want)
	}
}

func TestSlowAnswer(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/user", githubtest.Hang)

	client, _ := testClient(t, server.Address)

	token, err := client.login.Token(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	_, _, failure := client.try(t.Context(), token, call{method: http.MethodGet, path: "/user", status: http.StatusOK}, 20*time.Millisecond)
	if failure == nil || !failure.again {
		t.Fatalf("%v, want that another try can help", failure)
	}

	assertFailure(t, failure, Unreachable, "it took too long to answer")
}

func TestTimeForOneTry(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/user", githubtest.Answer(http.StatusBadGateway, ""))

	client, fake := testClient(t, server.Address)
	tries := &slowTries{next: client.http.Transport, clock: fake}
	client.http.Transport = tries

	_, err := client.Account(t.Context())
	assertFailure(t, err, Unreachable, "fault")

	// They start 0, 18, 37 and 58 seconds after the first, and there is one minute.
	want := seconds(15, 15, 15, 2)
	if len(tries.limits) != len(want) {
		t.Fatalf("%d tries, want %d", len(tries.limits), len(want))
	}

	for i, limit := range tries.limits {
		if limit > want[i] {
			t.Errorf("try %d had %s, want at most %s", i, limit, want[i])
		}
	}
}

// slowTries lets each try take 17 seconds, and writes down how long it may take.
type slowTries struct {
	next   http.RoundTripper
	clock  *clock
	limits []time.Duration
}

func (s *slowTries) RoundTrip(request *http.Request) (*http.Response, error) {
	deadline, _ := request.Context().Deadline()
	s.limits = append(s.limits, time.Until(deadline))
	s.clock.time = s.clock.time.Add(17 * time.Second)

	return s.next.RoundTrip(request)
}

func TestStopped(t *testing.T) {
	t.Parallel()

	cause := errors.New("made up reason")

	t.Run("while it asks", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancelCause(t.Context())
		server := githubtest.New(t)
		server.Handle(http.MethodGet, "/user", func(writer http.ResponseWriter, request *http.Request) {
			cancel(cause)
			githubtest.Hang(writer, request)
		})

		client, fake := testClient(t, server.Address)
		_, err := client.Account(ctx)
		if !errors.Is(err, cause) || !strings.Contains(err.Error(), "womm was stopped while it asked GitHub") || len(fake.waits) != 0 {
			t.Errorf("%v after waiting %v", err, fake.waits)
		}

		if _, blamed := errors.AsType[*APIError](err); blamed {
			t.Errorf("%v says that GitHub is to blame", err)
		}
	})

	t.Run("while it waits", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancelCause(t.Context())
		server := githubtest.New(t)
		server.Handle(http.MethodGet, "/user", githubtest.Answer(http.StatusBadGateway, ""))

		client, _ := testClient(t, server.Address)
		client.wait = func(ctx context.Context, _ time.Duration) {
			cancel(cause)
			wait(ctx, time.Hour)
		}

		if _, err := client.Account(ctx); !errors.Is(err, cause) || len(server.Requests()) != 1 {
			t.Errorf("%v after %d requests", err, len(server.Requests()))
		}
	})
}

func TestWait(t *testing.T) {
	t.Parallel()

	wait(t.Context(), time.Nanosecond)

	if err := t.Context().Err(); err != nil {
		t.Error(err)
	}
}

func TestOverride(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		value, version string
		// address is empty when the variable is refused.
		address, says string
	}{
		{"", "v1.2.3", "https://api.github.com", ""},
		{"", development, "https://api.github.com", ""},
		{"http://127.0.0.1:8080", development, "http://127.0.0.1:8080", ""},
		{"http://127.9.8.7:1/", "", "http://127.9.8.7:1", ""},
		{"http://[::1]:8080", "v1.2.3-rc.1", "http://[::1]:8080", ""},
		{"http://127.0.0.1:8080", "v1.2.3", "", "this womm is a release"},
		{"anything", "1.2.3", "", "this womm is a release"},
		{"http://localhost:8080", development, "", "not the address of a stand-in"},
		{"https://127.0.0.1:8080", development, "", "not the address"},
		{"HTTP://127.0.0.1:8080", development, "", "not the address"},
		{"127.0.0.1:8080", development, "", "not the address"},
		{"http://127.0.0.1", development, "", "not the address"},
		{"http://127.0.0.1:0", development, "", "not the address"},
		{"http://127.0.0.1:8080/api", development, "", "not the address"},
		{"http://127.0.0.1:8080//", development, "", "not the address"},
		{"http://127.0.0.1:8080?x", development, "", "not the address"},
		{"http://127.0.0.1:8080@evil.example:80", development, "", "not the address"},
		{"http://" + hidden + "@127.0.0.1:8080", development, "", "not the address"},
		{"http://127.0.0.1.evil.example:80", development, "", "not the address"},
		{"http://127.1:80", development, "", "not the address"},
		{"http://2130706433:80", development, "", "not the address"},
		{"http://0.0.0.0:80", development, "", "not the address"},
		{"http://[::]:80", development, "", "not the address"},
		{"http://[::1%25lo]:80", development, "", "not the address"},
		{"http://[::1%lo]:80", development, "", "not the address"},
		{"http://192.0.2.1:80", development, "", "not the address"},
		{" http://127.0.0.1:80", development, "", "not the address"},
		{"https://api.github.com", development, "", "not the address"},
	} {
		client, err := NewClient(NewLogin(nil), []string{"WOMM_TEST_API_URL=" + test.value}, test.version)
		if test.address == "" {
			if _, ok := errors.AsType[*OverrideError](err); !ok || !strings.Contains(err.Error(), test.says) || !strings.Contains(err.Error(), "Unset it") || strings.Contains(err.Error(), hidden) {
				t.Errorf("%q with %q: %v, want a refusal", test.value, test.version, err)
			}

			continue
		}

		if err != nil || client.address != test.address {
			t.Errorf("%q with %q: %v, want %s", test.value, test.version, err, test.address)

			continue
		}

		wantOverride := ""
		if test.value != "" {
			wantOverride = test.address
		}

		if got := client.Override(); got != wantOverride {
			t.Errorf("%q: the override is %q, want %q", test.value, got, wantOverride)
		}

		transport, _ := client.http.Transport.(*http.Transport)
		if hasProxy := transport.Proxy != nil; hasProxy != (test.value == "") {
			t.Errorf("%q: a proxy is looked for: %t", test.value, hasProxy)
		}
	}
}

// A test that forgets its stand-in ends at once, and does not wait for an answer.
func TestNoClientWithoutAStandIn(t *testing.T) {
	t.Parallel()

	for _, version := range []string{development, "v1.2.3"} {
		_, err := NewClient(NewLogin(nil), gittest.Environ(t), version)
		if _, ok := errors.AsType[*OverrideError](err); !ok || !strings.Contains(err.Error(), "WOMM_TEST_API_URL") {
			t.Errorf("%s: %v, want a refusal", version, err)
		}
	}
}

// A proxy often needs a password, which stands in its address.
func TestProxyHidesPassword(t *testing.T) {
	t.Parallel()

	refuses := githubtest.New(t)
	refuses.Handle(http.MethodGet, "/user", githubtest.Answer(http.StatusProxyAuthRequired, "", "Proxy-Authenticate", hidden))

	with := func(place string) func(*http.Request) (*url.URL, error) {
		return http.ProxyURL(&url.URL{Scheme: "http", User: url.UserPassword("user", hidden), Host: place})
	}

	for _, test := range []struct {
		name  string
		proxy func(*http.Request) (*url.URL, error)
		// address is where the API is meant to be.
		address string
		reason  Reason
		says    string
		tries   int
	}{
		{"not there", with("127.0.0.1:1"), "http://api.example", Unreachable, "refused", 6},
		{"not there, for https", with("127.0.0.1:1"), "https://api.example", Unreachable, "refused", 6},
		{"refuses", with(strings.TrimPrefix(refuses.Address, "http://")), "http://api.example", BadAnswer, "status 407", 1},
		{"refuses, for https", with(strings.TrimPrefix(refuses.Address, "http://")), "https://api.example", Unreachable, "could not be read", 6},
		{"cannot be read", func(*http.Request) (*url.URL, error) {
			return nil, errors.New("invalid proxy address http://user:" + hidden + "@")
		}, "https://api.example", Unreachable, "the proxy in HTTPS_PROXY cannot be read", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			client, fake := testClient(t, refuses.Address)
			client.address = test.address
			client.http.Transport = &http.Transport{Proxy: quietProxy(test.proxy)}

			_, err := client.Account(t.Context())
			assertFailure(t, err, test.reason, test.says)

			if tries := len(fake.waits) + 1; tries != test.tries {
				t.Errorf("womm tried %d times, want %d", tries, test.tries)
			}

			if strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), hidden) {
				t.Error("the error holds the password of the proxy")
			}
		})
	}
}

func TestUnknownCertificate(t *testing.T) {
	t.Parallel()

	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)

	client, fake := testClient(t, "http://127.0.0.1:1")
	client.address = server.URL

	_, err := client.Account(t.Context())
	assertFailure(t, err, Unreachable, "certificate")

	if len(fake.waits) != 0 {
		t.Errorf("womm tried again: %v", fake.waits)
	}
}

func TestTextOfACertificate(t *testing.T) {
	t.Parallel()

	failure := unreachable(&tls.CertificateVerificationError{Err: errors.New("made for \x1b[1m")})
	assertFailure(t, failure, Unreachable, `made for \x1b[1m"`)
}

// Go prints the headers of HTTP/2 when GODEBUG asks for it.
func TestOnlyHTTP1(t *testing.T) {
	t.Parallel()

	protocol := make(chan string, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		protocol <- request.Proto

		_, _ = io.WriteString(writer, octocat)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	client, _ := testClient(t, "http://127.0.0.1:1")
	client.address = server.URL

	transport, _ := client.http.Transport.(*http.Transport)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	// A TLSClientConfig alone turns HTTP/2 off.
	transport.ForceAttemptHTTP2 = true

	if _, err := client.Account(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := <-protocol; got != "HTTP/1.1" {
		t.Errorf("the request came as %s", got)
	}
}

func TestNoConnectionStaysOpen(t *testing.T) {
	t.Parallel()

	after := make(chan http.ConnState, 10)
	server := httptest.NewUnstartedServer(githubtest.Answer(http.StatusOK, octocat))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateIdle || state == http.StateClosed {
			after <- state
		}
	}
	server.Start()
	t.Cleanup(server.Close)

	client, _ := testClient(t, server.URL)
	if _, err := client.Account(t.Context()); err != nil {
		t.Fatal(err)
	}

	if state := <-after; state != http.StateClosed {
		t.Errorf("after the answer the connection is %s", state)
	}
}

// TestRealGitHubIsOutOfReach asks only which way a request would go, and sends none.
func TestRealGitHubIsOutOfReach(t *testing.T) {
	t.Parallel()

	client, err := NewClient(NewLogin(nil), nil, development)
	if err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, client.address+"/user", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	transport, _ := client.http.Transport.(*http.Transport)
	if proxy, err := transport.Proxy(request); err != nil || proxy == nil || proxy.String() != deadProxy {
		t.Error("a request to the real GitHub would not end at the proxy of TestMain")
	}
}

// Go's own words for a broken answer can hold a part of it.
func TestBrokenAnswer(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodGet, "/user", func(writer http.ResponseWriter, _ *http.Request) {
		connection, _, err := http.NewResponseController(writer).Hijack()
		if err != nil {
			t.Error(err)

			return
		}

		_, _ = connection.Write([]byte("HTTP/1.1 200 OK\r\n" + hidden + "\r\n\r\n"))
		_ = connection.Close()
	})

	client, _ := testClient(t, server.Address)
	_, err := client.Account(t.Context())
	assertFailure(t, err, Unreachable, "could not be read")

	if strings.Contains(err.Error(), hidden) {
		t.Error("the error holds a part of the answer")
	}
}

// The first call for the token can take a minute of its own, for gh.
func TestSlowToken(t *testing.T) {
	t.Parallel()

	fault := githubtest.Answer(http.StatusInternalServerError, "")

	for name, test := range map[string]struct {
		path, answer string
		ask          func(ctx context.Context, client *Client) error
	}{
		"Account": {"/user", octocat, func(ctx context.Context, client *Client) error {
			_, err := client.Account(ctx)

			return err
		}},
		"Repository": {"/repos/octo/app", `{"id": 7, "full_name": "octo/app"}`, func(ctx context.Context, client *Client) error {
			_, err := client.Repository(ctx, testRepository.Repository)

			return err
		}},
		"Status": {"/repos/octo/app/commits/" + testCommit + "/statuses", "[]", func(ctx context.Context, client *Client) error {
			_, err := client.Status(ctx, testRepository, testCommit)

			return err
		}},
		"PullRequests": {"/repos/octo/app/pulls", "[]", func(ctx context.Context, client *Client) error {
			_, _, err := client.PullRequests(ctx, testRepository, testCommit)

			return err
		}},
	} {
		for _, faults := range []int{0, 5} {
			t.Run(fmt.Sprintf("%s after %d faults", name, faults), func(t *testing.T) {
				t.Parallel()

				server := githubtest.New(t)
				server.Handle(http.MethodGet, test.path, append(slices.Repeat([]http.HandlerFunc{fault}, faults), githubtest.Answer(http.StatusOK, test.answer))...)

				client, fake := testClient(t, server.Address)
				read := client.login.read
				client.login.read = func(ctx context.Context) (Token, error) {
					fake.wait(ctx, 61*time.Second)

					return read(ctx)
				}

				if err := test.ask(t.Context(), client); err != nil {
					t.Error(err)
				}

				if requests := len(server.Requests()); requests != faults+1 {
					t.Errorf("%d requests, want %d", requests, faults+1)
				}

				if want := append(seconds(61), seconds(1, 2, 4, 8, 16)[:faults]...); !slices.Equal(fake.waits, want) {
					t.Errorf("waited %v, want %v", fake.waits, want)
				}
			})
		}
	}
}

// roundTrip takes the place of a transport.
type roundTrip func(request *http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	return r(request)
}
