package github

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

// nowhere is a place where nobody listens.
const nowhere = "127.0.0.1:1"

// noSocks returns the address of a proxy that answers the greeting of SOCKS, which has
// three bytes, with something else.
func noSocks(t *testing.T) string {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		defer connection.Close() //nolint:errcheck // nothing more goes through it

		_, _ = io.ReadFull(connection, make([]byte, 3))
		_, _ = io.WriteString(connection, "no")
	}()

	return listener.Addr().String()
}

func TestNeverConnected(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	server.Handle(http.MethodPost, "/gone", githubtest.Gone)
	server.Handle(http.MethodPost, "/cut", githubtest.Cut("{"))
	server.Handle(http.MethodPost, "/hang", githubtest.Hang)
	server.Handle(http.MethodPost, "/fault", githubtest.Answer(502, ""))

	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.StartTLS()
	t.Cleanup(secure.Close)

	place := strings.TrimPrefix(server.Address, "http://")
	through := func(scheme, place string) *http.Transport {
		return &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: scheme, Host: place})}
	}
	// waiting makes no connection until the time for the try is over.
	waiting := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()

		return nil, ctx.Err()
	}}
	unknown := &http.Transport{DialContext: (&net.Dialer{Resolver: &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("no name server")
	}}}).DialContext}

	for name, test := range map[string]struct {
		transport http.RoundTripper
		address   string
		limit     time.Duration
		want      bool
	}{
		"refused":                       {&http.Transport{}, "http://" + nowhere, tryLimit, true},
		"refused, for https":            {&http.Transport{}, "https://" + nowhere, tryLimit, true},
		"unknown name":                  {unknown, "http://api.example", tryLimit, true},
		"proxy refused":                 {through("http", nowhere), "http://api.example", tryLimit, true},
		"proxy refused, for https":      {through("http", nowhere), "https://api.example", tryLimit, true},
		"proxy with TLS refused":        {through("https", nowhere), "https://api.example", tryLimit, true},
		"proxy with SOCKS refused":      {through("socks5", nowhere), "https://api.example", tryLimit, true},
		"proxy does not go on":          {through("http", place), "https://api.example", tryLimit, false},
		"proxy speaks no TLS":           {through("https", place), "https://api.example", tryLimit, false},
		"proxy speaks no SOCKS":         {through("socks5", noSocks(t)), "https://api.example", tryLimit, false},
		"no TLS":                        {&http.Transport{}, "https://" + place, tryLimit, false},
		"certificate that is not known": {&http.Transport{}, secure.URL, tryLimit, false},
		"gone":                          {&http.Transport{}, server.Address + "/gone", tryLimit, false},
		"cut off":                       {&http.Transport{}, server.Address + "/cut", tryLimit, false},
		"fault":                         {&http.Transport{}, server.Address + "/fault", tryLimit, false},
		"no answer in time":             {&http.Transport{}, server.Address + "/hang", 20 * time.Millisecond, false},
		"no connection in time":         {waiting, "http://" + nowhere, 20 * time.Millisecond, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, _ := testClient(t, server.Address)
			client.address, client.http.Transport = test.address, test.transport

			token, err := client.login.Token(t.Context())
			if err != nil {
				t.Fatal(err)
			}

			_, _, failure := client.try(t.Context(), token, call{method: http.MethodPost, status: http.StatusOK}, test.limit)
			if failure == nil || failure.Reason != Unreachable || failure.unsent != test.want {
				t.Errorf("%+v, want that it was never sent: %t", failure, test.want)
			}
		})
	}

	// What stands deeper inside can be about something else.
	dial := &net.OpError{Op: "dial", Err: errors.New("a")}
	for _, err := range []error{
		&net.OpError{Op: "read", Err: dial},
		&net.OpError{Op: "proxyconnect", Err: &url.Error{Op: "a", Err: dial}},
		&net.OpError{Op: "proxyconnect", Err: &net.OpError{Op: "remote error", Err: dial}},
	} {
		if neverConnected(err) {
			t.Errorf("%#v counts as no connection", err)
		}
	}
}

// unconnected lets no connection be made for some of the requests that write, by their
// place among them, the last one for all that follow, and also for each that reads after
// the first try to write, if reads is set.
type unconnected struct {
	next   http.RoundTripper
	refuse []bool
	reads  bool
	writes int
}

func (u *unconnected) RoundTrip(request *http.Request) (*http.Response, error) {
	refuse := u.reads && u.writes > 0

	if request.Method != http.MethodGet {
		refuse = u.refuse[min(u.writes, len(u.refuse)-1)]
		u.writes++
	}

	if refuse {
		request = request.Clone(request.Context())
		request.URL.Host = nowhere
	}

	return u.next.RoundTrip(request)
}

func TestCommentWithoutConnection(t *testing.T) {
	t.Parallel()

	gone, own := githubtest.Gone, []githubtest.Comment{{Body: oldText, User: octo}}

	for name, test := range map[string]struct {
		before  []githubtest.Comment
		refuse  []bool
		reads   bool
		creates []http.HandlerFunc
		// another run posts a comment before the first try to write.
		another bool
		asked   []string
		tries   int
		waits   []time.Duration
		says    string
		maybe   bool
	}{
		"for a while":                 {refuse: []bool{true, true, true, false}, asked: []string{"find", "find", "find", "find", "create"}, tries: 4, waits: seconds(1, 2, 4)},
		"for good":                    {refuse: []bool{true}, asked: slices.Repeat([]string{"find"}, 6), tries: 6, waits: seconds(1, 2, 4, 8, 16), says: "refused"},
		"for good, and none to look":  {refuse: []bool{true}, reads: true, asked: []string{"find"}, tries: 1, waits: seconds(1, 1, 2, 4, 8, 16), says: "could not look for an earlier comment"},
		"after a lost answer":         {refuse: []bool{false, true, true, false}, creates: []http.HandlerFunc{gone, nil}, asked: []string{"find", "create", "find", "find", "find", "create"}, tries: 4, waits: seconds(1, 2, 4)},
		"between two lost answers":    {refuse: []bool{false, true, false}, creates: []http.HandlerFunc{gone}, asked: []string{"find", "create", "find", "find", "create"}, tries: 3, waits: seconds(1, 2), says: "too early", maybe: true},
		"for good after a lost one":   {refuse: []bool{false, true}, creates: []http.HandlerFunc{gone}, asked: append([]string{"find", "create"}, slices.Repeat([]string{"find"}, 5)...), tries: 6, waits: seconds(1, 2, 4, 8, 16), says: "refused", maybe: true},
		"update, for good":            {before: own, refuse: []bool{true}, asked: []string{"find"}, tries: 6, waits: seconds(1, 2, 4, 8, 16), says: "refused"},
		"another run was faster":      {refuse: []bool{true, false}, another: true, asked: []string{"find", "find", "update 1"}, tries: 2, waits: seconds(1), says: "Check that the token may write to the pull requests"},
		"another run, and a lost one": {refuse: []bool{false}, creates: []http.HandlerFunc{gone}, another: true, asked: []string{"find", "create", "find", "update 1"}, tries: 2, waits: seconds(1), says: "(HTTP status 403)", maybe: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			server, client, fake := commenting(t, test.before...)
			server.Handle(http.MethodPatch, oneCommentPath+"1", githubtest.Answer(403, ""))

			for i, create := range test.creates {
				if create == nil {
					test.creates[i] = server.Known
				}
			}

			if test.creates != nil {
				server.Handle(http.MethodPost, commentsPath, test.creates...)
			}

			tries := &unconnected{next: client.http.Transport, refuse: test.refuse, reads: test.reads}
			client.http.Transport = tries

			if test.another {
				wait := client.wait
				client.wait = func(ctx context.Context, duration time.Duration) {
					server.AddComments(7, 12, own...)
					wait(ctx, duration)
				}
			}

			err := client.Comment(t.Context(), testRepository, 12, "new")
			if (err == nil) != (test.says == "") || err != nil && !strings.Contains(err.Error(), test.says) || errors.Is(err, ErrMaybeDone) != test.maybe {
				t.Errorf("%v, want %q, and that it may be done: %t", err, test.says, test.maybe)
			}

			if got := askedAbout(t, server); !slices.Equal(got, test.asked) || tries.writes != test.tries || !slices.Equal(fake.waits, test.waits) {
				t.Errorf("asked %q with %d tries to write after waiting %v, want %q, %d and %v", got, tries.writes, fake.waits, test.asked, test.tries, test.waits)
			}
		})
	}
}

func TestPostWithoutAnyConnection(t *testing.T) {
	t.Parallel()

	gone := githubtest.Gone

	for name, test := range map[string]struct {
		refuse []bool
		posts  []http.HandlerFunc
		asked  []string
		tries  int
		waits  []time.Duration
		says   string
		maybe  bool
	}{
		"for a while":               {refuse: []bool{true, true, false}, asked: []string{"look", "look", "look", "post"}, tries: 3, waits: seconds(1, 2)},
		"for good":                  {refuse: []bool{true}, asked: slices.Repeat([]string{"look"}, 6), tries: 6, waits: seconds(1, 2, 4, 8, 16), says: "refused"},
		"then without a proof":      {refuse: []bool{true, false}, posts: []http.HandlerFunc{githubtest.Answer(201, "{}")}, asked: []string{"look", "look", "post"}, tries: 2, waits: seconds(1), says: "does not say", maybe: true},
		"then not allowed":          {refuse: []bool{true, false}, posts: []http.HandlerFunc{githubtest.Answer(403, "")}, asked: []string{"look", "look", "post"}, tries: 2, waits: seconds(1), says: "Check that the token may write the commit statuses"},
		"for good after a lost one": {refuse: []bool{false, true}, posts: []http.HandlerFunc{gone}, asked: append([]string{"look", "post"}, slices.Repeat([]string{"look"}, 5)...), tries: 6, waits: seconds(1, 2, 4, 8, 16), says: "refused", maybe: true},
	} {
		for _, state := range []State{StateSuccess, StateFailure} {
			t.Run(name+", "+string(state), func(t *testing.T) {
				t.Parallel()

				server, client, fake := posting(t)
				if test.posts != nil {
					server.Handle(http.MethodPost, postPath, test.posts...)
				}

				tries := &unconnected{next: client.http.Transport, refuse: test.refuse}
				client.http.Transport = tries
				confirmed := 0

				var err error
				if state == StateFailure {
					err = client.Fail(t.Context(), testRepository, testCommit, "")
				} else {
					err = client.Pass(t.Context(), testRepository, testCommit, "", func(context.Context) error {
						confirmed++

						return nil
					})
				}

				if (err == nil) != (test.says == "") || err != nil && !strings.Contains(err.Error(), test.says) || errors.Is(err, ErrMaybeDone) != test.maybe {
					t.Errorf("%v, want %q, and that it may be done: %t", err, test.says, test.maybe)
				}

				if got := asked(t, server); !slices.Equal(got, test.asked) || tries.writes != test.tries || !slices.Equal(fake.waits, test.waits) || state == StateSuccess && confirmed != test.tries {
					t.Errorf("asked %q with %d tries, %d times confirmed, after waiting %v, want %q, %d and %v", got, tries.writes, confirmed, fake.waits, test.asked, test.tries, test.waits)
				}
			})
		}
	}
}
