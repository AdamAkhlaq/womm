package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	// marker is the first line of every comment of womm, by which it finds its own. A
	// reader does not see it.
	marker = "<!-- womm -->"

	// commentLimit is in bytes, which are never fewer than characters.
	commentLimit = 60_000
)

// postedComment is a comment in an answer.
type postedComment struct {
	ID   int64   `json:"id"`
	Body *string `json:"body"`
	// User is nil for an account that is gone.
	User *account `json:"user"`
}

// Comment puts a text into womm's own comment on a pull request, named by its number,
// or adds that comment if there is none. Its own is the oldest one that begins with the
// marker, which Comment adds, and is by the account of the token.
//
// Without an error, GitHub has confirmed the comment. One that is an ErrMaybeDone leaves
// open whether GitHub has it. If the context ends while a request that writes is under
// way, that one is finished first.
func (c *Client) Comment(ctx context.Context, repository KnownRepository, number int64, text string) error {
	body := marker + "\n" + strings.ToValidUTF8(text, "?")

	fault := ""

	switch {
	case number <= 0:
		fault = fmt.Sprintf("comment on the pull request %d, and no pull request has that number", number)
	case strings.TrimSpace(text) == "":
		fault = "post a comment without a text"
	case len(body) >= commentLimit:
		fault = fmt.Sprintf("post a comment of %d bytes, its first line included, and one has to stay under %d", len(body), commentLimit)
	}

	if fault != "" {
		return fmt.Errorf("womm was to %s. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", fault)
	}

	problem := fmt.Sprintf("could not post the comment on the pull request %d of %s", number, repository)

	own, err := c.ownAccount(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", problem, err)
	}

	err = c.comment(ctx, repository, number, own.ID, body)
	if err == nil {
		return nil
	}

	failure, _ := errors.AsType[*APIError](err)

	switch {
	case failure == nil, errors.Is(err, ErrMaybeDone):
	case failure.Reason == Refused:
		return fmt.Errorf("%s: %w. Check that the pull request is still there and that its conversation is not locked", problem, err)
	case failure.Reason == NotFound:
		return fmt.Errorf("%s: %w. Check that the pull request is still there, and that the account of the token from %s may see and comment on it", problem, err, failure.Source)
	case failure.Reason == NotAllowed:
		return fmt.Errorf("%s: %w. Check that the token may write to the pull requests of this repository, that the conversation is not locked, and whether its organisation has to approve the token first", problem, err)
	}

	return fmt.Errorf("%s: %w", problem, err)
}

// errNoLongerFound names what a 404 can mean, because GitHub does not say which it is. It
// leaves nothing open: if womm wrote into the comment before, that is gone with it.
var errNoLongerFound = errors.New("GitHub does not find the earlier comment of womm any more, and no time was left to look for another. Run womm again: if the comment was deleted, that adds a new one. If this comes back, check that the pull request is still there, and that the token may write to the pull requests of this repository")

func (c *Client) comment(ctx context.Context, repository KnownRepository, number, own int64, body string) error {
	found, err := c.findComment(ctx, repository, number, own, 0, c.now().Add(retryLimit))
	if err != nil {
		return err
	}

	// All that writes has one minute together.
	end := c.now().Add(retryLimit)

	var gone int64

	if found != nil {
		err = c.updateComment(ctx, repository, found.ID, own, body, end)
		if failure, ok := errors.AsType[*APIError](err); !ok || failure.Reason != NotFound {
			return err
		}

		// Most likely it was deleted meanwhile, and the list can still have it for a while, before
		// another one of womm.
		gone = found.ID

		found, err = c.findComment(ctx, repository, number, own, gone, end)

		// Once the end is over, womm sends nothing, or the end broke the search off. Neither
		// says anything about GitHub.
		if failure, ok := errors.AsType[*APIError](err); ok && failure.Status == 0 && ctx.Err() == nil && !c.now().Before(end) {
			return errNoLongerFound
		}

		if err != nil {
			return err
		}

		if found != nil {
			return c.updateComment(ctx, repository, found.ID, own, body, end)
		}
	}

	found, lost, err := c.createComment(ctx, repository, number, own, gone, body, end)
	if err != nil || found == nil {
		return err
	}

	// After a lost answer, its own can still arrive beside that one.
	err = c.updateComment(ctx, repository, found.ID, own, body, end)
	if err == nil || !lost || errors.Is(err, ErrMaybeDone) {
		return err
	}

	return fmt.Errorf("%w. %w", err, ErrMaybeDone)
}

// findComment returns the oldest comment of womm by an account, or nil if there is none.
// It passes over the one with the id gone, and does not try again after end.
func (c *Client) findComment(ctx context.Context, repository KnownRepository, number, own, gone int64, end time.Time) (*postedComment, error) {
	const problem = "could not look for an earlier comment of womm"

	// GitHub lists them by rising id.
	for page := 1; page <= mostPages; page++ {
		var answer []*postedComment

		more, err := c.getPage(ctx, fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=%d&page=%d", repository, number, perPage, page), end, &answer)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", problem, err)
		}

		wrong := answer == nil

		for _, one := range answer {
			// Without its text, nobody can tell whether one by this account is the one.
			if one == nil || one.ID <= 0 || one.by(own) && one.Body == nil {
				wrong = true

				break
			}

			if one.by(own) && one.ID != gone && isMarked(*one.Body) {
				return one, nil
			}
		}

		if wrong {
			return nil, fmt.Errorf("%s: %w", problem, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer is not a list of comments"})
		}

		if !more {
			return nil, nil //nolint:nilnil // To have no comment is an answer, and no error.
		}
	}

	return nil, fmt.Errorf("%s: the pull request has more than %d comments, and none of the oldest is womm's. It adds none, because there could be one already", problem, mostPages*perPage)
}

// errFound ends the tries to add a comment. A second one would stay for good, unlike a
// second status, so here a look is enough.
var errFound = errors.New("womm has a comment there by now")

// createComment adds a comment. If womm looks before another try and there is a comment of womm
// with another text by then, it returns that one, and has added none that it knows of. lost
// says whether an answer was lost before.
func (c *Client) createComment(ctx context.Context, repository KnownRepository, number, own, gone int64, body string, end time.Time) (other *postedComment, lost bool, err error) {
	err = c.write(ctx, &write{
		method: http.MethodPost, path: fmt.Sprintf("/repos/%s/issues/%d/comments", repository, number), status: http.StatusCreated, end: end, onceMore: true,
		content: map[string]string{"body": body},
		before:  func(context.Context) error { return nil },
		proof:   func(answer []byte) bool { return provesComment(answer, 0, own, body) },
		look: func(ctx context.Context, end time.Time) error {
			found, failure := c.findComment(ctx, repository, number, own, gone, end)
			if failure != nil || found == nil {
				return failure
			}

			if !sameText(*found.Body, body) {
				other = found
			}

			return errFound
		},
	})
	if errors.Is(err, errFound) {
		return other, errors.Is(err, ErrMaybeDone), nil
	}

	return nil, false, err
}

// updateComment gives a comment another text. To do that twice does no harm, so it does
// not look after a lost answer.
func (c *Client) updateComment(ctx context.Context, repository KnownRepository, id, own int64, body string, end time.Time) error {
	return c.write(ctx, &write{
		method: http.MethodPatch, path: fmt.Sprintf("/repos/%s/issues/comments/%d", repository, id), status: http.StatusOK, end: end,
		content: map[string]string{"body": body},
		before:  func(context.Context) error { return nil },
		proof:   func(answer []byte) bool { return provesComment(answer, id, own, body) },
		look:    func(context.Context, time.Time) error { return nil },
	})
}

// provesComment reports whether an answer has a comment with a text by an account, and
// with an id unless that is zero.
func provesComment(answer []byte, id, own int64, body string) bool {
	var got postedComment

	// What cannot be read stays empty.
	_ = json.Unmarshal(answer, &got)

	return got.ID > 0 && (id == 0 || got.ID == id) && got.by(own) && got.Body != nil && sameText(*got.Body, body)
}

func (p *postedComment) by(id int64) bool {
	return p.User != nil && p.User.ID == id
}

func isMarked(body string) bool {
	first, _, _ := strings.Cut(body, "\n")

	return strings.TrimSuffix(first, "\r") == marker
}

// sameText compares what GitHub has with what womm sent. GitHub does not say that it
// keeps line ends and the blanks at the end as they are. At the start there can be none,
// or womm would not find the marker again.
func sameText(one, other string) bool {
	plain := func(text string) string { return strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), " \t\n") }

	return plain(one) == plain(other)
}
