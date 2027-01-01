package marking

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/githubtest"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

const development = "(devel)"

// finished returns a real run that has passed and still holds its lock.
func finished(t *testing.T) (*run.Subject, *run.Outcome) {
	t.Helper()

	repo := gittest.New(t)
	repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'echo made-up-login'}]\n")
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

	outcome := subject.Test(t.Context(), &run.TestOptions{})
	if outcome.ExitCode() != run.ExitPassed {
		t.Fatalf("the run ended with %d: %v", outcome.ExitCode(), outcome.Err)
	}

	return subject, outcome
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

	subject, _ := finished(t)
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

// The second run changes the comment of the first, and leaves alone what is not womm's.
func TestCommentWithTheRealClient(t *testing.T) {
	t.Parallel()

	planted := githubtest.Comment{Body: "<!-- womm -->\nnot by womm", User: &githubtest.User{Login: "other", ID: 2}}
	what := &Job{Repository: named, Commit: testCommit}
	server, client := standIn(t, testCommit)
	server.AddPullRequests(7, githubtest.PullRequest{Number: 42, Commit: testCommit, Fork: 7}, githubtest.PullRequest{Number: 57, Commit: testCommit, Fork: 9}, githubtest.PullRequest{Number: 58, Commit: strings.Repeat("1", 40), Fork: 7})
	server.AddComments(7, 42, planted)

	for _, text := range []string{"first", "second"} {
		words := &Words{
			Prepare: func(string) (func() (string, error), error) {
				return func() (string, error) { return text, nil }, nil
			},
			Say: func(string, github.KnownRepository) {},
		}
		assertComments(t, Comment(t.Context(), nil, client, what, &Result{Mark: Behind}, words), "57 commented, 42 commented", "")

		if got := server.Comments(7, 42); len(got) != 2 || got[0].Body != planted.Body || got[1].Body != "<!-- womm -->\n"+text {
			t.Errorf("the comments on 42 are %+v", got)
		}

		if got := server.Comments(7, 57); len(got) != 1 || got[0].Body != "<!-- womm -->\n"+text {
			t.Errorf("the comments on 57 are %+v", got)
		}
	}

	if got := server.Comments(7, 58); len(got) != 0 {
		t.Errorf("a pull request with another commit has %+v", got)
	}
}

// After a second signal the run ends while its text is still being written. The race
// detector notices it if the one touches what the other lets go of.
func TestReleaseWhileTheTextIsWritten(t *testing.T) {
	t.Parallel()

	subject, outcome := finished(t)
	commit := subject.Snapshot.Commit
	server, client := standIn(t, commit)
	server.AddPullRequests(7, githubtest.PullRequest{Number: 42, Commit: commit, Fork: 7})

	stopNow, released, written := make(chan struct{}), make(chan struct{}), make(chan string, 1)

	result := Comment(t.Context(), stopNow, client, &Job{Repository: named, Commit: commit}, &Result{Mark: Behind}, &Words{
		Prepare: func(string) (func() (string, error), error) {
			cleaner, _, err := subject.Cleaner("made-up-login")
			if err != nil {
				return nil, err
			}

			folder, err := subject.Storage.LogsDir()
			if err != nil {
				return nil, err
			}

			return func() (string, error) {
				// This goes on beside Release, and after it.
				close(stopNow)

				text, err := textOf(folder, outcome, cleaner)
				if err != nil {
					t.Error(err)
				}

				<-released

				if again, err := textOf(folder, outcome, cleaner); err != nil || again != text {
					t.Errorf("after the release the text is %q, and was %q (%v)", again, text, err)
				}

				written <- text

				return text, nil
			}, nil
		},
		Say: func(string, github.KnownRepository) { t.Error("womm went on") },
	})

	if err := subject.Release(); err != nil {
		t.Error(err)
	}

	close(released)

	if text := <-written; text != "0 [GitHub token]" {
		t.Errorf("the text is %q", text)
	}

	assertComments(t, result, "42 not tried", "")

	if result.Stopped == nil || len(server.Comments(7, 42)) != 0 {
		t.Errorf("%+v", result)
	}
}

// textOf reads what the text of a comment is made of.
func textOf(folder string, outcome *run.Outcome, cleaner *clean.Cleaner) (string, error) {
	runs, err := runlog.Runs(folder)
	if err != nil {
		return "", err
	}

	check := outcome.Record.Checks[0]

	output, _, err := runs[0].RawEnd(check.Command)
	if err != nil {
		return "", err
	}

	cleaned, err := cleaner.Clean(string(output))

	return fmt.Sprintf("%d %s", outcome.ExitCode(), cleaned.Last(40, 1000)), err
}
