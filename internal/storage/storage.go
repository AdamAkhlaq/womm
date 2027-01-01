// Package storage decides where womm keeps its own files, and makes sure that
// only the user who runs womm can reach them.
package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	rootName = "womm"
	// version is raised when something kept below it changes in a way that an
	// older or newer womm would misread.
	version = "v1"

	folderMode   = 0o700
	othersAccess = 0o077
)

// Storage is womm's folder, as used for one working folder and its project.
//
// Its methods return absolute paths. Those that end in Dir return a folder that
// exists. Those that end in Path return a place in a folder that exists, and
// leave it to the caller to make what belongs there.
type Storage struct {
	root    string
	folder  string
	project string
	write   func(*os.File, []byte) (int, error)
	sync    func(*os.File) error
}

// CacheDir returns the user's cache folder, which is what Open needs. The
// folder may not exist yet. It returns ErrNoCacheDir when the environment does
// not name one.
func CacheDir() (string, error) {
	folder, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("%w: %w", err, ErrNoCacheDir)
	}

	// Go checks this for XDG_CACHE_HOME but not for HOME.
	if !filepath.IsAbs(folder) {
		return "", fmt.Errorf("%q is a relative path: %w", folder, ErrNoCacheDir)
	}

	return folder, nil
}

// Open returns womm's folder in the user's cache folder, and makes it if it is
// missing. It returns ErrInsideProject, ErrSymbolicLink, ErrNotFolder,
// ErrOtherOwner or ErrOpenToOthers when that folder must not be used. It makes
// nothing inside any worktree of the project that has a .git, whatever it
// returns.
func Open(cacheDir string, repository *git.Repository) (*Storage, error) {
	return open(cacheDir, repository, os.Geteuid())
}

func open(cacheDir string, repository *git.Repository, user int) (*Storage, error) {
	root, err := rootIn(cacheDir)
	if err != nil {
		return nil, err
	}

	inside, err := insideProject(root, repository)
	if err != nil {
		return nil, fmt.Errorf("womm could not tell whether %q is outside the project: %w", root, err)
	}

	if inside {
		return nil, fmt.Errorf("%q: %w", root, ErrInsideProject)
	}

	err = makePrivate(root, user)
	if err != nil {
		return nil, err
	}

	return &Storage{
		root:    root,
		folder:  folderID(repository.Root),
		project: projectID(repository.CommonDir),
		write:   (*os.File).Write,
		sync:    (*os.File).Sync,
	}, nil
}

// rootIn returns the path of womm's folder, which may not exist.
func rootIn(cacheDir string) (string, error) {
	if !filepath.IsAbs(cacheDir) {
		return "", fmt.Errorf("%q is a relative path: %w", cacheDir, ErrNoCacheDir)
	}

	parent, err := resolve(filepath.Clean(cacheDir))
	if err != nil {
		return "", cannotUse(filepath.Join(cacheDir, rootName), err)
	}

	return filepath.Join(parent, rootName), nil
}

// resolve resolves symbolic links in a path whose last parts may not exist.
func resolve(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}

	parent, err := resolve(filepath.Dir(path))

	return filepath.Join(parent, filepath.Base(path)), err
}

// insideProject says whether a path is in the git directory or in any worktree of
// the project. It compares the folders themselves and not their paths, because a
// file system that ignores case gives one folder many paths.
func insideProject(path string, repository *git.Repository) (bool, error) {
	workTree, err := os.Stat(repository.Root)
	if err != nil {
		return false, cannotRead(err)
	}

	commonDir, err := os.Stat(repository.CommonDir)
	if err != nil {
		return false, cannotRead(err)
	}

	for {
		info, err := os.Lstat(path)
		if err != nil && !isMissing(err) {
			return false, cannotRead(err)
		}

		if err == nil && (os.SameFile(info, workTree) || os.SameFile(info, commonDir)) {
			return true, nil
		}

		worktree, err := isWorktreeOf(path, commonDir)
		if err != nil {
			return false, fmt.Errorf("%q may be a worktree of the project, because its .git cannot be followed: %w. Correct or remove that .git if you may, or ask its owner to. Otherwise, on Linux, set XDG_CACHE_HOME to a folder that is not below %[1]q. Then try again", path, err)
		}

		if worktree {
			return true, nil
		}

		parent := filepath.Dir(path)
		if parent == path {
			return false, nil
		}

		path = parent
	}
}

func cannotRead(err error) error {
	return fmt.Errorf("%w. Make sure that you can read the project and the folders above womm's, then try again", err)
}

// isWorktreeOf says whether the .git of a folder leads to a common git directory.
// Without a .git, or with one that leads nowhere, the folder is no worktree.
func isWorktreeOf(folder string, commonDir fs.FileInfo) (bool, error) {
	found, err := findCommonDir(folder)
	if isMissing(err) {
		return false, nil
	}

	return err == nil && os.SameFile(found, commonDir), err
}

// findCommonDir follows what git leaves in a worktree: a .git that is a file
// names a git directory, and a git directory may name the common one.
func findCommonDir(worktree string) (fs.FileInfo, error) {
	gitDir := filepath.Join(worktree, ".git")

	entry, err := os.Lstat(gitDir)
	if err != nil {
		return nil, err
	}

	target, err := os.Stat(gitDir)
	if err != nil {
		return nil, err
	}

	if target.Mode().IsRegular() {
		gitDir, err = readPath(gitDir, "gitdir: ", worktree)
		if err != nil {
			return nil, err
		}
	}

	commonDir, err := readPath(filepath.Join(gitDir, "commondir"), "", gitDir)

	// Git names a common directory only in the git directory of a linked worktree,
	// which is never a real folder called .git. Such a folder is its own common
	// directory, even when another user's cannot be read.
	if errors.Is(err, fs.ErrNotExist) || (err != nil && entry.IsDir()) {
		return os.Stat(gitDir)
	}

	if err != nil {
		return nil, err
	}

	return os.Stat(commonDir)
}

// isMissing also covers a path that goes through something other than a folder.
func isMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// readPath reads a file in which git keeps one path, which may be relative to
// base. A file without the prefix is not one of git's, so it names nothing.
func readPath(file, prefix, base string) (string, error) {
	// Reading a named pipe would wait for ever.
	info, err := os.Stat(file)
	if err != nil {
		return "", err
	}

	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%q is not a regular file", file)
	}

	content, err := os.ReadFile(file) //nolint:gosec // Git wrote the file, and only the path in it is used.
	if err != nil {
		return "", err
	}

	path, found := strings.CutPrefix(string(content), prefix)
	if !found {
		return "", fs.ErrNotExist
	}

	path = strings.TrimRight(path, "\r\n")
	if filepath.IsAbs(path) {
		return path, nil
	}

	// Not Join, which would drop a ".." together with a link before it.
	return base + "/" + path, nil
}

// makePrivate makes a folder if it is missing, and says whether womm may use what
// is there.
func makePrivate(folder string, user int) error {
	if err := os.MkdirAll(filepath.Dir(folder), folderMode); err != nil {
		return cannotUse(folder, err)
	}

	if err := os.Mkdir(folder, folderMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return cannotUse(folder, err)
	}

	info, err := os.Lstat(folder)
	if err != nil {
		return cannotUse(folder, err)
	}

	return inspectAt(folder, info, user)
}

func inspectAt(folder string, info fs.FileInfo, user int) error {
	if err := inspect(info, user); err != nil {
		return fmt.Errorf("%q: %w", folder, err)
	}

	return nil
}

func inspect(info fs.FileInfo, user int) error {
	if info.Mode()&fs.ModeSymlink != 0 {
		return ErrSymbolicLink
	}

	if !info.IsDir() {
		return ErrNotFolder
	}

	if status, ok := info.Sys().(*syscall.Stat_t); !ok || int(status.Uid) != user {
		return ErrOtherOwner
	}

	if info.Mode().Perm()&othersAccess != 0 {
		return ErrOpenToOthers
	}

	return nil
}

// Root is womm's folder itself, for a message.
func (s *Storage) Root() string { return s.root }

// CopyPath is where the clean copy of the working folder goes. It stays the same
// across runs and versions of womm.
func (s *Storage) CopyPath() (string, error) {
	return s.place("copies", s.folder)
}

// LockPath is the file to lock while a run uses the working folder. Every
// version of womm uses the same one.
func (s *Storage) LockPath() (string, error) {
	return s.place("locks", s.folder)
}

// RunsPath is the folder in which each run in the working folder has a file while it
// goes on. Every version of womm uses the same one, because they share the clean copy.
func (s *Storage) RunsPath() (string, error) {
	return s.place("runs", s.folder)
}

// PortsDir is for reserving ports. Every run on the machine by this user shares
// it, whatever the project and the version of womm.
func (s *Storage) PortsDir() (string, error) {
	return s.makeDir("ports")
}

// SnapshotsPath is where the bare repository that holds the project's snapshots
// goes. Every worktree of the project shares it.
func (s *Storage) SnapshotsPath() (string, error) {
	return s.place(version, "projects", s.project, "git")
}

// PassesDir is for the project's passes. Every worktree of the project shares
// it.
func (s *Storage) PassesDir() (string, error) {
	return s.makeDir(version, "projects", s.project, "passes")
}

// LastSeenDir is for what the most recent run saw of each check of the project. Every
// worktree of the project shares it.
func (s *Storage) LastSeenDir() (string, error) {
	return s.makeDir(version, "projects", s.project, "last-seen")
}

// LogsDir is for the logs of the working folder's recent runs.
func (s *Storage) LogsDir() (string, error) {
	return s.makeDir(version, "folders", s.folder, "logs")
}

// SetupCachesDir is for the setup caches of the working folder.
func (s *Storage) SetupCachesDir() (string, error) {
	return s.makeDir(version, "folders", s.folder, "setup")
}

func (s *Storage) place(elements ...string) (string, error) {
	last := len(elements) - 1

	folder, err := s.makeDir(elements[:last]...)
	if err != nil {
		return "", err
	}

	return filepath.Join(folder, elements[last]), nil
}

func (s *Storage) makeDir(elements ...string) (string, error) {
	folder := filepath.Join(s.root, filepath.Join(elements...))
	if err := os.MkdirAll(folder, folderMode); err != nil {
		return "", cannotUse(folder, err)
	}

	return folder, nil
}

func cannotUse(path string, err error) error {
	return fmt.Errorf("womm cannot use %q for its files: %w. Make sure that every part of the path is a folder or a link to one, that you may write there and that the disk is not full, then try again", path, err)
}
