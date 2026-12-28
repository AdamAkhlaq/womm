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
// Besides the errors of Claim it returns ErrSnapshot when the snapshot does not
// agree with itself, ErrCheckout, ErrMalformedCommit, ErrIncomplete, ErrAltered or
// ErrClash when the files are not all there as in the commit, and those of
// snapshot.Store.Exact when the project has lost some of the commit. It then
// removes what it had made, also when the context has ended. If womm is killed
// instead, a later Create does that, but not while a git command of the killed
// womm is still running.
//
// It does not notice an object whose content does not match its name.
func Create(ctx context.Context, source *Source, tested snapshot.Snapshot) (*Copy, error) {
	entries, err := source.read(ctx, tested)
	if err != nil {
		return nil, stopped(ctx, source.explain(ctx, tested.Commit, err))
	}

	folder, err := Claim(ctx, source.Storage)
	if err != nil {
		return nil, err
	}

	if err := source.fill(ctx, tested.Commit, entries, folder); err != nil {
		err = stopped(ctx, err)

		// The context may be what stopped the checkout.
		if removeErr := folder.Remove(context.WithoutCancel(ctx)); removeErr != nil {
			err = fmt.Errorf("%w\nwomm then could not remove the unfinished copy: %w", err, removeErr)
		}

		return nil, err
	}

	return folder, nil
}

// stopped replaces an error that came after the context had ended. It would name
// a git command, and give advice that has nothing to do with the reason.
func stopped(ctx context.Context, err error) error {
	if ctx.Err() == nil {
		return err
	}

	return fmt.Errorf("womm was stopped before its clean copy was ready: %w. The next run makes a new one", context.Cause(ctx))
}

// read lists the files of a snapshot. It refuses one without a full hash.
func (s *Source) read(ctx context.Context, tested snapshot.Snapshot) ([]git.TreeEntry, error) {
	entries, err := s.Store.Tree(ctx, tested.Commit)
	if err != nil {
		return nil, err
	}

	top, err := s.Store.Run(ctx, &git.Command{Args: []string{"rev-parse", "--verify", tested.Commit + "^{tree}"}})
	if err != nil {
		return nil, err
	}

	if tested.Kind == "" || tested.Tree != strings.TrimSpace(string(top)) {
		return nil, fmt.Errorf("commit %s, folder %q, kind %q: %w", tested.Commit, tested.Tree, tested.Kind, ErrSnapshot)
	}

	return entries, nil
}

// fill makes the repository in an empty folder and checks the commit out.
func (s *Source) fill(ctx context.Context, commit string, entries []git.TreeEntry, folder *Copy) error {
	repository := s.Git.Bare(filepath.Join(folder.path, ".git"), settings...)
	repository.Root = folder.path

	if err := s.initialise(ctx, commit, repository); err != nil {
		return folder.cannotMake(err)
	}

	folder.reached("repository made")

	if err := checkOut(ctx, commit, repository); err != nil {
		return s.explain(ctx, commit, err)
	}

	folder.reached("checked out")

	if err := confirm(ctx, commit, repository, entries); err != nil {
		return s.explain(ctx, commit, err)
	}

	return nil
}

func checkOut(ctx context.Context, commit string, repository *git.Repository) error {
	// Not `git checkout`, which can leave out a file whose object is missing and
	// still succeed.
	for _, args := range [][]string{{"update-ref", "--no-deref", "HEAD", commit}, {"read-tree", "-m", "-u", commit}} {
		if _, err := repository.Run(ctx, &git.Command{Args: args}); err != nil {
			return err
		}
	}

	_, err := repository.Run(ctx, &git.Command{Args: []string{"diff-index", "--cached", "--quiet", commit, "--"}})
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == 1 {
		return fmt.Errorf("commit %s: %w", commit, ErrMalformedCommit)
	}

	return err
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

// confirm makes sure that the copy is what the checkout should have left, since
// git reports success for more than that.
func confirm(ctx context.Context, commit string, repository *git.Repository, entries []git.TreeEntry) error {
	// The first line is the commit, and the second is a branch if there is one.
	head, err := repository.Run(ctx, &git.Command{Args: []string{"rev-parse", "HEAD", "--symbolic-full-name", "HEAD"}})
	if err != nil {
		return err
	}

	if string(head) != commit+"\nHEAD\n" {
		return fmt.Errorf("HEAD, which is %q: %w", head, ErrAltered)
	}

	var disk abilities

	for name, able := range map[string]*bool{"core.fileMode": &disk.modes, "core.symlinks": &disk.links} {
		value, configErr := repository.Run(ctx, &git.Command{Args: []string{"config", "--type=bool", "--default=true", "--get", name}})
		if configErr != nil {
			return configErr
		}

		*able = string(value) == "true\n"
	}

	top, err := os.OpenRoot(repository.Root)
	if err != nil {
		return fmt.Errorf("womm could not look at its clean copy: %w. Try again", err)
	}
	defer func() { _ = top.Close() }()

	return confirmFiles(top, entries, disk)
}

// abilities say what git keeps apart in the copy: it finds out what the disk can
// do, and the developer can turn links off.
type abilities struct {
	modes bool
	links bool
}

// confirmFiles looks for every path of the commit on the disk, and for two paths
// that have become one file there. It accepts no link in place of a folder: a
// check could write through it.
func confirmFiles(top *os.Root, entries []git.TreeEntry, disk abilities) error {
	folders := make(map[string]bool)
	files := make(map[uint64]string, len(entries))

	if err := confirmFolders(top, ".git/", folders); err != nil {
		return err
	}

	for _, entry := range entries {
		if err := confirmFolders(top, entry.Path, folders); err != nil {
			return err
		}

		info, err := look(top, entry.Path)
		if err != nil {
			return err
		}

		number := system(info).Ino
		if other, found := files[number]; found {
			return fmt.Errorf("%q and %q: %w", other, entry.Path, ErrClash)
		}

		if !disk.match(entry.Mode, info.Mode()) {
			return fmt.Errorf("%q: %w", entry.Path, ErrAltered)
		}

		files[number] = entry.Path
	}

	return nil
}

// confirmFolders looks at each folder above a path from the top down, once.
func confirmFolders(top *os.Root, path string, confirmed map[string]bool) error {
	for i := range len(path) {
		folder := path[:i]
		if path[i] != '/' || confirmed[folder] {
			continue
		}

		info, err := look(top, folder)
		if err != nil {
			return err
		}

		if !info.IsDir() {
			return fmt.Errorf("%q: %w", folder, ErrAltered)
		}

		confirmed[folder] = true
	}

	return nil
}

func look(top *os.Root, name string) (fs.FileInfo, error) {
	info, err := top.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%q: %w", name, ErrIncomplete)
	}

	if err != nil {
		return nil, fmt.Errorf("womm could not look at %q in its clean copy: %w. Try again", name, reason(err))
	}

	return info, nil
}

// match says whether something on the disk is of the kind that git's mode names.
func (d abilities) match(mode string, found fs.FileMode) bool {
	switch {
	case mode == "160000":
		return found.IsDir()
	case mode == "120000" && d.links:
		return found.Type() == fs.ModeSymlink
	case mode == "120000" || !d.modes:
		return found.IsRegular()
	default:
		return found.IsRegular() && (found&0o100 != 0) == (mode == "100755")
	}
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
