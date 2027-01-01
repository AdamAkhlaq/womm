package run

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/copyfiles"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

// tokenName stands for the GitHub token in what womm posts. No variable can have it.
const tokenName = "GitHub token"

// secretFiles returns the contents of the `copy` files by name. It is a function, so that
// nothing that prints a struct with one in it shows them.
type secretFiles func() map[string][]byte

func keepSecret(files []copyfiles.File) secretFiles {
	contents := make(map[string][]byte, len(files))
	for i := range files {
		contents[files[i].Path] = files[i].Content
	}

	return func() map[string][]byte { return contents }
}

// hidden returns what nobody may see in what womm posts about a run. It is a function for the
// same reason. It is nil if there is nothing to post.
type hidden func() clean.Private

// hide puts it together for the commands in one clean copy.
func (s *Subject) hide(made *prepared, env *runenv.Environment) hidden {
	private := clean.Private{CopyFiles: made.secrets(), Variables: map[string]string{}}

	for _, variable := range env.Inherited() {
		private.Variables[variable.Name] = variable.Value
	}

	// The storage has resolved the links in the path of the user's cache folder.
	path := made.folder.Path()
	private.CleanCopy = []string{path}

	if resolved, err := filepath.EvalSymlinks(s.cacheDir); err == nil {
		if inside, err := filepath.Rel(resolved, path); err == nil && filepath.IsLocal(inside) {
			private.CleanCopy = append(private.CleanCopy, filepath.Join(s.cacheDir, inside))
		}
	}

	if home := homeOf(s.environ); home != "" {
		private.Home = []string{home}

		if resolved, err := filepath.EvalSymlinks(home); err == nil {
			private.Home = append(private.Home, resolved)
		}
	}

	return func() clean.Private { return private }
}

// outputs returns what a record is to have of the output of an advisory check. It is a
// function for the same reason. Once womm is told to stop, it returns nothing and no error,
// because a stop does not wait until all is clean.
type outputs func(check runlog.Command) (*passes.Output, error)

// keepOutputs is for the commands in one clean copy. To make a cleaner can take a second, so
// that waits until a check needs it, and all checks share it.
func (s *Subject) keepOutputs(ctx context.Context, logs runlog.Run) outputs {
	private, newCleaner, stopNow := s.hidden, s.newCleaner, s.stopNow
	cleaner := sync.OnceValues(func() (*clean.Cleaner, []string) {
		all := private()
		// Whoever shows the output shortens these. Until then a secret can have one in it.
		all.Home = nil

		return newCleaner(all)
	})

	return func(check runlog.Command) (*passes.Output, error) {
		var output *passes.Output

		raw, earlier, logErr := logs.RawEnd(check)
		ready := make(chan error, 1)

		// It may go on after the run is over, so it uses only what is in memory.
		go func() {
			defer func() {
				if value := recover(); value != nil {
					ready <- fmt.Errorf("%s: %w", check, &schedule.PanicError{Task: "the cleaning of an output", Value: value, Stack: debug.Stack()})
				}
			}()

			known, unreadable := cleaner()
			output = keepEnd(known, unreadable, raw, earlier, logErr)
			ready <- nil
		}()

		select {
		case err := <-ready:
			return output, err
		case <-ctx.Done():
		case <-stopNow:
		}

		return nil, nil
	}
}

// keepEnd takes what clean.New and RawEnd returned.
func keepEnd(cleaner *clean.Cleaner, unreadable []string, raw []byte, earlier bool, logErr error) *passes.Output {
	switch {
	case len(unreadable) > 0:
		return passes.LeaveOut(passes.UnknownSecrets)
	case logErr != nil:
		return passes.LeaveOut(passes.NoLog)
	case len(raw) == 0 && earlier:
		return passes.LeaveOut(passes.LongLine)
	}

	output, err := cleaner.Clean(string(raw))
	if err != nil {
		return passes.LeaveOut(passes.TooHard)
	}

	return passes.KeepOutput(output, earlier)
}

// homeOf returns HOME, of which the last one counts, or nothing if it is no full path.
func homeOf(environ []string) string {
	home := ""

	for _, variable := range environ {
		if value, found := strings.CutPrefix(variable, "HOME="); found {
			home = value
		}
	}

	if !filepath.IsAbs(home) {
		return ""
	}

	return home
}

// Cleaner returns what makes the output of the last Test fit to be posted, and the names of
// the `copy` files in which it cannot know every secret. The token is that for GitHub, or
// empty. Call it after Test and before Release, which lets go of every secret, and never
// while a Test is going on.
//
// It is the only way to them from outside this package, and shows none itself.
func (s *Subject) Cleaner(token string) (cleaner *clean.Cleaner, unreadable []string, err error) {
	if s.hidden == nil {
		return nil, nil, errors.New("womm wanted to post the output of a run that has none or is over, so it left the output out. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues")
	}

	private := s.hidden()
	if token != "" {
		private.Variables = maps.Clone(private.Variables)
		private.Variables[tokenName] = token
	}

	cleaner, unreadable = clean.New(private)

	return cleaner, unreadable, nil
}
