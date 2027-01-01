package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestDoctorAfterAKilledRun(t *testing.T) {
	t.Parallel()

	k := newKillable(t)
	k.repo.Git("remote", "add", "origin", "https://github.com/octo/app.git")
	k.repo.Write("check", k.started+k.waits)
	k.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: sh check}]\n")
	k.repo.Commit("check")

	server := onGitHub(t, true)
	environ := server.Alone(t, k.repo.Environ(), "")

	says := func(code int, line, end string) {
		t.Helper()

		cmd := womm(t, k.repo, "doctor")
		cmd.Env = environ

		got := finish(t, cmd)
		if got.code != code || !strings.Contains(got.stdout, line) || !strings.HasSuffix(got.stdout, end) || got.stderr != "" {
			t.Errorf("%+v, want exit code %d, %q and %q", got, code, line, end)
		}
	}

	const nothing, healthy = "  ok   leftovers    nothing was found that a killed run left\n", "\n\nNo problem found\n"

	says(0, nothing, healthy)

	h := hold(t, womm(t, k.repo, "--no-mark"), k.events)
	says(0, "  note leftovers    another womm is using this folder", healthy)

	h.kill(t)
	says(1, "  FAIL leftovers    an earlier womm run in this folder was killed", "\n\n1 problem\n")

	k.goOn(t)
	waitUntilFree(t, k.repo)
	says(0, nothing, healthy)
}

// onGitHub is a stand-in that knows octo/app. The test fails if womm posts anything to it.
func onGitHub(t *testing.T, push bool) *githubtest.Server {
	t.Helper()

	server := githubtest.New(t)
	server.SetAccount(githubtest.User{Login: "octocat", ID: 1})
	server.Handle(http.MethodGet, "/repos/octo/app", githubtest.Answer(http.StatusOK,
		fmt.Sprintf(`{"id": 7, "full_name": "octo/app", "archived": false, "permissions": {"push": %t}}`, push)))

	t.Cleanup(func() {
		for _, request := range server.Requests() {
			if request.Method != http.MethodGet || request.Header.Get("Authorization") != "Bearer "+githubtest.MadeUp {
				t.Errorf("the %s to %s is not a GET with the token", request.Method, request.Path)
			}
		}
	})

	return server
}

// A womm that is given neither a stand-in nor a text that it refuses asks the real GitHub.
func TestAForgottenStandInLeadsNowhere(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Git("remote", "add", "origin", "https://github.com/octo/app.git")
	repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Commit("checks")

	githubtest.AssertNowhere(t)

	cmd := womm(t, repo, "doctor")
	cmd.Env = append(cmd.Env, "WOMM_TEST_API_URL=")

	// womm does not try again after such a certificate.
	if got := finish(t, cmd); !strings.Contains(got.stdout, "FAIL account ") || !strings.Contains(got.stdout, "certificate") {
		t.Errorf("%+v, want an account that womm could not ask for", got)
	}
}

func TestDoctorAsksGitHub(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Git("remote", "add", "origin", "https://github.com/octo/app.git")
	repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Commit("checks")

	for _, may := range []bool{true, false} {
		server := onGitHub(t, may)
		cmd := womm(t, repo, "doctor")
		cmd.Env = server.Alone(t, repo.Environ(), "echo "+githubtest.MadeUp)

		code, end := 0, "  note permission   octocat may push to octo/app. GitHub does not say whether the token may write commit statuses and pull requests, so check that if it is a fine-grained one\n\nNo problem found\n"
		if !may {
			code, end = 1, "  FAIL permission   octocat may not push to octo/app, so womm cannot mark its commits. Ask for write access, or log in with another account. With --no-mark, --wip or --only nothing is marked, so they can do without this, but not without what else a run needs\n\n1 problem\n"
		}

		want := "  ok   repository   octo/app, from origin\n  ok   login        a token from the GitHub CLI\n  note account      octocat, says the stand-in at " +
			server.Address + ". womm asks it and not GitHub, because WOMM_TEST_API_URL is set\n  ok   on GitHub    octo/app\n" + end

		got := finish(t, cmd)
		if got.code != code || !strings.HasSuffix(got.stdout, want) || got.stderr != "" || strings.Contains(got.stdout, githubtest.MadeUp) {
			t.Errorf("may push %t: %+v, want exit code %d and at the end %q", may, got, code, want)
		}

		if asked := len(server.Requests()); asked != 2 {
			t.Errorf("womm sent %d requests, want 2", asked)
		}
	}

	const password = "made-up-password-7Qx"

	repo.Git("remote", "set-url", "origin", "https://user:"+password+"@github.com/octo/app.git")

	cmd := womm(t, repo, "doctor")
	cmd.Env = onGitHub(t, true).Alone(t, repo.Environ(), "")

	if got := finish(t, cmd); got.code != 1 || !strings.Contains(got.stdout, "holds a password") || strings.Contains(got.stdout+got.stderr, password) {
		t.Error("womm shows the password in the address of origin, or does not say that it is there")
	}
}
