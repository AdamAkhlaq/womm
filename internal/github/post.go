package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// longestDescription is in characters. GitHub's documentation names no limit.
const longestDescription = 140

// Fail posts a womm status that says that a commit, named by its full hash, did not
// pass. The errors are those of Pass.
func (c *Client) Fail(ctx context.Context, repository KnownRepository, commit, description string) error {
	return c.postStatus(ctx, repository, commit, StateFailure, description, func(context.Context) error { return nil })
}

// Pass posts a womm status that says that a commit, named by its full hash, passed.
// Nothing else in womm can. It asks confirm before every try whether that is still true,
// and an error from it, which Pass wraps, ends the matter without a status.
//
// Without an error, GitHub has confirmed the status. One that is an ErrMaybeDone leaves
// open whether GitHub has it. If the context ends while a request is under way, that one
// is finished first, and its outcome returned.
func (c *Client) Pass(ctx context.Context, repository KnownRepository, commit, description string, confirm func(context.Context) error) error {
	if confirm == nil {
		return errors.New("womm was to mark a commit without a last look at its passes. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues")
	}

	return c.postStatus(ctx, repository, commit, StateSuccess, description, confirm)
}

func (c *Client) postStatus(ctx context.Context, repository KnownRepository, commit string, state State, description string, confirm func(context.Context) error) error {
	if err := checkCommit(commit); err != nil {
		return err
	}

	problem := fmt.Sprintf("could not post the status of the commit %.7s to %s", commit, repository)

	account, err := c.Account(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", problem, err)
	}

	// Only with the one from before can womm tell whether one is new.
	before, err := c.Status(ctx, repository, commit)
	if err != nil {
		return fmt.Errorf("%s: %w", problem, err)
	}

	// The list can be late, so another one can also be older.
	isNew := func(id int64) bool { return id > 0 && (before == nil || id > before.ID) }

	err = c.write(ctx, &write{
		method: http.MethodPost, path: fmt.Sprintf("/repos/%s/statuses/%s", repository, commit), status: http.StatusCreated,
		content: map[string]string{"state": string(state), "context": statusContext, "description": describe(description)},
		before:  confirm,
		proof: func(answer []byte) bool {
			var got postedStatus

			// What cannot be read stays empty.
			_ = json.Unmarshal(answer, &got)

			return isNew(got.ID) && got.State == state && got.Context != nil && strings.EqualFold(*got.Context, statusContext) && strings.EqualFold(got.Creator.Login, account)
		},
		look: func(ctx context.Context, end time.Time) error {
			latest, failure := c.status(ctx, repository, commit, end)

			switch {
			case failure != nil:
				return failure
			case latest == nil, !isNew(latest.ID):
				return nil
			case latest.State == state && strings.EqualFold(latest.Creator, account):
				// It is no proof that GitHub shows nothing newer, and to post it again does
				// no harm.
				return nil
			default:
				return fmt.Errorf("another womm status was posted meanwhile, %s by %.100q, and womm does not replace it. Run womm again", latest.State, latest.Creator)
			}
		},
	})

	failure, _ := errors.AsType[*APIError](err)

	switch {
	case err == nil:
		return nil
	case failure == nil, errors.Is(err, ErrMaybeDone):
	case failure.Reason == Refused:
		return fmt.Errorf("%s: %w. Check that the commit is pushed. GitHub also takes no more than 1,000 womm statuses for one commit, and after that only a new commit can get one", problem, err)
	case failure.Reason == NotFound:
		return fmt.Errorf("%s: %w. Check that the commit is pushed, and that the account of the token from %s may write to the repository", problem, err, failure.Source)
	case failure.Reason == NotAllowed:
		return fmt.Errorf("%s: %w. Check that the token may write the commit statuses of this repository, and whether its organisation has to approve the token first", problem, err)
	}

	return fmt.Errorf("%s: %w", problem, err)
}

// describe makes one line of a description, without what a terminal or a browser could
// take for more than text, and cuts it.
func describe(text string) string {
	text = strings.Map(func(char rune) rune {
		if unicode.IsControl(char) || unicode.Is(unicode.Bidi_Control, char) {
			return ' '
		}

		return char
	}, strings.ToValidUTF8(text, "?"))

	characters := []rune(strings.Join(strings.Fields(text), " "))
	if len(characters) <= longestDescription {
		return string(characters)
	}

	return string(characters[:longestDescription-3]) + "..."
}
