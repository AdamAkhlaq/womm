package snapshot

import (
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

// Base is the tip of a base branch. The store can read the commit.
type Base struct {
	// Commit is the full hash of the commit.
	Commit string
	// Stale is why the branch could not be fetched, in words that can be printed.
	// The commit is then the tip as the project itself last fetched it. It is nil
	// when the commit has just come from origin.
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

	limited, cancel := context.WithTimeoutCause(ctx, s.fetchLimit, fmt.Errorf("%w %s", errTooSlow, s.fetchLimit))
	defer cancel()

	last := s.projectCommit(ctx, "refs/remotes/origin/"+name)

	commit, err := s.fetch(limited, name, last)
	if err == nil {
		return Base{Commit: commit}, nil
	}

	if ctx.Err() != nil {
		return Base{}, fmt.Errorf("fetching the base %q was stopped before it finished: %w", name, context.Cause(ctx))
	}

	if errors.Is(err, ErrNoSuchBranch) {
		return Base{}, err
	}

	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.Stderr != "" {
		err = fmt.Errorf("git printed: %s", failure.Stderr)
	}

	if limited.Err() != nil {
		err = context.Cause(limited)
	}

	if last == "" {
		return Base{}, fmt.Errorf("%q: %w\nThe fetch failed because %w", name, ErrNoBase, err)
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
func (s *Store) fetch(ctx context.Context, name, last string) (string, error) {
	if _, found, err := s.project.OriginURL(ctx); err != nil {
		return "", err
	} else if !found {
		return "", errNoOrigin
	}

	store, err := s.reachingOrigin(ctx)
	if err != nil {
		return "", err
	}

	s.forgetPruned(ctx)

	// Each run fetches to a name of its own, so two at once cannot get in each
	// other's way, or read each other's answer.
	fetched := newRefs + rand.Text()

	// Relative paths in the address and the settings start from the project.
	_, err = store.Run(ctx, &git.Command{Dir: s.project.Root, Network: true, Args: []string{
		"-c", "core.alternateRefsCommand=" + naming(last, s.projectCommit(ctx, "HEAD")),
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--no-write-commit-graph",
		"origin", branchPrefix + name + ":" + fetched,
	}})
	if err != nil {
		if s.isGone(ctx, store, name) {
			return "", fmt.Errorf("%q: %w", name, ErrNoSuchBranch)
		}

		return "", err
	}

	output, err := s.Run(ctx, &git.Command{Args: []string{"rev-parse", "--verify", fetched + "^{commit}"}})
	if err != nil {
		return "", errNothingFetched
	}

	commit := strings.TrimSpace(string(output))

	// If this fails, as when another run holds the lock, the objects are kept by
	// the first name instead.
	_, _ = s.Run(ctx, &git.Command{Args: []string{"update-ref", "--stdin"}, Stdin: fmt.Appendf(nil,
		"update %s%x %s\ndelete %s\n", baseRefs, sha256.Sum256([]byte(name)), commit, fetched)})

	return commit, nil
}

// isGone reports whether origin answers and does not have the branch. Git gives
// a fetch that fails for this the same exit code as any other.
func (s *Store) isGone(ctx context.Context, store *git.Repository, name string) bool {
	output, err := store.Run(ctx, &git.Command{Dir: s.project.Root, Network: true, Args: []string{"ls-remote", "origin", branchPrefix + name}})

	return err == nil && !strings.Contains(string(output), "\t"+branchPrefix+name+"\n")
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

// forgetPruned removes the store's references to commits that are no longer
// there. A commit that the project already had when it was fetched is only in
// the project, which can prune it, and no fetch succeeds after that. Nothing is
// lost if this fails, because git then says why the fetch does.
func (s *Store) forgetPruned(ctx context.Context) {
	names, _ := s.Run(ctx, &git.Command{Args: []string{"for-each-ref", "--format=%(objectname) %(refname)", "refs/womm/"}})

	found, err := s.Run(ctx, &git.Command{Args: []string{"cat-file", "--batch-check=%(objecttype) %(rest)"}, Stdin: names})
	if err != nil {
		return
	}

	var gone strings.Builder

	for line := range strings.Lines(string(names)) {
		_, reference, _ := strings.Cut(line, " ")
		if !strings.Contains(string(found), "commit "+reference) {
			gone.WriteString("delete " + reference)
		}
	}

	if gone.Len() > 0 {
		_, _ = s.Run(ctx, &git.Command{Args: []string{"update-ref", "--stdin"}, Stdin: []byte(gone.String())})
	}
}
