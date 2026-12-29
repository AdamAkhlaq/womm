// Package setupcache keeps what a project's setup made, such as node_modules, for
// the next run. So far it saves a cache. Restoring one and removing old ones follow.
//
// What an entry of setup.cache selects, how a cache lies on the disk and what the
// caller owes is in docs/decisions/2026-12-28-setup-cache.md.
package setupcache

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
)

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
	// create opens the record that is to be written.
	create func(caches *os.Root, path string) (*os.File, error)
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

	c := &Cache{Options: *options, sync: syncDisk, create: create, transfer: newTransfer, reached: func(string) {}}
	if runtime.GOOS == "linux" {
		c.mounts = "/proc/self/mountinfo"
	}

	return c, nil
}

func isWithin(path, folder string) bool {
	return strings.HasPrefix(path+"/", strings.TrimSuffix(folder, "/")+"/")
}

// Save copies what the entries select from the clean copy into the cache, in place of
// one with the same key. It also removes what killed saves left.
//
// Call it when setup has succeeded and its processes are stopped, before anything else
// runs in the copy, and hold the lock of the working folder. Nothing may write in the
// copy meanwhile, because nothing compares a cache with the copy again.
//
// The cache appears whole or not at all. No error says anything about the setup, so
// the run can go on after one, with a warning.
func (c *Cache) Save(ctx context.Context) (Saved, error) {
	if len(c.Entries) == 0 {
		return Saved{Why: `"cache" lists nothing`}, nil
	}

	if err := c.checkMounts(); err != nil {
		return Saved{}, err
	}

	saved, err := c.save(ctx)
	if err != nil {
		return saved, c.cannotSave(ctx, err)
	}

	return saved, nil
}

func (c *Cache) save(ctx context.Context) (saved Saved, err error) {
	caches, err := openTop(c.Folder)
	if err != nil {
		return saved, err
	}
	defer func() { _ = caches.Close() }()

	err = c.sweep(ctx, caches)
	if err != nil {
		return saved, err
	}

	name := unfinishedName()

	// Once the context has ended, the next save sweeps instead.
	defer func() {
		if ctx.Err() == nil {
			err = errors.Join(err, c.discard(ctx, caches, name))
		}
	}()

	saved, err = c.build(ctx, caches, name)
	if err != nil || saved.Why != "" {
		return saved, err
	}

	c.reached("record written")

	err = c.discard(ctx, caches, c.Key)
	if err != nil {
		return saved, err
	}

	c.reached("old cache removed")

	if ctx.Err() != nil {
		return saved, context.Cause(ctx)
	}

	return saved, caches.Rename(name, c.Key)
}

// build makes a whole cache under a name that no reader takes for one.
func (c *Cache) build(ctx context.Context, caches *os.Root, name string) (Saved, error) {
	from, err := openTop(c.Copy)
	if err != nil {
		return Saved{}, &failure{path: ".", cause: reason(err)}
	}
	defer func() { _ = from.Close() }()

	chosen, err := choose(c.Entries, c.LeaveOut)
	if err != nil {
		return Saved{}, err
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
	if runtime.GOOS == "darwin" {
		// There, no call waits for one whole file system. See syncDisk.
		t.flush = func(handle *os.File) error { return syscall.Fsync(int(handle.Fd())) }
	}

	if err := t.tree(ctx, from, to); err != nil {
		return Saved{}, err
	}

	saved := Saved{Why: chosen.whyNothing(t.total), Skipped: t.skipped}
	if saved.Why != "" {
		return saved, nil
	}

	c.reached("content written")

	// Without this, the record could survive a power loss that the content does not.
	if err := c.sync(disk); err != nil {
		return Saved{}, err
	}

	c.reached("content on the disk")

	return saved, c.writeRecord(caches, name, &record{
		Version: layoutVersion, Copy: []byte(c.Copy), Total: t.total, LeftOut: inBytes(chosen.leftOut), Relied: inBytes(chosen.relied),
	})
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
