package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/AdamAkhlaq/womm/internal/config"
)

// KnownRepository is a repository as GitHub itself names it. Its Source is the place
// that named it for womm, perhaps in other letter case or by a name that it had before.
type KnownRepository struct {
	Repository

	// ID stays the same when a repository gets another name or owner.
	ID int64
}

// Repository asks GitHub which repository a name stands for. The name in the answer is
// the one to print and to use in every later request, because a request that writes
// follows no redirect. An error is an *APIError unless there is no token, the context
// ended or womm has a fault.
func (c *Client) Repository(ctx context.Context, named Repository) (KnownRepository, error) {
	if !config.IsRepo(named.String()) {
		return KnownRepository{}, fmt.Errorf("womm was to ask GitHub for %q, which is no name of a repository. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", named)
	}

	var answer struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	}

	problem := fmt.Sprintf("could not look up the repository %s, named by %s, on GitHub", named, named.Source)

	err := c.get(ctx, "/repos/"+named.String(), &answer)
	failure, _ := errors.AsType[*APIError](err)

	switch {
	case err == nil:
	case failure != nil && failure.Reason == NotFound:
		return KnownRepository{}, fmt.Errorf("%s: %w. Check the name, and that the account of the token from %s may see the repository", problem, err, failure.Source)
	case failure != nil && failure.Reason == NotAllowed:
		return KnownRepository{}, fmt.Errorf("%s: %w. Check that the token may read the metadata of this repository, and whether its organisation has to approve the token first", problem, err)
	default:
		return KnownRepository{}, fmt.Errorf("%s: %w", problem, err)
	}

	if answer.ID <= 0 || !config.IsRepo(answer.FullName) {
		return KnownRepository{}, fmt.Errorf("%s: %w", problem, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer has no id and name of a repository"})
	}

	return KnownRepository{split(named.Source, answer.FullName), answer.ID}, nil
}
