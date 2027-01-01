package marking

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/AdamAkhlaq/womm/internal/comment"
	"github.com/AdamAkhlaq/womm/internal/github"
)

// commentLimit is how long all comments of a run may take. It begins after Post.
const commentLimit = 3 * time.Minute

// Discussion is what Comment needs of a github.Client, which is the one that Post had.
type Discussion interface {
	Account(ctx context.Context) (string, error)
	Repository(ctx context.Context, named github.Repository) (github.KnownRepository, error)
	PullRequests(ctx context.Context, repository github.KnownRepository, commit string) (numbers []int64, all bool, err error)
	Comment(ctx context.Context, repository github.KnownRepository, number int64, text string) error
}

// Words are for what Comment tells others.
type Words struct {
	// Prepare is called at most once, while the run still has its secrets. What it returns
	// writes the text. That can take a minute and go on after Comment has returned, so it may
	// touch nothing that the run lets go of at its end.
	Prepare func(account string) (write func() (string, error), err error)
	// Say is called before the first comment if Post said nothing, because the commit is
	// behind its base. It must not wait for anybody.
	Say func(account string, repository github.KnownRepository)
}

// CommentState is what became of womm's comment on one pull request.
type CommentState string

const (
	// Commented means that GitHub has confirmed the comment.
	Commented CommentState = "commented"
	// CommentUnknown means that only GitHub knows whether it has the comment.
	CommentUnknown CommentState = "unknown"
	// CommentFailed means that GitHub does not have it.
	CommentFailed CommentState = "failed"
	// NotTried means that GitHub does not have it, because womm was stopped or out of time, had
	// no answer or another one from its second look at the repository, or heard at an earlier
	// pull request that the token is bad, that there is a rate limit or that nobody answers. It
	// had sent nothing by then, or only what GitHub refused and womm was to try again.
	NotTried CommentState = "not tried"
)

// PullRequest is one that got a comment, or should have.
type PullRequest struct {
	Number int64
	State  CommentState
	// Err is why there is no comment or why womm does not know, if GitHub said so.
	Err error
}

// Comments is what Comment came to. None of it changes the exit code, but for Stopped.
type Comments struct {
	// PullRequests are those whose last commit is that of the run. They are nil if womm did
	// not come to look for them, and empty if there are none.
	PullRequests []PullRequest
	// Incomplete is set if the repository has more open pull requests than womm looks through.
	Incomplete bool
	// Err is why womm did not come to try all of them, if that is not in the last one tried.
	Err error
	// TextErr is why there was no text. The comments then say only that it is missing.
	TextErr error
	// Stopped is why womm was told to stop, or nil.
	Stopped error

	// These are as in Result, which does not have them for a commit that is behind its base.
	Account    string
	Repository github.KnownRepository
	Renamed    bool
}

// These are beside the reason why there is no mark.
var (
	errNoUse        = errors.New("womm did not try to write one, because GitHub takes no requests from it now or does not answer")
	errNoAccount    = errors.New("womm did not try to write one, because it could not find out which account writes to which repository on GitHub")
	errNoRepository = errors.New("womm did not try to write one, because it does not know which repository on GitHub the pull request is in")
)

// Comment puts womm's comment on each open pull request whose last commit is that of the
// job, after Post came to marked and while the run still holds its lock.
//
// If the context ends, womm finishes a request that writes and begins no other. If stopNow is
// closed, Comment returns at once, but for Prepare. Once it has returned, it calls neither
// Prepare nor Say any more and begins no comment.
func Comment(ctx context.Context, stopNow <-chan struct{}, hub Discussion, job *Job, marked *Result, words *Words) *Comments {
	c := &commenting{job: job, hub: hub, marked: marked, words: words, turn: make(chan struct{}, 1)}

	// Once womm was told to stop, no comment begins.
	if marked != nil && marked.Stopped != nil {
		return &Comments{Stopped: marked.Stopped}
	}

	if why := stopped(ctx, stopNow); why != nil {
		return &Comments{Stopped: why}
	}

	if why := c.hopeless(); why != nil {
		return &Comments{Err: why}
	}

	result := c.wait(ctx, stopNow)
	if result.Stopped = stopped(ctx, stopNow); result.Stopped != nil {
		result.Err = nil
	}

	return result
}

type commenting struct {
	hub    Discussion
	job    *Job
	marked *Result
	words  *Words

	// turn holds one value while Prepare or Say is called, and guards what follows.
	turn  chan struct{}
	found Comments
}

// hopeless returns why there is no use in asking GitHub for anything, or nil.
func (c *commenting) hopeless() error {
	switch {
	case c.marked == nil:
		return errors.New("womm was to comment on a commit that it did not try to mark. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues")
	case len(c.job.Commit) > sha1Length:
		return errors.New("womm cannot find the pull requests of this commit, because this repository names its commits by SHA-256, and GitHub knows only names by SHA-1")
	case c.marked.Mark == Behind:
		return nil
	case c.marked.Mark == Unreachable, lastOne(c.marked.Err), lastOne(c.marked.OlderErr):
		return errNoUse
	case c.marked.Account == "":
		return errNoAccount
	case c.marked.Repository.ID == 0:
		return errNoRepository
	default:
		return nil
	}
}

// lastOne reports whether an error says that the next request would go wrong too.
func lastOne(err error) bool {
	failure, ok := errors.AsType[*github.APIError](err)

	return errors.Is(err, errLate) || ok && slices.Contains([]github.Reason{github.BadToken, github.RateLimited, github.Unreachable}, failure.Reason)
}

func (c *commenting) wait(ctx context.Context, stopNow <-chan struct{}) *Comments {
	limited, cancel := context.WithTimeout(ctx, commentLimit)
	done := make(chan error, 1)

	go func() { done <- c.comment(limited) }()

	var err error

	select {
	case err = <-done:
	case <-stopNow:
	}

	c.turn <- struct{}{}
	defer func() { <-c.turn }()

	// From here on nothing begins any more, because all that does takes a turn.
	cancel()

	result := c.found
	result.Err, result.Renamed = err, renamed(c.found.Repository, c.job)
	result.PullRequests = slices.Clone(result.PullRequests)

	return &result
}

// inTurn calls do unless the context has ended, which it has once Comment has returned. It
// reports whether it did.
func (c *commenting) inTurn(ctx context.Context, do func()) bool {
	c.turn <- struct{}{}
	defer func() { <-c.turn }()

	if ctx.Err() != nil {
		return false
	}

	do()

	return true
}

// note changes what womm has found out. Once Comment has returned, nobody reads that any more.
func (c *commenting) note(do func()) {
	c.turn <- struct{}{}
	defer func() { <-c.turn }()

	do()
}

// comment returns why womm did not come to try all pull requests.
func (c *commenting) comment(ctx context.Context) error {
	account, err := c.hub.Account(ctx)
	if err != nil {
		return late(ctx, err)
	}

	c.note(func() { c.found.Account = account })

	repository := c.marked.Repository
	if repository.ID == 0 {
		if repository, err = c.hub.Repository(ctx, c.job.Repository); err != nil {
			return late(ctx, err)
		}
	}

	c.note(func() { c.found.Repository = repository })

	if err = c.look(ctx, repository); err != nil || len(c.found.PullRequests) == 0 {
		return err
	}

	text, err := c.text(ctx, account)
	if err != nil {
		return err
	}

	if c.marked.Mark == Behind && !c.inTurn(ctx, func() { c.words.Say(account, repository) }) {
		return errLate
	}

	// A name can change hands, and the pull requests are those of this one.
	again, err := c.hub.Repository(ctx, c.job.Repository)
	if err != nil {
		return late(ctx, err)
	}

	if again.ID != repository.ID {
		c.note(func() { c.found.Repository = github.KnownRepository{} })

		return fmt.Errorf("the name %q led to two repositories on GitHub within a moment, so womm wrote no comment. Check the name and run womm again", c.job.Repository)
	}

	c.note(func() { c.found.Repository = again })

	return c.each(ctx, again, text)
}

func (c *commenting) look(ctx context.Context, repository github.KnownRepository) error {
	numbers, all, err := c.hub.PullRequests(ctx, repository, c.job.Commit)
	if err != nil {
		return late(ctx, err)
	}

	pulls := make([]PullRequest, 0, len(numbers))
	for _, number := range numbers {
		pulls = append(pulls, PullRequest{Number: number, State: NotTried})
	}

	if !c.inTurn(ctx, func() { c.found.PullRequests, c.found.Incomplete = pulls, !all }) {
		return errLate
	}

	return nil
}

// text returns what the comments say. If nobody can write that, it is that it is missing, so
// that an older comment does not go on as if it were about this run.
func (c *commenting) text(ctx context.Context, account string) (string, error) {
	type answer struct {
		text string
		err  error
	}

	var (
		write func() (string, error)
		got   answer
	)

	if !c.inTurn(ctx, func() {
		got.err = safely(func() (err error) { write, err = c.words.Prepare(account); return err })
	}) {
		return "", errLate
	}

	if got.err == nil {
		written := make(chan answer, 1)

		go func() {
			var now answer

			now.err = safely(func() (err error) { now.text, err = write(); return err })
			written <- now
		}()

		// It hears of no stop itself.
		select {
		case got = <-written:
		case <-ctx.Done():
			return "", errLate
		}
	}

	if got.err == nil {
		return got.text, nil
	}

	if !c.inTurn(ctx, func() { c.found.TextErr = got.err }) {
		return "", errLate
	}

	return comment.Missing(c.job.Commit), nil
}

// safely calls do and returns a panic as an error. Otherwise Go would end womm, after it has
// perhaps marked the commit and before it says so.
func safely(do func() error) (err error) {
	defer func() {
		if why := recover(); why != nil {
			err = fmt.Errorf("womm failed while it wrote its comment: %v. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", why)
		}
	}()

	return do()
}

func (c *commenting) each(ctx context.Context, repository github.KnownRepository, text string) error {
	// Nobody else changes the list, so its numbers can be read without the turn.
	for i := range c.found.PullRequests {
		one := &c.found.PullRequests[i]

		// Until GitHub has answered, nobody knows.
		if !c.inTurn(ctx, func() { one.State = CommentUnknown }) {
			return errLate
		}

		err := c.hub.Comment(ctx, repository, one.Number, text)
		state := stateOf(ctx, err)

		// The client takes a time that is over for a stop.
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded) {
			err = late(ctx, err)

			if state == CommentUnknown {
				err = fmt.Errorf("%w. %w", err, github.ErrMaybeDone)
			}
		}

		c.note(func() {
			if one.State = state; state != NotTried {
				one.Err = err
			}
		})

		if state == NotTried {
			return errLate
		}

		if lastOne(err) {
			return nil
		}
	}

	return nil
}

func stateOf(ctx context.Context, err error) CommentState {
	failure, answered := errors.AsType[*github.APIError](err)

	switch {
	case err == nil:
		return Commented
	case errors.Is(err, github.ErrMaybeDone):
		return CommentUnknown
	case ctx.Err() != nil && (!answered || failure.Status == 0):
		// The end broke it off before anything was sent.
		return NotTried
	default:
		return CommentFailed
	}
}

// late returns an error as it is, unless the time was over. Of a stop nobody reads it.
func late(ctx context.Context, err error) error {
	if ctx.Err() == nil {
		return err
	}

	if failure, ok := errors.AsType[*github.APIError](err); ok {
		return fmt.Errorf("%w. The last answer was: %w", errLate, failure)
	}

	return errLate
}
