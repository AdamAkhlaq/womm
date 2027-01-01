package cli

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/githubtest"
	"github.com/AdamAkhlaq/womm/internal/marking"
	content "github.com/AdamAkhlaq/womm/internal/report"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

func TestCommentInWords(t *testing.T) {
	t.Parallel()

	const earlier = "\nAn earlier comment of womm on a pull request may still show another result."

	pull := func(number int64, state marking.CommentState, err error) marking.PullRequest {
		return marking.PullRequest{Number: number, State: state, Err: err}
	}
	failure := errors.New("test failure")

	for name, test := range map[string]struct {
		comments *marking.Comments
		// The line of the summary, the warnings and the numbers for a script.
		want, warnings, numbers string
		reached                 bool
	}{
		"none wanted": {numbers: "[] true"},
		"no pull request": {
			comments: &marking.Comments{PullRequests: []marking.PullRequest{}}, numbers: "[] false",
			want: "No open pull request has 3f9c2ab as its last commit, so there is no comment\n",
		},
		"more than womm looks through": {
			comments: &marking.Comments{PullRequests: []marking.PullRequest{}, Incomplete: true}, numbers: "[] true",
			warnings: "The repository has more open pull requests than womm looks through, so there can be one with this commit and without a comment about this run." + earlier,
		},
		"one of more than womm looks through": {
			comments: &marking.Comments{PullRequests: []marking.PullRequest{pull(42, marking.Commented, nil)}, Incomplete: true}, numbers: "[42] false",
			reached: true, want: "Updated the comment on pull request 42\n",
			warnings: "The repository has more open pull requests than womm looks through, so there can be one with this commit and without a comment about this run." + earlier,
		},
		"three": {
			comments: &marking.Comments{PullRequests: []marking.PullRequest{pull(60, marking.Commented, nil), pull(57, marking.Commented, nil), pull(42, marking.Commented, nil)}},
			numbers:  "[42 57 60] false", reached: true, want: "Updated the comment on pull requests 42, 57 and 60\n",
		},
		"each goes wrong": {
			comments: &marking.Comments{PullRequests: []marking.PullRequest{pull(60, marking.CommentUnknown, failure), pull(57, marking.CommentFailed, failure), pull(42, marking.NotTried, nil)}, Err: failure},
			numbers:  "[] false", reached: true,
			warnings: "GitHub may have the comment on pull request 60: test failure.\nThere is no comment about this run on pull request 57: test failure.\nwomm did not comment on pull request 42: test failure." + earlier,
		},
		"the last one tried says why": {
			comments: &marking.Comments{PullRequests: []marking.PullRequest{pull(57, marking.CommentFailed, failure), pull(42, marking.NotTried, nil)}},
			numbers:  "[] false", warnings: "There is no comment about this run on pull request 57: test failure.\nFor the same reason womm did not comment on pull request 42." + earlier,
		},
		"no account": {
			comments: &marking.Comments{Err: failure}, numbers: "[] true", warnings: "There is no comment about this run on a pull request: test failure." + earlier,
		},
		"no text": {
			comments: &marking.Comments{PullRequests: []marking.PullRequest{pull(42, marking.Commented, nil)}, TextErr: failure},
			numbers:  "[42] false", reached: true, want: "Updated the comment on pull request 42\n", warnings: "womm could not write the text for its comment, so any comment of this run says only that the result is missing: test failure.",
		},
		"stopped early": {
			comments: &marking.Comments{Stopped: failure}, numbers: "[] true",
			warnings: "womm was stopped before it looked for pull requests to comment on." + earlier,
		},
		"stopped after all": {
			comments: &marking.Comments{PullRequests: []marking.PullRequest{pull(42, marking.Commented, nil)}, Stopped: failure},
			numbers:  "[42] false", reached: true, want: "Updated the comment on pull request 42\n",
		},
	} {
		subject := &run.Subject{Decision: &base.Decision{Head: git.Head{Commit: headHash}, Base: "main"}}
		m := &marker{result: &marking.Result{Mark: marking.Behind}, comments: test.comments}

		var warnings []string

		for _, each := range m.notices(subject, run.ExitPassed) {
			if each.kind != warning {
				t.Errorf("%s: %q is no warning", name, each.text)
			}

			warnings = append(warnings, each.text)
		}

		numbers := m.confirmed()
		if got := m.commented(subject); got != test.want || strings.Join(warnings, "\n") != test.warnings || fmt.Sprint(numbers, numbers == nil) != test.numbers || m.reached() != test.reached {
			t.Errorf("%s: %q with %q, %v (nil: %t), and GitHub has something: %t", name, got, warnings, numbers, numbers == nil, m.reached())
		}

		// What GitHub shows is not called a run without a result.
		if got := m.fate(subject, exitInterrupted); strings.Contains(got, "is behind main") != test.reached {
			t.Errorf("%s: after a stop %q", name, got)
		}
	}
}

// hubOf returns a marker for a stand-in that has the commit, and a pull request that ends in it.
func hubOf(t *testing.T) (*marker, *githubtest.Server) {
	t.Helper()

	server := githubtest.New(t)
	server.SetAccount(githubtest.User{Login: "octo-cat", ID: 1})
	server.AddRepository(7, "octo/app")
	server.AddCommit(7, headHash)
	server.AddPullRequests(7, githubtest.PullRequest{Number: 42, Commit: headHash, Fork: 7})

	m, err := newMarker(&runFlags{}, []string{"WOMM_GITHUB_TOKEN=made-up-token", "WOMM_TEST_API_URL=" + server.Address})
	if err != nil {
		t.Fatal(err)
	}

	return m, server
}

// Nobody reads who posts where until all is posted. A run without secrets has no text.
func TestPostWaitsForNoReader(t *testing.T) {
	t.Parallel()

	for kind, mark := range map[snapshot.Kind]marking.Mark{snapshot.Exact: marking.MarkedFailed, snapshot.Merged: marking.Behind} {
		m, server := hubOf(t)
		subject := &run.Subject{
			Decision: &base.Decision{Head: git.Head{Commit: headHash}, Base: "main"}, Snapshot: snapshot.Snapshot{Kind: kind},
			Repository: github.Repository{Owner: "octo", Name: "app", Source: github.FromOrigin}, Config: &config.Config{Comment: config.Comment{Enabled: true}},
		}
		outcome := &run.Outcome{Record: &engine.Record{Checks: []engine.Result{ended(runlog.Check("unit"), engine.Failed)}}}
		lines := make(chan string, 1)

		m.post(t.Context(), nil, subject, outcome, lines)

		if line := <-lines; !strings.HasPrefix(line, "Posting to octo/app as octo-cat") || !m.is(mark) || fmt.Sprint(m.numbers(marking.Commented)) != "[42]" || m.code(t.Context(), outcome) != run.ExitFailed {
			t.Errorf("%s: %q, %s and %+v", kind, line, m.result.Mark, m.comments)
		}

		if got := server.Comments(7, 42); m.comments.TextErr == nil || len(got) != 1 || !strings.Contains(got[0].Body, "the result could not be written here") {
			t.Errorf("%s: %v and %+v", kind, m.comments.TextErr, got)
		}
	}
}

// What is printed is read only after the run has given up its lock, so by then all is posted.
func TestNobodyReadsWhileWommPosts(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n")
	commit := p.repo.Commit("checks")
	_, server := hubOf(t)
	server.AddCommit(7, commit)
	server.AddPullRequests(7, githubtest.PullRequest{Number: 57, Commit: commit, Fork: 7})

	stdout := &waitingWriter{open: make(chan struct{})}
	process := p.process(p.repo.Dir())
	process.Stdout = stdout
	process.Environ = append(process.Environ, "WOMM_REPO=octo/app", "WOMM_GITHUB_TOKEN=made-up-token", "WOMM_TEST_API_URL="+server.Address)
	process.Stops = func(ctx context.Context) (context.Context, <-chan struct{}, func()) {
		return ctx, nil, func() {
			if len(server.Comments(7, 57)) != 1 {
				t.Error("womm gave up its lock without a comment")
			}

			close(stdout.open)
		}
	}

	execute(t, process).assertCode(t, exitOK)

	if got := stdout.String(); !strings.Contains(got, "\nPosting to octo/app as octo-cat") || !strings.HasSuffix(got, "\nUpdated the comment on pull request 57\n") {
		t.Errorf("%q", got)
	}
}

// After a second signal the run ends while the text is still being written. The race detector
// notices it if the one touches what the other uses.
func TestReleaseWhileTheCommentIsWritten(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'echo made-up-token; exit 3'}]\n")
	p.repo.Commit("checks")

	subject, err := run.Choose(t.Context(), &run.Options{Dir: p.repo.Dir(), CacheDir: p.cache, Environ: p.repo.Environ(), Version: currentVersion()})
	if err != nil {
		t.Fatal(err)
	}

	m, _ := hubOf(t)
	m.result = &marking.Result{Mark: marking.MarkedFailed}

	var written, again string

	started, ended := make(chan struct{}), make(chan struct{})

	outcome := test(t.Context(), subject, &run.TestOptions{}, func(outcome *run.Outcome) {
		warnings := make(chan []error, 2)

		write, err := m.prepare(t.Context(), subject, outcome, "octo-cat", warnings)
		if err != nil {
			t.Error(err)
			close(ended)

			return
		}

		go func() {
			defer close(ended)
			close(started)

			var writeErr error
			if written, writeErr = write(); writeErr != nil {
				t.Error(writeErr)
			}
		}()

		<-started

		outcome.Warnings = append(outcome.Warnings, errors.New("added at the end"))

		t.Cleanup(func() {
			if again, err = write(); err != nil || again != written {
				t.Errorf("after the release the text is %q, and was %q (%v)", again, written, err)
			}
		})
	})

	<-ended

	if outcome.ExitCode() != run.ExitFailed || !strings.Contains(written, ", with womm `"+currentVersion()+"`, by `octo-cat`") || !strings.Contains(written, "[") || strings.Contains(written, "made-up-token") {
		t.Errorf("exit code %d and %q", outcome.ExitCode(), written)
	}
}

// The comment lacks the output then and nothing else, and the user hears why.
func TestCommentWithoutLogs(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'echo its output; exit 3'}]\n")
	p.repo.Commit("checks")

	subject, err := run.Choose(t.Context(), &run.Options{Dir: p.repo.Dir(), CacheDir: p.cache, Environ: p.repo.Environ(), Version: currentVersion()})
	if err != nil {
		t.Fatal(err)
	}

	m, server := hubOf(t)
	m.result = &marking.Result{Mark: marking.MarkedFailed, Account: "octo-cat", Repository: github.KnownRepository{Repository: github.Repository{Owner: "octo", Name: "app"}, ID: 7}}

	folder, err := subject.Storage.LogsDir()
	if err != nil {
		t.Fatal(err)
	}

	outcome := test(t.Context(), subject, &run.TestOptions{}, func(outcome *run.Outcome) {
		// Not even root can look into a file as if it were a folder.
		if err = errors.Join(os.RemoveAll(folder), os.WriteFile(folder, nil, 0o600)); err != nil {
			t.Error(err)
		}

		job := &marking.Job{Repository: github.Repository{Owner: "octo", Name: "app"}, Commit: headHash}
		m.comment(t.Context(), nil, subject, outcome, job, nil)
	})

	if got := server.Comments(7, 42); len(got) != 1 || !strings.Contains(got[0].Body, "1 of 1 check failed") || strings.Contains(got[0].Body, "its output") || m.comments.TextErr != nil {
		t.Errorf("%+v, and the comments are %+v", m.comments, got)
	}

	if got := errors.Join(outcome.Warnings...); got == nil || !strings.Contains(got.Error(), "the output of unit is missing in the comment: ") || !strings.Contains(got.Error(), folder) {
		t.Errorf("the warnings are %v", got)
	}
}

func TestLogsOf(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	writeLog(t, p.startRun(t, p.repo.Dir(), firstID), runlog.Check("unit"), "first\n")
	writeLog(t, p.startRun(t, p.repo.Dir(), secondID), runlog.Check("unit"), "second\n")

	repository := &git.Repository{Root: p.repo.Dir(), CommonDir: filepath.Join(p.repo.Dir(), ".git")}

	store, err := storage.Open(p.cache, repository)
	if err != nil {
		t.Fatal(err)
	}

	empty, err := storage.Open(t.TempDir(), repository)
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = logsOf(empty, firstID).RawEnd(runlog.Check("unit"))
	if _, none := errors.AsType[*runlog.NoRunError](err); !none {
		t.Errorf("no run has kept any logs, and the error is %v", err)
	}

	for id, want := range map[string]string{firstID: "first\n", secondID: "second\n", "": ""} {
		output, _, err := logsOf(store, id).RawEnd(runlog.Check("unit"))
		if _, removed := errors.AsType[*runlog.RemovedError](err); string(output) != want || removed != (want == "") {
			t.Errorf("the run %q has %q and %v, want %q", id, output, err, want)
		}
	}
}

// noOutput has no log of any command.
type noOutput struct{}

func (noOutput) RawEnd(command runlog.Command) (output []byte, earlier bool, err error) {
	return nil, false, &runlog.NoLogError{Command: command}
}

// randomRecord is what a run can come to, and some of it is no result.
func randomRecord(random *rand.Rand) *engine.Record {
	record := &engine.Record{Started: time.Unix(1, 0), Duration: time.Second}

	first := func(command runlog.Command, states ...engine.State) engine.Result {
		result := ended(command, states[random.IntN(len(states))])
		result.Started, result.Duration = time.Unix(1, 0), time.Second

		return result
	}

	if random.IntN(2) == 0 {
		record.Setup = []engine.Result{first(runlog.Setup(), engine.Passed, engine.SetupRestored, engine.Failed, engine.TimedOut, engine.Unverified)}
	}

	if countResults(record).stopper == nil && random.IntN(3) == 0 {
		record.Before = []engine.Result{first(runlog.Before(1), engine.Passed, engine.Failed, engine.TimedOut, engine.Unverified)}
	}

	begun := countResults(record).stopper == nil

	for i := range 1 + random.IntN(3) {
		command := runlog.Check(fmt.Sprintf("check-%d", i))
		result := ended(command, engine.NotStarted)

		if begun {
			result = first(command, engine.Passed, engine.Passed, engine.Failed, engine.TimedOut, engine.Blocked, engine.NotStarted, engine.Unverified, engine.Reused)
		}

		switch result.State {
		case engine.Reused:
			result = reusedCheck(fmt.Sprintf("check-%d", i), time.Unix(1, 0))
		case engine.Failed:
			// Its dir can be missing, and then it never began.
			if random.IntN(3) == 0 {
				result.Started, result.Duration = time.Time{}, 0
			}
		case engine.Blocked, engine.NotStarted:
			result.Started, result.Duration = time.Time{}, 0
		default:
		}

		result.Advisory = i > 0 && random.IntN(4) == 0
		record.Checks = append(record.Checks, result)
	}

	if random.IntN(2) == 0 {
		record.Changed = []cleancopy.Change{{}}
	}

	return record
}

// The status and the first line of the comment stand beside each other on GitHub.
func TestStatusAndCommentAgree(t *testing.T) {
	t.Parallel()

	const rounds = 20_000

	seed := uint64(time.Now().UnixNano())
	random := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // It is for a test.
	seen := map[string]int{}

	for range rounds {
		record := randomRecord(random)

		verdict := record.Verdict()
		if verdict != engine.RunPassed && verdict != engine.RunFailed {
			continue
		}

		mark := marking.MarkedFailed
		if verdict == engine.RunPassed {
			mark = marking.Marked
		}

		text, _, err := content.Text(&content.Run{
			Subject: &run.Subject{
				Decision: &base.Decision{Head: git.Head{Commit: headHash}}, Snapshot: snapshot.Snapshot{Kind: snapshot.Exact},
				Config: &config.Config{Comment: config.Comment{Excerpts: config.ExcerptsNever}},
			},
			Outcome: &run.Outcome{Record: record}, Mark: &marking.Result{Mark: mark}, Account: "octo-cat", Version: "v0.1.0",
		}, noOutput{}, nil, nil)
		if err != nil {
			t.Fatalf("seed %d: %v for %+v", seed, err, record)
		}

		line, _, _ := strings.Cut(strings.TrimPrefix(text, "**womm: "), "**")
		status := describeRun(record, verdict == engine.RunPassed)

		kind := agree(status, line)
		if kind == "" {
			t.Fatalf("seed %d: the status says %q and the comment %q: %+v", seed, status, line, record)
		}

		seen[kind]++
	}

	if len(seen) != 5 {
		t.Errorf("seed %d: not every kind was seen: %v", seed, seen)
	}
}

// agree returns what the two say together, or nothing if they contradict each other.
func agree(status, line string) string {
	passed, reused, _ := strings.Cut(status, ", ")

	switch {
	case reused != "" && strings.HasPrefix(line, passed+" ("+reused+") in "):
		return "reused"
	case reused == "" && strings.HasSuffix(status, " passed") && strings.HasPrefix(line, status+" in "):
		return "passed"
	case strings.Contains(status, " of ") && strings.HasPrefix(line, status+" in "):
		return "checks"
	case status == "files changed in the clean copy" && strings.HasPrefix(line, "failed, because files changed in the clean copy, after "):
		return "files"
	case status == "setup failed" || status == "before command 1 failed":
		// No check began.
		var waiting, all int
		if _, err := fmt.Sscanf(line, "failed, %d of %d check", &waiting, &all); err == nil && waiting == all {
			return "setup"
		}
	}

	return ""
}
