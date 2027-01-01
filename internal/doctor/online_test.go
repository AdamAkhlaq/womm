package doctor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

var online = []string{"login", "account", "on GitHub", "permission"}

// noTime is for the tests that are not about GitHub. womm then asks nobody.
func noTime(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, time.Nanosecond)
}

// newServer refuses all but GET.
func newServer(t *testing.T) *githubtest.Server {
	t.Helper()

	server := githubtest.New(t)
	server.SetAccount(githubtest.User{Login: "octocat", ID: 1})
	server.Handle(http.MethodGet, "/repos/octo/app", described("octo/app", `"archived": false, "permissions": {"push": true}`))

	t.Cleanup(func() {
		for _, request := range server.Requests() {
			if request.Method != http.MethodGet {
				t.Errorf("womm doctor sent a %s to %s", request.Method, request.Path)
			}
		}
	})

	return server
}

// newOnline is a patient that has a stand-in for GitHub and the time to ask it.
func newOnline(t *testing.T) (*patient, *githubtest.Server) {
	t.Helper()

	p := newPatient(t)
	p.Version, p.limit = "(devel)", nil

	return p, p.server
}

func described(name, more string) http.HandlerFunc {
	return githubtest.Answer(http.StatusOK, fmt.Sprintf(`{"id": 7, "full_name": %q, %s}`, name, more))
}

// assertOnline checks one finding, that those after it were skipped because of it if it
// stands in their way, and that those before are as for a healthy project.
func assertOnline(t *testing.T, found map[string]Finding, name string, kind Kind, texts ...string) {
	t.Helper()

	usual := map[string]Kind{"login": Fine, "account": Note, "on GitHub": Fine, "permission": Note}
	after, blocked := false, kind == Problem || kind == Unknown

	for _, each := range online {
		got, want := found[each], usual[each]

		switch {
		case each == name:
			after, want = true, kind

			for _, text := range texts {
				if !strings.Contains(got.Text, text) {
					t.Errorf("%s: %q has no %q", each, got.Text, text)
				}
			}
		case after && blocked:
			want = Skipped

			if got.Text != "not checked: see "+name+" above" {
				t.Errorf("%s: %q, want that it was skipped because of %s", each, got.Text, name)
			}
		}

		if got.Kind != want || strings.HasPrefix(got.Text, "could not look: ") != (want == Unknown) {
			t.Errorf("%s: %+v, want kind %d", each, got, want)
		}
	}
}

func TestOnline(t *testing.T) {
	t.Parallel()

	p, server := newOnline(t)
	found := p.look(t)
	assert(t, found, "", Fine, "")
	assertOnline(t, found, "", Fine)

	for name, want := range map[string]string{
		"login":      "a token from WOMM_GITHUB_TOKEN",
		"account":    "octocat, says the stand-in at " + server.Address + ". womm asks it and not GitHub, because WOMM_TEST_API_URL is set",
		"on GitHub":  "octo/app",
		"permission": "octocat may push to octo/app. GitHub does not say whether the token may write commit statuses and pull requests, so check that if it is a fine-grained one",
	} {
		if found[name].Text != want {
			t.Errorf("%s: %q, want %q", name, found[name].Text, want)
		}
	}

	var asked []string
	for _, request := range server.Requests() {
		asked = append(asked, request.Method+" "+request.Path)
	}

	if want := []string{"GET /user", "GET /repos/octo/app"}; !slices.Equal(asked, want) {
		t.Errorf("womm asked %q, want %q", asked, want)
	}

	// No test may get this answer from GitHub itself.
	if text, err := accountText("octocat", ""); text != "octocat" || err != nil {
		t.Errorf("the account is %q, %v", text, err)
	}
}

func TestLogin(t *testing.T) {
	t.Parallel()

	const advice = "womm needs a login to mark a commit. With --no-mark, --wip or --only nothing is marked, so they can do without this"

	for name, test := range map[string]struct {
		script string
		kind   Kind
		texts  []string
	}{
		"gh":            {"echo " + githubtest.MadeUp, Fine, []string{"a token from the GitHub CLI"}},
		"not logged in": {"exit 1", Problem, []string{`Run "gh auth login"`, advice}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p, server := newOnline(t)
			p.Environ = p.server.Alone(t, p.repo.Environ(), test.script)
			assertOnline(t, p.look(t), "login", test.kind, test.texts...)

			if asked := len(server.Requests()) > 0; asked != (test.kind == Fine) {
				t.Errorf("womm asked GitHub: %t", asked)
			}
		})
	}

	p, _ := newOnline(t)
	p.Environ = append(p.Environ, "WOMM_GITHUB_TOKEN="+githubtest.MadeUp+" x")
	assertOnline(t, p.look(t), "login", Problem, "does not hold a token", advice)

	// Without a PATH there is no git either, which the login does not need.
	p.Environ = append(p.Environ, "WOMM_GITHUB_TOKEN=", "PATH=")
	if got := p.look(t)["login"]; got.Kind != Problem || !strings.Contains(got.Text, "is not installed or not on PATH") {
		t.Errorf("without gh: %+v", got)
	}
}

func TestAccount(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		answer http.HandlerFunc
		kind   Kind
		text   string
	}{
		"bad token":    {githubtest.Answer(401, ""), Problem, "GitHub does not accept the token from WOMM_GITHUB_TOKEN"},
		"no person":    {githubtest.Answer(403, ""), Problem, "It has to be the token of a person"},
		"rate limit":   {githubtest.Answer(429, "", "Retry-After", "3600"), Unknown, "GitHub takes no more requests"},
		"no use of it": {githubtest.Answer(200, "{}"), Unknown, "womm cannot use"},
		"refused":      {githubtest.Answer(422, ""), Unknown, "GitHub refused this"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p, server := newOnline(t)
			server.Handle(http.MethodGet, "/user", test.answer)
			assertOnline(t, p.look(t), "account", test.kind, test.text)
		})
	}

	p, server := newOnline(t)
	p.Version = "v1.2.3"
	assertOnline(t, p.look(t), "account", Problem, "WOMM_TEST_API_URL is set, and this womm is a release")

	if len(server.Requests()) > 0 {
		t.Error("a release asked the stand-in")
	}
}

func TestOnGitHub(t *testing.T) {
	t.Parallel()

	const may = `"permissions": {"push": true}`

	for name, test := range map[string]struct {
		answer http.HandlerFunc
		kind   Kind
		text   string
	}{
		"other letter case": {described("Octo/App", may), Fine, "Octo/App"},
		"another name":      {described("octo/web", may), Note, "octo/app is called octo/web by now, and womm posts there. Correct it in origin"},
		"missing":           {githubtest.Answer(404, ""), Problem, "Check the name, and that the account"},
		"not allowed":       {githubtest.Answer(403, ""), Problem, "Check that the token may read the metadata"},
		"bad token":         {githubtest.Answer(401, ""), Problem, "GitHub does not accept the token"},
		"no use of it":      {githubtest.Answer(200, "{}"), Unknown, "womm cannot use"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p, server := newOnline(t)
			server.Handle(http.MethodGet, "/repos/octo/app", test.answer)
			assertOnline(t, p.look(t), "on GitHub", test.kind, test.text)
		})
	}

	// womm reads the file of the commit.
	p, server := newOnline(t)
	p.commit(good + "repo: octo/app\n")
	server.Handle(http.MethodGet, "/repos/octo/app", described("octo/web", may))
	assertOnline(t, p.look(t), "on GitHub", Note, `octo/app is called octo/web by now, and womm posts there. Correct it in "repo" in womm.yml, and commit it`)

	// It needs the repository, but the login and the account do not.
	p, _ = newOnline(t)
	p.repo.Git("remote", "remove", "origin")

	found := p.look(t)
	for name, want := range map[string]Kind{"repository": Problem, "login": Fine, "account": Note, "on GitHub": Skipped, "permission": Skipped} {
		if got := found[name]; got.Kind != want || want == Skipped && got.Text != "not checked: see repository above" {
			t.Errorf("%s: %+v, want kind %d", name, got, want)
		}
	}
}

func TestPermission(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		more string
		kind Kind
		text string
	}{
		"may push":         {`"permissions": {"push": true}`, Note, "octocat may push to octo/app"},
		"may not":          {`"archived": false, "permissions": {"pull": true, "push": false}`, Problem, "octocat may not push to octo/app, so womm cannot mark its commits. Ask for write access, or log in with another account. With --no-mark, --wip or --only nothing is marked"},
		"archived":         {`"archived": true, "permissions": {"push": true}`, Problem, "octo/app is archived, so nothing in it can be changed"},
		"both":             {`"archived": true, "permissions": {"push": false}`, Problem, "octo/app is archived"},
		"not said":         {`"archived": false`, Unknown, "GitHub did not say whether octocat may push to octo/app"},
		"nothing of it":    {`"permissions": null`, Unknown, "GitHub did not say"},
		"only other words": {`"permissions": {"admin": true, "pull": true}`, Unknown, "GitHub did not say"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p, server := newOnline(t)
			server.Handle(http.MethodGet, "/repos/octo/app", described("octo/app", test.more))
			assertOnline(t, p.look(t), "permission", test.kind, test.text)
		})
	}
}

// ending is a context whose time is over when a test says so.
type ending struct {
	context.Context //nolint:containedctx // It is one.

	over chan struct{}
}

func (e *ending) Deadline() (time.Time, bool) { return time.Now().Add(time.Hour), true }
func (e *ending) Done() <-chan struct{}       { return e.over }

func (e *ending) Err() error {
	select {
	case <-e.over:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestTimeForGitHub(t *testing.T) {
	t.Parallel()

	// With a second left there is no time for a second try.
	short := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, time.Second)
	}

	for name, path := range map[string]string{"account": "/user", "on GitHub": "/repos/octo/app"} {
		p, server := newOnline(t)
		p.limit = short
		server.Handle(http.MethodGet, path, githubtest.Gone)
		assertOnline(t, p.look(t), name, Unknown, "GitHub could not be reached")
	}

	// The time ends while womm waits for an answer. A stop would be an error of Look.
	p, server := newOnline(t)
	over := make(chan struct{})
	p.limit = func(ctx context.Context) (context.Context, context.CancelFunc) {
		return &ending{ctx, over}, func() {}
	}

	server.Handle(http.MethodGet, "/repos/octo/app", func(writer http.ResponseWriter, request *http.Request) {
		close(over)
		githubtest.Hang(writer, request)
	})
	assertOnline(t, p.look(t), "on GitHub", Unknown, "it took too long to answer")

	// gh gets a part of the same time.
	p, server = newOnline(t)
	p.Environ = p.server.Alone(t, p.repo.Environ(), "exec /bin/sleep 60")
	p.limit = noTime
	assertOnline(t, p.look(t), "login", Unknown, `could not look: "gh auth token" gave no answer within the 20 seconds that womm doctor takes for GitHub and its CLI. See whether it waits for an answer from you`, "or set WOMM_GITHUB_TOKEN")

	if len(server.Requests()) > 0 {
		t.Error("womm asked GitHub without a token")
	}

	before := time.Now()
	ctx, cancel := new(Options).limitOnline(t.Context())
	after := time.Now()

	defer cancel()

	if end, ok := ctx.Deadline(); !ok || end.Before(before.Add(20*time.Second)) || end.After(after.Add(20*time.Second)) {
		t.Errorf("the time ends at %v, want 20 seconds after %v", end, before)
	}
}

func TestStoppedOnline(t *testing.T) {
	t.Parallel()

	p, server := newOnline(t)
	reason := errors.New("test signal")
	ctx, stop := context.WithCancelCause(t.Context())

	server.Handle(http.MethodGet, "/user", func(writer http.ResponseWriter, request *http.Request) {
		stop(reason)
		githubtest.Hang(writer, request)
	})

	last := ""
	if err := Look(ctx, p.Options, func(finding Finding) { last = finding.Name }); !errors.Is(err, reason) || last != "login" {
		t.Errorf("Look = %v after %s", err, last)
	}
}

// With both at once, the stop counts, and the error holds it.
func TestStoppedWhenTheTimeIsOver(t *testing.T) {
	t.Parallel()

	p, server := newOnline(t)
	reason := errors.New("test signal")
	ctx, stop := context.WithCancelCause(t.Context())
	over := make(chan struct{})
	// It does not hear of the stop, as when the deadline came first.
	p.limit = func(context.Context) (context.Context, context.CancelFunc) {
		return &ending{t.Context(), over}, func() {}
	}

	server.Handle(http.MethodGet, "/user", func(writer http.ResponseWriter, request *http.Request) {
		stop(reason)
		close(over)
		githubtest.Hang(writer, request)
	})

	last := ""
	if err := Look(ctx, p.Options, func(finding Finding) { last = finding.Name }); !errors.Is(err, reason) || !errors.Is(err, context.DeadlineExceeded) || last != "login" {
		t.Errorf("Look = %v after %s", err, last)
	}
}

// Whatever GitHub and gh print, no token is ever shown. TestNoSecrets has the addresses.
func TestNoTokenOnline(t *testing.T) {
	t.Parallel()

	const echo = `{"message": "Bearer ` + githubtest.MadeUp + `"}`

	for _, path := range []string{"/user", "/repos/octo/app"} {
		for _, status := range []int{200, 401, 403, 404, 422} {
			for source, script := range map[string]string{"WOMM_GITHUB_TOKEN": "", "the GitHub CLI": "echo " + githubtest.MadeUp + " >&2; echo " + githubtest.MadeUp} {
				p, server := newOnline(t)
				p.Environ = append(server.Alone(t, p.repo.Environ(), script), "GH_TOKEN="+githubtest.MadeUp, "GITHUB_TOKEN="+githubtest.MadeUp)
				server.Handle(http.MethodGet, path, githubtest.Answer(status, echo))

				var text strings.Builder
				for _, finding := range p.look(t) {
					text.WriteString(finding.Text + "\n")
				}

				asked := slices.ContainsFunc(server.Requests(), func(request githubtest.Request) bool { return request.Path == path })
				if !asked || strings.Contains(text.String(), githubtest.MadeUp) || !strings.Contains(text.String(), "a token from "+source) {
					t.Errorf("%s, status %d for %s (asked: %t): the findings hold a token, or not where it is from", source, status, path, asked)
				}
			}
		}
	}
}
