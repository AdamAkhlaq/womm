// Package snapshot keeps what a run tests as a commit in womm's own git storage,
// and never writes to the project.
package snapshot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// settings go on every command in the store, because configuration that the
// developer passes in the environment wins over the store's own file. The
// decision note on the snapshot store explains each one.
var settings = []string{
	"core.hooksPath=/dev/null",
	"hook.reference-transaction.enabled=false",
	"hook.post-index-change.enabled=false",
	"maintenance.auto=false",
}

// Store is a bare repository of womm's own that borrows the project's objects.
// Every worktree of the project shares it, and several runs may use it at once.
type Store struct {
	repository *git.Repository
}

// Open returns the project's store, and makes it if it is missing. It returns
// ErrUnusableStore when something else is in its place.
func Open(ctx context.Context, g *git.Git, s *storage.Storage, project *git.Repository) (*Store, error) {
	return open(ctx, g, s, project, func() {})
}

// open calls beforeRename when a new store is ready but not yet in its place.
func open(ctx context.Context, g *git.Git, s *storage.Storage, project *git.Repository, beforeRename func()) (*Store, error) {
	path, err := s.SnapshotsPath()
	if err != nil {
		return nil, err
	}

	output, err := project.Run(ctx, &git.Command{Args: []string{"rev-parse", "--show-object-format"}})
	if err != nil {
		return nil, err
	}

	format := strings.TrimSpace(string(output))
	borrowed := filepath.Join(project.CommonDir, "objects")

	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		if err := create(ctx, g, path, format, beforeRename); err != nil {
			return nil, fmt.Errorf("womm could not make its storage for snapshots at %q: %w", path, err)
		}
	}

	store := &Store{repository: g.Bare(path, settings...)}

	if err := store.inspect(ctx, format, borrowed); err != nil {
		return nil, err
	}

	if err := borrow(s, path, borrowed); err != nil {
		return nil, err
	}

	return store, nil
}

// create makes the store under another name and renames it into place, so nobody
// ever sees half a repository. Of several runs that do this at once, the first to
// rename wins and the others use its store. Each then sees to the alternates.
func create(ctx context.Context, g *git.Git, path, format string, beforeRename func()) error {
	temporary, err := os.MkdirTemp(filepath.Dir(path), "git.new-*")
	if err != nil {
		return fmt.Errorf("%w. Make sure that you may write there and that the disk is not full, then try again", err)
	}

	defer func() { _ = os.RemoveAll(temporary) }()

	// Every choice is spelled out, because the developer's configuration can
	// change git's own defaults. Older versions of git cannot read a repository
	// with another reference format, and one store may meet several versions.
	_, err = g.Bare(temporary, settings...).Run(ctx, &git.Command{Args: []string{
		"-c", "init.defaultRefFormat=files",
		"init", "--quiet", "--bare", "--template=", "--initial-branch=main", "--object-format=" + format,
	}})
	if err != nil {
		return err
	}

	beforeRename()

	if err := os.Rename(temporary, path); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w. Make sure that you may write there, then try again", err)
	}

	return nil
}

func (s *Store) inspect(ctx context.Context, format, borrowed string) error {
	path := s.repository.GitDir

	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return unusable(path, "is not a folder")
	}

	facts, err := s.Run(ctx, &git.Command{Args: []string{"rev-parse", "--is-bare-repository", "--show-object-format"}})
	if failure, ok := errors.AsType[*git.CommandError](err); ok {
		return unusable(path, "is not a sound repository. Git printed: "+failure.Stderr)
	}

	if err != nil {
		return err
	}

	bare, found, _ := strings.Cut(strings.TrimSpace(string(facts)), "\n")

	switch {
	case bare != "true":
		return unusable(path, "is not a bare repository")
	case found != format:
		return unusable(path, fmt.Sprintf("holds %s objects, and the project holds %s", found, format))
	}

	// With a link in between, womm would write to the project.
	own, err := os.Stat(filepath.Join(path, "objects"))
	if err != nil {
		return unusable(path, "has no objects folder that can be read")
	}

	if theirs, err := os.Stat(borrowed); err != nil {
		return fmt.Errorf("womm could not read the project's objects: %w. Make sure that you can read the project, then try again", err)
	} else if os.SameFile(own, theirs) {
		return unusable(path, "leads to the project's own objects")
	}

	return nil
}

func unusable(path, reason string) error {
	return fmt.Errorf("%q %s: %w", path, reason, ErrUnusableStore)
}

// borrow makes the store read the project's objects, and those that the project
// itself borrows, which git follows from there.
func borrow(s *storage.Storage, path, borrowed string) error {
	alternates := filepath.Join(path, "objects", "info", "alternates")
	want := alternatesLine(borrowed)

	if got, err := os.ReadFile(alternates); err == nil && string(got) == want { //nolint:gosec // The file is in womm's own folder.
		return nil
	}

	return s.WriteFile(alternates, []byte(want))
}

// alternatesLine writes an absolute path as git reads it from an alternates
// file. A path ends at the line break unless it is quoted.
func alternatesLine(path string) string {
	if strings.Contains(path, "\n") {
		path = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(path) + `"`
	}

	return path + "\n"
}

// Run runs git in the store. Nothing of the developer's runs there, and no
// maintenance starts. See the decision note on the snapshot store before adding
// a command that writes.
func (s *Store) Run(ctx context.Context, command *git.Command) ([]byte, error) {
	return s.repository.Run(ctx, command)
}

// Tree lists everything in a commit, as git.Repository.Tree does.
func (s *Store) Tree(ctx context.Context, commit string) ([]git.TreeEntry, error) {
	return s.repository.Tree(ctx, commit)
}

// ReadFile returns one file of a commit, as git.Repository.ReadFile does.
func (s *Store) ReadFile(ctx context.Context, commit, name string) ([]byte, error) {
	return s.repository.ReadFile(ctx, commit, name)
}
