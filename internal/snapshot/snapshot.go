package snapshot

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// Kind says how a snapshot was made. The zero value is no kind.
type Kind string

// Exact is a commit of the project, exactly as it is. A result can mark a commit
// only if it comes from a snapshot of this kind, and then only the snapshot's
// own Commit.
const Exact Kind = "exact"

// Snapshot is what a run tests. Everything in it can be read through the store.
type Snapshot struct {
	Kind Kind
	// Commit is the full hash of the commit to check out.
	Commit string
	// Tree is the full hash of the commit's top folder.
	Tree string
}

var fullHashPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// Exact returns the snapshot of one commit of the project, named by its full
// hash. It returns ErrNotFullHash, ErrUnknownCommit, ErrNotCommit, or
// ErrIncompleteCommit when the project lacks some of the commit's files.
func (s *Store) Exact(ctx context.Context, commit string) (Snapshot, error) {
	if !fullHashPattern.MatchString(commit) {
		return Snapshot{}, fmt.Errorf("%q: %w", commit, ErrNotFullHash)
	}

	output, err := s.Run(ctx, &git.Command{
		Args:  []string{"cat-file", "--batch-check=%(objecttype) %(objectname)"},
		Stdin: []byte(commit + "\n" + commit + "^{tree}\n"),
	})
	if err != nil {
		return Snapshot{}, err
	}

	// Git answers "missing" after the name for what it cannot find.
	found, top, _ := strings.Cut(string(output), "\n")

	switch found {
	case "commit " + commit:
	case commit + " missing":
		return Snapshot{}, fmt.Errorf("%s: %w", commit, ErrUnknownCommit)
	default:
		return Snapshot{}, fmt.Errorf("%s: %w", commit, ErrNotCommit)
	}

	tree, hasTree := strings.CutPrefix(strings.TrimSuffix(top, "\n"), "tree ")
	if !hasTree {
		return Snapshot{}, fmt.Errorf("commit %s: %w", commit, ErrIncompleteCommit)
	}

	// This reads the folders and looks up each file without reading it. Only the
	// objects that are missing are printed.
	missing, err := s.Run(ctx, &git.Command{Args: []string{"rev-list", "--objects", "--quiet", "--missing=print", tree}})
	if err != nil {
		return Snapshot{}, err
	}

	if count := strings.Count(string(missing), "\n"); count > 0 {
		return Snapshot{}, fmt.Errorf("commit %s lacks %d files or folders: %w", commit, count, ErrIncompleteCommit)
	}

	return Snapshot{Kind: Exact, Commit: commit, Tree: tree}, nil
}
