package github

import (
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
	account    string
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

	client.http = &http.Client{
		Transport:     &http.Transport{Proxy: quietProxy(proxy)},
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

// Account returns the name of the account that the token belongs to. The first call
// asks GitHub and every later one gets the same answer, an error included.
func (c *Client) Account(ctx context.Context) (string, error) {
	c.once.Do(func() { c.account, c.accountErr = c.askAccount(ctx) })

	return c.account, c.accountErr
}

func (c *Client) askAccount(ctx context.Context) (string, error) {
	var user struct {
		Login string `json:"login"`
	}

	const problem = "could not find out which GitHub account the token belongs to"

	err := c.get(ctx, "/user", &user)
	if failure, ok := errors.AsType[*APIError](err); ok && failure.Reason == NotAllowed {
		return "", fmt.Errorf(`%s: %w. It has to be the token of a person, from "gh auth login" or a personal access token. The token that GitHub Actions gives a workflow is not`, problem, err)
	}

	if err != nil {
		return "", fmt.Errorf("%s: %w", problem, err)
	}

	if !accountPattern.MatchString(user.Login) {
		return "", fmt.Errorf("%s: %w", problem, &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer has no name of an account"})
	}

	return user.Login, nil
}

// get reads something from GitHub into answer. It tries again for up to a minute
// when that can help. An error is an *APIError unless there is no token or the
// context ended.
func (c *Client) get(ctx context.Context, path string, answer any) error {
	token, err := c.login.Token(ctx)
	if err != nil {
		return err
	}

	end := c.now().Add(retryLimit)

	for pause := time.Second; ; pause *= 2 {
		content, failure := c.try(ctx, token, path, min(tryLimit, end.Sub(c.now())))

		if ctx.Err() != nil {
			return fmt.Errorf("womm was stopped while it asked GitHub: %w", context.Cause(ctx))
		}

		if failure == nil {
			if json.Unmarshal(content, answer) != nil {
				return &APIError{Reason: BadAnswer, Status: http.StatusOK, detail: "the answer is not what womm expects"}
			}

			return nil
		}

		if !failure.again {
			return failure
		}

		next := max(pause, failure.Until.Sub(c.now()))
		if !c.now().Add(next).Before(end) {
			return failure
		}

		// If the context ends meanwhile, the next try fails before it sends anything.
		c.wait(ctx, next)
	}
}

// try makes one request.
func (c *Client) try(ctx context.Context, token Token, path string, limit time.Duration) ([]byte, *APIError) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.address+path, http.NoBody)
	if err != nil {
		return nil, unreachable(err)
	}

	request.Header.Set("Authorization", "Bearer "+token.Reveal())
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-Github-Api-Version", apiVersion)
	request.Header.Set("User-Agent", "womm/"+c.version)

	response, err := c.http.Do(request)
	if err != nil {
		return nil, unreachable(err)
	}
	defer response.Body.Close() //nolint:errcheck // It is only read.

	content, err := io.ReadAll(io.LimitReader(response.Body, longestAnswer+1))

	switch {
	case response.StatusCode != http.StatusOK:
		return nil, c.refusal(response, content, token)
	case err != nil:
		return nil, unreachable(err)
	case len(content) > longestAnswer:
		return nil, &APIError{Reason: BadAnswer, Status: response.StatusCode, detail: "the answer is too long"}
	default:
		return content, nil
	}
}

// refusal reads why GitHub did not do what it was asked.
func (c *Client) refusal(response *http.Response, content []byte, token Token) *APIError {
	var said struct {
		Message string `json:"message"`
	}

	// Without a message, the status says enough.
	_ = json.Unmarshal(content, &said)

	status, header := response.StatusCode, response.Header
	failure := &APIError{
		Status: status,
		Source: token.Source(),
		// GitHub has no reason to repeat a token, and it must never be shown.
		Message: strings.ReplaceAll(said.Message, token.Reveal(), "***"),
	}

	limited := status == http.StatusTooManyRequests ||
		status == http.StatusForbidden && (header.Get("Retry-After") != "" || header.Get("X-Ratelimit-Remaining") == "0" || strings.Contains(strings.ToLower(said.Message), "rate limit"))

	switch {
	case limited:
		failure.Reason, failure.again, failure.Until = RateLimited, true, c.allowedAgain(header)
	case status == http.StatusUnauthorized:
		failure.Reason = BadToken
	case status == http.StatusForbidden:
		failure.Reason = NotAllowed
	case status == http.StatusNotFound:
		failure.Reason = NotFound
	case status >= http.StatusInternalServerError:
		failure.Reason, failure.again = Unreachable, true
	default:
		failure.Reason = BadAnswer
	}

	return failure
}

// allowedAgain returns when GitHub takes requests again. Its documentation asks for
// a minute when it does not say.
func (c *Client) allowedAgain(header http.Header) time.Time {
	if seconds, err := strconv.ParseUint(header.Get("Retry-After"), 10, 31); err == nil {
		return c.now().Add(time.Duration(seconds) * time.Second)
	}

	if seconds, err := strconv.ParseUint(header.Get("X-Ratelimit-Reset"), 10, 40); err == nil && header.Get("X-Ratelimit-Remaining") == "0" {
		return time.Unix(int64(seconds), 0)
	}

	return c.now().Add(time.Minute)
}
