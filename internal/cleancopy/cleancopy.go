// Package cleancopy keeps the folder of the clean copy, in which every check
// runs: it makes the folder, recognises it in a later run, and removes it. So far
// the folder is empty. Checking the snapshot out into it follows.
package cleancopy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	folderMode = 0o700
	fileMode   = 0o600
)

// Copy is the folder of a clean copy. Claim makes one.
//
// Beside it lies a marker that holds the folder's inode number, which is how a
// later run knows that womm made the folder. The marker is not in the copy,
// because a check may delete anything there.
type Copy struct {
	path      string
	marker    string
	unclaimed string

	// The rest is replaced in tests.

	// mounts is the file in which Linux lists what is mounted.
	mounts string
	device func(fs.FileInfo) any
	// reached is called after each step that a kill could come after.
	reached func(step string)
}

// Claim makes an empty folder for the clean copy at its place in womm's storage,
// after removing a copy that an earlier run left there, whole or not. The caller
// holds the lock of the working folder until the copy is removed.
//
// It returns ErrOccupied, and changes nothing, when womm did not make what is
// there, and ErrMounted when something is mounted inside a leftover.
func Claim(place *storage.Storage) (*Copy, error) {
	path, err := place.CopyPath()
	if err != nil {
		return nil, err
	}

	// Programs report their folder with links resolved, so that is the path to
	// give them. The user may have linked the folder that holds all copies.
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil, cannotMake(path, err)
	}

	folder := newCopy(filepath.Join(parent, filepath.Base(path)))

	if err := folder.claim(); err != nil {
		return nil, err
	}

	return folder, nil
}

func newCopy(path string) *Copy {
	return &Copy{
		path: path, marker: path + ".marker", unclaimed: path + ".new",
		mounts: "/proc/self/mountinfo", device: device, reached: func(string) {},
	}
}

// Path is the top folder of the copy, with symbolic links resolved. It is the
// same for every run in a working folder.
func (c *Copy) Path() string {
	return c.path
}

// claim makes the folder under another name, and gives it its own only when the
// marker is on the disk. A copy of womm's therefore always has its marker,
// whenever womm is killed.
func (c *Copy) claim() error {
	if err := c.Remove(); err != nil {
		return err
	}

	if err := os.Mkdir(c.unclaimed, folderMode); err != nil {
		return cannotMake(c.path, err)
	}

	c.reached("folder made")

	info, err := os.Lstat(c.unclaimed)
	if err != nil {
		return cannotMake(c.path, err)
	}

	if err := c.writeMarker(inode(info)); err != nil {
		return cannotMake(c.path, err)
	}

	c.reached("marker written")

	if err := os.Rename(c.unclaimed, c.path); err != nil {
		return cannotMake(c.path, err)
	}

	c.reached("folder in place")

	return nil
}

func (c *Copy) writeMarker(content string) error {
	file, err := os.OpenFile(c.marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}

	_, writeErr := file.WriteString(content)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}

	// After a power loss the copy must not be there without its marker. Not every
	// file system can sync a folder, and the worst that follows is ErrOccupied.
	if folder, err := os.Open(filepath.Dir(c.marker)); err == nil {
		_ = folder.Sync()
		_ = folder.Close()
	}

	return nil
}

// Remove deletes the copy and everything in it, and never follows a symbolic
// link. It returns ErrOccupied, and changes nothing, when something else is in
// the copy's place, and ErrMounted when something is mounted inside. A copy that
// is gone already is not an error.
func (c *Copy) Remove() error {
	// This removes nothing but an empty folder, which is all that womm leaves
	// under this name.
	if err := syscall.Rmdir(c.unclaimed); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%q: %w", c.unclaimed, ErrOccupied)
	}

	info, err := os.Lstat(c.path)

	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return cannotRemove(c.path, err)
	case !info.IsDir() || !c.isMarked(info):
		return fmt.Errorf("%q: %w", c.path, ErrOccupied)
	default:
		if err := c.removeAll(info); err != nil {
			return err
		}

		c.reached("copy removed")
	}

	if err := os.Remove(c.marker); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return cannotRemove(c.marker, err)
	}

	return nil
}

func (c *Copy) isMarked(info fs.FileInfo) bool {
	content, err := os.ReadFile(c.marker)

	return err == nil && string(content) == inode(info)
}

func (c *Copy) removeAll(info fs.FileInfo) error {
	mounted, err := c.findMount()
	if err != nil {
		return err
	}

	if mounted != "" {
		return fmt.Errorf("%q: %w", mounted, ErrMounted)
	}

	parent, err := os.OpenRoot(filepath.Dir(c.path))
	if err != nil {
		return cannotRemove(c.path, err)
	}
	defer func() { _ = parent.Close() }()

	return c.removeFolder(parent, c.path, info, c.device(info))
}

// removeFolder deletes a folder and all it holds. Each folder is opened from the
// one above it and compared with what was looked at, so that a program which is
// still running cannot lead this out of the copy by putting a link in the way.
func (c *Copy) removeFolder(parent *os.Root, path string, info fs.FileInfo, onDevice any) error {
	name := filepath.Base(path)

	if c.device(info) != onDevice {
		return fmt.Errorf("%q: %w", path, ErrMounted)
	}

	// Only ever a folder: a file may be a hard link to one of the project's.
	if info.Mode().Perm()&folderMode != folderMode {
		if err := parent.Chmod(name, folderMode); err != nil {
			return cannotRemove(path, err)
		}
	}

	folder, err := parent.OpenRoot(name)
	if err != nil {
		return cannotRemove(path, err)
	}
	defer func() { _ = folder.Close() }()

	if opened, statErr := folder.Stat("."); statErr != nil || !os.SameFile(info, opened) {
		return cannotRemove(path, errors.New("it was replaced while womm was removing it"))
	}

	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		return cannotRemove(path, err)
	}

	for _, entry := range entries {
		if err := c.removeEntry(folder, filepath.Join(path, entry.Name()), onDevice); err != nil {
			return err
		}
	}

	if err := parent.Remove(name); err != nil {
		return cannotRemove(path, err)
	}

	return nil
}

func (c *Copy) removeEntry(folder *os.Root, path string, onDevice any) error {
	name := filepath.Base(path)

	info, err := folder.Lstat(name)
	if err == nil && info.IsDir() {
		return c.removeFolder(folder, path, info, onDevice)
	}

	if err == nil {
		err = folder.Remove(name)
	}

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return cannotRemove(path, err)
	}

	c.reached("entry removed")

	return nil
}

// findMount returns a place inside the copy where something is mounted, or
// nothing. Only Linux has the list. It shows what device numbers do not: a folder
// of the same file system that is mounted a second time.
func (c *Copy) findMount() (string, error) {
	list, err := os.ReadFile(c.mounts)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", cannotRemove(c.path, err)
	}

	for line := range strings.Lines(string(list)) {
		const mountPoint = 4

		fields := strings.Split(line, " ")
		if len(fields) <= mountPoint {
			continue
		}

		// The kernel writes these characters in octal, and no others.
		point := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(fields[mountPoint])
		if point == c.path || strings.HasPrefix(point, c.path+"/") {
			return point, nil
		}
	}

	return "", nil
}

func inode(info fs.FileInfo) string {
	return strconv.FormatUint(info.Sys().(*syscall.Stat_t).Ino, 10) //nolint:errcheck,forcetypeassert // Always so on Linux and macOS.
}

func device(info fs.FileInfo) any {
	return info.Sys().(*syscall.Stat_t).Dev //nolint:errcheck,forcetypeassert // Always so on Linux and macOS.
}

func cannotMake(path string, err error) error {
	return fmt.Errorf("womm could not make its clean copy at %q: %w. Make sure that you may write there and that the disk is not full, then try again", path, err)
}

func cannotRemove(path string, err error) error {
	return fmt.Errorf("womm could not remove %q, which is part of its clean copy: %w. Make sure that no program is still using the copy, then try again. If that does not help, remove %[1]q by hand, with sudo if a container or another user made files in it", path, err)
}
