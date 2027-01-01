package marking

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/githubtest"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/run"
)

const development = "(devel)"

// finished returns a real run that has passed and still holds its lock.
func finished(t *testing.T) *run.Subject {
	t.Helper()

	repo := gittest.New(t)
	repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Commit("checks")

	subject, err := run.Choose(t.Context(), &run.Options{Dir: repo.Dir(), CacheDir: gittest.TempDir(t), Version: development, Environ: repo.Environ()})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := subject.Release(); err != nil {
			t.Error(err)
		}
	})

	if outcome := subject.Test(t.Context(), &run.TestOptions{}); outcome.ExitCode() != run.ExitPassed {
		t.Fatalf("the run ended with %d: %v", outcome.ExitCode(), outcome.Err)
	}

	return subject
}

// standIn returns a stand-in for GitHub that has the commit with a tick by somebody else,
// and a client for it. With a made-up token in the variable, nobody starts gh.
func standIn(t *testing.T, commit string) (*githubtest.Server, *github.Client) {
	t.Helper()

	server := githubtest.New(t)
	server.SetAccount(githubtest.User{Login: "octo-cat", ID: 1})
	server.AddRepository(7, "octo/app")
	server.AddCommit(7, commit, githubtest.Status{State: "success", Context: "womm", Creator: &githubtest.User{Login: "other", ID: 2}})

	environ := []string{"WOMM_GITHUB_TOKEN=made-up-token-of-a-test", "WOMM_TEST_API_URL=" + server.Address}

	client, err := github.NewClient(github.NewLogin(environ), environ, development)
	if err != nil {
		t.Fatal(err)
	}

	if client.Override() != server.Address {
		t.Fatal("the client does not ask the stand-in")
	}

	return server, client
}

// sent returns the bodies of all requests that are more than a question.
func sent(server *githubtest.Server) []string {
	var bodies []string

	for _, request := range server.Requests() {
		if request.Method != http.MethodGet {
			bodies = append(bodies, request.Method+" "+request.Path+" "+request.Body)
		}
	}

	return bodies
}

// The same with the real client and a real run, as far as the two can be had in a test.
func TestWithARealRun(t *testing.T) {
	t.Parallel()

	subject := finished(t)
	commit := subject.Snapshot.Commit
	what := &Job{Repository: named, Commit: commit, Exact: true, Passed: true, Description: "1 check passed"}
	post := func(client *github.Client) *Result {
		return Post(t.Context(), nil, client, subject, what, func(string, github.KnownRepository) {})
	}

	server, client := standIn(t, commit)
	assertResult(t, post(client), Marked, 0, "")

	if got := sent(server); len(got) != 1 || !strings.HasPrefix(got[0], "POST /repos/octo/app/statuses/"+commit+" ") || !strings.Contains(got[0], `"state":"success"`) || !strings.Contains(got[0], "1 check passed") {
		t.Errorf("womm sent %q", got)
	}

	what.Passed = false
	server, client = standIn(t, commit)
	assertResult(t, post(client), MarkedFailed, 1, "")

	if got := sent(server); len(got) != 1 || !strings.Contains(got[0], `"state":"failure"`) {
		t.Errorf("womm sent %q", got)
	}

	server, client = standIn(t, commit)
	server.Handle(http.MethodPost, "/repos/octo/app/statuses/"+commit, githubtest.Answer(http.StatusUnprocessableEntity, `{"message": "no"}`))

	result := post(client)
	assertResult(t, result, Refused, 1, "GitHub refused")

	if result.Older == nil || result.Older.Creator != "other" {
		t.Errorf("the tick of somebody else is %+v", result.Older)
	}

	// Another commit than the one that was tested.
	what.Passed, what.Commit = true, testCommit
	server, client = standIn(t, testCommit)
	assertResult(t, post(client), Refused, 3, "did not test exactly that commit")

	nothing := slices.Clone(sent(server))

	// Without its pass the same run marks nothing.
	folder, err := subject.Storage.PassesDir()
	if err != nil {
		t.Fatal(err)
	}

	if err = os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}

	what.Commit = commit
	server, client = standIn(t, commit)
	assertResult(t, post(client), PassGone, 3, `check "unit"`)

	if nothing = append(nothing, sent(server)...); len(nothing) != 0 {
		t.Errorf("womm sent %q", nothing)
	}
}
