// Package setupcache keeps what a project's setup made, such as node_modules, for
// the next run. It saves and restores a cache, and removes old ones.
//
// What an entry of setup.cache selects, how a cache lies on the disk and what the
// caller owes is in docs/decisions/2026-12-28-setup-cache.md.
package setupcache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const noEntries = `"cache" lists nothing`

var validKey = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Options says which cache is meant, and what belongs in it.
type Options struct {
	// Folder is the folder of all setup caches of the working folder. It exists.
	Folder string
	// Key is a SHA-256 in lowercase hexadecimal, over all that the setup depends on.
	Key string
	// Copy is the top folder of the clean copy, with no symbolic link in it.
	Copy string
	// Entries is setup.cache as the config holds it.
	Entries []string
	// LeaveOut holds every path in the copy that setup did not make: the files and
	// links of the snapshot, and the copy files. They are relative to the copy, with
	// slashes, and spelled as on the disk.
	LeaveOut []string
}

// Cache is the place of one setup cache, whether it exists or not.
type Cache struct {
	Options

	// The rest is replaced in tests.

	// mounts is the file in which Linux lists what is mounted. It is empty on macOS,
	// which has none.
	mounts string
	// sync returns when what was written among the caches is on the disk.
	sync func(caches *os.File) error
	// flush hands one file or folder of the content to the disk. It is nil on Linux,
	// where sync does it for all of them.
	flush func(handle *os.File) error
	// syncRecord returns when the record is on the disk, and on macOS all else too.
	syncRecord func(record *os.File) error
	// create opens the record that is to be written.
	create func(caches *os.Root, path string) (*os.File, error)
	now    func() time.Time
	// maxRecord is how large a record may be. The bound is for damaged ones.
	maxRecord int64
	// lstat looks at what may be a cache.
	lstat func(caches *os.Root, path string) (os.FileInfo, error)
	// transfer makes what copies and deletes trees.
	transfer func(*choice) *transfer
	// reached is called at each point where a test may stop womm, or do what another
	// program could do at that moment.
	reached func(point string)
}

// Saved is what Save did when it returned no error.
type Saved struct {
	// Why says, for the user, why there is no cache. It is empty when one was saved.
	Why string
	// Skipped holds the paths of the named pipes, sockets and devices that the
	// entries select and that were left out.
	Skipped []string
	// Left says, for the user, whether the cache was saved, and what went wrong when old
	// ones were to be removed. The next save tries again.
	Left error
	// Unknown is as in the result of Used.
	Unknown []string
}

// New refuses options that only a fault in womm can cause. It touches no file.
func New(options *Options) (*Cache, error) {
	const fault = "This is a fault in womm, so please report it"

	if !validKey.MatchString(options.Key) {
		return nil, fmt.Errorf("womm tried to use %q as the key of a setup cache. "+fault, shorten(options.Key))
	}

	for _, path := range []string{options.Folder, options.Copy} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return nil, fmt.Errorf("womm tried to use %q for a setup cache, which is not an absolute path in its simplest form. "+fault, path)
		}
	}

	if isWithin(options.Folder, options.Copy) || isWithin(options.Copy, options.Folder) {
		return nil, fmt.Errorf("womm tried to keep the setup caches of %q in %q, but neither may be inside the other. "+fault, options.Copy, options.Folder)
	}

	if _, err := choose(options.Entries, nil); err != nil {
		return nil, fmt.Errorf("womm accepted a malformed \"cache\" in its config: %w. "+fault, err)
	}

	c := &Cache{Options: *options, sync: syncDisk, syncRecord: (*os.File).Sync, create: create, now: time.Now, maxRecord: 64 << 20, lstat: (*os.Root).Lstat, transfer: newTransfer, reached: func(string) {}}

	switch runtime.GOOS {
	case "linux":
		c.mounts = "/proc/self/mountinfo"
	case "darwin":
		// There, no call waits for one whole file system. See syncDisk.
		c.flush = func(handle *os.File) error { return syscall.Fsync(int(handle.Fd())) }
	}

	return c, nil
}

func isWithin(path, folder string) bool {
	return strings.HasPrefix(path+"/", strings.TrimSuffix(folder, "/")+"/")
}

// Save copies what the entries select from the clean copy into the cache, in place of
// one with the same key. It also removes what killed saves left, and all caches but
// this one and the one used last before it.
//
// Call it when setup has succeeded and its processes are stopped, before anything else
// runs in the copy, and hold the lock of the working folder. Nothing may write in the
// copy meanwhile, because nothing compares a cache with the copy again.
//
// Before that, make sure that the tracked files still match the snapshot and that the
// copy files are as they were copied. A cache lacks what setup did to them, so a run
// with it could pass where this one fails.
//
// The cache appears whole or not at all. No error says anything about the setup, so
// the run can go on after one, with a warning.
func (c *Cache) Save(ctx context.Context) (Saved, error) {
	if len(c.Entries) == 0 {
		return Saved{Why: noEntries}, nil
	}

	folder, copied, err := c.checkPlaces()
	if err != nil {
		return Saved{}, fmt.Errorf("womm saved no setup cache, because %w", err)
	}

	saved, err := c.save(ctx, folder, copied)
	if err != nil {
		return saved, c.cannotSave(ctx, err)
	}

	return saved, nil
}

func (c *Cache) save(ctx context.Context, folder, copied string) (Saved, error) {
	caches, err := openTop(folder)
	if err != nil {
		return Saved{}, err
	}
	defer func() { _ = caches.Close() }()

	// What cannot be removed is in nobody's way, because no name is used twice.
	swept := c.sweep(ctx, caches)
	if ctx.Err() != nil {
		return Saved{}, context.Cause(ctx)
	}

	name := unfinishedName()

	saved, err := c.build(ctx, caches, copied, name)
	if err == nil && saved.Why == "" {
		err = c.publish(ctx, caches, name)
		if err == nil {
			var left error

			saved.Unknown, left = c.prune(ctx, caches)
			if left != nil && ctx.Err() == nil {
				saved.Left = c.cannotPrune("womm saved the setup cache", left)
			}

			return saved, nil
		}
	}

	// Once the context has ended, the next save sweeps instead.
	if ctx.Err() == nil {
		err = errors.Join(err, c.discard(ctx, caches, name))
	}

	if err != nil {
		return saved, errors.Join(err, swept)
	}

	if swept != nil {
		saved.Left = c.cannotPrune("womm saved no setup cache", swept)
	}

	return saved, nil
}

// publish gives a whole cache its key as its name, and takes it away from an older cache
// with that key. Between the two renames there is no cache, because a folder with
// something in it cannot be replaced.
func (c *Cache) publish(ctx context.Context, caches *os.Root, name string) error {
	c.reached("record written")

	if ctx.Err() != nil {
		return context.Cause(ctx)
	}

	old, err := takeAway(caches, c.Key)
	if err != nil {
		return err
	}

	c.reached("old cache out of the way")

	if err := caches.Rename(name, c.Key); err != nil {
		if old != "" {
			// The old cache is still whole. If this fails too, the next save sweeps it.
			_ = caches.Rename(old, c.Key)
		}

		return err
	}

	c.reached("cache in place")

	return nil
}

// build makes a whole cache under a name that no reader takes for one.
func (c *Cache) build(ctx context.Context, caches *os.Root, copied, name string) (Saved, error) {
	from, err := openTop(copied)
	if err != nil {
		return Saved{}, &failure{path: ".", cause: reason(err)}
	}
	defer func() { _ = from.Close() }()

	chosen, err := choose(c.Entries, c.LeaveOut)
	if err != nil {
		return Saved{}, err
	}

	if path := chosen.lost(from); path != "" {
		return Saved{Why: whyLost(path)}, nil
	}

	err = errors.Join(caches.Mkdir(name, folderMode), caches.Mkdir(name+"/"+contentName, folderMode))
	if err != nil {
		return Saved{}, err
	}

	to, err := caches.OpenRoot(name + "/" + contentName)
	if err != nil {
		return Saved{}, err
	}
	defer func() { _ = to.Close() }()

	// It is opened before anything is copied, so that it learns of every write that fails.
	disk, err := caches.Open(".")
	if err != nil {
		return Saved{}, err
	}
	defer func() { _ = disk.Close() }()

	t := c.transfer(chosen)
	if c.flush != nil {
		t.flush = func(handle *os.File) error {
			return uninterrupted(func() error { return c.flush(handle) })
		}
	}

	err = t.tree(ctx, from, to)
	if err != nil {
		return Saved{}, err
	}

	saved := Saved{Why: chosen.whyNothing(t.total), Skipped: t.skipped}
	if saved.Why != "" {
		return saved, nil
	}

	// The walk also knows of a link above a file, or of another spelling.
	if path, differs := chosen.differs(inBytes(chosen.leftOut)); differs {
		saved.Why = whyLost(path)

		return saved, nil
	}

	text, err := json.Marshal(&record{
		Version: layoutVersion, Key: c.Key, Copy: []byte(c.Copy), Total: t.total, LeftOut: inBytes(chosen.leftOut), Relied: inBytes(chosen.relied),
	})
	if err != nil {
		return Saved{}, err
	}

	if int64(len(text)) > c.maxRecord {
		saved.Why = fmt.Sprintf(`what "cache" selects holds %d files and folders of the project, and womm cannot list so many`+noCache+`Name folders that hold only what setup creates`, len(chosen.leftOut)+len(chosen.relied))

		return saved, nil
	}

	c.reached("content written")

	// Without this, the record could survive a power loss that the content does not.
	if err := uninterrupted(func() error { return c.sync(disk) }); err != nil {
		return Saved{}, err
	}

	c.reached("content on the disk")

	return saved, c.writeRecord(caches, name, text)
}

// uninterrupted repeats a system call that a signal interrupted, as Go itself does,
// but not without end.
func uninterrupted(call func() error) error {
	const attempts = 100

	var err error

	for range attempts {
		if err = call(); !errors.Is(err, syscall.EINTR) {
			break
		}
	}

	return err
}

// openTop opens a folder by its path, unless it is a link.
func openTop(path string) (*os.Root, error) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()

	return newTransfer(nil).open(parent, filepath.Base(path))
}
