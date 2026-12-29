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
// read through the store and every file was there. The content of files was not
// read. Git refuses a file that is cut short, has a changed bit or is of the
// wrong type only when it reads it. It does not notice an object that is intact
// but holds other content than its name says, neither here nor in a checkout.
type Snapshot struct {
	Kind Kind
	// Commit is the full hash of the commit to check out.
	Commit string
	// Tree is the full hash of the commit's top folder.
	Tree string
	// Base is the full hash of the base commit that Merge was given. The others
	// leave it empty.
	Base string
	// OwnFiles is true when the files are exactly those of the commit that Exact,
	// Merge or WorkInProgress was given. It is for telling the user. Whatever marks a commit must
	// compare the trees itself and not trust this.
	OwnFiles bool
}

// Exact returns the snapshot of one commit of the project, named by its full
// hash. It returns ErrNotFullHash, ErrUnknownCommit, ErrNotCommit,
// ErrIncompleteCommit when the project lacks some of the commit's files, or
// ErrUnreadable when some of it is damaged.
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
		return Snapshot{}, s.explainMissing(ctx, commit, commit, fmt.Errorf("%s: %w", commit, ErrUnknownCommit))
	default:
		return Snapshot{}, fmt.Errorf("%s: %w", commit, ErrNotCommit)
	}

	if completeErr := s.checkComplete(ctx, commit); completeErr != nil {
		return Snapshot{}, completeErr
	}

	output, err := s.Run(ctx, &git.Command{Args: []string{"rev-parse", "--verify", commit + "^{tree}"}})
	if err != nil {
		return Snapshot{}, err
	}

	tree := strings.TrimSpace(string(output))
	if !s.isFullHash(tree) {
		return Snapshot{}, fmt.Errorf("git gave %.200q as the top folder of commit %s, which is not a full hash. Check that the git on PATH is an ordinary git, then try again", tree, commit)
	}

	return Snapshot{Kind: Exact, Commit: commit, Tree: tree, OwnFiles: true}, nil
}

// checkComplete makes sure that every folder of a commit can be read and that
// every file is there. It does not read the files.
func (s *Store) checkComplete(ctx context.Context, commit string) error {
	// This prints only the objects that are missing, each after a question mark.
	missing, err := s.Run(ctx, &git.Command{Args: []string{"rev-list", "--objects", "--no-walk", "--quiet", "--missing=print", commit}})
	if err != nil {
		return unreadable("commit "+commit, err)
	}

	if first, _, found := strings.Cut(string(missing), "\n"); found {
		object := strings.TrimPrefix(first, "?")

		return s.explainMissing(ctx, commit, object, fmt.Errorf("commit %s lacks %d files or folders, among them object %s: %w",
			commit, strings.Count(string(missing), "\n"), object, ErrIncompleteCommit))
	}

	// Where the file of a folder's object is empty, rev-list leaves out all that
	// the folder holds and still succeeds. This fails.
	if _, err := s.Tree(ctx, commit); err != nil {
		return unreadable("commit "+commit, err)
	}

	return nil
}

// explainMissing returns the error for an object of a commit that git did not
// find. That is the given error, with anything that git printed while it looked,
// or ErrUnreadable if the object is there after all but damaged.
func (s *Store) explainMissing(ctx context.Context, commit, object string, missing error) error {
	// This asks only whether there is such an object, so it succeeds for one that
	// is damaged. Which other exit code it gives depends on the remotes that git
	// would have fetched from, and a signal says nothing about the object.
	_, err := s.Run(ctx, &git.Command{Args: []string{"cat-file", "-e", object}})

	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode > 0 {
		if failure.Stderr == "" {
			return missing
		}

		return fmt.Errorf("%w\nGit also printed: %s\n%s", missing, failure.Stderr, chainAdvice)
	}

	if err == nil {
		_, err = s.Run(ctx, &git.Command{Args: []string{"cat-file", "-t", object}})
	}

	if err == nil {
		return missing
	}

	return unreadable("commit "+commit+", object "+object, err)
}

func unreadable(what string, err error) error {
	if failure, ok := errors.AsType[*git.CommandError](err); ok {
		return fmt.Errorf("%s: git printed: %s\n%w", what, failure.Stderr, ErrUnreadable)
	}

	return err
}
