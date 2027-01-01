package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const (
	twoChecks = "version: 1\nbase: none\nchecks: [{name: lint, run: 'true'}, {name: unit, run: test ! -e broken}]\n"
	bothRan   = "  lint started\n  lint ended: 0s\n  unit started\n  unit ended: 0s\n\n  ok   lint   0s\n  ok   unit   0s\n\n"
)

// marked is a project with a stand-in for GitHub that knows its commit.
type marked struct {
	repo   *gittest.Repo
	server *githubtest.Server
	commit string
}

func newMarked(t *testing.T) *marked {
	t.Helper()

	repo := gittest.New(t)
	repo.Write("womm.yml", strings.Replace(twoChecks, "base: none\n", "base: none\nparallel: 1\n", 1))

	m := &marked{repo: repo, server: githubtest.New(t), commit: repo.Commit("checks")}
	m.server.SetAccount(githubtest.User{Login: "octo-cat", ID: 1})
	m.server.AddRepository(7, "octo/app")
	m.server.AddCommit(7, m.commit)

	return m
}

// breaks commits a file with which a check fails. GitHub has the commit with the statuses.
func (m *marked) breaks(t *testing.T, statuses ...githubtest.Status) {
	t.Helper()
	m.repo.Write("broken", "")
	m.commit = m.repo.Commit("breaks unit")
	m.server.AddCommit(7, m.commit, statuses...)
}

func (m *marked) womm(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()

	cmd := womm(t, m.repo, args...)
	cmd.Env = append(cmd.Env, "WOMM_TEST_API_URL="+m.server.Address, "WOMM_REPO=octo/app")

	return cmd
}

func (m *marked) statusPath() string { return "/repos/octo/app/statuses/" + m.commit }

func (m *marked) header() string { return "womm  main @ " + m.commit[:7] + "  (the base is none)\n\n" }

// noPull is the line for a commit that no open pull request has.
func (m *marked) noPull() string {
	return "No open pull request has " + m.commit[:7] + " as its last commit, so there is no comment\n"
}

func (m *marked) posting() string {
	return "Posting to octo/app as octo-cat, at the stand-in " + m.server.Address + "\n"
}

// posted returns the state and the description of every status that womm sent, and makes
// sure that it sent nothing else.
func (m *marked) posted(t *testing.T) []string {
	t.Helper()

	var found []string

	for _, request := range m.server.Requests() {
		if request.Method == http.MethodGet {
			continue
		}

		var status struct{ State, Description, Context string }
		if err := json.Unmarshal([]byte(request.Body), &status); err != nil || request.Path != m.statusPath() || status.Context != "womm" {
			t.Errorf("womm sent %s %s with %s (%v)", request.Method, request.Path, request.Body, err)
		}

		found = append(found, status.State+": "+status.Description)
	}

	return found
}

func (m *marked) assertPosted(t *testing.T, want ...string) {
	t.Helper()

	if got := m.posted(t); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("womm posted %q, want %q", got, want)
	}
}

// mark is what the object of --json says about the mark.
type mark struct {
	Result          string  `json:"result"`
	Error           *string `json:"error"`
	Marked          bool    `json:"marked"`
	NotMarkedReason *string `json:"not_marked_reason"`
	Status          *string `json:"status"`
	Account         *string `json:"account"`
	Repository      *string `json:"repository"`
	PullRequests    []int64 `json:"pull_requests"`
	Warnings        []string
}

func markOf(t *testing.T, r result) mark {
	t.Helper()

	var found mark
	if err := json.Unmarshal([]byte(r.stdout), &found); err != nil {
		t.Fatalf("%v in %q", err, r.stdout)
	}

	return found
}

func text(value *string) string {
	if value == nil {
		return "null"
	}

	return *value
}

func (m *mark) assert(t *testing.T, result string, isMarked bool, reason, status, account, repository string) {
	t.Helper()

	if m.Result != result || m.Marked != isMarked || text(m.NotMarkedReason) != reason || text(m.Status) != status || text(m.Account) != account || text(m.Repository) != repository {
		t.Errorf("the object has result %s, marked %t, reason %s, status %s, account %s and repository %s", m.Result, m.Marked, text(m.NotMarkedReason), text(m.Status), text(m.Account), text(m.Repository))
	}
}

func TestMarked(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	finish(t, m.womm(t)).assert(t, 0, m.header()+bothRan+m.posting()+"LGTM  2 checks passed in 0s\n"+
		"Marked "+m.commit[:7]+" on octo/app as octo-cat\n"+m.noPull(), "")
	m.assertPosted(t, "success: 2 checks passed")
	finish(t, womm(t, m.repo, "logs")).assertText(t, "ended with exit code 0")

	m = newMarked(t)
	object := markOf(t, finish(t, m.womm(t, "--json")))
	object.assert(t, "passed", true, "null", "success", "octo-cat", "octo/app")

	t.Log("a failure")

	m = newMarked(t)
	m.breaks(t)

	want := m.posting() + "1 of 2 checks did not pass, after 0s: unit\nNot marked: " + m.commit[:7] + " now shows as failed on octo/app, posted as octo-cat\n" + m.noPull()
	if got := finish(t, m.womm(t)); got.code != 1 || !strings.HasSuffix(durations.ReplaceAllString(got.stdout, "0s"), want) {
		t.Errorf("exit code %d and %q, want 1 and %q at the end", got.code, got.stdout, want)
	}

	m.assertPosted(t, "failure: 1 of 2 checks failed")

	object = markOf(t, finish(t, m.womm(t, "--json")))
	object.assert(t, "failed", false, "failed", "failure", "octo-cat", "octo/app")
}

// assertText checks a text in standard error.
func (r result) assertText(t *testing.T, want string) {
	t.Helper()

	if !strings.Contains(r.stderr, want) {
		t.Errorf("standard error %q, want %q in it", r.stderr, want)
	}
}

// What GitHub or the login does not allow costs a run that passed its exit code, and never
// one that failed.
func TestNotMarked(t *testing.T) {
	t.Parallel()

	refused := githubtest.Answer(http.StatusForbidden, `{"message": "no"}`)

	for name, test := range map[string]struct {
		prepare             func(m *marked)
		reason, err, last   string
		account, repository string
	}{
		"bad token": {
			func(m *marked) {
				m.server.Handle(http.MethodGet, "/user", githubtest.Answer(http.StatusUnauthorized, "{}"))
			},
			"refused", "GitHub does not accept the token from WOMM_GITHUB_TOKEN.", "womm could not post the result to GitHub", "null", "null",
		},
		"no repository": {
			func(m *marked) {
				m.server.Handle(http.MethodGet, "/repos/octo/app", githubtest.Answer(http.StatusNotFound, "{}"))
			},
			"refused", "GitHub cannot find", "womm could not post the result to GitHub", "octo-cat", "null",
		},
		"may not post": {
			func(m *marked) { m.server.Handle(http.MethodPost, m.statusPath(), refused) },
			"refused", "GitHub does not allow this", "womm could not post the result to GitHub", "octo-cat", "octo/app",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := newMarked(t)
			test.prepare(m)

			got := finish(t, m.womm(t))
			got.assertText(t, test.err)

			if got.code != 3 || strings.Contains(got.stdout, "LGTM") || strings.Contains(got.stdout, "\nMarked") || !strings.Contains(got.stdout, "\n2 checks passed in ") || !strings.HasSuffix(got.stdout, "Not marked: "+test.last+"\n"+map[bool]string{true: m.noPull()}[test.repository != "null"]) {
				t.Errorf("exit code %d and %q", got.code, got.stdout)
			}

			object := markOf(t, finish(t, m.womm(t, "--json")))
			object.assert(t, "not_marked", false, test.reason, "null", test.account, test.repository)

			if !strings.Contains(text(object.Error), test.err) {
				t.Errorf("the error of the object is %s", text(object.Error))
			}

			m.breaks(t)
			test.prepare(m)

			got = finish(t, m.womm(t, "--json"))
			object = markOf(t, got)
			object.assert(t, "failed", false, "failed", "null", test.account, test.repository)

			if got.code != 1 || object.Error != nil || !strings.Contains(strings.Join(object.Warnings, "\n"), test.err) {
				t.Errorf("exit code %d and %+v", got.code, object)
			}
		})
	}
}

// Somebody else's tick stands although this run failed and could not say so.
func TestOlderTickStands(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	m.breaks(t, githubtest.Status{State: "success", Context: "womm", Creator: &githubtest.User{Login: "other", ID: 2}})
	m.server.Handle(http.MethodPost, m.statusPath(), githubtest.Answer(http.StatusForbidden, "{}"))

	want := "GitHub STILL SHOWS " + m.commit[:7] + " AS PASSED, posted by other, and this run contradicts that"
	if got := finish(t, m.womm(t)); got.code != 1 || !strings.HasSuffix(got.stdout, "\n"+want+"\n"+m.noPull()) {
		t.Errorf("exit code %d and %q", got.code, got.stdout)
	}

	object := markOf(t, finish(t, m.womm(t, "--json")))
	if last := object.Warnings[len(object.Warnings)-1]; last != want {
		t.Errorf("the last warning is %q", last)
	}
}

// The merge result is not the commit's own, so womm posts no status. That is so even if its
// files are the same.
func TestBehindItsBaseIsNotMarked(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	m.repo.Write("womm.yml", strings.Replace(twoChecks, "base: none\n", "", 1))
	m.repo.Commit("with a base")

	origin := m.repo
	m.repo = origin.Clone()
	m.repo.Checkout("feature")
	m.repo.Write("own", "")
	m.commit = m.repo.Commit("own")[:7]

	origin.Write("behind", "")
	origin.Commit("behind")

	got := finish(t, m.womm(t))
	if want := "for the merge result\nNot marked: " + m.commit + " is behind main, so its own files are not what was tested\nMerge it and run womm on main, or update the branch and run womm again\n" + m.noPull(); got.code != 0 || !strings.HasSuffix(got.stdout, want) {
		t.Errorf("exit code %d and %q, want 0 and %q at the end", got.code, got.stdout, want)
	}

	object := markOf(t, finish(t, m.womm(t, "--json")))
	object.assert(t, "passed", false, "behind_base", "null", "octo-cat", "octo/app")

	m.repo.Write("behind", "")
	m.commit = m.repo.Commit("has what main has")[:7]

	got = finish(t, m.womm(t))
	if strings.Contains(got.stdout, "merge result\n") || !strings.Contains(got.stdout, "Not marked: "+m.commit+" is behind main") || got.code != 0 {
		t.Errorf("the same files: exit code %d and %q", got.code, got.stdout)
	}

	m.repo.Write("broken", "")
	m.commit = m.repo.Commit("breaks unit")[:7]

	if got = finish(t, m.womm(t)); got.code != 1 || !strings.HasSuffix(got.stdout, "Not marked: "+m.commit+" is behind main, so its own files are not what was tested\n"+m.noPull()) {
		t.Errorf("exit code %d and %q", got.code, got.stdout)
	}

	object = markOf(t, finish(t, m.womm(t, "--json")))
	object.assert(t, "failed", false, "behind_base", "null", "octo-cat", "octo/app")

	m.assertPosted(t)
}

// Only a run that is to mark its commit needs a repository on GitHub, and it says so before
// any command runs.
func TestNoRepositoryOnGitHub(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	started := filepath.Join(gittest.TempDir(t), "started")
	m.repo.Write("womm.yml", "version: 1\nbase: none\nenv: {set: {STARTED: '"+started+"'}}\nchecks: [{name: unit, run: touch \"$STARTED\"}]\n")
	m.commit = m.repo.Commit("one check")

	run := func(args ...string) result {
		cmd := m.womm(t, args...)
		cmd.Env = append(cmd.Env, "WOMM_REPO=")

		return finish(t, cmd)
	}

	got := run()
	if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "has no remote called origin") || !strings.HasSuffix(got.stderr, "`womm --no-mark` runs the checks without one.\n") {
		t.Errorf("exit code %d, %q and %q", got.code, got.stdout, got.stderr)
	}

	object := markOf(t, run("--json"))
	object.assert(t, "invalid", false, "no_result", "null", "null", "null")
	assertGone(t, started)

	for flag, reason := range map[string]string{"--no-mark": "no_mark", "--wip": "wip", "--only=unit": "only"} {
		got = run(flag, "--json")
		if object = markOf(t, got); got.code != 0 {
			t.Errorf("%s: exit code %d and %q", flag, got.code, got.stderr)
		}

		object.assert(t, "passed", false, reason, "null", "null", "null")
	}

	if asked := m.server.Requests(); len(asked) != 0 {
		t.Errorf("womm asked GitHub %v", asked)
	}
}

// Nothing is posted for a run that came to no result.
func TestNoResultIsNotPosted(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	m.repo.Write("womm.yml", "version: 1\nbase: none\nversions: ['false']\nchecks: [{name: unit, run: 'true'}]\n")
	m.commit = m.repo.Commit("versions fail")
	m.server.AddCommit(7, m.commit)

	if got := finish(t, m.womm(t)); got.code != 4 || !strings.HasSuffix(got.stdout, "\nNot marked: the run came to no result\n") {
		t.Errorf("exit code %d and %q", got.code, got.stdout)
	}

	// The check stops womm itself.
	m.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'kill -INT $(cat \"$PID\"); exec sleep 20'}]\nenv: {inherit: [PID]}\n")
	m.commit = m.repo.Commit("stops")
	m.server.AddCommit(7, m.commit)

	folder := gittest.TempDir(t)
	cmd := exec.CommandContext(t.Context(), "sh", "-c", `echo $$ > "$PID" && exec "$0"`, program)
	cmd.Dir, cmd.Env = m.repo.Dir(), m.womm(t).Env
	cmd.Env = append(cmd.Env, "PID="+filepath.Join(folder, "pid"))

	if got := finish(t, cmd); got.code != 130 || !strings.HasSuffix(got.stdout, "so no result counts\nNot marked: womm was stopped\n") {
		t.Errorf("exit code %d, %q and %q", got.code, got.stdout, got.stderr)
	}

	if asked := m.server.Requests(); len(asked) != 0 {
		t.Errorf("womm asked GitHub %v", asked)
	}
}

// The login is missing only once it is needed, and the message says what to do.
func TestNoLogin(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	folder := gittest.TempDir(t)
	writeProgram(t, filepath.Join(folder, "gh"), "#!/bin/sh\nexit 1\n")

	cmd := m.womm(t)
	for _, variable := range cmd.Env {
		if path, ok := strings.CutPrefix(variable, "PATH="); ok {
			cmd.Env = append(cmd.Env, "PATH="+folder+":"+path)
		}
	}

	cmd.Env = append(cmd.Env, "WOMM_GITHUB_TOKEN=")

	got := finish(t, cmd)
	got.assertText(t, `gh auth login`)

	if got.code != 3 || !strings.Contains(got.stdout, "\n2 checks passed in ") || strings.Contains(got.stdout, "Posting to") {
		t.Errorf("exit code %d, %q and %q", got.code, got.stdout, got.stderr)
	}

	assertPasses(t, m.repo, "lint unit")
}

func TestAddressThatIsNoStandIn(t *testing.T) {
	t.Parallel()

	m := newMarked(t)
	cmd := m.womm(t)
	cmd.Env = append(cmd.Env, "WOMM_TEST_API_URL=https://example.com")

	if got := finish(t, cmd); got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "WOMM_TEST_API_URL is not the address of a stand-in") {
		t.Errorf("exit code %d, %q and %q", got.code, got.stdout, got.stderr)
	}
}

// heldPost is a run whose status is on its way until the test lets GitHub answer.
type heldPost struct {
	*marked
	cmd    *exec.Cmd
	stdout bytes.Buffer
	// lines has those of standard error, and is closed when womm has ended.
	lines chan string
	// read is what the test has read of standard error so far.
	read   strings.Builder
	answer chan struct{}
}

func holdPost(t *testing.T, args ...string) *heldPost {
	t.Helper()

	m := newMarked(t)

	return holdRequest(t, m, http.MethodPost, m.statusPath(), args...)
}

// holdRequest starts womm and returns once the first such request waits for its answer.
func holdRequest(t *testing.T, m *marked, method, path string, args ...string) *heldPost {
	t.Helper()

	h := &heldPost{marked: m, answer: make(chan struct{}), lines: make(chan string, 100)}
	arrived := make(chan struct{})

	h.server.Handle(method, path, func(writer http.ResponseWriter, request *http.Request) {
		close(arrived)

		select {
		case <-h.answer:
			h.server.Known(writer, request)
		case <-request.Context().Done():
		}
	}, h.server.Known)

	h.cmd = h.womm(t, args...)
	h.cmd.Stdout = &h.stdout

	stderr, err := h.cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}

	go func() {
		defer close(h.lines)

		reader := bufio.NewReader(stderr)

		for {
			line, err := reader.ReadString('\n')
			h.lines <- line

			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-arrived:
			return h
		case line, ok := <-h.lines:
			h.read.WriteString(line)

			if !ok {
				t.Fatalf("womm posted nothing and ended with %v: %s", h.cmd.Wait(), h.read.String())
			}
		}
	}
}

func (h *heldPost) signal(t *testing.T, sent syscall.Signal) {
	t.Helper()

	if err := h.cmd.Process.Signal(sent); err != nil {
		t.Error(err)
	}
}

func (h *heldPost) finish(t *testing.T) result {
	t.Helper()

	for line := range h.lines {
		h.read.WriteString(line)
	}

	return result{exitCode(t, h.cmd.Wait()), h.stdout.String(), h.read.String()}
}

// awaitStopping reads lines of standard error until womm says that it heard a signal.
func (h *heldPost) awaitStopping(t *testing.T) {
	t.Helper()

	const want = "stopping: waiting"

	for line := range h.lines {
		h.read.WriteString(line)

		if strings.Contains(line, want) {
			return
		}
	}

	t.Fatalf("womm ended before %q in %q", want, h.read.String())
}

// The request that posts is finished after the first signal, and womm says both.
func TestStoppedWhilePosting(t *testing.T) {
	t.Parallel()

	const stopped = "womm: stopped (interrupt signal) when the checks were over and the result was on its way to GitHub. The summary says what became of it.\n"

	h := holdPost(t)
	h.signal(t, syscall.SIGINT)
	h.awaitStopping(t)
	close(h.answer)

	got := h.finish(t)
	if want := "\nStopped after the checks, which took 0s\nMarked " + h.commit[:7] + " on octo/app as octo-cat\n"; got.code != 130 || !strings.HasSuffix(durations.ReplaceAllString(got.stdout, "0s"), want) || !strings.HasSuffix(got.stderr, stopped) {
		t.Errorf("exit code %d, %q and %q", got.code, got.stdout, got.stderr)
	}

	h.assertPosted(t, "success: 2 checks passed")
	finish(t, womm(t, h.repo, "logs")).assertText(t, "ended with exit code 130")

	t.Log("a second signal")

	h = holdPost(t, "--json")
	h.signal(t, syscall.SIGINT)
	h.awaitStopping(t)
	h.signal(t, syscall.SIGINT)

	got = h.finish(t)
	if want := "Only GitHub knows whether it has the result for " + h.commit[:7] + ". Look at the commit on octo/app\n"; got.code != 130 || !strings.Contains(got.stderr, want) || !strings.Contains(got.stderr, stopped) {
		t.Errorf("exit code %d and %q, want 130 and %q", got.code, got.stderr, want)
	}

	object := markOf(t, got)
	object.assert(t, "interrupted", false, "unknown", "null", "octo-cat", "octo/app")
}

// Nothing was posted yet, so nobody has to wait for an answer.
func TestStoppedBeforePosting(t *testing.T) {
	t.Parallel()

	h := holdRequest(t, newMarked(t), http.MethodGet, "/user")
	h.signal(t, syscall.SIGINT)

	if got := h.finish(t); got.code != 130 || !strings.HasSuffix(got.stdout, "\nNot marked: womm was stopped before it posted anything\n") {
		t.Errorf("exit code %d, %q and %q", got.code, got.stdout, got.stderr)
	}

	h.assertPosted(t)
}

// A run that is killed while it posts never looks like one that ended, and the next marks.
func TestKilledWhilePosting(t *testing.T) {
	t.Parallel()

	h := holdPost(t)
	h.signal(t, syscall.SIGKILL)

	if got := h.finish(t); got.code != -1 {
		t.Errorf("womm was not killed: %+v", got)
	}

	finish(t, womm(t, h.repo, "logs")).assertText(t, "It is still going or was killed")
	assertPasses(t, h.repo, "lint unit")

	if got := finish(t, h.womm(t)); got.code != 0 || !strings.Contains(got.stdout, "\nMarked "+h.commit[:7]+" on ") {
		t.Errorf("the next run: exit code %d, %q and %q", got.code, got.stdout, got.stderr)
	}
}
