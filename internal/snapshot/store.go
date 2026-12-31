// Package snapshot keeps what a run tests as a commit in womm's own git storage.
// Opening the storage and reading from it never touch the project. See Store.Run
// for commands that write.
package snapshot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	sha1Length   = 40
	sha256Length = 64
)

// settings go on every command in the store, because configuration that the
// developer passes in the environment wins over the store's own file. The
// decision note on the snapshot store explains each one.
var settings = append([]string{"core.bare=true"}, withoutHooks...)

// withoutHooks turns off what git runs by itself.
var withoutHooks = []string{
	"core.hooksPath=/dev/null",
	"hook.reference-transaction.enabled=false",
	"hook.post-index-change.enabled=false",
	"maintenance.auto=false",
}

// Store is a bare repository of womm's own that borrows the project's objects.
// Every worktree of the project shares it, and several runs may use it at once.
type Store struct {
	git        *git.Git
	repository *git.Repository
	project    *git.Repository
	format     string
	hashLength int
	fetchLimit time.Duration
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

	if _, missing := os.Lstat(path); errors.Is(missing, fs.ErrNotExist) {
		if createErr := create(ctx, g, path, format, beforeRename); createErr != nil {
			return nil, fmt.Errorf("womm could not make its storage for snapshots at %q: %w", path, createErr)
		}
	}

	store := &Store{git: g, repository: g.Bare(path, settings...), project: project, format: format, hashLength: sha1Length, fetchLimit: fetchLimit}
	if format == "sha256" {
		store.hashLength = sha256Length
	}

	// This comes before git runs in the store, because git would wait for ever on
	// a named pipe here.
	alternates := filepath.Join(path, "objects", "info", "alternates")

	current, err := readRegular(alternates)
	if err != nil {
		return nil, unusable(path, "has something other than a file at objects/info/alternates")
	}

	if err := store.inspect(ctx, format); err != nil {
		return nil, err
	}

	// Git reads the project's objects through this file, and follows the project's
	// own alternates from there.
	if want := alternatesLine(filepath.Join(project.CommonDir, "objects")); current != want {
		if err := s.WriteFile(alternates, []byte(want)); err != nil {
			return nil, err
		}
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

	if _, err := initialise(ctx, g, temporary, format); err != nil {
		return err
	}

	beforeRename()

	if err := os.Rename(temporary, path); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w. Make sure that you may write there, then try again", err)
	}

	return nil
}

// initialise makes a bare repository in an empty folder.
func initialise(ctx context.Context, g *git.Git, path, format string) (*git.Repository, error) {
	repository := g.Bare(path, settings...)

	// Every choice is spelled out, because the developer's configuration can
	// change git's own defaults. Older versions of git cannot read a repository
	// with another reference format, and one store may meet several versions.
	_, err := repository.Run(ctx, &git.Command{Args: []string{
		"-c", "init.defaultRefFormat=files",
		"init", "--quiet", "--bare", "--template=", "--initial-branch=main", "--object-format=" + format,
	}})

	return repository, err
}

func (s *Store) inspect(ctx context.Context, format string) error {
	path := s.repository.GitDir

	// Through a link, womm would write to another repository, or to the project.
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return unusable(path, "is not a real folder")
	}

	for _, name := range []string{"objects", "objects/info"} {
		info, err := os.Lstat(filepath.Join(path, name))
		if name == "objects/info" && errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil || !info.IsDir() {
			return unusable(path, "has no real folder "+name)
		}
	}

	// Git answers the first from the store's own file, whatever the settings say.
	// The third prints nothing, because the store has no branches. It makes git read
	// packed-refs, which if damaged would make a later command fail as if the
	// project were damaged.
	facts, err := s.Run(ctx, &git.Command{Args: []string{"rev-parse", "--is-bare-repository", "--show-object-format", "--branches=none"}})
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

	return nil
}

func unusable(path, reason string) error {
	return fmt.Errorf("%q %s: %w", path, reason, ErrUnusableStore)
}

// readRegular returns the content of a file, or nothing if it cannot be opened.
// It returns an error if there is something other than a regular file. It opens
// the path once and without waiting, and asks what it has opened, so it never
// waits on a named pipe.
func readRegular(path string) (string, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // The file is in womm's own folder.
	if err != nil {
		return "", nil // The file is then written anew.
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return "", err
	}

	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%q is not a regular file", path)
	}

	content, err := io.ReadAll(file)

	return string(content), err
}

// alternatesLine writes an absolute path as git reads it from an alternates
// file. A path ends at the line break unless it is quoted.
func alternatesLine(path string) string {
	if strings.Contains(path, "\n") {
		path = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(path) + `"`
	}

	return path + "\n"
}

// Run runs git in the store, with the developer's hooks and automatic
// maintenance turned off as far as git can do that.
//
// A command that only reads never touches the project. One that writes an object
// which the project already has makes git renew the modification time of the
// project's own object file or pack, never its content. That is accepted, but
// should stay rare. See the decision note on the snapshot store before adding a
// command that writes.
func (s *Store) Run(ctx context.Context, command *git.Command) ([]byte, error) {
	return s.repository.Run(ctx, command)
}

// Tree lists everything in a commit, as git.Repository.Tree does. It returns
// ErrNotFullHash when the commit is not named by its full hash.
func (s *Store) Tree(ctx context.Context, commit string) ([]git.TreeEntry, error) {
	if err := s.checkHash(commit); err != nil {
		return nil, err
	}

	return s.repository.Tree(ctx, commit)
}

// ReadFileUpTo returns one file of a commit, as git.Repository.ReadFileUpTo does. It
// returns ErrNotFullHash when the commit is not named by its full hash.
func (s *Store) ReadFileUpTo(ctx context.Context, commit, name string, limit int) ([]byte, error) {
	if err := s.checkHash(commit); err != nil {
		return nil, err
	}

	return s.repository.ReadFileUpTo(ctx, commit, name, limit)
}

// checkHash refuses the start of a longer hash too: 40 digits are a full hash
// with SHA-1 and an abbreviation with SHA-256.
func (s *Store) checkHash(commit string) error {
	if !s.isFullHash(commit) {
		return fmt.Errorf("%q: %w", commit, ErrNotFullHash)
	}

	return nil
}

func (s *Store) isFullHash(text string) bool {
	return len(text) == s.hashLength && strings.Trim(text, "0123456789abcdef") == ""
}
