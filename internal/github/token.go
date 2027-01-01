package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// ghLimit leaves time to answer a system that asks whether gh may read its
	// password store.
	ghLimit = time.Minute
	// outputDelay is how long to wait for the end of gh's output once gh has ended,
	// because something it left behind can hold the output open.
	outputDelay = 2 * time.Second

	// longestToken is far above any token of GitHub's.
	longestToken = 4096

	loginAdvice   = `Run "gh auth login" or set ` + tokenVariable
	waitingAdvice = "See whether it waits for an answer from you, such as in a window of the system's password store, or set " + tokenVariable
)

var errTooLong = errors.New("the GitHub CLI took too long")

// Token is a token for the GitHub API. Printing or encoding one shows nothing of
// it.
type Token struct {
	// Nothing that prints a value by looking inside it calls a function.
	reveal func() string
	source TokenSource
}

// TokenSource is the place that a token came from, worded for a person.
type TokenSource string

// The places in the order in which they count.
const (
	FromTokenVariable TokenSource = tokenVariable
	FromGh            TokenSource = "the GitHub CLI"
)

// Source returns the place that the token came from.
func (t Token) Source() TokenSource {
	return t.source
}

// Reveal returns the token itself, for the header of a request to the GitHub API, for
// what takes it out of the output that womm posts, and for nothing else. It is empty
// for a Token that did not come from a Login.
func (t Token) Reveal() string {
	if t.reveal == nil {
		return ""
	}

	return t.reveal()
}

// Format keeps the token out of every message that it is printed in.
func (Token) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "github.Token")
}

// Login gives the developer's token. It may be used from several goroutines.
type Login struct {
	// read holds the environment, which can hold tokens, out of sight.
	read func(ctx context.Context) (Token, error)

	once  sync.Once
	token Token
	err   error
}

// NewLogin returns the login in environ, which is womm's own environment, normally
// os.Environ(). It reads nothing yet.
func NewLogin(environ []string) *Login {
	return newLogin(environ, ghLimit)
}

func newLogin(environ []string, limit time.Duration) *Login {
	environ = slices.Clone(environ)

	return &Login{read: func(ctx context.Context) (Token, error) {
		if value := lookUp(environ, tokenVariable); value != "" {
			if !isToken(value) {
				return Token{}, errors.New(tokenVariable + " does not hold a token: it has a space, a line break or another character that no token has, or it is too long. Set it to the token alone")
			}

			return newToken(FromTokenVariable, value), nil
		}

		return askGh(ctx, environ, limit)
	}}
}

// Token returns WOMM_GITHUB_TOKEN if it is set and not empty, otherwise the token
// that the GitHub CLI has for github.com. The first call reads it and every later
// one gets the same answer, an error included. So the context of the first caller
// decides for all of them. The first call can take about a minute and 2 seconds, and
// the others wait for it.
func (l *Login) Token(ctx context.Context) (Token, error) {
	l.once.Do(func() { l.token, l.err = l.read(ctx) })

	return l.token, l.err
}

func newToken(source TokenSource, value string) Token {
	return Token{reveal: func() string { return value }, source: source}
}

// isToken judges a text that is not empty, and accepts what can stand in the
// header of a request. GitHub may change the form of its tokens, so it asks for no
// more.
func isToken(text string) bool {
	return len(text) <= longestToken &&
		!strings.ContainsFunc(text, func(r rune) bool { return r <= ' ' || r > '~' })
}

// askGh leaves everything that gh printed out of its errors.
func askGh(ctx context.Context, environ []string, limit time.Duration) (Token, error) {
	program := findGh(environ)
	if program == "" {
		return Token{}, errors.New(`womm needs a GitHub login, and the GitHub CLI (gh) is not installed or not on PATH. Install it from https://cli.github.com and run "gh auth login", or set ` + tokenVariable)
	}

	limited, cancel := context.WithTimeoutCause(ctx, limit, errTooLong)
	defer cancel()

	var printed answer

	cmd := exec.CommandContext(limited, program, "auth", "token", "--hostname", host) //nolint:gosec // The program is gh, and no shell reads the arguments.
	// No file of the project may choose the gh that a version manager starts.
	cmd.Dir = "/"
	cmd.Env = append(slices.Clone(environ), "PWD=/", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	cmd.Stdout = &printed
	cmd.WaitDelay = outputDelay
	// A session of its own has no terminal to ask on, and is a group that can be
	// stopped as a whole.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		// Once gh has been waited for, its number can belong to another program.
		if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
			return err
		}

		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}

	err := cmd.Run()

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Token{}, fmt.Errorf(`"gh auth token" gave no answer in the time that womm had for it: %w. %s`, context.Cause(ctx), waitingAdvice)
	}

	if ctx.Err() != nil {
		return Token{}, fmt.Errorf("womm was stopped while it asked the GitHub CLI for a token: %w", context.Cause(ctx))
	}

	// What still holds the output open is not gh, which has given its answer.
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}

	exit, exited := errors.AsType[*exec.ExitError](err)

	switch {
	case err != nil && limited.Err() != nil:
		return Token{}, fmt.Errorf(`%w: "gh auth token" gave no answer within %s. %s`, errTooLong, limit, waitingAdvice)
	case exited:
		return Token{}, fmt.Errorf(`the GitHub CLI gave no token for %s (%w), so it is probably not logged in. %s. If "gh auth status" says that you are logged in, gh is too old to give its token: update it`, host, exit, loginAdvice)
	case err != nil:
		return Token{}, fmt.Errorf("could not start the GitHub CLI. Check that %q is an ordinary gh, or set %s: %w", program, tokenVariable, err)
	}

	token := strings.TrimSuffix(string(printed), "\n")

	switch {
	case token == "":
		return Token{}, errors.New(`"gh auth token" printed nothing. ` + loginAdvice)
	case !isToken(token):
		return Token{}, fmt.Errorf(`"gh auth token" printed something that is not a token. Check that %q is an ordinary gh, or set %s`, program, tokenVariable)
	default:
		return newToken(FromGh, token), nil
	}
}

// findGh returns the gh on the PATH in environ, or nothing.
func findGh(environ []string) string {
	for _, folder := range filepath.SplitList(lookUp(environ, "PATH")) {
		// A relative entry could find a program inside the project.
		if !filepath.IsAbs(folder) {
			continue
		}

		if path, err := exec.LookPath(filepath.Join(folder, "gh")); err == nil {
			return path
		}
	}

	return ""
}

// answer keeps the start of what gh prints, which is enough to see that it is too
// long for a token.
type answer []byte

func (a *answer) Write(printed []byte) (int, error) {
	const most = longestToken + 2

	*a = append(*a, printed[:min(len(printed), most-len(*a))]...)

	return len(printed), nil
}
