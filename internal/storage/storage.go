// Package storage decides where womm keeps its own files, and makes sure that
// only the user who runs womm can reach them.
package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
// nothing inside the project, whatever it returns.
func Open(cacheDir string, repository *git.Repository) (*Storage, error) {
	return open(cacheDir, repository, os.Geteuid())
}

func open(cacheDir string, repository *git.Repository, user int) (*Storage, error) {
	if !filepath.IsAbs(cacheDir) {
		return nil, fmt.Errorf("%q is a relative path: %w", cacheDir, ErrNoCacheDir)
	}

	parent, err := resolve(filepath.Clean(cacheDir))
	if err != nil {
		return nil, cannotUse(cacheDir, err)
	}

	root := filepath.Join(parent, rootName)

	inside, err := insideProject(root, repository)
	if err != nil {
		return nil, fmt.Errorf("womm could not tell whether %q is outside the project: %w. Make sure that you can read the project and the folders above both, then try again", root, err)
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
		sync:    (*os.File).Sync,
	}, nil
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

// insideProject compares the folders themselves and not their paths, because a
// file system that ignores case gives one folder many paths.
func insideProject(path string, repository *git.Repository) (bool, error) {
	workTree, err := os.Stat(repository.Root)
	if err != nil {
		return false, err
	}

	commonDir, err := os.Stat(repository.CommonDir)
	if err != nil {
		return false, err
	}

	for {
		info, err := os.Lstat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}

		if err == nil && (os.SameFile(info, workTree) || os.SameFile(info, commonDir)) {
			return true, nil
		}

		// From a linked worktree, this recognises the main one.
		if info, err := os.Stat(filepath.Join(path, ".git")); err == nil && os.SameFile(info, commonDir) {
			return true, nil
		}

		parent := filepath.Dir(path)
		if parent == path {
			return false, nil
		}

		path = parent
	}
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
	return fmt.Errorf("womm cannot use %q for its files: %w. Make sure that you may write there and that the disk is not full, then try again", path, err)
}
