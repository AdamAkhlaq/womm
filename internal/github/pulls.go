package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

// PullRequests returns the numbers of the open pull requests into a repository whose
// head is a commit, named by its full hash, with the newest first. The head can be in a
// fork. Without all, the repository has more open pull requests than womm looks through,
// so there can be others, and the user has to be told. An error is an *APIError unless
// there is no token, the context ended or womm cannot ask.
func (c *Client) PullRequests(ctx context.Context, repository KnownRepository, commit string) (numbers []int64, all bool, err error) {
	err = checkCommit(commit)
	if err != nil {
		return nil, false, err
	}

	// Without an id, every pull request would seem to be into another repository.
	if repository.ID <= 0 {
		return nil, false, errors.New("womm was to look for pull requests in a repository that it has not looked up on GitHub. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues")
	}

	problem := fmt.Sprintf("could not look for the open pull requests of the commit %.7s in %s", commit, repository)

	end, err := c.retryEnd(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", problem, err)
	}

	for page := 1; page <= mostPages; page++ {
		var answer []struct {
			Number int64  `json:"number"`
			State  string `json:"state"`
			Head   struct {
				SHA string `json:"sha"`
			} `json:"head"`
			Base struct {
				Repo struct {
					ID int64 `json:"id"`
				} `json:"repo"`
			} `json:"base"`
		}

		more, err := c.getPage(ctx, fmt.Sprintf("/repos/%s/pulls?state=open&per_page=%d&page=%d", repository, perPage, page), end, &answer)
		failure, _ := errors.AsType[*APIError](err)

		switch {
		case err == nil:
		case failure != nil && failure.Reason == NotFound:
			return nil, false, fmt.Errorf("%s: %w. Check that the account of the token from %s may see the repository", problem, err, failure.Source)
		case failure != nil && failure.Reason == NotAllowed:
			return nil, false, fmt.Errorf("%s: %w. Check that the token may read the pull requests of this repository, and whether its organisation has to approve the token first", problem, err)
		default:
			return nil, false, fmt.Errorf("%s: %w", problem, err)
		}

		if answer == nil {
			return nil, false, fmt.Errorf("%s: %w", problem, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer is not a list"})
		}

		for _, one := range answer {
			if one.Number <= 0 || one.State != "open" || !commitPattern.MatchString(one.Head.SHA) {
				return nil, false, fmt.Errorf("%s: %w", problem, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer has a pull request that is not open, or has no number or head"})
			}

			if one.Base.Repo.ID != repository.ID {
				return nil, false, fmt.Errorf("%s: %w. If a newer womm says this too, report it at https://github.com/AdamAkhlaq/womm/issues", problem, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: fmt.Sprintf("the answer has the pull request %d, which is into another repository or does not say into which", one.Number)})
			}

			// One that is opened meanwhile moves the others on, so a page can repeat some.
			if one.Head.SHA == commit && !slices.Contains(numbers, one.Number) {
				numbers = append(numbers, one.Number)
			}
		}

		if !more {
			return numbers, true, nil
		}
	}

	return numbers, false, nil
}
