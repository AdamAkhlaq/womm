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
	// look finds out whether a try was carried out although its answer was lost. It may
	// go on until a time.
	look func(ctx context.Context, end time.Time) (done bool, err error)
}

// write sends a request that writes, for up to a minute. After a lost
// answer it looks before it sends it again. An error is an *APIError unless there is no token, the context
// ended or before said no, and also an ErrMaybeDone if GitHub may have done it.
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
	end := c.now().Add(retryLimit)

	lost := false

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

		// To break off a request that GitHub may already carry out would only lose its
		// answer, so it gets its whole time, also when womm is to stop.
		answer, _, failure := c.try(context.WithoutCancel(ctx), token, request, tryLimit)
		if failure == nil && what.proof(answer) {
			return nil
		}

		if failure == nil {
			failure = &APIError{Reason: BadAnswer, Status: what.status, detail: "the answer does not say that it was done"}
		}

		unanswered := failure.again && failure.Reason == Unreachable
		lost = lost || unanswered || failure.Status/100 == http.StatusOK/100

		next := max(pause, failure.Until.Sub(c.now()))
		if !failure.again || !c.now().Add(next).Before(end) {
			return fail(failure)
		}

		c.wait(ctx, next)

		if !unanswered {
			continue
		}

		if done, err := what.look(ctx, end); err != nil {
			return fail(err)
		} else if done {
			return nil
		}
	}
}
