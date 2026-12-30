package setupcache

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

// kept is how many caches a working folder keeps.
const kept = 2

// usedCache begins what the user is told when old caches could not be removed.
const usedCache = "womm used the setup cache"

var (
	errNoCache = errors.New("it is not a setup cache")
	errLink    = errors.New("it is a link")
)

// Used marks the cache as the one used last. Then it removes all but this one and the
// one used last before it, and what killed saves left. Save and Restore do the same.
//
// Hold the lock of the working folder, because a run may be using what this removes. An
// error does not mean that this cache cannot be used, so the engine shows it as a
// warning.
//
// It returns the names of what is neither a cache nor a leftover. womm did not make
// that, so it stays.
func (c *Cache) Used(ctx context.Context) ([]string, error) {
	place, _, err := c.checkPlaces()
	if err != nil {
		return nil, notPruned(err)
	}

	caches, err := c.open(place)
	if err != nil {
		return nil, c.cannotPrune(usedCache, err)
	}
	defer func() { _ = caches.Close() }()

	return c.used(ctx, caches)
}

func notPruned(err error) error {
	return fmt.Errorf("womm removed no old setup cache, because %w", err)
}

func (c *Cache) used(ctx context.Context, caches *os.Root) ([]string, error) {
	_, err := c.usedAt(caches, c.Key)
	if err != nil {
		return nil, fmt.Errorf("womm removed no old setup cache in %q, because it found none to mark as used: %q: %w. Make sure that no other womm runs in this working folder", c.Folder, c.Key, reason(err))
	}

	unknown, err := c.prune(ctx, caches)

	switch {
	case ctx.Err() != nil:
		return unknown, fmt.Errorf("womm was stopped before it had removed all old setup caches: %w. The next save removes them", context.Cause(ctx))
	case err != nil:
		return unknown, c.cannotPrune(usedCache, err)
	default:
		return unknown, nil
	}
}

func (c *Cache) prune(ctx context.Context, caches *os.Root) ([]string, error) {
	there, err := c.others(caches)
	if err == nil {
		err = c.markUsed(caches, there.caches)
	}

	if err != nil {
		return there.unknown, err
	}

	c.reached("cache marked as used")

	doomed, failed := there.links, there.failed
	for _, old := range there.caches[min(len(there.caches), kept-1):] {
		doomed = append(doomed, old.key)
	}

	for _, name := range doomed {
		_, err := takeAway(caches, name)
		failed = append(failed, err)

		c.reached("old cache taken away")
	}

	return there.unknown, errors.Join(append(failed, c.sweep(ctx, caches))...)
}

type use struct {
	key string
	at  time.Time
}

// entries is what the folder of all caches holds besides this cache and leftovers.
type entries struct {
	// caches has the one used last first.
	caches []use
	// links have the name of a cache.
	links   []string
	unknown []string
	// failed holds an error for each that may be a cache and could not be looked at.
	failed []error
}

func (c *Cache) others(caches *os.Root) (there entries, err error) {
	names, err := c.transfer(nil).list(caches)

	// Which of two caches used at the same time goes must not depend on the disk.
	slices.Sort(names)

	for _, name := range names {
		if name == c.Key || strings.HasPrefix(name, unfinished) {
			continue
		}

		at, formErr := c.usedAt(caches, name)

		switch isKey := validKey.MatchString(name); {
		case isKey && formErr == nil:
			there.caches = append(there.caches, use{name, at})
		case isKey && errors.Is(formErr, errLink):
			there.links = append(there.links, name)
		case isKey && !errors.Is(formErr, errNoCache):
			there.failed = append(there.failed, fmt.Errorf("%q could not be looked at: %w", name, reason(formErr)))
		default:
			there.unknown = append(there.unknown, name)
		}
	}

	slices.SortStableFunc(there.caches, func(a, b use) int { return b.at.Compare(a.at) })

	return there, err
}

// usedAt fails with errLink or errNoCache when the entry has not the form of a cache. It
// does not read the record, so that a cache with a damaged one, or of another version,
// grows old like any other.
func (c *Cache) usedAt(caches *os.Root, name string) (time.Time, error) {
	folder, err := c.lstat(caches, name)
	if err != nil {
		return time.Time{}, err
	}

	if folder.Mode().Type() == os.ModeSymlink {
		return time.Time{}, errLink
	}

	file, err := c.lstat(caches, name+"/"+recordName)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || err == nil && !file.Mode().IsRegular() {
		return time.Time{}, errNoCache
	}

	if err != nil {
		return time.Time{}, err
	}

	return file.ModTime(), nil
}

// markUsed gives this cache a later time than every other has. A clock that went back
// must not make the cache used last look like the oldest.
func (c *Cache) markUsed(caches *os.Root, others []use) error {
	now := c.now()
	// Some file systems keep whole seconds only.
	if len(others) > 0 && !now.Truncate(time.Second).After(others[0].at) {
		now = others[0].at.Add(time.Second)
	}

	if err := caches.Chtimes(c.Key+"/"+recordName, time.Time{}, now); err != nil {
		return fmt.Errorf("%q could not be marked as used: %w", c.Key, reason(err))
	}

	return nil
}
