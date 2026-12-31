package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// statusContext is the name of womm's own status.
	statusContext = "womm"

	perPage = 100
	// mostPages is how far womm looks through a list.
	mostPages = 100
)

// State is what a commit status says about its commit.
type State string

// The states that GitHub has. womm never posts StatePending or StateError, and only Pass
// posts StateSuccess.
const (
	StateSuccess State = "success"
	StateFailure State = "failure"
	StatePending State = "pending"
	StateError   State = "error"
)

// Status is a status that GitHub has for a commit. Anybody who may write to the
// repository can have posted it.
type Status struct {
	ID    int64
	State State
	// Description is as GitHub sent it, control characters included.
	Description string
	// Creator is the name of the account that posted it, or nothing if GitHub names none.
	Creator string
}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func checkCommit(commit string) error {
	if !commitPattern.MatchString(commit) {
		return fmt.Errorf("womm cannot ask GitHub about the commit %q, because it is not a full SHA-1 hash, and GitHub names every commit by one", commit)
	}

	return nil
}

// Status returns the latest womm status of a commit, named by its full hash, or nil if
// it has none. An error is an *APIError unless there is no token, the context ended or
// womm cannot ask.
func (c *Client) Status(ctx context.Context, repository KnownRepository, commit string) (*Status, error) {
	return c.status(ctx, repository, commit, time.Time{})
}

// postedStatus is a status in an answer.
type postedStatus struct {
	ID          int64   `json:"id"`
	State       State   `json:"state"`
	Context     *string `json:"context"`
	Description string  `json:"description"`
	Creator     struct {
		Login string `json:"login"`
	} `json:"creator"`
}

// status is Status, and does not try again after end, or for a minute if that is zero.
func (c *Client) status(ctx context.Context, repository KnownRepository, commit string, end time.Time) (*Status, error) {
	if err := checkCommit(commit); err != nil {
		return nil, err
	}

	problem := fmt.Sprintf("could not read the statuses of the commit %.7s in %s", commit, repository)

	noNames := &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer is not a list of statuses that each have a name"}

	if end.IsZero() {
		var err error
		if end, err = c.retryEnd(ctx); err != nil {
			return nil, fmt.Errorf("%s: %w", problem, err)
		}
	}

	// The newest comes first. One that is posted meanwhile moves the others to a later
	// page, so none is missed.
	for page := 1; page <= mostPages; page++ {
		var answer []*postedStatus

		more, err := c.getPage(ctx, fmt.Sprintf("/repos/%s/commits/%s/statuses?per_page=%d&page=%d", repository, commit, perPage, page), end, &answer)
		failure, _ := errors.AsType[*APIError](err)

		switch {
		case err == nil:
		case failure != nil && failure.Reason == NotFound:
			return nil, fmt.Errorf("%s: %w. Check that the commit is pushed, and that the account of the token from %s may see the repository", problem, err, failure.Source)
		case failure != nil && failure.Reason == NotAllowed:
			return nil, fmt.Errorf("%s: %w. Check that the token may read the commit statuses of this repository, and whether its organisation has to approve the token first", problem, err)
		default:
			return nil, fmt.Errorf("%s: %w", problem, err)
		}

		if answer == nil {
			return nil, fmt.Errorf("%s: %w", problem, noNames)
		}

		for _, one := range answer {
			if one == nil || one.Context == nil {
				return nil, fmt.Errorf("%s: %w", problem, noNames)
			}

			if !strings.EqualFold(*one.Context, statusContext) {
				continue
			}

			if one.ID <= 0 || !slices.Contains([]State{StateSuccess, StateFailure, StatePending, StateError}, one.State) {
				return nil, fmt.Errorf("%s: %w", problem, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer has a womm status without an id or without a state that womm knows"})
			}

			return &Status{ID: one.ID, State: one.State, Description: one.Description, Creator: one.Creator.Login}, nil
		}

		if !more {
			return nil, nil //nolint:nilnil // To have no status is an answer, and no error.
		}
	}

	return nil, fmt.Errorf("%s: it has more than %d, and womm found none of its own among the newest", problem, mostPages*perPage)
}
