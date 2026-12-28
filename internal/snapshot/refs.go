package snapshot

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// reference is a name in the store and the commit it leads to.
type reference struct {
	name, commit string
}

// references lists those whose names start with a folder.
func (s *Store) references(ctx context.Context, folder string) ([]reference, error) {
	output, err := s.Run(ctx, &git.Command{Args: []string{"for-each-ref", "--format=%(objectname) %(refname)", folder}})
	if failure, ok := errors.AsType[*git.CommandError](err); ok {
		return nil, unusable(s.repository.GitDir, "has damaged references. Git printed: "+failure.Stderr)
	}

	if err != nil {
		return nil, err
	}

	var found []reference

	for line := range strings.Lines(string(output)) {
		commit, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		found = append(found, reference{name: name, commit: commit})
	}

	return found, nil
}

// pruned returns the references to commits that are no longer there. A commit
// that the project already had when it was fetched is only in the project, which
// can prune it, and no fetch of any base succeeds after that.
func (s *Store) pruned(ctx context.Context) ([]reference, error) {
	all, err := s.references(ctx, "refs/")
	if err != nil {
		return nil, err
	}

	var wanted strings.Builder
	for _, one := range all {
		wanted.WriteString(one.commit + "\n")
	}

	found, err := s.Run(ctx, &git.Command{Args: []string{"cat-file", "--batch-check"}, Stdin: []byte(wanted.String())})

	return slices.DeleteFunc(all, func(one reference) bool { return !strings.Contains(string(found), one.commit+" missing\n") }), err
}

// forget removes references that still lead to the same commit. Another run may
// have moved one on. A failure loses nothing: git then says why the fetch fails.
func (s *Store) forget(ctx context.Context, references []reference) {
	for _, one := range references {
		_, _ = s.Run(ctx, &git.Command{Args: []string{"update-ref", "-d", one.name, one.commit}})
	}
}

// removeBroken removes files that hold no commit where git keeps references, as
// a power loss can leave them. Git neither lists nor deletes such a reference,
// and no fetch succeeds while it is there. Git renames a finished file into
// place, so none is empty for another reason.
func (s *Store) removeBroken() {
	_ = filepath.WalkDir(filepath.Join(s.repository.GitDir, "refs"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || strings.HasSuffix(path, ".lock") {
			return nil //nolint:nilerr // Another run can remove a file or folder meanwhile.
		}

		content, err := os.ReadFile(path) //nolint:gosec // The file is in womm's own folder.
		if err == nil && !s.isFullHash(strings.TrimSpace(string(content))) {
			_ = os.Remove(path) //nolint:gosec // Only the user can reach the folder, and a link is not followed.
		}

		return nil
	})
}
