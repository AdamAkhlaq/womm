package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AdamAkhlaq/womm/internal/config"
)

const (
	apiAddress = "https://api.github.com"
	apiVersion = "2022-11-28"

	// addressVariable is for womm's own tests.
	addressVariable = "WOMM_TEST_API_URL"

	// tryLimit is how long one request may take, and retryLimit is how long womm
	// goes on trying.
	tryLimit   = 15 * time.Second
	retryLimit = time.Minute

	mostRedirects = 3
	longestAnswer = 10 << 20

	// longestMessage is how many bytes womm keeps of what GitHub says about a refusal.
	longestMessage = 1000
	// pieceLength is how many characters of the token in a row are too many to show.
	pieceLength = 4
)

// OverrideError means that WOMM_TEST_API_URL is set where it may not be, or to
// something that it may not hold. The developer has to unset it.
type OverrideError struct {
	problem string
}

func (e *OverrideError) Error() string {
	return e.problem
}

// Client asks the GitHub API, and it asks the login for the token when it makes its
// first request. It may be used from several goroutines.
type Client struct {
	address  string
	override bool
	version  string
	login    *Login
	http     *http.Client

	now func() time.Time
	// wait returns early when the context ends.
	wait func(ctx context.Context, duration time.Duration)

	once       sync.Once
	account    account
	accountErr error
}

// NewClient returns a client for the GitHub API. The environment is womm's own,
// normally os.Environ(), and the version is that of the running womm. It makes no
// request. Every error is an *OverrideError.
func NewClient(login *Login, environ []string, version string) (*Client, error) {
	client := &Client{address: apiAddress, version: version, login: login, now: time.Now, wait: wait}
	proxy := http.ProxyFromEnvironment

	if value := lookUp(environ, addressVariable); value != "" {
		if config.IsRelease(version) {
			return nil, &OverrideError{addressVariable + " is set, and this womm is a release. Only a development build may send its requests anywhere but to GitHub. Unset it and run womm again"}
		}

		address, ok := loopback(value)
		if !ok {
			return nil, &OverrideError{addressVariable + " is not the address of a stand-in on this machine, such as http://127.0.0.1:8080. It is only for tests of womm itself. Unset it and run womm again"}
		}

		client.address, client.override, proxy = address, true, nil
	}

	// With GODEBUG=http2debug=2, Go prints the headers of HTTP/2, the token among them.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)

	client.http = &http.Client{
		// The checks can take minutes between two requests, and nobody would notice
		// that a connection from before them is dead.
		Transport:     &http.Transport{Proxy: quietProxy(proxy), Protocols: protocols, DisableKeepAlives: true},
		CheckRedirect: client.checkRedirect,
	}

	return client, nil
}

// Override returns the address of the stand-in that takes the place of GitHub, or
// nothing. A run that has one must say so before it posts anything.
func (c *Client) Override() string {
	if !c.override {
		return ""
	}

	return c.address
}

// loopback puts the address together again from what it read, so that nothing else
// in the text can lead a request elsewhere. It takes no name, because a name such as
// localhost can stand for any machine.
func loopback(text string) (address string, ok bool) {
	rest, ok := strings.CutPrefix(text, "http://")
	if !ok {
		return "", false
	}

	place, err := netip.ParseAddrPort(strings.TrimSuffix(rest, "/"))
	if err != nil || !place.Addr().IsLoopback() || place.Addr().Zone() != "" || place.Port() == 0 {
		return "", false
	}

	return "http://" + place.String(), true
}

var errProxy = errors.New("the address of the proxy in HTTPS_PROXY cannot be read. Correct it or unset it")

// quietProxy keeps the address of a proxy, which can hold a password, out of the
// error that Go makes for one that it cannot read.
func quietProxy(proxy func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	if proxy == nil {
		return nil
	}

	return func(request *http.Request) (*url.URL, error) {
		address, err := proxy(request)
		if err != nil {
			return nil, errProxy
		}

		return address, nil
	}
}

var errRedirect = errors.New("GitHub sent womm on to another place")

// checkRedirect keeps the token with the server that it is for.
func (c *Client) checkRedirect(request *http.Request, via []*http.Request) error {
	next := request.URL
	if next.Scheme+"://"+next.Host != c.address || next.User != nil || len(via) > mostRedirects {
		return errRedirect
	}

	return nil
}

func wait(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()

	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// accountPattern keeps what womm prints to a plain name.
var accountPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

// account is a GitHub account. Its name can change hands, and its id cannot.
type account struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
}

// Account returns the name of the account that the token belongs to. The first call
// asks GitHub and every later one gets the same answer, an error included.
func (c *Client) Account(ctx context.Context) (string, error) {
	own, err := c.ownAccount(ctx)

	return own.Login, err
}

func (c *Client) ownAccount(ctx context.Context) (account, error) {
	c.once.Do(func() { c.account, c.accountErr = c.askAccount(ctx) })

	return c.account, c.accountErr
}

func (c *Client) askAccount(ctx context.Context) (account, error) {
	var user account

	const problem = "could not find out which GitHub account the token belongs to"

	err := c.get(ctx, "/user", &user)
	if failure, ok := errors.AsType[*APIError](err); ok && failure.Reason == NotAllowed {
		return account{}, fmt.Errorf(`%s: %w. It has to be the token of a person, from "gh auth login" or a personal access token. The token that GitHub Actions gives a workflow is not`, problem, err)
	}

	if err != nil {
		return account{}, fmt.Errorf("%s: %w", problem, err)
	}

	if !accountPattern.MatchString(user.Login) || user.ID <= 0 {
		return account{}, fmt.Errorf("%s: %w", problem, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer has no name or no id of an account"})
	}

	return user, nil
}

// get reads something from GitHub into answer. It tries again for up to a minute
// when that can help. An error is an *APIError unless there is no token or the
// context ended.
func (c *Client) get(ctx context.Context, path string, answer any) error {
	end, err := c.retryEnd(ctx)
	if err != nil {
		return err
	}

	_, err = c.getPage(ctx, path, end, answer)

	return err
}

// retryEnd returns when womm stops trying: after a minute, without the time to get the
// token, or when the time of the caller is over. To wait beyond that would only hide why
// GitHub did not answer.
func (c *Client) retryEnd(ctx context.Context) (time.Time, error) {
	_, err := c.login.Token(ctx)

	end := c.now().Add(retryLimit)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(end) {
		end = deadline
	}

	return end, err
}

// getPage is get for a list, and says whether GitHub has another page of it. The time
// after which it does not try again is for all pages together.
func (c *Client) getPage(ctx context.Context, path string, end time.Time, answer any) (more bool, err error) {
	token, err := c.login.Token(ctx)
	if err != nil {
		return false, err
	}

	request := call{method: http.MethodGet, path: path, status: http.StatusOK}

	for pause := time.Second; ; pause *= 2 {
		if ctx.Err() != nil {
			return false, stopped(ctx)
		}

		content, more, failure := c.try(ctx, token, request, min(tryLimit, end.Sub(c.now())))

		switch {
		case ctx.Err() == nil:
		case failure != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
			// Nobody stopped womm, so what happened to the request matters too.
			return false, fmt.Errorf("%w. %w", failure, stopped(ctx))
		default:
			return false, stopped(ctx)
		}

		if failure == nil {
			if json.Unmarshal(content, answer) != nil {
				return false, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer is not what womm expects"}
			}

			return more, nil
		}

		if !failure.again {
			return false, failure
		}

		next := max(pause, failure.Until.Sub(c.now()))
		if !c.now().Add(next).Before(end) {
			return false, failure
		}

		// If the context ends meanwhile, there is no other try.
		c.wait(ctx, next)
	}
}

func stopped(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("womm had no more time to ask GitHub: %w", context.Cause(ctx))
	}

	return fmt.Errorf("womm was stopped while it asked GitHub: %w", context.Cause(ctx))
}

// call is one request, and status the only one that means that it went well.
type call struct {
	method, path string
	body         []byte
	status       int
}

// try makes one request.
func (c *Client) try(ctx context.Context, token Token, asked call, limit time.Duration) (content []byte, more bool, failure *APIError) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, asked.method, c.address+asked.path, bytes.NewReader(asked.body))
	if err != nil {
		return nil, false, unreachable(err)
	}

	request.Header.Set("Authorization", "Bearer "+token.Reveal())
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-Github-Api-Version", apiVersion)
	request.Header.Set("User-Agent", "womm/"+c.version)

	client := *c.http

	if asked.method != http.MethodGet {
		request.Header.Set("Content-Type", "application/json")

		// Go would send some of them again as a GET, which can go well without anything
		// having been written.
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}

	response, err := client.Do(request)
	if err != nil {
		return nil, false, unreachable(err)
	}
	defer response.Body.Close() //nolint:errcheck // It is only read.

	content, err = io.ReadAll(io.LimitReader(response.Body, longestAnswer+1))

	switch {
	case response.StatusCode != asked.status:
		return nil, false, c.refusal(response, content, token)
	case err != nil:
		return nil, false, unreachable(err)
	case len(content) > longestAnswer:
		return nil, false, &APIError{Reason: BadAnswer, Status: response.StatusCode, detail: "the answer is too long"}
	default:
		// The address of the next page is not used: womm counts the pages itself.
		more = strings.Contains(strings.Join(response.Header.Values("Link"), ","), `rel="next"`)

		return content, more, nil
	}
}

// refusal reads why GitHub did not do what it was asked.
func (c *Client) refusal(response *http.Response, content []byte, token Token) *APIError {
	var said struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}

	// Without a message, the status says enough.
	_ = json.Unmarshal(content, &said)

	status, header := response.StatusCode, response.Header
	failure := &APIError{Status: status, Source: token.Source()}
	texts := []string{said.Message}

	for _, one := range said.Errors {
		if one.Message != "" {
			texts = append(texts, one.Message)
		}
	}

	text := strings.Join(texts, ": ")

	// GitHub has no reason to repeat a token, and no part of it may be shown.
	if message := text[:min(len(text), longestMessage)]; !holdsPiece(message, token.Reveal()) {
		failure.Message = message
	}

	limited := status == http.StatusTooManyRequests ||
		status == http.StatusForbidden && (header.Get("Retry-After") != "" || header.Get("X-Ratelimit-Remaining") == "0" || strings.Contains(strings.ToLower(said.Message), "rate limit"))

	switch {
	case limited:
		failure.Reason = RateLimited
		failure.Until, failure.again = c.allowedAgain(header)
	case status == http.StatusUnauthorized:
		failure.Reason = BadToken
	case status == http.StatusForbidden:
		failure.Reason = NotAllowed
	case status == http.StatusNotFound, status == http.StatusGone:
		failure.Reason = NotFound
	case status == http.StatusUnprocessableEntity:
		failure.Reason = Refused
	case status >= http.StatusMultipleChoices && status < http.StatusBadRequest && status != http.StatusNotModified:
		failure.Reason, failure.detail = BadAnswer, errRedirect.Error()
	case status >= http.StatusInternalServerError:
		failure.Reason, failure.again = Unreachable, true
	default:
		failure.Reason = BadAnswer
	}

	return failure
}

// publicPrefixes are how GitHub's tokens begin, which is no secret.
var publicPrefixes = []string{"github_pat_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_"}

// holdsPiece reports whether a text holds a piece of the token, in capitals or not. A
// piece that lies wholly within a public prefix of the token does not count.
func holdsPiece(text, token string) bool {
	first := 0

	for _, prefix := range publicPrefixes {
		if strings.HasPrefix(token, prefix) {
			first = len(prefix) - pieceLength + 1
		}
	}

	text, token = strings.ToLower(text), strings.ToLower(token)
	if len(token) < pieceLength {
		return strings.Contains(text, token)
	}

	for end := first + pieceLength; end <= len(token); end++ {
		if strings.Contains(text, token[end-pieceLength:end]) {
			return true
		}
	}

	return false
}

// allowedAgain returns when GitHub takes requests again, and whether waiting for that
// can help. Its documentation asks for a minute when it does not say. A time that has
// passed or is more than a day away is not worth showing, so it returns none.
func (c *Client) allowedAgain(header http.Header) (until time.Time, soon bool) {
	now := c.now()
	until = now.Add(time.Minute)

	if seconds, err := strconv.ParseUint(header.Get("Retry-After"), 10, 31); err == nil {
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if seconds, err := strconv.ParseUint(header.Get("X-Ratelimit-Reset"), 10, 40); err == nil && header.Get("X-Ratelimit-Remaining") == "0" {
		until = time.Unix(int64(seconds), 0)
	}

	switch {
	case until.After(now.Add(24 * time.Hour)):
		return time.Time{}, false
	case !until.After(now):
		return time.Time{}, true
	default:
		return until, true
	}
}
