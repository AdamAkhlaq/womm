package snapshot

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	// fetchLimit is how long a fetch may take altogether. The decision note on
	// fetching the base gives the reason.
	fetchLimit = time.Minute

	branchPrefix = "refs/heads/"
	// newRefs holds what one run has just fetched, and baseRefs the last commit
	// that any run fetched of each base.
	newRefs  = "refs/womm/fetch/"
	baseRefs = "refs/womm/base/"
)

// Base is the tip of a base branch.
type Base struct {
	// Commit is the full hash of the commit.
	Commit string
	// Stale is why the branch could not be fetched, in words that can be printed.
	// The commit is then the tip as the project itself last fetched it, and a
	// project that is a partial clone may lack some of its files. It is nil when
	// the commit has just come from origin and the store has all of its files.
	Stale error
}

// FetchBase returns the tip of a branch of the project's origin. It fetches the
// branch into the store, and falls back on what the project last fetched when it
// cannot. It never asks for a password and gives up after a minute.
//
// It returns ErrNotBranchName, ErrNoSuchBranch when origin answers and does not
// have the branch, ErrNoBase when the fetch failed and the project has not
// fetched the branch either, and the context's cause when the context ends.
func (s *Store) FetchBase(ctx context.Context, name string) (Base, error) {
	if err := s.checkBranchName(ctx, name); err != nil {
		return Base{}, err
	}

	limited, cancel := context.WithTimeoutCause(ctx, s.fetchLimit, fmt.Errorf(
		"origin did not send everything within %s. Run `git fetch origin` in the project, which has no such limit, and try again", s.fetchLimit))
	defer cancel()

	last := s.projectCommit(ctx, "refs/remotes/origin/"+name)

	var commit string

	settings, err := s.originSettings(ctx)
	if err == nil {
		commit, err = s.fetch(limited, name, last, settings)
	}

	switch {
	case err == nil:
		return Base{Commit: commit}, nil
	case ctx.Err() != nil:
		return Base{}, fmt.Errorf("fetching the base %q was stopped before it finished: %w", name, context.Cause(ctx))
	case errors.Is(err, ErrNoSuchBranch):
		return Base{}, err
	case limited.Err() != nil:
		err = context.Cause(limited)
	default:
		err = explain(err, settings)
	}

	if last == "" {
		return Base{}, fmt.Errorf("%q: %w\nThe fetch failed: %w", name, ErrNoBase, err)
	}

	return Base{Commit: last, Stale: err}, nil
}

func (s *Store) checkBranchName(ctx context.Context, name string) error {
	refused := fmt.Errorf("%q: %w", name, ErrNotBranchName)

	// Git lets a reference end in these, but a branch is not called so, and most
	// of them mean something else.
	if name == "HEAD" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "refs/") || s.isFullHash(name) ||
		strings.ContainsRune(name, 0) {
		return refused
	}

	_, err := s.Run(ctx, &git.Command{Args: []string{"check-ref-format", branchPrefix + name}})
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == 1 {
		return refused
	}

	return err
}

// projectCommit returns the commit that a name in the project leads to, or
// nothing when there is no such name or git cannot read it.
func (s *Store) projectCommit(ctx context.Context, name string) string {
	output, err := s.project.Run(ctx, &git.Command{Args: []string{"rev-parse", "--verify", "--quiet", name + "^{commit}"}})
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(output))
}

// fetch brings the tip of a branch into the store and returns its commit. The
// last one is what the project has of the branch, if anything.
func (s *Store) fetch(ctx context.Context, name, last string, settings []setting) (string, error) {
	if _, found, err := s.project.OriginURL(ctx); err != nil {
		return "", err
	} else if !found {
		return "", errNoOrigin
	}

	s.removeBroken()

	pruned, err := s.pruned(ctx)
	if err != nil {
		return "", err
	}

	s.forget(ctx, pruned)

	// Each run fetches to a name of its own, so two at once cannot get in each
	// other's way, or read each other's answer.
	fetched := newRefs + rand.Text()

	args := []string{
		"-c", "core.alternateRefsCommand=" + naming(last, s.projectCommit(ctx, "HEAD")),
		"fetch", "--quiet", "--refmap=", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
		"origin", branchPrefix + name + ":" + fetched,
	}

	// When there is no such branch, git also looks for the whole name in these
	// places, and would take a tag that is called refs/heads/main.
	for _, place := range []string{"refs/", "tags/", "heads/refs/", "remotes/"} {
		args = append(args, "^refs/"+place+"*")
	}

	_, err = s.atOrigin(ctx, settings, args...)

	commit, resolveErr := s.Run(ctx, &git.Command{Args: []string{"rev-parse", "--verify", fetched + "^{commit}"}})
	if err != nil || resolveErr != nil {
		return "", s.explainFetch(ctx, name, settings, cmp.Or(err, errNothingFetched))
	}

	tip := strings.TrimSpace(string(commit))

	if err := s.checkComplete(ctx, tip); err != nil {
		// What the store has makes git take the rest to be there too. Without any
		// reference the next fetch asks for it.
		all, _ := s.references(ctx, baseRefs)
		s.forget(ctx, append(all, reference{name: fetched, commit: tip}))

		if errors.Is(err, ErrIncompleteCommit) {
			return "", errIncompleteTip
		}

		return "", fmt.Errorf("%w. %s", err, s.removalAdvice())
	}

	// If this fails, as when another run holds the lock, the objects are kept by
	// the first name instead.
	_, _ = s.Run(ctx, &git.Command{Args: []string{"update-ref", "--stdin"}, Stdin: fmt.Appendf(nil,
		"update %s%x %s\ndelete %s\n", baseRefs, sha256.Sum256([]byte(name)), tip, fetched)})

	return tip, nil
}

// explainFetch asks origin what it has, because git ends a fetch of a branch
// that is not there with the same exit code as any other failure.
func (s *Store) explainFetch(ctx context.Context, name string, settings []setting, err error) error {
	output, askErr := s.atOrigin(ctx, settings, "ls-remote", "origin", branchPrefix+name)

	switch {
	case askErr != nil:
		return err
	case !strings.Contains(string(output), "\t"+branchPrefix+name+"\n"):
		return fmt.Errorf("%q: %w", name, ErrNoSuchBranch)
	case errors.Is(err, errNothingFetched):
		return err
	default:
		return fmt.Errorf("%w\nOrigin answers and has the branch. %s", explain(err, settings), s.removalAdvice())
	}
}

func (s *Store) removalAdvice() string {
	return fmt.Sprintf("Run `git fetch origin` in the project. If that works and this stays, womm's own storage is damaged: when no womm is running, remove %q, and womm will make a new one", s.repository.GitDir)
}

// naming returns the command that tells git which of the project's commits it
// has, so that it does not download them again. Left to itself, git would run
// in the project to list every reference there.
func naming(commits ...string) string {
	known := strings.TrimSpace(strings.Join(commits, " "))
	if known == "" {
		return "true"
	}

	// Git adds the path of the project, which the comment sign takes away.
	return `printf '%s\n' ` + known + " #"
}
