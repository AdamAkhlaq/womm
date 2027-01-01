package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/marking"
	content "github.com/AdamAkhlaq/womm/internal/report"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// comment puts the result on the pull requests of the commit, after m.result has become
// what it stays.
func (m *marker) comment(ctx context.Context, stopNow <-chan struct{}, subject *run.Subject, outcome *run.Outcome, job *marking.Job, say sayer) {
	// The text can still be on its way when Comment is back.
	warnings := make(chan []error, 1)

	m.comments = marking.Comment(ctx, stopNow, m.hub, job, m.result, &marking.Words{
		Prepare: func(account string) (func() (string, error), error) {
			return m.prepare(ctx, subject, outcome, account, warnings)
		},
		Say: say,
	})

	select {
	case found := <-warnings:
		outcome.Warnings = append(outcome.Warnings, found...)
	default:
	}
}

// prepare takes what the text needs of the run's secrets, and returns what writes it.
func (m *marker) prepare(ctx context.Context, subject *run.Subject, outcome *run.Outcome, account string, warnings chan<- []error) (func() (string, error), error) {
	token, err := m.login.Token(ctx)
	if err != nil {
		return nil, err
	}

	cleaner, unreadable, err := subject.Cleaner(token.Reveal())
	if err != nil {
		return nil, err
	}

	logs := logsOf(subject.Storage, outcome.RunID)

	// The end of the run can add to the warnings of the outcome while the text is written. The
	// text does not read those.
	told := &content.Run{Subject: subject, Outcome: outcome, Mark: m.result, Account: account, Version: currentVersion()}

	return func() (string, error) {
		text, found, err := content.Text(told, logs, cleaner, unreadable)
		warnings <- found

		return text, err
	}, nil
}

// noLogs stands for logs that cannot be found. The comment then only lacks the output.
type noLogs struct{ err error }

func (n noLogs) RawEnd(runlog.Command) (output []byte, earlier bool, err error) {
	return nil, false, n.err
}

func logsOf(store *storage.Storage, id string) content.Logs {
	folder, err := store.LogsDir()
	if err != nil {
		return noLogs{err}
	}

	runs, err := runlog.Runs(folder)
	if err != nil {
		return noLogs{err}
	}

	for _, each := range runs {
		if each.ID == id {
			return each
		}
	}

	return noLogs{&runlog.RemovedError{ID: id}}
}

// commented is what the summary says about the comments that GitHub has.
func (m *marker) commented(subject *run.Subject) string {
	found := m.comments

	switch {
	case found == nil || found.PullRequests == nil:
		return ""
	case len(found.PullRequests) == 0 && !found.Incomplete:
		return fmt.Sprintf("No open pull request has %s as its last commit, so there is no comment\n", short(subject.Decision.Head.Commit))
	case len(m.numbers(marking.Commented)) == 0:
		return ""
	default:
		return fmt.Sprintf("Updated the comment on %s\n", pullRequests(m.numbers(marking.Commented)))
	}
}

// confirmed is what a script gets. It is nil, and not empty, if there can be a pull request
// that womm did not see.
func (m *marker) confirmed() []int64 {
	numbers := m.numbers(marking.Commented)
	if len(numbers) == 0 && m.comments != nil && m.comments.Incomplete {
		return nil
	}

	return numbers
}

// numbers returns the pull requests with a state by rising number, and nil if womm did not
// come to look for any.
func (m *marker) numbers(state marking.CommentState) []int64 {
	if m == nil || m.comments == nil || m.comments.PullRequests == nil {
		return nil
	}

	found := []int64{}

	for _, one := range m.comments.PullRequests {
		if one.State == state {
			found = append(found, one.Number)
		}
	}

	slices.Sort(found)

	return found
}

func pullRequests(numbers []int64) string {
	words := make([]string, len(numbers))
	for i, number := range numbers {
		words[i] = strconv.FormatInt(number, 10)
	}

	if last := len(words) - 1; last > 0 {
		return "pull requests " + strings.Join(words[:last], ", ") + " and " + words[last]
	}

	return "pull request " + strings.Join(words, "")
}

// missing is what keeps the comments from saying what the run came to.
func (m *marker) missing() []notice {
	found := m.comments
	if found == nil {
		return nil
	}

	var all []notice

	add := func(format string, args ...any) { all = append(all, notice{warning, fmt.Sprintf(format, args...)}) }

	if found.TextErr != nil {
		add("womm could not write the text for its comment, so any comment of this run says only that the result is missing: %s", sentence(found.TextErr))
	}

	// From here on an older comment can be left.
	before := len(all)

	for _, one := range found.PullRequests {
		switch one.State {
		case marking.CommentUnknown:
			why := errors.New("womm did not wait for the answer")
			if one.Err != nil {
				why = one.Err
			}

			add("GitHub may have the comment on pull request %d: %s", one.Number, sentence(why))
		case marking.CommentFailed:
			add("There is no comment about this run on pull request %d: %s", one.Number, sentence(one.Err))
		case marking.Commented, marking.NotTried:
		}
	}

	untried := m.numbers(marking.NotTried)

	switch {
	case found.Stopped != nil && found.PullRequests == nil:
		add("womm was stopped before it looked for pull requests to comment on.")
	case found.Stopped != nil && len(untried) > 0:
		add("womm was stopped before it commented on %s.", pullRequests(untried))
	case len(untried) > 0 && found.Err != nil:
		add("womm did not comment on %s: %s", pullRequests(untried), sentence(found.Err))
	case len(untried) > 0:
		// It is that of the last one tried, which is the last warning so far.
		add("For the same reason womm did not comment on %s.", pullRequests(untried))
	case found.Err != nil:
		add("There is no comment about this run on a pull request: %s", sentence(found.Err))
	}

	if found.Incomplete {
		add("The repository has more open pull requests than womm looks through, so there can be one with this commit and without a comment about this run.")
	}

	if len(all) > before {
		add("An earlier comment of womm on a pull request may still show another result.")
	}

	return all
}
