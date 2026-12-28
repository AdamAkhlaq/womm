package cleancopy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	fileMode     = 0o600
	sha256Length = 64
)

// settings go on womm's own commands in the copy and win over the developer's.
// They are not written into the copy, where a check may have hooks of its own.
var settings = []string{
	"core.hooksPath=/dev/null",
	"hook.reference-transaction.enabled=false",
	"hook.post-index-change.enabled=false",
}

// lasting settings are written into the copy. They keep git commands that a
// check runs from leaving a process behind that still writes to the copy.
var lasting = [][2]string{
	{"core.fsmonitor", "false"},
	{"maintenance.auto", "false"},
}

// Source is where the clean copy comes from. Storage and Store are those of
// Project.
type Source struct {
	Git     *git.Git
	Project *git.Repository
	Storage *storage.Storage
	Store   *snapshot.Store
}

// Create makes the clean copy of a snapshot: a repository of its own with the
// snapshot's commit checked out and no branch. It first removes a copy that an
// earlier run left behind. The caller holds the lock of the working folder until
// the copy is removed.
//
// Besides the errors of Claim it returns ErrCheckout, ErrIncomplete or ErrClash
// when the files could not all be written, and those of snapshot.Store.Exact when
// the project has lost some of the commit. It then removes what it had made, also
// when the context has ended. If womm is killed instead, the next Create does that.
func Create(ctx context.Context, source *Source, tested snapshot.Snapshot) (*Copy, error) {
	// This also refuses a snapshot without a full hash, before anything changes.
	entries, err := source.Store.Tree(ctx, tested.Commit)
	if err != nil {
		return nil, source.explain(ctx, tested.Commit, err)
	}

	folder, err := Claim(ctx, source.Storage)
	if err != nil {
		return nil, err
	}

	if err := source.fill(ctx, tested.Commit, entries, folder); err != nil {
		// The context may be what stopped the checkout.
		if removeErr := folder.Remove(context.WithoutCancel(ctx)); removeErr != nil {
			err = fmt.Errorf("%w\nwomm then could not remove the unfinished copy: %w", err, removeErr)
		}

		return nil, err
	}

	return folder, nil
}

// fill makes the repository in an empty folder and checks the commit out.
func (s *Source) fill(ctx context.Context, commit string, entries []git.TreeEntry, folder *Copy) error {
	repository := s.Git.Bare(filepath.Join(folder.path, ".git"), settings...)
	repository.Root = folder.path

	if err := s.initialise(ctx, commit, repository); err != nil {
		return folder.cannotMake(err)
	}

	folder.reached("repository made")

	// Not `git checkout`, which can leave out a file whose object is missing and
	// still succeed.
	for _, args := range [][]string{
		{"update-ref", "--no-deref", "HEAD", commit},
		{"read-tree", "-m", "-u", commit},
		{"diff-index", "--cached", "--quiet", commit, "--"},
	} {
		if _, err := repository.Run(ctx, &git.Command{Args: args}); err != nil {
			return s.explain(ctx, commit, err)
		}
	}

	folder.reached("checked out")

	if err := confirm(folder.path, entries); err != nil {
		return s.explain(ctx, commit, err)
	}

	return nil
}

func (s *Source) initialise(ctx context.Context, commit string, repository *git.Repository) error {
	format := "sha1"
	if len(commit) == sha256Length {
		format = "sha256"
	}

	// The developer's configuration can change these defaults of git. A template
	// can bring hooks and sparse checkout patterns, and one machine may have a git
	// that cannot read another reference format.
	commands := [][]string{{"-c", "init.defaultRefFormat=files", "init", "--quiet", "--template=", "--object-format=" + format}}
	for _, setting := range lasting {
		commands = append(commands, []string{"config", setting[0], setting[1]})
	}

	for _, args := range commands {
		if _, err := repository.Run(ctx, &git.Command{Args: args}); err != nil {
			return err
		}
	}

	store, err := s.Storage.SnapshotsPath()
	if err != nil {
		return err
	}

	// The project comes first. The store borrows from it too, and the other order
	// would reach the project's own alternates one step later, where git may
	// already have stopped following them.
	borrowed := alternatesLine(filepath.Join(s.Project.CommonDir, "objects")) + alternatesLine(filepath.Join(store, "objects"))

	info := filepath.Join(repository.GitDir, "objects", "info")

	err = errors.Join(os.MkdirAll(info, folderMode), os.WriteFile(filepath.Join(info, "alternates"), []byte(borrowed), fileMode))
	if err != nil {
		return err
	}

	// Without this git cannot walk the history of a shallow clone.
	shallow, err := os.ReadFile(filepath.Join(s.Project.CommonDir, "shallow"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(repository.GitDir, "shallow"), shallow, fileMode) //nolint:gosec // The path is in womm's own folder.
}

// alternatesLine writes an absolute path as git reads it from an alternates
// file. It is the twin of the function of that name in internal/snapshot, and
// the two must stay the same.
func alternatesLine(path string) string {
	if strings.Contains(path, "\n") {
		path = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(path) + `"`
	}

	return path + "\n"
}

// confirm looks for every path of the commit on the disk, and for two paths that
// have become one file there.
func confirm(root string, entries []git.TreeEntry) error {
	seen := make(map[uint64]string, len(entries))

	for _, entry := range entries {
		info, err := os.Lstat(filepath.Join(root, entry.Path))
		if err != nil || info.IsDir() != (entry.Type == git.TypeCommit) {
			return fmt.Errorf("%q: %w", entry.Path, ErrIncomplete)
		}

		number := system(info).Ino
		if other, found := seen[number]; found {
			return fmt.Errorf("%q and %q: %w", other, entry.Path, ErrClash)
		}

		seen[number] = entry.Path
	}

	return nil
}

// explain says why a checkout failed, as far as womm can find out for itself.
// Git gives every reason the same exit code and only words tell them apart.
func (s *Source) explain(ctx context.Context, commit string, err error) error {
	// An object can vanish after the snapshot was taken.
	if _, lost := s.Store.Exact(ctx, commit); lost != nil {
		return lost
	}

	if failure, ok := errors.AsType[*git.CommandError](err); ok {
		return fmt.Errorf("%w: %w", ErrCheckout, failure)
	}

	return err
}
