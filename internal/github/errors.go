package github

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"
)

// Reason is why GitHub did not do what womm asked.
type Reason string

const (
	// BadToken means that GitHub does not know the token, or no longer.
	BadToken Reason = "bad token"
	// NotAllowed means that the token may not do this.
	NotAllowed Reason = "not allowed"
	// NotFound means that there is no such thing, or none that the token may see.
	NotFound Reason = "not found"
	// Refused means that GitHub understood the request and does not do it.
	Refused Reason = "refused"
	// RateLimited means that GitHub takes no more requests for a while.
	RateLimited Reason = "rate limited"
	// Unreachable means that womm got no answer, or that GitHub has a fault.
	Unreachable Reason = "unreachable"
	// BadAnswer means that womm cannot use the answer.
	BadAnswer Reason = "bad answer"
)

// APIError means that a request to GitHub failed, after trying again where that
// could help. It never holds a piece of the token or a header of the answer.
type APIError struct {
	Reason Reason
	// Status is the HTTP status, or zero without an answer.
	Status int
	// Message is the start of what GitHub said, as it said it, or nothing if that held
	// a piece of the token. Error makes it safe to print.
	Message string
	// Source is where the token came from, if GitHub answered.
	Source TokenSource
	// Until is when GitHub takes requests again, for RateLimited. It is zero when
	// GitHub gave no time that can be right.
	Until time.Time

	// detail is womm's own word on what went wrong.
	detail string
	// again is set when another try can help.
	again bool
	// unsent is set when there never was a connection, so GitHub cannot have done anything.
	unsent bool
}

func (e *APIError) Error() string {
	var text string

	switch e.Reason {
	case BadToken:
		text = fmt.Sprintf("GitHub does not accept the token from %s. It may have expired or been withdrawn. ", e.Source)
		if e.Source == FromGh {
			text += `It is the one in GH_TOKEN or GITHUB_TOKEN if one of them is set, and otherwise the login that "gh auth login" stored. Renew that one, or set ` + tokenVariable
		} else {
			text += "Set it to one that works, or unset it to use the login of the GitHub CLI"
		}
	case NotAllowed:
		text = fmt.Sprintf("GitHub does not allow this with the token from %s", e.Source)
	case NotFound:
		text = "GitHub cannot find this, or the token may not see it"
	case Refused:
		text = "GitHub refused this"
	case RateLimited:
		text = "GitHub takes no more requests from this account "
		if e.Until.IsZero() {
			text += "for a while. Run womm again later"
		} else {
			text += "until " + e.Until.Format("15:04:05 on 2 January 2006 MST") + ". Run womm again after that"
		}
	case Unreachable:
		text = "GitHub could not be reached"
		if e.Status != 0 {
			text = "GitHub has a fault at the moment"
		}

		text += ". Try again later, and see https://www.githubstatus.com"
	default:
		text = "GitHub gave an answer that womm cannot use. Try again, and look for a newer womm if it stays like this"
	}

	if e.detail != "" {
		text += " (" + e.detail + ")"
	}

	if e.Status != 0 {
		text += fmt.Sprintf(" (HTTP status %d", e.Status)
		if e.Message != "" {
			text += fmt.Sprintf(", and GitHub said %.200q", e.Message)
		}

		text += ")"
	}

	return text
}

// unreachable explains an error from Go's HTTP client. It shows only the kinds that
// cannot hold a part of the answer or the password of a proxy.
func unreachable(err error) *APIError {
	failure := &APIError{Reason: Unreachable, again: true, detail: "the answer could not be read", unsent: neverConnected(err)}

	certificate, untrusted := errors.AsType[*tls.CertificateVerificationError](err)
	network, failed := errors.AsType[*net.OpError](err)

	switch {
	case errors.Is(err, errRedirect), badLocation(err):
		return &APIError{Reason: BadAnswer, detail: errRedirect.Error()}
	case errors.Is(err, errProxy):
		failure.again, failure.detail = false, errProxy.Error()
	case untrusted:
		failure.again, failure.detail = false, fmt.Sprintf("%q", certificate.Error())
	case errors.Is(err, context.DeadlineExceeded):
		failure.detail = "it took too long to answer"
	case failed:
		failure.detail = network.Error()
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		failure.detail = "the connection ended too early"
	}

	return failure
}

// neverConnected reports whether the connection to GitHub, or to the proxy on the way
// there, was never made. It says no whenever that is not sure. For a proxy, Go also calls
// what goes wrong after the connection "proxyconnect", and only a dial inside of it counts.
// womm keeps no connection, so Go never sends a request again on a new one.
func neverConnected(err error) bool {
	failure, ok := errors.AsType[*net.OpError](err)
	if ok && failure.Op == "proxyconnect" {
		failure, ok = failure.Err.(*net.OpError) //nolint:errorlint // Deeper inside, it could be of something else.
	}

	return ok && failure.Op == "dial"
}

// badLocation reports whether Go could not read where GitHub sent womm on to. Go has
// no type for this error, and never asks checkRedirect about it.
func badLocation(err error) bool {
	failure, ok := errors.AsType[*url.Error](err)

	return ok && strings.HasPrefix(failure.Err.Error(), "failed to parse Location header")
}
