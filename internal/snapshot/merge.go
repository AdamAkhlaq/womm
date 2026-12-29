package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	attributesFile = ".gitattributes"

	// maxConflicts and maxPathLength bound what an error says about conflicts.
	maxConflicts  = 10
	maxPathLength = 100
)

// Merged is what a base branch would contain after merging a commit into it. A
// result can never mark a commit through a snapshot of this kind.
const Merged Kind = "merged"

// withoutSettings hides every configuration and attributes file of the
// developer's, and configuration in the environment, any of which can change the
// result of a merge or run a program.
var withoutSettings = []string{
	"GIT_CONFIG_GLOBAL=" + os.DevNull,
	"GIT_CONFIG_SYSTEM=" + os.DevNull,
	"GIT_CONFIG_NOSYSTEM=1",
	"GIT_CONFIG_PARAMETERS=",
	"GIT_CONFIG_COUNT=0",
	"GIT_ATTR_NOSYSTEM=1",
}

// ownIdentity is the author and committer of womm's own commits. No address can
// end in .invalid.
var ownIdentity = []string{
	"GIT_AUTHOR_NAME=womm", "GIT_AUTHOR_EMAIL=womm@womm.invalid",
	"GIT_COMMITTER_NAME=womm", "GIT_COMMITTER_EMAIL=womm@womm.invalid",
}

// Merge returns the snapshot of what a base would contain after merging a commit
// into it. Both are full hashes, and the commit is normally the one at HEAD.
//
//   - When the commit already contains the base, that is the commit itself. The
//     snapshot is the one that Exact gives, with its Base set.
//   - When the base already contains the commit, it is the base itself, with the
//     kind Merged.
//   - Otherwise it is a merge commit, which only the store has. The same two
//     commits and the same merged files always give the same one.
//
// It returns ErrConflict, ErrNoSharedHistory, or the errors of Exact for either
// commit, and for what the merge needs of older ones. The developer's settings
// have no influence, and nothing is fetched.
func (s *Store) Merge(ctx context.Context, commit, base string) (Snapshot, error) {
	own, err := s.Exact(ctx, commit)
	if err != nil {
		return Snapshot{}, err
	}

	merged, err := s.Exact(ctx, base)
	if err != nil {
		return Snapshot{}, fmt.Errorf("the base: %w", err)
	}

	shared, err := s.sharedCommits(ctx, commit, base)
	if err != nil {
		return Snapshot{}, err
	}

	if slices.Equal(shared, []string{base}) {
		own.Base = base

		return own, nil
	}

	if !slices.Equal(shared, []string{commit}) {
		if merged, err = s.mergeCommit(ctx, commit, base, shared); err != nil {
			return Snapshot{}, err
		}
	}

	merged.Kind = Merged
	merged.Base = base
	merged.OwnFiles = merged.Tree == own.Tree

	return merged, nil
}

// sharedCommits returns the best common ancestors of two commits, of which there
// is at least one.
func (s *Store) sharedCommits(ctx context.Context, commit, base string) ([]string, error) {
	output, err := s.Run(ctx, &git.Command{Args: []string{"merge-base", "--all", base, commit}})
	if err == nil {
		return strings.Fields(string(output)), nil
	}

	histories := fmt.Sprintf("the histories of commits %s and %s", commit, base)

	failure, ok := errors.AsType[*git.CommandError](err)
	if !ok {
		return nil, err
	}

	// Older versions of git give the same answer when there is no common ancestor
	// and when a commit on the way to it is missing. This fails for the second.
	_, err = s.Run(ctx, &git.Command{Args: []string{"rev-list", "--quiet", base, commit}})
	incomplete, ok := errors.AsType[*git.CommandError](err)

	switch {
	case ok && s.project.Shallow:
		return nil, fmt.Errorf("%s: %w\nGit printed: %s", histories, ErrNoSharedHistory, incomplete.Stderr)
	case err != nil:
		return nil, unreadable(histories, err)
	case failure.ExitCode != 1:
		return nil, unreadable(histories, failure)
	}

	return nil, fmt.Errorf("%s: %w", histories, ErrNoSharedHistory)
}

// mergeCommit merges a commit into a base and records the result as a commit.
func (s *Store) mergeCommit(ctx context.Context, commit, base string, shared []string) (Snapshot, error) {
	if err := s.checkAncestors(ctx, shared, map[[2]string]bool{}); err != nil {
		return Snapshot{}, err
	}

	tree, err := s.mergeTree(ctx, commit, base, shared)
	if err != nil {
		return Snapshot{}, err
	}

	date, err := s.laterDate(ctx, commit, base)
	if err != nil {
		return Snapshot{}, err
	}

	merged, err := s.record(ctx, tree, date, fmt.Sprintf("Merge %s into %s\n\nThis is what the base would contain after the merge. womm made this commit to test it, and only womm's own storage has it.\n",
		commit, base), base, commit)
	if err != nil {
		return Snapshot{}, fmt.Errorf("the merge of commit %s into base %s: %w", commit, base, err)
	}

	return merged, nil
}

// record makes a commit of womm's own and returns its snapshot, as Exact does.
func (s *Store) record(ctx context.Context, tree, date, message string, parents ...string) (Snapshot, error) {
	args := []string{"commit-tree"}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}

	output, err := s.Run(ctx, &git.Command{
		Args:  append(args, tree),
		Env:   slices.Concat(withoutSettings, ownIdentity, []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}),
		Stdin: []byte(message),
	})
	if err != nil {
		return Snapshot{}, err
	}

	recorded, err := s.Exact(ctx, strings.TrimSpace(string(output)))
	if err != nil {
		return Snapshot{}, err
	}

	if recorded.Tree != tree {
		return Snapshot{}, fmt.Errorf("git made a commit with the top folder %s and not %s. Check that the git on PATH is an ordinary git, then try again", recorded.Tree, tree)
	}

	return recorded, nil
}

// checkAncestors makes sure that git can read the top folder of each common
// ancestor. Git 2.38 and 2.43 take one that is missing for an empty folder, and
// report success for a wrong merge. Git notices whatever else is missing.
//
// When there are several, git first merges them with each other, and for that
// needs their own common ancestors, and so on. The map holds the pairs that have
// been looked at.
func (s *Store) checkAncestors(ctx context.Context, ancestors []string, seen map[[2]string]bool) error {
	for i, ancestor := range ancestors {
		if _, err := s.Run(ctx, &git.Command{Args: []string{"ls-tree", ancestor}}); err != nil {
			return explainFailedMerge(ctx, s.checkComplete, []string{ancestor}, err)
		}

		for _, other := range ancestors[:i] {
			pair := [2]string{ancestor, other}
			if seen[pair] {
				continue
			}

			seen[pair] = true

			older, err := s.sharedCommits(ctx, ancestor, other)
			if errors.Is(err, ErrNoSharedHistory) && !s.project.Shallow {
				continue
			}

			if err != nil {
				return err
			}

			if err := s.checkAncestors(ctx, older, seen); err != nil {
				return err
			}
		}
	}

	return nil
}

// mergeTree returns the full hash of the merged files' top folder.
func (s *Store) mergeTree(ctx context.Context, commit, base string, shared []string) (string, error) {
	folder, err := os.MkdirTemp(filepath.Dir(s.repository.GitDir), "git.new-*")
	if err != nil {
		return "", fmt.Errorf("%w. Make sure that you may write there and that the disk is not full, then try again", err)
	}

	defer func() { _ = os.RemoveAll(folder) }()

	if attributesErr := s.writeAttributes(ctx, base, folder); attributesErr != nil {
		return "", attributesErr
	}

	// With a working tree git reads the attributes there, as `git merge` does.
	repository := s.git.Bare(s.repository.GitDir, append(slices.Clone(settings), "core.attributesFile="+os.DevNull)...)
	repository.Root = folder

	output, err := repository.Run(ctx, &git.Command{
		Args: []string{"merge-tree", "--write-tree", "-z", "--name-only", "--no-messages", base, commit}, Env: withoutSettings,
	})

	failure, failed := errors.AsType[*git.CommandError](err)
	if err != nil && (!failed || failure.ExitCode != 1) {
		return "", explainFailedMerge(ctx, s.checkComplete, shared, err)
	}

	// Git writes a tree even for a conflict, with marks in its files. Only success
	// with nothing after the tree means that there was none.
	tree, rest, ended := strings.Cut(string(output), "\x00")

	switch {
	case !ended || !s.isFullHash(tree):
		return "", fmt.Errorf("git merge-tree printed something womm does not understand: %.200q. Check that the git on PATH is an ordinary git, then try again", output)
	case failed || rest != "":
		return "", fmt.Errorf("merging commit %s into base %s: %w%s", commit, base, ErrConflict, listConflicts(rest))
	}

	return tree, nil
}

// writeAttributes puts the attributes files of a commit into a folder.
func (s *Store) writeAttributes(ctx context.Context, commit, folder string) error {
	entries, err := s.Tree(ctx, commit)
	if err != nil {
		return err
	}

	// No path in a commit can lead out of a root.
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	for _, entry := range entries {
		// Git does not follow a link here.
		if path.Base(entry.Path) != attributesFile || !strings.HasPrefix(entry.Mode, "100") {
			continue
		}

		content, err := s.Run(ctx, &git.Command{Args: []string{"cat-file", "blob", entry.Hash}})
		if err != nil {
			return unreadable(fmt.Sprintf("commit %s, file %.*q", commit, maxPathLength, entry.Path), err)
		}

		if err := errors.Join(root.MkdirAll(path.Dir(entry.Path), 0o700), root.WriteFile(entry.Path, content, 0o600)); err != nil {
			return fmt.Errorf("womm could not copy the attributes files that the merge needs: %w. Make sure that the disk is not full, then try again", err)
		}
	}

	return nil
}

// explainFailedMerge returns ErrIncompleteCommit when a common ancestor lacks
// files. That is not looked for before, because most merges need few of them. An
// error that is not git's own answer, such as that womm was stopped or that git may
// still be running, is returned as it is, also when it comes from the check.
func explainFailedMerge(ctx context.Context, check func(ctx context.Context, commit string) error, ancestors []string, err error) error {
	if _, answered := errors.AsType[*git.CommandError](err); !answered {
		return err
	}

	for _, ancestor := range ancestors {
		problem := check(ctx, ancestor)

		switch {
		case errors.Is(problem, ErrIncompleteCommit):
			return fmt.Errorf("the merge needs files of an older commit: %w\nGit also printed: %w", problem, err)
		case problem != nil && !errors.Is(problem, ErrUnreadable):
			return problem
		}
	}

	return unreadable("the merge", err)
}

func listConflicts(names string) string {
	paths := slices.DeleteFunc(strings.Split(names, "\x00"), func(name string) bool { return name == "" })
	if len(paths) == 0 {
		return "\nGit named no file, which happens when it cannot tell where a folder was moved"
	}

	var list strings.Builder

	list.WriteString("\nThe conflicts are in:")

	for _, name := range paths[:min(len(paths), maxConflicts)] {
		fmt.Fprintf(&list, "\n  %.*q", maxPathLength, name)
	}

	if more := len(paths) - maxConflicts; more > 0 {
		fmt.Fprintf(&list, "\n  and %d more", more)
	}

	return list.String()
}

// laterDate returns the later of two commits' dates, as git reads a date. A merge
// commit with an earlier one would mislead git when it walks the history.
func (s *Store) laterDate(ctx context.Context, commits ...string) (string, error) {
	output, err := s.Run(ctx, &git.Command{Args: append([]string{"rev-list", "--no-walk", "--format=%ct"}, commits...)})
	if err != nil {
		return "", err
	}

	var latest int64

	for line := range strings.Lines(string(output)) {
		// The other lines name the commits. A damaged date is as good as none.
		if seconds, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64); err == nil {
			latest = max(latest, seconds)
		}
	}

	return fmt.Sprintf("@%d +0000", latest), nil
}
