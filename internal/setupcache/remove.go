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
	"regexp"
	"slices"
	"strings"
	"syscall"
)

const (
	// unfinished starts the names of what is being built or deleted. No key looks
	// like that.
	unfinished = "unfinished-"

	maxMountLine = 1 << 20
)

// ErrNotRemoved means that Remove did not take the cache away. It may still be there, and
// then it can be restored again.
var ErrNotRemoved = errors.New("womm could not remove the setup cache, so a later run may restore it again")

// Remove makes sure that no run restores the cache any more, and deletes it. It is for a
// cache that turned out to be bad after it had been restored. There may be none.
//
// The cache first loses its name, which also happens when the context has ended. If that
// fails, the error is ErrNotRemoved. Any other error means that no more than files that
// nothing uses were left, which the next save deletes.
//
// Call it before the clean copy is removed. It looks at the copy, as Save and Restore do,
// and if womm is killed between the two, the cache that has to go is gone already. Hold
// the lock of the working folder.
func (c *Cache) Remove(ctx context.Context) error {
	place, _, err := c.checkPlaces()
	if err != nil {
		return c.notRemoved(err)
	}

	caches, err := c.open(place)
	if err != nil {
		return c.notRemoved(reason(err))
	}
	defer func() { _ = caches.Close() }()

	doomed, err := takeAway(caches, c.Key)
	if err != nil {
		return c.notRemoved(err)
	}

	c.reached("name taken away")

	err = c.delete(ctx, caches, doomed)

	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("womm was stopped before it had deleted all of a setup cache: %w. No run restores it any more, and the next save deletes the rest", context.Cause(ctx))
	default:
		return fmt.Errorf("womm removed the setup cache and no run restores it any more, but files of it are left. In its folder %q: %w. The next save tries again. Make sure that nothing is mounted there and that you may write there", c.Folder, err)
	}
}

// Clear deletes every setup cache of a working folder, and what killed saves left. The
// folder of all its caches is open already, and the path is only for messages and for the
// system's list of what is mounted. Anything that womm did not make stays there.
//
// Each cache loses its name first, so after a stop no run restores a part of one. After
// another error Clear goes on with the next cache. The caller holds the lock of the working
// folder.
func Clear(ctx context.Context, caches *os.Root, path string) error {
	return newCache(&Options{Folder: path}).clear(ctx, caches)
}

func (c *Cache) clear(ctx context.Context, caches *os.Root) error {
	err := c.checkMounts(c.Folder, c.Folder)
	if err != nil {
		return fmt.Errorf("womm removed no setup cache in %q: %w. Then try again", c.Folder, err)
	}

	top, err := caches.Stat(".")
	if err != nil {
		return c.notCleared(c.Folder, err)
	}

	c.reached("folder looked at")

	names, err := c.transfer(nil).list(caches)
	failed := []error{c.notCleared(c.Folder, err)}

	stopped := func() error {
		return fmt.Errorf("womm was stopped before it had removed every setup cache in %q: %w. Try again to remove the rest", c.Folder, context.Cause(ctx))
	}

	for _, name := range names {
		if ctx.Err() != nil {
			return stopped()
		}

		if !validKey.MatchString(name) && !unfinishedKey.MatchString(name) {
			continue
		}

		c.reached("cache chosen")

		doomed := unfinishedName()

		err := caches.Rename(name, doomed)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			failed = append(failed, c.notCleared(filepath.Join(c.Folder, name), err))

			continue
		}

		c.reached("name taken away")

		t := c.transfer(nil)
		t.at, t.onDevice = doomed, t.device(top)

		err = t.delete(ctx, caches, doomed)
		if err != nil && ctx.Err() != nil {
			return stopped()
		}

		failed = append(failed, c.notCleared(filepath.Join(c.Folder, t.at), err))
	}

	return errors.Join(failed...)
}

// notCleared returns nil for nil.
func (c *Cache) notCleared(path string, err error) error {
	if err == nil {
		return nil
	}

	// Its path is the end of the one here.
	if failed, ok := errors.AsType[*failure](err); ok {
		err = failed.cause
	}

	return fmt.Errorf("womm could not remove %q, which belongs to a setup cache: %w. Make sure that nothing is mounted there, that no program is using it and that you may change the folder it is in, then try again. If that does not help, remove it by hand, with sudo if another user made it", path, reason(err))
}

func (c *Cache) notRemoved(err error) error {
	return fmt.Errorf("%w: %w. If this happens again, make sure that nothing is mounted in %q, and remove that folder", ErrNotRemoved, err, c.Folder+"/"+c.Key)
}

// unfinishedKey is narrower than the prefix, which is enough where a run tidies up after
// runs. Go may make its text longer one day.
var unfinishedKey = regexp.MustCompile(`^` + unfinished + `[A-Z2-7]{26,}$`)

func unfinishedName() string {
	return unfinished + rand.Text()
}

// sweep deletes what killed saves left, and what was taken away. It goes on after an
// error.
func (c *Cache) sweep(ctx context.Context, caches *os.Root) error {
	names, err := c.transfer(nil).list(caches)
	if err != nil {
		err = fmt.Errorf("the folder of all setup caches could not be listed: %w", reason(err))
	}

	failed := []error{err}

	for _, name := range names {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		if strings.HasPrefix(name, unfinished) {
			failed = append(failed, c.discard(ctx, caches, name))
		}
	}

	return errors.Join(failed...)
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
// through links or, on some disks, differ in capitals only. It returns what it looked
// at, for open. Its errors go on after "because".
func (c *Cache) checkPlaces() (folder, copied place, err error) {
	folder, err = c.look(c.Folder)
	if err != nil {
		return place{}, place{}, fmt.Errorf("its folder %q is not one that womm can use: %w. Remove what is there, and womm makes it again", c.Folder, err)
	}

	copied, err = c.look(c.Copy)
	if err != nil {
		return place{}, place{}, fmt.Errorf("womm cannot use the clean copy %q: %w. Make sure that nothing else removes or moves it while womm runs", c.Copy, err)
	}

	for _, pair := range [][2]string{{folder.path, copied.path}, {copied.path, folder.path}} {
		inside, err := isReallyWithin(pair[0], pair[1])
		if err != nil {
			return place{}, place{}, fmt.Errorf("womm cannot look at each folder above %q: %w. Make sure that you may enter them all", pair[0], reason(err))
		}

		if inside {
			return place{}, place{}, fmt.Errorf("its folder %q and the clean copy %q are inside each other. If a link in womm's storage leads there, remove it. Otherwise this is a fault in womm, so please report it", c.Folder, c.Copy)
		}
	}

	c.reached("places compared")

	return folder, copied, c.checkMounts(folder.path, copied.path)
}

// place is a folder as it was when womm looked at it. Its path has no links.
type place struct {
	path string
	info fs.FileInfo
}

// look resolves the links above a folder. The folder itself may not be one, and womm
// looks at it last, so it follows no link that another program puts in its place.
func (c *Cache) look(path string) (place, error) {
	above, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return place{}, reason(err)
	}

	c.reached("links above resolved")

	p := place{path: filepath.Join(above, filepath.Base(path))}

	p.info, err = os.Lstat(p.path)
	if err == nil && !p.info.IsDir() {
		err = syscall.ENOTDIR
	}

	c.reached("place looked at")

	return p, reason(err)
}

// open opens the folder that womm looked at, and nothing that took its place. All that
// follows goes through what this returns, whatever becomes of the path.
func (c *Cache) open(p place) (*os.Root, error) {
	parent, err := os.OpenRoot(filepath.Dir(p.path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()

	folder, err := c.transfer(nil).open(parent, filepath.Base(p.path))
	if err != nil {
		return nil, err
	}

	info, err := folder.Stat(".")
	if err == nil && !os.SameFile(info, p.info) {
		err = errChanged
	}

	// A folder above that became a link may have led to another one since the first look.
	// The path is empty when it leads nowhere now.
	if now, _ := filepath.EvalSymlinks(p.path); err == nil && now != p.path {
		err = errChanged
	}

	if err != nil {
		_ = folder.Close()

		return nil, err
	}

	return folder, nil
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

	const unknown = "womm could not read the system's list of what is mounted: %q: %w. Make /proc available as usual"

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
			return fmt.Errorf("something is mounted at %q. Unmount it, and make sure that setup does not leave it mounted", point)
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
