// Package cleancopy makes the clean copy, in which every check runs, and removes
// it with whatever checks left in it. The copy is a git repository of its own that
// borrows objects from the project and from womm's store.
//
// Create compares the copy with the commit, and Verify does so again after each
// check. The decision note on the content of the clean copy says what neither of
// them notices.
package cleancopy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	folderMode = 0o700
	// maxDepth bounds the open files and the memory that a removal needs.
	maxDepth = 1024
)

// Copy is the folder of a clean copy. Claim makes one.
type Copy struct {
	path string
	// made is the folder itself, and written holds every file, link and submodule
	// of the commit and HEAD, all as Create found them after the checkout.
	made    fs.FileInfo
	written map[string]state
	// ownGit holds what is in .git, as GitChanges needs it.
	ownGit map[string]state
	commit string
	// shallow is the content of .git/shallow, if isShallow says that there is one.
	shallow    []byte
	isShallow  bool
	entries    []git.TreeEntry
	repository *git.Repository
	// top is that folder too. It stays open until Remove succeeds, so that the disk
	// cannot give its number to another one.
	top     *os.Root
	removed atomic.Bool
	// said is what git and the filters printed during the checkout.
	said string

	// The rest is replaced in tests.

	// mounts is the file in which Linux lists what is mounted. It is empty on
	// macOS, which has none.
	mounts   string
	device   func(fs.FileInfo) any
	chmod    func(path string, mode fs.FileMode) error
	maxDepth int
	// reached is called at each point where a test may stop womm, or do what
	// another program could do at that moment.
	reached func(point string)
}

// Claim makes an empty folder for the clean copy at its place in womm's storage,
// after removing whatever is there. The place is womm's own, so what it holds was
// left by an earlier run or its commands. The caller holds the lock of the
// working folder until the copy is removed.
//
// It returns ErrLinkedFolder when the folder of all copies is not a real one, and
// otherwise the errors of Remove. When the context ends or womm is killed, the
// next Claim removes what is left.
func Claim(ctx context.Context, place *storage.Storage) (*Copy, error) {
	path, err := place.CopyPath()
	if err != nil {
		return nil, err
	}

	folder := newCopy(path)
	if err := folder.claim(ctx); err != nil {
		return nil, err
	}

	return folder, nil
}

func newCopy(path string) *Copy {
	folder := &Copy{path: path, device: device, chmod: os.Chmod, maxDepth: maxDepth, reached: func(string) {}}
	if runtime.GOOS == "linux" {
		folder.mounts = "/proc/self/mountinfo"
	}

	return folder
}

// Path is the top folder of the copy, with no symbolic link in it. It is the same
// for every run in a working folder.
func (c *Copy) Path() string {
	return c.path
}

// Written returns what Create found in the copy at a path of the commit. The kind is
// "file", "executable" or "link", which is not always that of the commit: git can write
// a file for a link. The hash is git's, of the bytes of a file, which git may have
// converted, or of the target of a link. Both are empty for a submodule. What commands
// change later does not show in them. Nothing is known for any path that is not a file,
// a link or a submodule of the commit.
func (c *Copy) Written(path string) (kind, hash string, known bool) {
	if path == headFile {
		return "", "", false
	}

	found, known := c.written[path]
	if !known {
		return "", "", false
	}

	return found.kind(), found.hash, true
}

// Shallow returns the list of commits at which git in the copy ends the history, as the
// file .git/shallow had it after the checkout. It is not that of the project, which may
// have been deepened since. Without such a file git shows the whole history.
func (c *Copy) Shallow() (file []byte, found bool) {
	return c.shallow, c.isShallow
}

// Warning is the end of what git and the developer's filters printed as errors
// while Create wrote the files, although git reported success. It is empty when
// they printed nothing. A filter that is not required and fails is one reason, and
// then the copy holds the file as the developer's own checkout would.
func (c *Copy) Warning() string {
	return strings.Map(func(char rune) rune {
		if char == '\n' || unicode.IsPrint(char) {
			return char
		}

		return '\uFFFD'
	}, strings.ReplaceAll(c.said, "\t", " "))
}

// Remove deletes whatever is at the copy's path. It never follows a symbolic
// link, and stops between two entries when the context ends. A copy that is gone
// already is not an error.
//
// It returns ErrMounted when something is mounted in the copy, ErrUnknownMounts
// when it cannot tell, and ErrTooDeep when the copy holds too many folders inside
// each other.
//
// No program should still be using the copy. A folder that one moves out of the
// copy during the removal may lose what it holds. Verify has no meaning afterwards,
// even if something is left.
func (c *Copy) Remove(ctx context.Context) error {
	err := c.remove(ctx)
	if err == nil {
		// In this order: once the top folder is closed, another can have its number.
		c.removed.Store(true)
		c.reached("removal known")

		if c.top != nil {
			_ = c.top.Close()
		}
	}

	return err
}

func (c *Copy) remove(ctx context.Context) error {
	parent, err := c.openParent()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()

	return c.removeFrom(ctx, parent)
}

func (c *Copy) claim(ctx context.Context) error {
	parent, err := c.openParent()
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()

	if err := c.removeFrom(ctx, parent); err != nil {
		return err
	}

	if ctx.Err() != nil {
		return fmt.Errorf("womm stopped before it made its clean copy at %q: %w. The next run in the same working folder makes it", c.path, context.Cause(ctx))
	}

	if err := parent.Mkdir(filepath.Base(c.path), folderMode); err != nil {
		return c.cannotMake(reason(err))
	}

	c.reached("folder made")

	return nil
}

// openParent opens the folder of all copies. The storage package has checked the
// folder above it, but not this one.
func (c *Copy) openParent() (*os.Root, error) {
	path := filepath.Dir(c.path)

	info, err := os.Lstat(path)
	if err == nil && !info.IsDir() {
		return nil, fmt.Errorf("%q: %w", path, ErrLinkedFolder)
	}

	c.reached("parent looked at")

	var parent *os.Root
	if err == nil {
		// The dot makes this fail, and not wait, for a named pipe.
		parent, err = os.OpenRoot(path + "/.")
	}

	if err == nil {
		if opened, statErr := parent.Stat("."); statErr != nil || !os.SameFile(info, opened) {
			_ = parent.Close()
			err = errReplaced
		}
	}

	if err != nil {
		return nil, fmt.Errorf("womm could not open %q, where it keeps its clean copies: %w. Make sure that the folder is yours and that you may read and change it, then try again", path, reason(err))
	}

	return parent, nil
}
