package snapshot

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// Kind says how a snapshot was made. The zero value is no kind.
type Kind string

// Exact is a commit of the project, exactly as it is. A result can mark a commit
// only if it comes from a snapshot of this kind, and then only the snapshot's
// own Commit.
const Exact Kind = "exact"

// Snapshot is what a run tests. When it was taken, every folder in it could be
// read through the store and every file was there. Whether a file is damaged is
// not known until it is read.
type Snapshot struct {
	Kind Kind
	// Commit is the full hash of the commit to check out.
	Commit string
	// Tree is the full hash of the commit's top folder.
	Tree string
}

// Exact returns the snapshot of one commit of the project, named by its full
// hash. It returns ErrNotFullHash, ErrUnknownCommit, ErrNotCommit,
// ErrIncompleteCommit when the project lacks some of the commit's files, or
// ErrUnreadable when git reports a problem with the project's objects.
func (s *Store) Exact(ctx context.Context, commit string) (Snapshot, error) {
	if err := s.checkHash(commit); err != nil {
		return Snapshot{}, err
	}

	found, err := s.Run(ctx, &git.Command{Args: []string{"cat-file", "--batch-check=%(objecttype)"}, Stdin: []byte(commit + "\n")})
	if err != nil {
		return Snapshot{}, err
	}

	switch strings.TrimSpace(string(found)) {
	case "commit":
	case commit + " missing":
		return Snapshot{}, s.explainMissing(ctx, commit, fmt.Errorf("%s: %w", commit, ErrUnknownCommit))
	default:
		return Snapshot{}, fmt.Errorf("%s: %w", commit, ErrNotCommit)
	}

	if completeErr := s.checkComplete(ctx, commit); completeErr != nil {
		return Snapshot{}, completeErr
	}

	tree, err := s.Run(ctx, &git.Command{Args: []string{"rev-parse", "--verify", commit + "^{tree}"}})
	if err != nil {
		return Snapshot{}, err
	}

	return Snapshot{Kind: Exact, Commit: commit, Tree: strings.TrimSpace(string(tree))}, nil
}

// checkComplete makes sure that every folder of a commit can be read and that
// every file is there. It does not read the files.
func (s *Store) checkComplete(ctx context.Context, commit string) error {
	// This prints only the objects that are missing, each after a question mark.
	missing, err := s.Run(ctx, &git.Command{Args: []string{"rev-list", "--objects", "--no-walk", "--quiet", "--missing=print", commit}})
	if err != nil {
		return unreadable(commit, err)
	}

	if first, _, found := strings.Cut(string(missing), "\n"); found {
		return s.explainMissing(ctx, strings.TrimPrefix(first, "?"),
			fmt.Errorf("commit %s lacks %d files or folders: %w", commit, strings.Count(string(missing), "\n"), ErrIncompleteCommit))
	}

	// Where the file of a folder's object is empty, rev-list leaves out all that
	// the folder holds and still succeeds. This fails.
	if _, err := s.Tree(ctx, commit); err != nil {
		return unreadable(commit, err)
	}

	return nil
}

// explainMissing returns the given error for an object that git did not find,
// or git's own reason if it has one: the object is there but damaged, or git
// did not look in every place that the project borrows from.
func (s *Store) explainMissing(ctx context.Context, object string, missing error) error {
	// This looks no further than whether there is such an object, and is silent
	// if there is none.
	_, err := s.Run(ctx, &git.Command{Args: []string{"cat-file", "-e", object}})
	if err == nil {
		_, err = s.Run(ctx, &git.Command{Args: []string{"cat-file", "-t", object}})
	}

	if failure, ok := errors.AsType[*git.CommandError](err); err == nil || (ok && failure.Stderr == "") {
		return missing
	}

	return unreadable(object, err)
}

func unreadable(object string, err error) error {
	if failure, ok := errors.AsType[*git.CommandError](err); ok {
		return fmt.Errorf("%s: git printed: %s\n%w", object, failure.Stderr, ErrUnreadable)
	}

	return err
}
