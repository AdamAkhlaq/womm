package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/marking"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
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
			for _, each := range m.notices(subject) {
				messages = append(messages, each.text)
			}

			if got := strings.Join(lines, "\n"); code != test.code || got != test.want || strings.Join(messages, "\n") != test.notices || m.reason(code) != test.reason {
				t.Errorf("exit code %d, %q with %q, and %q for a script", code, got, messages, m.reason(code))
			}
		})
	}
}

func TestMarkWithoutAResult(t *testing.T) {
	t.Parallel()

	m, subject := &marker{}, &run.Subject{Decision: &base.Decision{Head: git.Head{Commit: headHash}}}

	for code, want := range map[int][2]string{
		4:   {"Not marked: the run came to no result", "no_result"},
		130: {"Not marked: womm was stopped", "stopped"},
	} {
		if got := [2]string{m.fate(subject, code), m.reason(code)}; got != want || m.reached() || m.doubts(subject) != nil || m.notices(subject) != nil {
			t.Errorf("exit code %d gives %q, want %q", code, got, want)
		}
	}
}

// Anybody may read it on GitHub, so it has no name from the project.
func TestDescribeRun(t *testing.T) {
	t.Parallel()

	lint, unit := ended(runlog.Check("lint"), engine.Passed), ended(runlog.Check("unit"), engine.Failed)
	advisory := ended(runlog.Check("review"), engine.Failed)
	advisory.Advisory = true

	for want, record := range map[string]*engine.Record{
		"1 check passed":                  {Checks: []engine.Result{lint, advisory}},
		"2 checks passed, 1 reused":       {Checks: []engine.Result{lint, reusedCheck("build", time.Unix(1, 0))}},
		"1 of 2 checks failed":            {Checks: []engine.Result{lint, unit, advisory}},
		"setup failed":                    {Setup: []engine.Result{ended(runlog.Setup(), engine.Failed)}, Checks: []engine.Result{unit}},
		"before command 2 failed":         {Before: []engine.Result{ended(runlog.Before(1), engine.Passed), ended(runlog.Before(2), engine.TimedOut)}},
		"files changed during the checks": {Checks: []engine.Result{lint}, Changed: []cleancopy.Change{{}}},
	} {
		if got := describeRun(record); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestBrief(t *testing.T) {
	t.Parallel()

	if got, want := brief("a\n b\t"+strings.Repeat("é", 200)), "a b "+strings.Repeat("é", 96)+"..."; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
