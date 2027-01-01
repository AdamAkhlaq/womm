package github

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// hidden stands in every test address for what no message may show.
const hidden = "made-up-secret"

func discover(t *testing.T, repo *gittest.Repo) *git.Repository {
	t.Helper()

	program, err := git.Find(t.Context(), repo.Environ())
	if err != nil {
		t.Fatal(err)
	}

	project, err := program.Discover(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	return project
}

func TestAddressOfOrigin(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	project := discover(t, repo)

	const unknown = "is not one that womm knows"

	for _, test := range []struct {
		address string
		// want is the owner and name, or empty when the address is refused.
		want string
		// says is part of the error.
		says string
	}{
		{"https://github.com/octo/app", "octo/app", ""},
		{"https://github.com/octo/app.git", "octo/app", ""},
		{"https://github.com/octo/app/", "octo/app", ""},
		{"https://github.com/octo/app.git/", "octo/app", ""},
		{"https://GitHub.COM/Octo/App.git", "Octo/App", ""},
		{"https://" + hidden + "@github.com/octo/app", "octo/app", ""},
		{"https://a.user_name-1@github.com/octo/app", "octo/app", ""},
		{"https://github.com/octo_corp/my.app-1", "octo_corp/my.app-1", ""},
		// internal/config accepts this name too.
		{"https://github.com/octo/-app", "octo/-app", ""},
		{"git@github.com:octo/app", "octo/app", ""},
		{"git@github.com:octo/app.git", "octo/app", ""},
		{"git@github.com:octo/app.git/", "octo/app", ""},
		{"git@GITHUB.com:octo/app.git", "octo/app", ""},
		{"ssh://git@github.com/octo/app", "octo/app", ""},
		{"ssh://git@github.com/octo/app.git", "octo/app", ""},
		{"ssh://git@github.com:22/octo/app.git/", "octo/app", ""},
		{"ssh://git@GitHub.com:22/octo/app", "octo/app", ""},
		{"git://github.com/octo/app.git", "octo/app", ""},

		{"https://name:" + hidden + "@github.com/octo/app", "", `holds a password or token: "https://***@github.com/octo/app"`},
		{"https://:" + hidden + "@github.com/octo/app", "", "holds a password"},
		{"ssh://git:" + hidden + "@github.com/octo/app", "", "holds a password"},
		{"https://name:" + hidden + "@example.com/octo/app", "", unknown + ` as a repository on github.com: "https://***@example.com/octo/app"`},
		{"https://name:" + hidden + "/x@github.com/octo/app", "", `"https://***@github.com/octo/app"`},
		{"https://name:" + hidden + "@" + hidden + "@github.com/octo/app", "", `"https://***@github.com/octo/app"`},
		{"name:" + hidden + "@github.com/octo/app", "", `"***@github.com/octo/app"`},
		{"https://github.com/octo/app?token=" + hidden, "", "does not show"},
		{"https://github.com/octo/app#" + hidden, "", "does not show"},
		{"https://evil.example?@github.com/octo/app", "", "does not show"},
		{"https://evil.example#@github.com/octo/app", "", "does not show"},
		{"https://evil.example?x=1@github.com/octo/app", "", "does not show"},
		{"https://evil.example?:x@github.com/octo/app", "", "does not show"},
		{"https://evil.example:?@github.com/octo/app", "", unknown},
		{"https://evil.example:#@github.com/octo/app", "", unknown},
		{"https://a b@github.com/octo/app", "", unknown},
		{"https://a\tb@github.com/octo/app", "", unknown},
		{"https://a\rb@github.com/octo/app", "", unknown},
		{`https://evil.example\@github.com/octo/app`, "", unknown},
		{"https://[a@github.com/octo/app", "", unknown},
		{"https://a%00@github.com/octo/app", "", unknown},
		{"https://a%40example.com@github.com/octo/app", "", "with a plain user name or none before the host"},
		{"https://é@github.com/octo/app", "", unknown},
		{"https://a b:" + hidden + "@github.com/octo/app", "", unknown},
		{"https://github.com\t/octo/app", "", unknown},
		{"https://github.com./octo/app", "", unknown},
		{"https://github.com/octo/app\n", "", "ends in a line break"},
		{"https://x:" + hidden + "\nrest@github.com/octo/app", "", "does not show"},
		{"https://x:12" + "\n34@github.com/octo/app", "", "does not show"},
		{"x:" + hidden + "\nrest@github.com:octo/app", "", "does not show"},
		{"https://x:" + hidden + "\nrest", "", "does not show"},
		{"ext::sh -c " + hidden + "% %S octo/app", "", "does not show"},
		{hidden + " x://github.com/octo/app", "", "does not show"},

		{"work:octo/app.git", "", `"work:octo/app.git"`},
		{"git@github-work:octo/app.git", "", `"git@github-work:octo/app.git"`},
		{"ssh://git@github-work/octo/app.git", "", `"ssh://git@github-work/octo/app.git"`},
		{"github.com:octo/app.git", "", unknown},
		{hidden + "@github.com:octo/app.git", "", unknown},
		{"ssh://github.com/octo/app.git", "", unknown},
		{"ssh://" + hidden + "@github.com/octo/app.git", "", unknown},
		{"git://git@github.com/octo/app.git", "", unknown},
		{"ssh://git@github.com:2222/octo/app.git", "", unknown},
		{"https://github.com:22/octo/app.git", "", unknown},
		{"git@github.com:22/octo/app.git", "", unknown},
		{"https://github.com.evil.example/octo/app", "", unknown},
		{"git@github.com.evil.example:octo/app", "", unknown},
		{"https://evilgithub.com/octo/app", "", unknown},
		{"https://github.com@evil.example/octo/app", "", unknown},
		{"https://evil.example/github.com/octo/app", "", unknown},
		{"https://gist.github.com/octo/0123456789abcdef", "", unknown},
		{"https://www.github.com/octo/app", "", unknown},
		{"https://github.example.com/octo/app", "", unknown},
		{"https://gitlab.com/octo/app", "", unknown},
		{"http://github.com/octo/app", "", unknown},
		{"HTTPS://github.com/octo/app", "", unknown},
		{"https://github.com/octo", "", unknown},
		{"https://github.com/octo/", "", unknown},
		{"https://github.com/", "", unknown},
		{"https://github.com/octo/app/more", "", unknown},
		{"https://github.com//octo/app", "", unknown},
		{"https://github.com/octo/app//", "", unknown},
		{"https://github.com/octo/..", "", unknown},
		{"https://github.com/octo/.git", "", unknown},
		{"https://github.com/octo/app.git.git", "", unknown},
		{"https://github.com/octo/a%70p", "", unknown},
		{"git@github.com:/octo/app", "", unknown},
		{"github.com/octo/app", "", unknown},
		{"octo/app", "", unknown},
		{"/srv/git/octo/app.git", "", `"/srv/git/octo/app.git"`},
		{"../app", "", unknown},
		{"file:///srv/git/app.git", "", unknown},
		{"no_push", "", `"no_push"`},
	} {
		repo.Git("config", "remote.origin.url", test.address)

		found, err := FindRepository(t.Context(), "", nil, project)
		if test.want != "" {
			if err != nil || found.String() != test.want || found.Source != FromOrigin {
				t.Errorf("%s: %+v, %v, want %s", test.address, found, err, test.want)
			}

			continue
		}

		assertRefused(t, test.address, err, FromOrigin, test.says)

		if found != (Repository{}) {
			t.Errorf("%s: %+v came with an error", test.address, found)
		}
	}
}

// assertRefused checks that a refusal says what was found and what to do, without
// what has to stay hidden.
func assertRefused(t *testing.T, name string, err error, source Source, says string) {
	t.Helper()

	refusal, ok := errors.AsType[*RepositoryError](err)
	if !ok || refusal.Source != source {
		t.Errorf("%s: %v, want a refusal of %s", name, err, source)

		return
	}

	text := err.Error()
	if !strings.Contains(text, says) || !strings.Contains(text, `"octo/app"`) || strings.Contains(text, hidden) {
		t.Errorf("%s: %s\nwant %q in it, advice, and nothing hidden", name, text, says)
	}

	if source == FromEnvironment && strings.Contains(text, "commit") {
		t.Errorf("%s: %s\nwant no word of a commit for a variable", name, text)
	}

	if source == FromOrigin && !strings.Contains(text, `Set "repo" in womm.yml to the owner and name of the GitHub repository, such as "octo/app", and commit it, or set WOMM_REPO to them`) {
		t.Errorf("%s: %s\nwant it to ask for repo", name, text)
	}
}

func TestSettingsOfOrigin(t *testing.T) {
	t.Parallel()

	const (
		url     = "remote.origin.url"
		pushURL = "remote.origin.pushurl"
		app     = "https://github.com/octo/app"
	)

	for _, test := range []struct {
		name       string
		config     [][2]string
		want, says string
	}{
		{"no remote", nil, "", "no remote called origin"},
		{"only another remote", [][2]string{{"remote.upstream.url", app}}, "", "no remote called origin"},
		{"two remotes", [][2]string{{"remote.upstream.url", "https://github.com/other/app"}, {url, app}}, "octo/app", ""},
		{"no address", [][2]string{{"remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"}}, "", "has no address"},
		{"push address", [][2]string{{url, "https://github.com/upstream/app"}, {pushURL, app}}, "octo/app", ""},
		{"only a push address", [][2]string{{pushURL, app}}, "octo/app", ""},
		{"push address elsewhere", [][2]string{{url, app}, {pushURL, "no_push"}}, "", `"no_push"`},
		{"insteadOf", [][2]string{{url, "gh:octo/app"}, {"url.git@github.com:.insteadOf", "gh:"}}, "octo/app", ""},
		{"insteadOf leads elsewhere", [][2]string{{url, app}, {"url.https://mirror.example/.insteadOf", "https://github.com/"}}, "", "https://mirror.example/octo/app"},
		{"insteadOf adds a password", [][2]string{{url, app}, {"url.https://x:" + hidden + "@github.com/.insteadOf", "https://github.com/"}}, "", "holds a password"},
		{"pushInsteadOf", [][2]string{{url, "gh:octo/app"}, {"url.https://mirror.example/.insteadOf", "gh:"}, {"url.git@github.com:.pushInsteadOf", "gh:"}}, "octo/app", ""},
		{"several addresses of one repository", [][2]string{{url, app}, {pushURL, app}, {pushURL, "git@github.com:Octo/App.git"}}, "octo/app", ""},
		{"several repositories", [][2]string{{url, app}, {pushURL, app}, {pushURL, "https://github.com/octo/mirror"}}, "", `"octo/app" and "octo/mirror"`},
		{"a strange address among others", [][2]string{{url, app}, {pushURL, "origin"}, {pushURL, app}}, "", `github.com: "origin"`},
		{"a password among several addresses", [][2]string{{pushURL, app}, {pushURL, "https://x:" + hidden + "@github.com/octo/app"}}, "", "holds a password or token: a text that womm does not show"},
		{"a line without a password among others", [][2]string{{pushURL, "git@mirror.example:octo/app"}, {pushURL, app}}, "", `"git@mirror.example:octo/app"`},
		{"another host as well", [][2]string{{url, app}, {url, "https://gitlab.com/octo/app"}}, "", "https://gitlab.com/octo/app"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			for _, setting := range test.config {
				repo.Git("config", "--add", setting[0], setting[1])
			}

			found, err := FindRepository(t.Context(), "", repo.Environ(), discover(t, repo))
			if test.want == "" {
				assertRefused(t, test.name, err, FromOrigin, test.says)
			} else if err != nil || found.String() != test.want {
				t.Errorf("%+v, %v, want %s", found, err, test.want)
			}
		})
	}
}

func TestEmptyAddressOfOrigin(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Git("config", "remote.origin.url", "")

	_, err := FindRepository(t.Context(), "", nil, discover(t, repo))
	assertRefused(t, "empty address", err, FromOrigin, "has no address")
}

func TestOrderOfPlaces(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Git("config", "remote.origin.url", "https://github.com/from/origin")

	project := discover(t, repo)

	for _, test := range []struct {
		name, configured string
		environ          []string
		want             Repository
	}{
		{"config", "from/config", []string{"WOMM_REPO=from/variable"}, Repository{"from", "config", FromConfig}},
		{"config before a bad variable", "from/config", []string{"WOMM_REPO=bad"}, Repository{"from", "config", FromConfig}},
		{"variable", "", []string{"WOMM_REPO=from/variable"}, Repository{"from", "variable", FromEnvironment}},
		{"last entry of the variable", "", []string{"WOMM_REPO=a/b", "WOMM_REPO=from/variable", "WOMM_REPOS=c/d"}, Repository{"from", "variable", FromEnvironment}},
		{"empty variable", "", []string{"WOMM_REPO="}, Repository{"from", "origin", FromOrigin}},
		{"origin", "", nil, Repository{"from", "origin", FromOrigin}},
	} {
		if found, err := FindRepository(t.Context(), test.configured, test.environ, project); err != nil || found != test.want {
			t.Errorf("%s: %+v, %v, want %+v", test.name, found, err, test.want)
		}
	}
}

func TestBadSetting(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ value, says string }{
		{"app", `WOMM_REPO is not the owner and name of a GitHub repository: "app". Set it to the owner and name`},
		{" octo/app", `" octo/app"`},
		{"octo/app.git", `"octo/app.git"`},
		{"https://evil.example?@github.com/octo/app", "Set it to the owner and name"},
		{"octo/app\n", `"octo/app\n"`},
		// An older git loses this when it writes its config, so it is only tried here.
		{"https://github.com/octo/app\r", "Set it to the owner and name"},
		{"https://github.com/octo/app.git", `Set it to "octo/app"`},
		{"https://x:" + hidden + "@github.com/octo/app", `"https://***@github.com/octo/app"`},
		{strings.Repeat("a", 300), `"` + strings.Repeat("a", 200) + `"`},
	} {
		// No repository is given, so asking git would fail the test.
		_, err := FindRepository(t.Context(), "", []string{"WOMM_REPO=" + test.value}, nil)
		assertRefused(t, test.value, err, FromEnvironment, test.says)
	}

	_, err := FindRepository(t.Context(), "app", nil, nil)
	assertRefused(t, "config", err, FromConfig, `"repo" in womm.yml is not the owner and name of a GitHub repository: "app". Set it to the owner and name, such as "octo/app", and commit it`)
}

func TestGitFails(t *testing.T) {
	t.Parallel()

	project := discover(t, gittest.New(t))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := FindRepository(ctx, "", nil, project)
	if _, refused := errors.AsType[*RepositoryError](err); refused || !errors.Is(err, git.ErrStopped) {
		t.Errorf("%v, want git's own error", err)
	}
}

func TestGitCannotReadConfig(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	project := discover(t, repo)
	repo.Write(".git/config", "[broken\n")

	_, err := FindRepository(t.Context(), "", nil, project)
	if _, refused := errors.AsType[*RepositoryError](err); err == nil || refused {
		t.Errorf("%v, want git's own error", err)
	}
}
