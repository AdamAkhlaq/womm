package cleancopy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

const (
	// openPath is O_PATH of Linux, which the syscall package does not have. It
	// opens a folder that may not be read.
	openPath = 0x200000

	maxMountLine = 1 << 20
)

// removal is one attempt to delete a copy.
type removal struct {
	*Copy

	// names lead from the copy to where the removal is.
	names []string
	// onDevice is the device of the folder of all copies.
	onDevice any
}

// Remove deletes the clean copy at a path, which storage.CopyPath returns, without making a
// new one. It goes through the open folder of all copies and looks for nothing above it.
// Otherwise it is like the method of a Copy: whatever is there is deleted, no link is
// followed, and the errors are the same. The caller holds the lock of the working folder.
func Remove(ctx context.Context, copies *os.Root, path string) error {
	return newCopy(path).removeFrom(ctx, copies)
}

func (c *Copy) removeFrom(ctx context.Context, parent *os.Root) error {
	_, err := parent.Lstat(filepath.Base(c.path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return c.cannotRemove(c.path, err)
	}

	err = c.checkMounts()
	if err != nil {
		return err
	}

	// Not the copy's own device, or what is mounted in its place would be emptied.
	above, err := parent.Stat(".")
	if err != nil {
		return c.cannotRemove(c.path, err)
	}

	r := &removal{Copy: c, onDevice: c.device(above)}

	return r.removeEntry(ctx, parent, filepath.Base(c.path))
}

func (r *removal) path() string {
	return filepath.Join(append([]string{r.Copy.path}, r.names...)...)
}

// removeEntry deletes one entry of a folder, whatever it is.
func (r *removal) removeEntry(ctx context.Context, parent *os.Root, name string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("womm stopped before it had removed all of its clean copy at %q: %w. The next run in the same working folder removes the rest", r.Copy.path, context.Cause(ctx))
	}

	info, err := parent.Lstat(name)
	if err == nil && info.IsDir() {
		err = r.empty(ctx, parent, name, info)
		if err != nil {
			return err
		}
	}

	// This deletes an empty folder, or the name alone of anything else.
	err = parent.Remove(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return r.cannotRemove(r.path(), err)
	}

	r.reached("entry removed")

	return nil
}

// empty deletes everything in a folder.
func (r *removal) empty(ctx context.Context, parent *os.Root, name string, info fs.FileInfo) error {
	if r.device(info) != r.onDevice {
		return fmt.Errorf("%q: %w", r.path(), ErrMounted)
	}

	if len(r.names) >= r.maxDepth {
		return fmt.Errorf("%q: %w. One of them is %q", r.Copy.path, ErrTooDeep, shorten(r.path()))
	}

	r.reached("folder looked at")

	folder, err := r.open(parent, name, info)
	if errors.Is(err, fs.ErrNotExist) {
		if _, goneErr := parent.Lstat(name); errors.Is(goneErr, fs.ErrNotExist) {
			return nil
		}
	}

	if err != nil {
		return r.cannotRemove(r.path(), err)
	}
	defer func() { _ = folder.Close() }()

	entries, err := list(folder)
	if err != nil {
		return r.cannotRemove(r.path(), err)
	}

	for _, entry := range entries {
		r.names = append(r.names, entry)

		if err := r.removeEntry(ctx, folder, entry); err != nil {
			return err
		}

		r.names = r.names[:len(r.names)-1]
	}

	return nil
}

// open opens the folder that info describes, and no other. A program that is
// still running may put something else in its place at any moment.
func (r *removal) open(parent *os.Root, name string, info fs.FileInfo) (*os.Root, error) {
	// The dot makes this fail, and not wait, for a named pipe.
	folder, err := parent.OpenRoot(name + "/.")
	if errors.Is(err, fs.ErrPermission) {
		r.reached("folder is closed")

		if unlockErr := r.unlock(parent, name, info); unlockErr != nil {
			return nil, unlockErr
		}

		r.reached("folder unlocked")

		folder, err = parent.OpenRoot(name + "/.")
	}

	if err != nil {
		return nil, err
	}

	if opened, err := folder.Stat("."); err != nil || !os.SameFile(info, opened) {
		_ = folder.Close()

		return nil, errReplaced
	}

	return folder, nil
}

// unlock lets the owner open a folder that could not be opened. It must not go by
// the folder's name: that may lead to a hard link to a file of the project's by
// now, whose mode would change with it.
func (c *Copy) unlock(parent *os.Root, name string, info fs.FileInfo) error {
	if runtime.GOOS == "darwin" {
		// This path leads to whatever has the inode number, wherever it is.
		status := system(info)

		return c.unlockAt(fmt.Sprintf("/.vol/%d/%d", status.Dev, status.Ino))
	}

	handle, err := parent.OpenFile(name, openPath|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()

	if opened, err := handle.Stat(); err != nil || !os.SameFile(info, opened) {
		return errReplaced
	}

	// A handle of this kind takes no chmod itself.
	return c.unlockAt(fmt.Sprintf("/proc/self/fd/%d", handle.Fd()))
}

func (c *Copy) unlockAt(path string) error {
	c.reached("folder compared")

	if err := c.chmod(path, folderMode); err != nil {
		return fmt.Errorf("its permissions could not be changed through %s: %w", path, reason(err))
	}

	return nil
}

// list returns the names in an open folder, and makes sure that the owner may
// delete them.
func list(folder *os.Root) ([]string, error) {
	handle, err := folder.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()

	info, err := handle.Stat()
	if err != nil {
		return nil, err
	}

	names, err := handle.Readdirnames(-1)
	if err == nil && len(names) > 0 && info.Mode().Perm()&folderMode != folderMode {
		err = handle.Chmod(folderMode)
	}

	return names, err
}

// checkMounts returns ErrMounted if something is mounted at the copy or below it.
// It shows what device numbers do not: a folder of the same file system that is
// mounted a second time.
func (c *Copy) checkMounts() error {
	if c.mounts == "" {
		return nil
	}

	file, err := os.Open(c.mounts)
	if err != nil {
		return fmt.Errorf("%w: %w", err, ErrUnknownMounts)
	}
	defer func() { _ = file.Close() }()

	lines := bufio.NewScanner(file)
	lines.Buffer(nil, maxMountLine)

	for lines.Scan() {
		const mountPoint = 4

		fields := strings.Split(lines.Text(), " ")
		if len(fields) <= mountPoint {
			continue
		}

		// The kernel writes these characters in octal, and no others.
		point := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(fields[mountPoint])
		if point == c.path || strings.HasPrefix(point, c.path+"/") {
			return fmt.Errorf("%q: %w", point, ErrMounted)
		}
	}

	if err := lines.Err(); err != nil {
		return fmt.Errorf("%q: %w: %w", c.mounts, err, ErrUnknownMounts)
	}

	return nil
}

func device(info fs.FileInfo) any {
	return system(info).Dev
}

func system(info fs.FileInfo) *syscall.Stat_t {
	return info.Sys().(*syscall.Stat_t) //nolint:errcheck,forcetypeassert // Always so on Linux and macOS.
}
