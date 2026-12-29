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
	names, err := newTransfer(nil).list(caches)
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

// discard deletes one entry of the folder of all caches, whatever it is, if it is
// there. It first takes its name away, so that nobody finds a cache of which a part is
// gone, and so that another womm that is still building it cannot give it a key.
func (c *Cache) discard(ctx context.Context, caches *os.Root, name string) error {
	top, err := caches.Stat(".")
	if err != nil {
		return err
	}

	t := c.transfer(nil)
	t.at, t.onDevice = unfinishedName(), t.device(top)

	err = caches.Rename(name, t.at)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	c.reached("name taken away")

	if err == nil {
		err = t.delete(ctx, caches, t.at)
	}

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

// checkMounts makes sure that nothing is mounted in the clean copy or among the
// caches: a save would copy it, or delete what it holds. The list shows what device
// numbers do not, which is a folder of the same file system mounted a second time.
func (c *Cache) checkMounts() error {
	if c.mounts == "" {
		return nil
	}

	const unknown = "womm saved no setup cache, because it could not read the system's list of what is mounted: %q: %w. Make /proc available as usual"

	file, err := os.Open(c.mounts)
	if err != nil {
		return fmt.Errorf(unknown, c.mounts, reason(err))
	}
	defer func() { _ = file.Close() }()

	// The list has no links in its paths.
	folder, err := filepath.EvalSymlinks(c.Folder)
	if err != nil {
		folder = c.Folder
	}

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
		if point != folder && isWithin(point, folder) || point != c.Copy && isWithin(point, c.Copy) {
			return fmt.Errorf("womm saved no setup cache, because something is mounted at %q. Unmount it, and make sure that setup does not leave it mounted", point)
		}
	}

	if err := lines.Err(); err != nil {
		return fmt.Errorf(unknown, c.mounts, reason(err))
	}

	return nil
}
