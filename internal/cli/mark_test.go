package cli

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/marking"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

// posts is a GitHub and a run for marking.Post that only give the answers of a test.
type posts struct {
	repository string
	err, no    error
	older      *github.Status
	olderErr   error
	asked      int
	// stop is called while the result is on its way.
	stop func()
}

func (p *posts) Account(context.Context) (string, error) { return "octo\ncat\x1b", nil }

func (p *posts) Repository(context.Context, github.Repository) (github.KnownRepository, error) {
	owner, name, _ := strings.Cut(p.repository, "/")

	return github.KnownRepository{Owner: owner, Name: name, ID: 7}, nil
}

func (p *posts) Status(context.Context, github.KnownRepository, string) (*github.Status, error) {
	return p.older, p.olderErr
}

func (p *posts) Fail(context.Context, github.KnownRepository, string, string) error {
	if p.stop != nil {
		p.stop()
	}

	return p.err
}

// ConfirmPass says yes, and no only when it is asked again.
func (p *posts) ConfirmPass(context.Context, string) error {
	p.asked++
	if p.asked == 1 {
		return nil
	}

	return p.no
}

// Pass asks twice, as the real one does after an answer that was lost.
func (p *posts) Pass(ctx context.Context, _ github.KnownRepository, _, _ string, confirm func(context.Context) error) error {
	if err := confirm(ctx); err != nil || p.no == nil {
		return errors.Join(err, p.err)
	}

	return errors.Join(confirm(ctx), p.err)
}

func TestMarkInWords(t *testing.T) {
	t.Parallel()

	lost := errors.Join(errors.New("answer lost"), github.ErrMaybeDone)
	older := &github.Status{State: github.StateSuccess, Creator: "other\tone"}

	for name, test := range map[string]struct {
		posts posts
		// These are as in marking.Job.
		exact, passed bool
		stop          bool
		code          int
		// The lines of the summary, and the messages and the word for a script.
		want, notices, reason string
	}{
		"failed": {
			posts: posts{repository: "octo/app"}, exact: true, code: 1, reason: "failed",
			want: "Not marked: 3f9c2ab now shows as failed on octo/app, posted as octo cat\x1b",
		},
		"failed and stopped": {
			posts: posts{repository: "octo/app"}, exact: true, stop: true, code: 130, reason: "failed",
			want: "Not marked: 3f9c2ab now shows as failed on octo/app, posted as octo cat\x1b",
		},
		"marked": {posts: posts{repository: "octo/app"}, exact: true, passed: true, want: "Marked 3f9c2ab on octo/app as octo cat\x1b"},
		"behind, and passed": {
			posts: posts{repository: "octo/app"}, passed: true, reason: "behind_base",
			want: "Not marked: 3f9c2ab is behind main, so its own files are not what was tested\nMerge it and run womm on main, or update the branch and run womm again",
		},
		"pass gone after a try": {
			posts: posts{repository: "octo/app", err: lost, no: run.ErrPassGone}, exact: true, passed: true, code: 3, reason: "pass_gone",
			want:    "Not marked: a pass that the commit needs does not count any more\nGitHub may have marked 3f9c2ab all the same, after an earlier try. Look at the commit on octo/app",
			notices: sentence(run.ErrPassGone),
		},
		"unreachable": {
			posts: posts{repository: "octo/app", err: &github.APIError{Reason: github.Unreachable}}, exact: true, passed: true, code: 3, reason: "unreachable",
			want:    "Not marked: womm could not post the result to GitHub",
			notices: "GitHub could not be reached. Try again later, and see https://www.githubstatus.com.",
		},
		"renamed": {
			posts: posts{repository: "octo/new"}, exact: true, code: 1, reason: "failed",
			want:    "Not marked: 3f9c2ab now shows as failed on octo/new, posted as octo cat\x1b",
			notices: "GitHub calls this repository octo/new, and origin says octo/app. Correct it there.",
		},
		"behind": {
			posts: posts{repository: "octo/app"}, code: 1, reason: "behind_base",
			want: "Not marked: 3f9c2ab is behind main, so its own files are not what was tested",
		},
		"refused, and an older tick": {
			posts: posts{repository: "octo/app", err: errors.New("test failure"), older: older}, exact: true, code: 1, reason: "failed",
			want: "Not marked: womm could not post the result to GitHub" +
				"\nGitHub STILL SHOWS 3f9c2ab AS PASSED, posted by other one, and this run contradicts that",
			notices: "test failure.",
		},
		"refused, and nobody knows": {
			posts: posts{repository: "octo/app", err: errors.New("test failure"), olderErr: errors.New("x")}, exact: true, code: 1, reason: "failed",
			want: "Not marked: womm could not post the result to GitHub" +
				"\nGitHub may still show an earlier result for 3f9c2ab",
			notices: "test failure.",
		},
		"lost": {
			posts: posts{repository: "octo/app", err: lost}, exact: true, code: 1, reason: "failed",
			want:    "Only GitHub knows whether it has the result for 3f9c2ab. Look at the commit on octo/app",
			notices: sentence(lost),
		},
		"refused and stopped": {
			posts: posts{repository: "octo/app", err: errors.New("test failure"), older: older}, exact: true, stop: true, code: 130, reason: "stopped",
			want: "Not marked: womm was stopped before it posted anything",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if test.stop {
				test.posts.stop = cancel
			}

			subject := &run.Subject{Decision: &base.Decision{Head: git.Head{Commit: headHash}, Base: "main"}, Repository: github.Repository{Owner: "octo", Name: "app", Source: github.FromOrigin}}
			outcome := &run.Outcome{Record: &engine.Record{Checks: []engine.Result{ended(runlog.Check("unit"), map[bool]engine.State{true: engine.Passed, false: engine.Failed}[test.passed])}}}
			m := &marker{result: marking.Post(ctx, nil, &test.posts, &test.posts, &marking.Job{
				Repository: subject.Repository, Commit: headHash, Exact: test.exact, Passed: test.passed, Description: "x",
			}, func(string, github.KnownRepository) {})}

			code := m.code(ctx, outcome)
			lines := append([]string{m.fate(subject, code)}, m.doubts(subject)...)

			var messages []string
			for _, each := range m.notices(subject, code) {
				messages = append(messages, each.text)

				if why := m.result.Err; (each.kind == problem) != (code == exitNotMarked && why != nil && each.text == sentence(why)) {
					t.Errorf("exit code %d with %q as %v", code, each.text, each.kind)
				}
			}

			if got := strings.Join(lines, "\n"); code != test.code || got != test.want || strings.Join(messages, "\n") != test.notices || m.reason(code) != test.reason {
				t.Errorf("exit code %d, %q with %q, and %q for a script", code, got, messages, m.reason(code))
			}
		})
	}
}

// The second signal is the only one here, so nothing else can be why womm does not wait.
func TestPostEndsAtOnce(t *testing.T) {
	t.Parallel()

	for path, want := range map[string]struct {
		mark     marking.Mark
		comments []marking.PullRequest
	}{
		"/repos/octo/app/statuses/" + headHash: {marking.Unknown, nil},
		"/repos/octo/app/issues/42/comments":   {marking.MarkedFailed, []marking.PullRequest{{Number: 42, State: marking.CommentUnknown}}},
	} {
		m, server := hubOf(t)
		stopNow, over := make(chan struct{}), make(chan struct{})

		// womm leaves the request behind, and the stand-in waits for its handler before it closes.
		t.Cleanup(func() { close(over) })
		server.Handle(http.MethodPost, path, func(http.ResponseWriter, *http.Request) {
			close(stopNow)
			<-over
		}, server.Known)

		subject := &run.Subject{
			Decision: &base.Decision{Head: git.Head{Commit: headHash}}, Snapshot: snapshot.Snapshot{Kind: snapshot.Exact},
			Repository: github.Repository{Owner: "octo", Name: "app", Source: github.FromOrigin}, Config: &config.Config{Comment: config.Comment{Enabled: true}},
		}
		outcome := &run.Outcome{Record: &engine.Record{Checks: []engine.Result{ended(runlog.Check("unit"), engine.Failed)}}}

		m.post(t.Context(), stopNow, subject, outcome, make(chan string, 1))

		if code := m.code(t.Context(), outcome); code != exitInterrupted || !m.is(want.mark) || !slices.Equal(m.comments.PullRequests, want.comments) {
			t.Errorf("%s: exit code %d, the mark is %s and the comments are %+v", path, code, m.result.Mark, m.comments)
		}
	}
}

func TestMarkWithoutAResult(t *testing.T) {
	t.Parallel()

	m, subject := &marker{}, &run.Subject{Decision: &base.Decision{Head: git.Head{Commit: headHash}}}

	for code, want := range map[int][2]string{
		4:   {"Not marked: the run came to no result", "no_result"},
		130: {"Not marked: womm was stopped", "stopped"},
	} {
		if got := [2]string{m.fate(subject, code), m.reason(code)}; got != want || m.reached() || m.doubts(subject) != nil || m.notices(subject, code) != nil {
			t.Errorf("exit code %d gives %q, want %q", code, got, want)
		}
	}
}

// Anybody may read it on GitHub, so it has no name from the project.
func TestDescribeRun(t *testing.T) {
	t.Parallel()

	check := func(name string, state engine.State) engine.Result { return ended(runlog.Check(name), state) }
	setup := func(state engine.State) []engine.Result { return []engine.Result{ended(runlog.Setup(), state)} }
	lint, unit, notRun := check("lint", engine.Passed), check("unit", engine.Failed), check("unit", engine.NotStarted)
	unsure := check("unit", engine.Unverified)
	changed := []cleancopy.Change{{}}

	advisory := check("review", engine.Failed)
	advisory.Advisory = true

	for name, test := range map[string]struct {
		want    string
		verdict engine.Verdict
		record  engine.Record
	}{
		"passed":                 {"1 check passed", engine.RunPassed, engine.Record{Checks: []engine.Result{lint, advisory}}},
		"reused":                 {"2 checks passed, 1 reused", engine.RunPassed, engine.Record{Checks: []engine.Result{lint, reusedCheck("build", time.Unix(1, 0))}}},
		"a check":                {"1 of 2 checks failed", engine.RunFailed, engine.Record{Checks: []engine.Result{lint, unit, advisory}}},
		"a check and who waits":  {"1 of 3 checks failed", engine.RunFailed, engine.Record{Checks: []engine.Result{check("lint", engine.Failed), check("unit", engine.Blocked), notRun}}},
		"a check out of time":    {"1 of 2 checks failed", engine.RunFailed, engine.Record{Checks: []engine.Result{lint, check("unit", engine.TimedOut)}}},
		"setup":                  {"setup failed", engine.RunFailed, engine.Record{Setup: setup(engine.Failed), Checks: []engine.Result{notRun}}},
		"before":                 {"before command 2 failed", engine.RunFailed, engine.Record{Before: []engine.Result{ended(runlog.Before(1), engine.Passed), ended(runlog.Before(2), engine.TimedOut)}, Checks: []engine.Result{notRun}}},
		"files":                  {"files changed in the clean copy", engine.RunFailed, engine.Record{Checks: []engine.Result{unsure, unsure}, Changed: changed}},
		"files and a check":      {"1 of 2 checks failed", engine.RunFailed, engine.Record{Checks: []engine.Result{unsure, unit}, Changed: changed}},
		"files in setup":         {"files changed in the clean copy", engine.RunFailed, engine.Record{Setup: setup(engine.Unverified), Checks: []engine.Result{notRun}, Changed: changed, ChangedBefore: true}},
		"files not compared":     {"1 of 2 checks failed", engine.RunFailed, engine.Record{Checks: []engine.Result{lint, unit}, Err: errors.New("disk full")}},
		"selected and no count":  {"files changed in the clean copy", engine.RunFailed, engine.Record{Only: []string{"review"}, Checks: []engine.Result{advisory}, Changed: changed}},
		"versions, not posted":   {"versions command 1 failed", engine.CouldNotRun, engine.Record{Versions: []engine.Result{ended(runlog.Versions(1), engine.Failed)}, Checks: []engine.Result{notRun}}},
		"an error, not posted":   {"the run failed", engine.CouldNotRun, engine.Record{Checks: []engine.Result{lint}, Err: errors.New("disk full")}},
		"no sense, for the rest": {"the run failed", engine.CouldNotRun, engine.Record{}},
	} {
		if got, verdict := describeRun(&test.record, test.verdict == engine.RunPassed), test.record.Verdict(); got != test.want || verdict != test.verdict {
			t.Errorf("%s: %q after a run that %s, want %q and %s", name, got, verdict, test.want, test.verdict)
		}
	}
}

// Whatever a run was made of, a failure is never described as a pass.
func TestDescriptionFitsTheVerdict(t *testing.T) {
	t.Parallel()

	states := []engine.State{
		engine.NotStarted, engine.Passed, engine.Failed, engine.TimedOut, engine.Blocked, engine.Interrupted, engine.Unverified, engine.SetupRestored, engine.NotSelected, engine.Reused,
	}
	seen := map[engine.Verdict]int{}

	for i := range len(states) * len(states) * len(states) * 16 {
		first, second, third, flags := states[i%10], states[i/10%10], states[i/100%10], i/1000
		record := &engine.Record{
			Setup:  []engine.Result{ended(runlog.Setup(), first)},
			Before: []engine.Result{ended(runlog.Before(1), second)},
			Checks: []engine.Result{ended(runlog.Check("unit"), third), ended(runlog.Check("lint"), second)},
		}
		record.Checks[1].Advisory = flags&1 != 0

		if flags&2 != 0 {
			record.Changed = []cleancopy.Change{{}}
		}

		if flags&4 != 0 {
			record.Err = errors.New("disk full")
		}

		if flags&8 != 0 {
			record.Only = []string{"unit"}
		}

		verdict := record.Verdict()
		seen[verdict]++

		if got := describeRun(record, verdict == engine.RunPassed); strings.Contains(got, "passed") != (verdict == engine.RunPassed) {
			t.Fatalf("a run that %s is described as %q: %+v", verdict, got, record)
		}
	}

	if seen[engine.RunPassed] == 0 || seen[engine.RunFailed] == 0 {
		t.Errorf("not every verdict was seen: %v", seen)
	}
}

func TestBrief(t *testing.T) {
	t.Parallel()

	if got, want := brief("a\n b\t"+strings.Repeat("é", 200)), "a b "+strings.Repeat("é", 96)+"..."; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
