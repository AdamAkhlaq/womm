package doctor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/github"
)

// onlineLimit is for all that womm asks the GitHub CLI and GitHub, together.
const onlineLimit = 20 * time.Second

// limitOnline gives its context no cause of its own, because womm would then not notice
// that a request took too long.
func (o *Options) limitOnline(ctx context.Context) (context.Context, context.CancelFunc) {
	if o.limit != nil {
		return o.limit(ctx)
	}

	return context.WithTimeout(ctx, onlineLimit)
}

// findLogin makes a login, and findAccount a client, that nothing with more time may use
// later: each asks only once, and keeps an error that came from having no more time.
func (e *examination) findLogin(ctx context.Context) (string, error) {
	e.login = github.NewLogin(e.Environ)

	token, err := e.login.Token(ctx)

	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "", fmt.Errorf(`"gh auth token" gave no answer within the %d seconds that womm doctor takes for GitHub and its CLI. See whether it waits for an answer from you, such as in a window of the system's password store, or set WOMM_GITHUB_TOKEN`, int(onlineLimit.Seconds()))
	case err != nil:
		return "", &problemError{fmt.Errorf("%w.\nwomm needs a login to mark a commit. %s", err, unmarked)}
	}

	return fmt.Sprintf("a token from %s", token.Source()), nil
}

func (e *examination) findAccount(ctx context.Context) (string, error) {
	var err error

	// It makes no request yet, and refuses only a stand-in that may not be used.
	e.client, err = github.NewClient(e.login, e.Environ, e.Version)
	if err != nil {
		return "", &problemError{err}
	}

	if e.account, err = e.client.Account(ctx); err != nil {
		return "", refusal(err)
	}

	return accountText(e.account, e.client.Override())
}

func accountText(account, standIn string) (string, error) {
	if standIn != "" {
		return "", &noteError{fmt.Sprintf("%s, says the stand-in at %s. womm asks it and not GitHub, because WOMM_TEST_API_URL is set", account, standIn)}
	}

	return account, nil
}

func (e *examination) askForRepository(ctx context.Context) (string, error) {
	var err error

	e.known, err = e.client.Repository(ctx, e.repository)
	if err != nil {
		return "", refusal(err)
	}

	if named := e.repository.String(); !strings.EqualFold(named, e.known.String()) {
		text := fmt.Sprintf("%s is called %s by now, and womm posts there. Correct it in %s", named, e.known, e.known.Source)
		if e.known.Source == github.FromConfig {
			text += ", and commit it"
		}

		return "", &noteError{text}
	}

	return e.known.String(), nil
}

// judgePermission goes by what GitHub said about the repository. Only a post would show
// whether the token may do it, and womm doctor posts nothing, so this is never fine.
func (e *examination) judgePermission(context.Context) (string, error) {
	switch {
	case e.known.Archived:
		return "", &problemError{fmt.Errorf("%s is archived, so nothing in it can be changed and womm cannot mark its commits. Unarchive it on GitHub, or name another repository. %s", e.known, unmarked)}
	case e.known.Push == github.PushDenied:
		return "", &problemError{fmt.Errorf("%s may not push to %s, so womm cannot mark its commits. Ask for write access, or log in with another account. %s", e.account, e.known, unmarked)}
	case e.known.Push == github.PushAllowed:
		return "", &noteError{fmt.Sprintf("%s may push to %s. GitHub does not say whether the token may write commit statuses and pull requests, so check that if it is a fine-grained one", e.account, e.known)}
	}

	return "", fmt.Errorf("GitHub did not say whether %s may push to %s. womm needs that to mark a commit", e.account, e.known)
}

// refusal says that an error is a problem if GitHub refused what a run needs too. With
// any other, such as a lost connection, womm does not know.
func refusal(err error) error {
	if failure, ok := errors.AsType[*github.APIError](err); ok {
		switch failure.Reason {
		case github.BadToken, github.NotAllowed, github.NotFound:
			return &problemError{err}
		default:
		}
	}

	return err
}
