package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/marking"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

// longestGitHubName is how many characters of a name from GitHub are shown.
const longestGitHubName = 100

// marker posts what a run came to, and puts into words what became of that. It is nil for a
// run that is not to mark its commit.
type marker struct {
	// hub is for this run alone. Once marking.Post ran out of time it must not be used
	// again, because it keeps the first error about the account.
	hub *github.Client
	// login is that of the client, which has asked it before anybody else does.
	login *github.Login
	// result is nil until womm has posted or tried to.
	result *marking.Result
	// comments is nil for a run without a result, and if the project wants none.
	comments *marking.Comments
}

// sayer is told who posts to which repository before anything is posted there.
type sayer = func(account string, repository github.KnownRepository)

// marks reports whether the run is to mark its commit.
func (f *runFlags) marks() bool { return !f.noMark && !f.wip && len(f.only) == 0 }

func newMarker(flags *runFlags, environ []string) (*marker, error) {
	if !flags.marks() {
		return nil, nil //nolint:nilnil // That is what a run without a mark has.
	}

	login := github.NewLogin(environ)

	hub, err := github.NewClient(login, environ, currentVersion())
	if err != nil {
		return nil, err
	}

	return &marker{hub: hub, login: login}, nil
}

// post posts the result and the comment if there is a result, and then writes down how the run
// ended. It hands over the line that says where it posts, and waits for nobody to print it.
// There is at most one, so lines needs room for that.
func (m *marker) post(ctx context.Context, stopNow <-chan struct{}, subject *run.Subject, outcome *run.Outcome, lines chan<- string) {
	defer close(lines)

	if m == nil {
		return
	}

	if code := outcome.ExitCode(); ctx.Err() == nil && (code == run.ExitPassed || code == run.ExitFailed) {
		job := &marking.Job{
			Repository: subject.Repository, Commit: subject.Decision.Head.Commit, Exact: subject.Snapshot.Kind == snapshot.Exact,
			Passed: code == run.ExitPassed, Description: describeRun(outcome.Record, code == run.ExitPassed),
		}
		say := func(account string, repository github.KnownRepository) {
			line := fmt.Sprintf("Posting to %s as %s", brief(repository.String()), brief(account))
			if address := m.hub.Override(); address != "" {
				line += ", at the stand-in " + address
			}

			lines <- line
		}

		m.result = marking.Post(ctx, stopNow, m.hub, subject, job, say)

		if subject.Config.Comment.Enabled {
			m.comment(ctx, stopNow, subject, outcome, job, say)
		}
	}

	// Without any command there is an error already, as in run.Choose.
	if err := subject.End(m.code(ctx, outcome)); err != nil && outcome.Record != nil {
		outcome.Warnings = append(outcome.Warnings, err)
	}
}

// code returns the exit code of womm.
func (m *marker) code(ctx context.Context, outcome *run.Outcome) int {
	switch {
	case ctx.Err() != nil, m != nil && m.comments != nil && m.comments.Stopped != nil:
		return exitInterrupted
	case m != nil && m.result != nil:
		return m.result.Code()
	default:
		return outcome.ExitCode()
	}
}

// reached reports whether GitHub has the result, or may have it, as a mark or in a comment.
func (m *marker) reached() bool {
	return m != nil && m.result != nil && (m.is(marking.Marked) || m.is(marking.MarkedFailed) || m.result.MaybeDone ||
		len(m.numbers(marking.Commented))+len(m.numbers(marking.CommentUnknown)) > 0)
}

func (m *marker) is(mark marking.Mark) bool { return m.result.Mark == mark }

// describeRun is for the status on GitHub, where anybody may read it. So it has no name that
// the project chose. Only a run that passed is called that.
func describeRun(record *engine.Record, passed bool) string {
	counted := countResults(record)
	checks := count(counted.total, "check")

	// A check that did not start, or that womm could not verify, did not fail.
	failed := 0

	selected := record.Selected()
	for i := range selected {
		if result := &selected[i]; !result.Advisory && didFail(result) {
			failed++
		}
	}

	switch {
	case passed && counted.reused > 0:
		return fmt.Sprintf("%s passed, %d reused", checks, counted.reused)
	case passed:
		return checks + " passed"
	case failed > 0:
		return fmt.Sprintf("%d of %s failed", failed, checks)
	case counted.stopper != nil && didFail(counted.stopper):
		return label(counted.stopper.Command) + " failed"
	case len(record.Changed) > 0:
		return "files changed in the clean copy"
	default:
		return "the run failed"
	}
}

func didFail(result *engine.Result) bool {
	return result.State == engine.Failed || result.State == engine.TimedOut
}

// fate says in one or two lines what became of the mark.
func (m *marker) fate(subject *run.Subject, code int) string {
	commit, base := short(subject.Decision.Head.Commit), subject.Decision.Base

	switch {
	case m.result == nil && code == exitInterrupted, m.result != nil && m.is(marking.Behind) && code == exitInterrupted && !m.reached():
		return "Not marked: womm was stopped"
	case m.result == nil:
		return "Not marked: the run came to no result"
	}

	account, repository := brief(m.result.Account), brief(m.result.Repository.String())

	switch m.result.Mark {
	case marking.Marked:
		return fmt.Sprintf("Marked %s on %s as %s", commit, repository, account)
	case marking.MarkedFailed:
		return fmt.Sprintf("Not marked: %s now shows as failed on %s, posted as %s", commit, repository, account)
	case marking.Behind:
		text := fmt.Sprintf("Not marked: %s is behind %s, so its own files are not what was tested", commit, base)
		if code == run.ExitPassed {
			text += fmt.Sprintf("\nMerge it and run womm on %s, or update the branch and run womm again", base)
		}

		return text
	case marking.Unknown:
		return fmt.Sprintf("Only GitHub knows whether it has the result for %s. Look at the commit on %s", commit, repository)
	case marking.NotPosted:
		return "Not marked: womm was stopped before it posted anything"
	case marking.PassGone:
		return "Not marked: a pass that the commit needs does not count any more"
	default:
		return "Not marked: womm could not post the result to GitHub"
	}
}

// doubts says what GitHub may show that is not what this run came to.
func (m *marker) doubts(subject *run.Subject) []string {
	if m == nil || m.result == nil {
		return nil
	}

	var found []string

	commit := short(subject.Decision.Head.Commit)

	if m.result.MaybeDone && !m.is(marking.Unknown) {
		found = append(found, fmt.Sprintf("GitHub may have marked %s all the same, after an earlier try. Look at the commit on %s", commit, brief(m.result.Repository.String())))
	}

	if older := m.result.Older; older != nil {
		found = append(found, fmt.Sprintf("GitHub STILL SHOWS %s AS PASSED, posted by %s, and this run contradicts that", commit, brief(older.Creator)))
	}

	if m.result.OlderErr != nil {
		found = append(found, fmt.Sprintf("GitHub may still show an earlier result for %s", commit))
	}

	return found
}

// where says who posted or was to post and where, and whether GitHub has another name for it.
// Behind its base womm finds that out only for the comments.
func (m *marker) where() (account string, repository github.KnownRepository, renamed bool) {
	if m.is(marking.Behind) && m.comments != nil {
		return m.comments.Account, m.comments.Repository, m.comments.Renamed
	}

	return m.result.Account, m.result.Repository, m.result.Renamed
}

// notices is why there is no mark or comment, and what to correct. The code is that of womm.
func (m *marker) notices(subject *run.Subject, code int) []notice {
	if m == nil || m.result == nil {
		return nil
	}

	var found []notice

	if _, repository, renamed := m.where(); renamed {
		found = append(found, notice{warning, fmt.Sprintf("GitHub calls this repository %s, and %s says %s. Correct it there.", brief(repository.String()), subject.Repository.Source, subject.Repository)})
	}

	if m.result.Err != nil {
		kind := warning
		if code == exitNotMarked {
			kind = problem
		}

		found = append(found, notice{kind, sentence(m.result.Err)})
	}

	return append(found, m.missing()...)
}

// reason is the word for a script, or nothing for a commit that is marked.
func (m *marker) reason(code int) string {
	switch {
	case m.result == nil && code == exitInterrupted:
		return "stopped"
	case m.result == nil:
		return "no_result"
	case m.is(marking.Marked):
		return ""
	case m.is(marking.Behind):
		return "behind_base"
	case m.is(marking.NotPosted):
		return "stopped"
	case m.is(marking.MarkedFailed), m.result.Code() == run.ExitFailed:
		return "failed"
	default:
		return token(string(m.result.Mark))
	}
}

// brief makes a name from GitHub fit into a line. What is left is made visible like any text.
func brief(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if characters := []rune(name); len(characters) > longestGitHubName {
		name = string(slices.Concat(characters[:longestGitHubName], []rune("...")))
	}

	return name
}
