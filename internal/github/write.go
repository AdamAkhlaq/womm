package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// ErrMaybeDone means that an answer to a request that writes was lost or says something
// else than it should, so nobody but GitHub knows whether it was carried out.
var ErrMaybeDone = errors.New("GitHub may have done it all the same, so look there")

// write is a request that changes something on GitHub.
type write struct {
	method, path string
	content      any
	// status is the only one that means that it was carried out.
	status int
	// before is asked before every try, and its error ends the write.
	before func(ctx context.Context) error
	// proof reports whether an answer says that GitHub did what it was asked.
	proof func(answer []byte) bool
	// look is asked before every other try, and its error ends the write. It may go on
	// until a time.
	look func(ctx context.Context, end time.Time) error
	// end is when it does not begin another try, or zero for a minute after the first.
	end time.Time
	// onceMore ends it with the first try that was sent after a lost answer, because each of
	// them can leave something behind.
	onceMore bool
}

// write sends a request that writes, until its end, and returns no error only with
// an answer that is a proof. An error is an *APIError unless there is no token, the
// context ended, or before or look said no, and also an ErrMaybeDone if GitHub may have
// done it.
func (c *Client) write(ctx context.Context, what *write) error {
	token, err := c.login.Token(ctx)
	if err != nil {
		return err
	}

	body, err := json.Marshal(what.content)
	if err != nil {
		return fmt.Errorf("womm has a fault: %w", err)
	}

	request := call{method: what.method, path: what.path, body: body, status: what.status}
	end, lost := what.end, false

	// Once an answer was lost, no error is sure any more: GitHub can be late to list what
	// it has carried out.
	fail := func(err error) error {
		if lost {
			return fmt.Errorf("%w. %w", err, ErrMaybeDone)
		}

		return err
	}

	for pause := time.Second; ; pause *= 2 {
		if err := what.before(ctx); err != nil {
			return fail(err)
		}

		if ctx.Err() != nil {
			return fail(stopped(ctx))
		}

		if end.IsZero() {
			end = c.now().Add(retryLimit)
		}

		// To break off a request that GitHub may already carry out would only lose its
		// answer, so it gets its whole time, also when womm is to stop.
		answer, _, failure := c.try(context.WithoutCancel(ctx), token, request, tryLimit)
		if failure == nil && what.proof(answer) {
			return nil
		}

		if failure == nil {
			failure = &APIError{Reason: BadAnswer, Status: what.status, detail: "the answer does not say that it was done"}
		}

		last := lost && what.onceMore && !failure.unsent
		lost = lost || failure.again && failure.Reason == Unreachable && !failure.unsent || failure.Status/100 == http.StatusOK/100

		next := max(pause, failure.Until.Sub(c.now()))
		if last || !failure.again || !c.now().Add(next).Before(end) {
			return fail(failure)
		}

		c.wait(ctx, next)

		if err := what.look(ctx, end); err != nil {
			return fail(err)
		}
	}
}
