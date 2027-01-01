// Package marking posts what a run came to, as the womm status of its commit and as womm's
// comment on the pull requests. It is the only part of womm that asks for either, and holds
// the order in which that happens. See docs/decisions/2027-01-01-order-of-marking.md and
// docs/decisions/2027-01-01-order-of-commenting.md.
package marking

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/run"
)

const (
	// limit is how long all of it may take, with the time to get the token.
	limit = 3 * time.Minute

	exitNotMarked = 3

	// sha1Length is how long the longest name of a commit is that GitHub has.
	sha1Length = 40
)

// GitHub is what Post needs of a github.Client. Whoever calls Post makes one for the run.
type GitHub interface {
	Account(ctx context.Context) (string, error)
	Repository(ctx context.Context, named github.Repository) (github.KnownRepository, error)
	Status(ctx context.Context, repository github.KnownRepository, commit string) (*github.Status, error)
	Pass(ctx context.Context, repository github.KnownRepository, commit, description string, confirm func(context.Context) error) error
	Fail(ctx context.Context, repository github.KnownRepository, commit, description string) error
}

// Run is what Post needs of a run.Subject.
type Run interface {
	ConfirmPass(ctx context.Context, commit string) error
}

// Job says what a run came to. It is only for a run that ended with exit code 0 or 1 and
// is to mark its commit, so not with --wip, --only or --no-mark.
type Job struct {
	// Repository is the one that the project names.
	Repository github.Repository
	// Commit is the full hash of the commit that HEAD named at the start.
	Commit string
	// Exact is set for a run whose snapshot is of the kind snapshot.Exact. The OwnFiles of a
	// run.Subject can be true for a branch behind its base too, for which nothing is posted.
	Exact bool
	// Passed is set for exit code 0 and nothing else.
	Passed bool
	// Description is for the status.
	Description string
}

// Mark is what became of the status.
type Mark string

const (
	// Marked means that GitHub has confirmed the tick.
	Marked Mark = "marked"
	// MarkedFailed means that GitHub has confirmed a status that says that the commit failed.
	MarkedFailed Mark = "marked as failed"
	// Behind means that the run tested the merge result, which is never marked.
	Behind Mark = "behind its base"
	// PassGone means that a pass did not count any more when womm read it again.
	PassGone Mark = "pass gone"
	// Refused means that womm or GitHub does not mark this commit, or not with this token.
	Refused Mark = "refused"
	// Unreachable means that GitHub did not answer, or takes no requests for now.
	Unreachable Mark = "unreachable"
	// Unknown means that only GitHub knows whether it has the status.
	Unknown Mark = "unknown"
	// NotPosted means that womm was told to stop before it posted anything.
	NotPosted Mark = "not posted"
)

// Result is what Post came to. The names, and Creator and Description of Older, are as
// GitHub sent them, so cut them and make them visible before they are shown.
type Result struct {
	Mark Mark
	// Err is why there is no mark. It is nil for Marked, MarkedFailed and Behind, and if
	// womm was told to stop.
	Err error
	// Stopped is why womm was told to stop, or nil. The commit can be marked all the same.
	Stopped error
	// MaybeDone is set if GitHub may have the status although womm cannot say so. That can
	// be so with any Mark but Marked, MarkedFailed, Behind and NotPosted.
	MaybeDone bool

	// Account and Repository are empty if womm did not come to ask, or got no answer. So is
	// Repository if the name led to two of them.
	Account    string
	Repository github.KnownRepository
	// Renamed is set if GitHub's name for the repository is another one than the project's,
	// and not only in letter case.
	Renamed bool

	// Older is a tick that GitHub still shows for the commit, by whatever account, although
	// this run failed and could not say so there.
	Older *github.Status
	// OlderErr is why womm could not find out whether there is such a tick.
	OlderErr error

	passed bool
}

// Code returns the exit code of the run.
func (r *Result) Code() int {
	switch {
	case r.Stopped != nil:
		return run.ExitInterrupted
	case !r.passed:
		return run.ExitFailed
	case r.Mark == Marked || r.Mark == Behind:
		return run.ExitPassed
	default:
		return exitNotMarked
	}
}

var (
	errLate = errors.New("GitHub did not answer in time, so womm gave up. Run womm again")
	errOver = errors.New("womm is no longer waiting for GitHub")
)

// Post posts the status of the commit of a run, while the run still holds its lock and its
// passes. It calls say with the account and the repository before it posts anything, and
// say must not wait for anybody.
//
// If the context ends, womm finishes a request that posts and begins no other. If stopNow
// is closed, Post returns at once, but for a confirmation that is under way. Once it has
// returned, it calls neither say nor the run any more.
func Post(ctx context.Context, stopNow <-chan struct{}, hub GitHub, tested Run, job *Job, say func(account string, repository github.KnownRepository)) *Result {
	result := post(ctx, stopNow, &posting{job: job, hub: hub, tested: tested, say: say, turn: make(chan struct{}, 1)})
	result.passed = job.Passed

	if result.Stopped = stopped(ctx, stopNow); result.Stopped == nil {
		return result
	}

	switch {
	case result.Mark == Marked || result.Mark == MarkedFailed || result.Mark == Behind:
	case result.MaybeDone:
		result.Mark = Unknown
	default:
		result.Mark = NotPosted
	}

	result.Err, result.Older, result.OlderErr = nil, nil, nil

	return result
}

func post(ctx context.Context, stopNow <-chan struct{}, p *posting) *Result {
	if !p.job.Exact {
		return &Result{Mark: Behind}
	}

	if len(p.job.Commit) > sha1Length {
		return &Result{Mark: Refused, Err: fmt.Errorf("womm cannot mark commit %s, because this repository names its commits by SHA-256, and GitHub knows only names by SHA-1. Run womm with --no-mark", p.job.Commit)}
	}

	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	done := make(chan *Result, 1)

	go func() { done <- p.post(limited) }()

	select {
	case result := <-done:
		return result
	case <-stopNow:
		// There may have been no first signal, and then a confirmation has heard nothing yet.
		cancel()

		return p.leave()
	}
}

// stopped returns why womm was told to stop, or nil. A time that is over is no stop.
func stopped(ctx context.Context, stopNow <-chan struct{}) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.Cause(ctx)
	}

	select {
	case <-stopNow:
		return context.Canceled
	default:
		return nil
	}
}

type posting struct {
	hub    GitHub
	job    *Job
	tested Run
	say    func(account string, repository github.KnownRepository)

	// turn holds one value while say or the run is called, and guards what follows. Only
	// post itself may read that without it.
	turn chan struct{}
	// left is set once Post has returned or is about to.
	left bool
	// begun is set once a request that posts can be under way.
	begun bool
	// no is what the last confirmation said.
	no error

	account    string
	repository github.KnownRepository
}

// leave ends the wait for GitHub.
func (p *posting) leave() *Result {
	p.turn <- struct{}{}
	defer func() { <-p.turn }()

	p.left = true

	return p.result(Unknown, nil, p.begun)
}

func (p *posting) result(mark Mark, err error, maybeDone bool) *Result {
	return &Result{
		Mark: mark, Err: err, MaybeDone: maybeDone, Account: p.account, Repository: p.repository,
		Renamed: renamed(p.repository, p.job),
	}
}

func renamed(repository github.KnownRepository, job *Job) bool {
	return repository.ID != 0 && !strings.EqualFold(repository.String(), job.Repository.String())
}

func (p *posting) post(ctx context.Context) *Result {
	err := p.prepare(ctx)

	switch {
	case err != nil:
	case p.job.Passed:
		if err = p.hub.Pass(ctx, p.repository, p.job.Commit, p.job.Description, p.confirm); err == nil {
			return p.result(Marked, nil, false)
		}
	default:
		if err = p.fail(ctx); err == nil {
			return p.result(MarkedFailed, nil, false)
		}
	}

	result := p.explain(ctx, err)

	if !p.job.Passed {
		result.Older, result.OlderErr = p.older(ctx)
	}

	return result
}

// prepare finds out who posts to which repository, and says so.
func (p *posting) prepare(ctx context.Context) error {
	account, err := p.hub.Account(ctx)
	if err != nil {
		return err
	}

	p.turn <- struct{}{}
	p.account = account
	<-p.turn

	repository, err := p.hub.Repository(ctx, p.job.Repository)
	if err != nil {
		return err
	}

	if !p.tell(account, repository) {
		return errOver
	}

	// A name can change hands, and what was said is about this one.
	again, err := p.hub.Repository(ctx, p.job.Repository)
	if err != nil {
		return err
	}

	p.turn <- struct{}{}
	defer func() { <-p.turn }()

	if again.ID != repository.ID {
		// Neither is known to be the right one, so none is asked for an older tick.
		p.repository = github.KnownRepository{}

		return fmt.Errorf("the name %q led to two repositories on GitHub within a moment, so womm posted nothing. Check the name and run womm again", p.job.Repository)
	}

	p.repository = again

	return nil
}

func (p *posting) tell(account string, repository github.KnownRepository) bool {
	p.turn <- struct{}{}
	defer func() { <-p.turn }()

	if p.left {
		return false
	}

	p.repository = repository
	p.say(account, repository)

	return true
}

// confirm is asked before every try to post a tick.
func (p *posting) confirm(ctx context.Context) error {
	p.turn <- struct{}{}
	defer func() { <-p.turn }()

	if p.left {
		return errOver
	}

	p.no = p.tested.ConfirmPass(ctx, p.job.Commit)
	p.begun = p.begun || p.no == nil

	return p.no
}

// begin reports whether womm may still post a failure.
func (p *posting) begin() bool {
	p.turn <- struct{}{}
	defer func() { <-p.turn }()

	p.begun = !p.left

	return p.begun
}

func (p *posting) fail(ctx context.Context) error {
	if !p.begin() {
		return errOver
	}

	return p.hub.Fail(ctx, p.repository, p.job.Commit, p.job.Description)
}

// explain says why there is no mark, and never gives a time that is over for a stop.
func (p *posting) explain(ctx context.Context, err error) *Result {
	maybeDone := errors.Is(err, github.ErrMaybeDone)
	failure, answered := errors.AsType[*github.APIError](err)

	// The client is done, so nobody else sets this any more.
	no := p.no

	switch {
	case ctx.Err() != nil && (no == nil || run.ExitCode(no) == run.ExitInterrupted):
		why := late(ctx, err)

		if maybeDone {
			return p.result(Unknown, why, true)
		}

		return p.result(Unreachable, why, false)
	case errors.Is(no, run.ErrPassGone):
		return p.result(PassGone, no, maybeDone)
	case no != nil:
		return p.result(Refused, no, maybeDone)
	case maybeDone:
		return p.result(Unknown, err, true)
	case answered && (failure.Reason == github.Unreachable || failure.Reason == github.RateLimited):
		return p.result(Unreachable, err, false)
	default:
		return p.result(Refused, err, false)
	}
}

// older looks for a tick that contradicts this run.
func (p *posting) older(ctx context.Context) (*github.Status, error) {
	if p.repository.ID == 0 {
		return nil, errors.New("womm does not know which repository on GitHub to ask for it")
	}

	if ctx.Err() != nil {
		return nil, errLate
	}

	latest, err := p.hub.Status(ctx, p.repository, p.job.Commit)

	switch {
	case err != nil && ctx.Err() != nil:
		return nil, errLate
	case err != nil:
		return nil, err
	case latest == nil || latest.State != github.StateSuccess:
		return nil, nil //nolint:nilnil // There is no such tick, which is an answer.
	default:
		return latest, nil
	}
}
