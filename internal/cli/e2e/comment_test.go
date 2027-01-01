package e2e

import (
	"encoding/json"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

const (
	hiddenLine  = "<!-- womm -->\n"
	madeUpLogin = "made-up-token"
	stays       = "womm: warning: An earlier comment of womm on a pull request may still show another result.\n"
)

// pulls adds open pull requests that end in the commit, and returns the path of the comments
// of the first.
func (m *marked) pulls(numbers ...int64) string {
	for _, number := range numbers {
		m.server.AddPullRequests(7, githubtest.PullRequest{Number: number, Commit: m.commit, Fork: 7})
	}

	return "/repos/octo/app/issues/42/comments"
}

// comment returns the only comment of womm on a pull request, which its second line has to
// begin with the text.
func (m *marked) comment(t *testing.T, number int64, headline string) githubtest.Comment {
	t.Helper()

	all := slices.DeleteFunc(m.server.Comments(7, number), func(one githubtest.Comment) bool { return one.User.ID != 1 })
	if len(all) != 1 || !strings.HasPrefix(all[0].Body, hiddenLine+headline) {
		t.Fatalf("the comments on pull request %d are %+v, want one with %q", number, all, headline)
	}

	return all[0]
}

// pullRequests returns what the object of --json has for them.
func (r result) pullRequests(t *testing.T) string {
	t.Helper()

	var found map[string]json.RawMessage
	if err := json.Unmarshal([]byte(r.stdout), &found); err != nil {
		t.Fatalf("%v in %q", err, r.stdout)
	}

	return strings.Join(strings.Fields(string(found["pull_requests"])), "")
}

func (r result) assertLines(t *testing.T, code int, stdout, stderr string) {
	t.Helper()

	if r.code != code || !strings.HasSuffix(r.stdout, "\n"+stdout) || !strings.Contains(r.stderr, stderr) {
		t.Errorf("exit code %d, %q and %q, want %d, %q and %q", r.code, r.stdout, r.stderr, code, stdout, stderr)
	}
}

// The second run changes the comments of the first. Nothing that is private is in any request
// but for the token in its header.
func TestCommented(t *testing.T) {
	t.Parallel()

	const secret = "hunter2-made-up-value"

	m := newMarked(t)
	m.repo.Write(".gitignore", ".env\n")
	m.repo.Write(".env", "PASSWORD="+secret+"\n")
	m.repo.Write("womm.yml", "version: 1\nbase: none\ncopy: [.env]\nenv: {inherit: [OTHER]}\nchecks: [{name: lint, run: 'true'}, {name: unit, run: 'cat .env; echo $OTHER; echo "+madeUpLogin+"; test -e fixed'}]\n")
	m.commit = m.repo.Commit("prints secrets")
	m.server.AddCommit(7, m.commit)
	m.pulls(57, 42)

	planted := githubtest.Comment{Body: hiddenLine + "**womm: 9 checks passed**", User: &githubtest.User{Login: "other", ID: 2}}
	m.server.AddComments(7, 42, planted)

	start := func(args ...string) *exec.Cmd {
		cmd := m.womm(t, args...)
		cmd.Env = append(cmd.Env, "OTHER=another-made-up-value")

		return cmd
	}

	finish(t, start()).assertLines(t, 1, "Updated the comment on pull requests 42 and 57\n", "")

	first := m.comment(t, 42, "**womm: 1 of 2 checks failed in ")
	m.comment(t, 57, "**womm: 1 of 2 checks failed in ")

	for _, want := range []string{"PASSWORD=[PASSWORD]\n[OTHER]\n[", "Marked `" + m.commit[:7] + "` as failed.", "`, by `octo-cat`\n"} {
		if !strings.Contains(first.Body, want) {
			t.Errorf("the comment is %q, want %q in it", first.Body, want)
		}
	}

	if got := finish(t, start("--json")); got.code != 1 || got.pullRequests(t) != "[42,57]" {
		t.Errorf("%+v", got)
	}

	if again := m.comment(t, 42, "**womm: 1 of 2 checks failed in "); again.ID != first.ID {
		t.Errorf("the second run wrote the comment %d, and the first %d", again.ID, first.ID)
	}

	if all := m.server.Comments(7, 42); all[0].Body != planted.Body {
		t.Errorf("the comment of somebody else is now %q", all[0].Body)
	}

	for _, request := range m.server.Requests() {
		for _, private := range []string{secret, "another-made-up-value", madeUpLogin} {
			if strings.Contains(request.Path+request.Body, private) {
				t.Errorf("%s %s has %q: %s", request.Method, request.Path, private, request.Body)
			}
		}
	}
}

// What womm cannot read line by line can be a secret, and then no output is posted at all.
func TestCommentWithoutOutput(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	m.repo.Write(".gitignore", "key.pem\n")
	m.repo.Write("key.pem", "a made-up key\nof two lines\n")
	m.repo.Write("womm.yml", "version: 1\nbase: none\ncopy: [key.pem]\nchecks: [{name: unit, run: 'cat key.pem; echo ordinary output; exit 3'}]\n")
	m.commit = m.repo.Commit("prints a key")
	m.server.AddCommit(7, m.commit)
	m.pulls(42)
	finish(t, m.womm(t)).assertLines(t, 1, "Updated the comment on pull request 42\n", "")

	body := m.comment(t, 42, "**womm: 1 of 1 check failed in ").Body
	if !strings.Contains(body, "Output is left out, because womm cannot read these files") || !strings.Contains(body, "`key.pem`") || strings.Contains(body, "of two lines") || strings.Contains(body, "ordinary output") {
		t.Errorf("the comment is %q", body)
	}
}

// Nothing is marked, but the comment says what came of the merge result.
func TestCommentBehindItsBase(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	m.repo.Write("womm.yml", strings.Replace(twoChecks, "base: none\n", "", 1))
	m.repo.Commit("with a base")

	origin := m.repo
	m.repo = origin.Clone()
	m.repo.Checkout("feature")
	m.repo.Write("own", "")
	m.commit = m.repo.Commit("own")
	m.server.AddCommit(7, m.commit)
	m.pulls(42)
	origin.Write("behind", "")
	origin.Commit("behind")

	got := finish(t, m.womm(t))
	got.assertLines(t, 0, "Updated the comment on pull request 42\n", "")

	if !strings.Contains(got.stdout, "\n\n"+m.posting()+"LGTM  ") {
		t.Errorf("%q does not say who posts", got.stdout)
	}

	if body := m.comment(t, 42, "**womm: 2 checks passed in ").Body; !strings.Contains(body, ", for the merge result**") || !strings.Contains(body, "is behind `main`") {
		t.Errorf("the comment is %q", body)
	}

	if status := m.statusPath(); slices.ContainsFunc(m.server.Requests(), func(one githubtest.Request) bool { return one.Path == status }) {
		t.Error("womm posted a status")
	}

	object := finish(t, m.womm(t, "--json"))
	mark := markOf(t, object)
	mark.assert(t, "passed", false, "behind_base", "null", "octo-cat", "octo/app")

	if got := object.pullRequests(t); got != "[42]" {
		t.Errorf("the object has the pull requests %s", got)
	}

	t.Log("the repository has another name by now")
	m.server.AddRepository(8, "octo/new", "octo/old")
	m.server.AddPullRequests(8, githubtest.PullRequest{Number: 42, Commit: m.commit, Fork: 8})

	old := func(args ...string) result {
		cmd := m.womm(t, args...)
		cmd.Env = append(cmd.Env, "WOMM_REPO=octo/old")

		return finish(t, cmd)
	}

	const renamed = "GitHub calls this repository octo/new, and WOMM_REPO says octo/old. Correct it there."

	if got = old(); strings.Count(got.stderr, renamed) != 1 {
		t.Errorf("standard error is %q, want once %q", got.stderr, renamed)
	}

	object = old("--json")

	mark = markOf(t, object)
	mark.assert(t, "passed", false, "behind_base", "null", "octo-cat", "octo/new")

	if object.pullRequests(t) != "[42]" || strings.Count(strings.Join(mark.Warnings, "\n"), renamed) != 1 {
		t.Errorf("%+v", object)
	}

	m.server.Handle(http.MethodGet, "/user", githubtest.Answer(http.StatusUnauthorized, "{}"))
	got = finish(t, m.womm(t))
	got.assertLines(t, 0, "Merge it and run womm on main, or update the branch and run womm again\n", stays)
	got.assertText(t, "womm: warning: There is no comment about this run on a pull request: could not find out which GitHub account the token belongs to: GitHub does not accept the token from WOMM_GITHUB_TOKEN.")
}

// A comment that fails costs nobody else's, and no exit code.
func TestCommentFails(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	comments := m.pulls(42, 57)
	m.server.Handle(http.MethodPost, comments, githubtest.Answer(http.StatusForbidden, "{}"))

	got := finish(t, m.womm(t))
	got.assertLines(t, 0, "Updated the comment on pull request 57\n", stays)
	got.assertText(t, "womm: warning: There is no comment about this run on pull request 42: could not post the comment")
	m.comment(t, 57, "**womm: 2 checks passed in ")

	if got = finish(t, m.womm(t, "--json")); got.pullRequests(t) != "[57]" || !strings.Contains(strings.Join(markOf(t, got).Warnings, "\n"), "on pull request 42: ") {
		t.Errorf("%+v", got)
	}

	t.Log("no comment is wanted")

	m = newMarked(t)
	m.repo.Write("womm.yml", twoChecks+"comment: {enabled: false}\n")
	m.commit = m.repo.Commit("no comment")
	m.server.AddCommit(7, m.commit)
	m.pulls(42)
	finish(t, m.womm(t)).assertLines(t, 0, "Marked "+m.commit[:7]+" on octo/app as octo-cat\n", "")
	m.assertPosted(t, "success: 2 checks passed")

	for _, request := range m.server.Requests() {
		if strings.Contains(request.Path, "/pulls") {
			t.Error("womm looked for pull requests")
		}
	}

	if got = finish(t, m.womm(t, "--json")); got.pullRequests(t) != "null" {
		t.Errorf("%+v", got)
	}
}

func TestStoppedWhileCommenting(t *testing.T) {
	t.Parallel()

	const (
		stopped = "womm: stopped (interrupt signal) when the checks were over and the result was on its way to GitHub. The summary says what became of it.\n"
		untried = "womm: warning: womm was stopped before it commented on pull request 42.\n"
	)

	m := newMarked(t)
	comments := strings.Replace(m.pulls(42, 57), "42", "57", 1)

	h := holdRequest(t, m, http.MethodPost, comments)
	h.signal(t, syscall.SIGINT)
	h.awaitStopping(t)
	close(h.answer)

	got := h.finish(t)
	got.assertLines(t, 130, "Marked "+m.commit[:7]+" on octo/app as octo-cat\nUpdated the comment on pull request 57\n", untried+stays+stopped)
	m.comment(t, 57, "**womm: 2 checks passed in ")
	finish(t, womm(t, m.repo, "logs")).assertText(t, "ended with exit code 130")

	t.Log("a second signal")

	m = newMarked(t)
	m.pulls(42, 57)
	h = holdRequest(t, m, http.MethodPost, comments, "--json")
	h.signal(t, syscall.SIGINT)
	h.awaitStopping(t)
	h.signal(t, syscall.SIGINT)

	if got = h.finish(t); got.code != 130 || got.pullRequests(t) != "[]" || !strings.Contains(got.stderr, "womm: warning: GitHub may have the comment on pull request 57: womm did not wait for the answer.\n"+untried+stays) {
		t.Errorf("%+v", got)
	}

	t.Log("a stop after a status that was refused")

	m = newMarked(t)
	m.pulls(57)
	m.server.Handle(http.MethodPost, m.statusPath(), githubtest.Answer(http.StatusForbidden, "{}"))
	h = holdRequest(t, m, http.MethodPost, comments, "--json")
	h.signal(t, syscall.SIGINT)
	h.awaitStopping(t)
	close(h.answer)

	got = h.finish(t)
	if warnings := strings.Join(markOf(t, got).Warnings, "\n"); got.code != 130 || got.pullRequests(t) != "[57]" || strings.Count(warnings, "could not post the status of the commit") != 1 {
		t.Errorf("%+v", got)
	}

	t.Log("a kill, and the next run")

	m = newMarked(t)
	m.pulls(57)
	h = holdRequest(t, m, http.MethodPost, comments)
	h.signal(t, syscall.SIGKILL)
	h.finish(t)
	finish(t, womm(t, m.repo, "logs")).assertText(t, "It is still going or was killed")
	finish(t, m.womm(t)).assertLines(t, 0, "Updated the comment on pull request 57\n", "")
	m.comment(t, 57, "**womm: 2 checks passed in ")
}
