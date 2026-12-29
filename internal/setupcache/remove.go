package setupcache

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// unfinished starts the names of what is being built or deleted. No key looks
	// like that.
	unfinished = "unfinished-"

	maxMountLine = 1 << 20
)

func unfinishedName() string {
	return unfinished + rand.Text()
}

// sweep deletes what killed saves left.
func (c *Cache) sweep(ctx context.Context, caches *os.Root) error {
	names, err := c.transfer(nil).list(caches)
	if err != nil {
		return err
	}

	for _, name := range names {
		if strings.HasPrefix(name, unfinished) {
			if err := c.discard(ctx, caches, name); err != nil {
				return err
			}
		}
	}

	return nil
}

// takeAway renames an entry of the folder of all caches, so that nobody finds a cache
// of which a part is gone, and so that another womm that is still building it cannot
// give it a key. It returns the new name, or nothing if there is no such entry.
func takeAway(caches *os.Root, name string) (string, error) {
	doomed := unfinishedName()

	err := caches.Rename(name, doomed)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("%q could not be removed: %w", name, reason(err))
	}

	return doomed, nil
}

// discard deletes one entry of the folder of all caches, whatever it is, if it is there.
func (c *Cache) discard(ctx context.Context, caches *os.Root, name string) error {
	doomed, err := takeAway(caches, name)
	if err != nil {
		return err
	}

	c.reached("name taken away")

	return c.delete(ctx, caches, doomed)
}

// delete deletes what was taken away, and does nothing without a name.
func (c *Cache) delete(ctx context.Context, caches *os.Root, doomed string) error {
	if doomed == "" {
		return nil
	}

	top, err := caches.Stat(".")
	if err != nil {
		return err
	}

	t := c.transfer(nil)
	t.at, t.onDevice = doomed, t.device(top)

	err = t.delete(ctx, caches, doomed)
	if failed, ok := errors.AsType[*failure](err); ok {
		err = failed.cause
	}

	if err != nil {
		return fmt.Errorf("%q could not be removed: %w", shorten(t.at), reason(err))
	}

	return nil
}

// delete removes one entry, with everything in it. It follows no link, and enters
// nothing that is mounted.
func (t *transfer) delete(ctx context.Context, parent *os.Root, name string) error {
	info, err := parent.Lstat(name)
	if err != nil {
		return err
	}

	if info.IsDir() {
		if t.device(info) != t.onDevice {
			return errMounted
		}

		folder, err := t.open(parent, name)
		if err != nil {
			return err
		}
		defer func() { _ = folder.Close() }()

		t.reached("folder opened")

		// A save can read every folder that it copies, so only writing may be missing.
		if info.Mode().Perm()&folderMode != folderMode {
			if modeErr := folder.Chmod(".", folderMode); modeErr != nil {
				return modeErr
			}
		}

		err = t.each(ctx, folder, t.at, func(name string, _ fs.FileInfo) error {
			return t.delete(ctx, folder, name)
		})
		if err != nil {
			return err
		}
	}

	t.reached("entry looked at")

	// This deletes an empty folder, or the name alone of anything else.
	return parent.Remove(name)
}

// checkPlaces compares the two folders as they really are, because their paths can lead
// through links or, on some disks, differ in capitals only.
func (c *Cache) checkPlaces(ctx context.Context) error {
	folder, err := filepath.EvalSymlinks(c.Folder)
	if err != nil {
		return c.cannotSave(ctx, fmt.Errorf("it cannot be found: %w", reason(err)))
	}

	copied, err := filepath.EvalSymlinks(c.Copy)
	if err != nil {
		return c.cannotSave(ctx, &failure{path: ".", cause: reason(err)})
	}

	for _, pair := range [][2]string{{folder, copied}, {copied, folder}} {
		inside, err := isReallyWithin(pair[0], pair[1])
		if err != nil {
			return c.cannotSave(ctx, err)
		}

		if inside {
			return fmt.Errorf("womm saved no setup cache, because its folder %q and the clean copy %q are inside each other. If a link in womm's storage leads there, remove it. Otherwise this is a fault in womm, so please report it", c.Folder, c.Copy)
		}
	}

	return c.checkMounts(folder, copied)
}

// isReallyWithin compares each folder above a path, and what it leads to, with a folder.
func isReallyWithin(path, folder string) (bool, error) {
	top, err := os.Stat(folder)
	if err != nil {
		return false, err
	}

	for {
		info, err := os.Stat(path)
		if err != nil || os.SameFile(info, top) {
			return err == nil, err
		}

		if path == filepath.Dir(path) {
			return false, nil
		}

		path = filepath.Dir(path)
	}
}

// checkMounts makes sure that nothing is mounted in the clean copy or among the
// caches: a save would copy it, or delete what it holds. The list shows what device
// numbers do not, which is a folder of the same file system mounted a second time. It
// has no links in its paths.
func (c *Cache) checkMounts(folder, copied string) error {
	if c.mounts == "" {
		return nil
	}

	const unknown = "womm saved no setup cache, because it could not read the system's list of what is mounted: %q: %w. Make /proc available as usual"

	file, err := os.Open(c.mounts)
	if err != nil {
		return fmt.Errorf(unknown, c.mounts, reason(err))
	}
	defer func() { _ = file.Close() }()

	lines := bufio.NewScanner(file)
	lines.Buffer(nil, maxMountLine)

	// Something is mounted at / on every system.
	empty := true

	for lines.Scan() {
		// Up to here, and after any number of optional fields come a dash and three more.
		const mountPoint, options = 4, 5

		empty = false

		fields := strings.Split(lines.Text(), " ")
		if len(fields) <= options || !strings.HasPrefix(fields[mountPoint], "/") || !slices.Contains(fields[options+1:], "-") {
			return fmt.Errorf(unknown, c.mounts, fmt.Errorf("womm does not understand the line %q", shorten(lines.Text())))
		}

		// The kernel writes these characters in octal, and no others.
		point := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(fields[mountPoint])
		if point != folder && isWithin(point, folder) || point != copied && isWithin(point, copied) {
			return fmt.Errorf("womm saved no setup cache, because something is mounted at %q. Unmount it, and make sure that setup does not leave it mounted", point)
		}
	}

	if err := lines.Err(); err != nil {
		return fmt.Errorf(unknown, c.mounts, reason(err))
	}

	if empty {
		return fmt.Errorf(unknown, c.mounts, errors.New("it is empty"))
	}

	return nil
}
