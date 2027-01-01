package setupcache

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// clearAll does what Clear does, with what the test replaced.
func (c *Cache) clearAll(t *testing.T, ctx context.Context) error { //nolint:revive // As everywhere in tests.
	t.Helper()

	caches, err := os.OpenRoot(c.Folder)
	must(t, err)

	defer func() { _ = caches.Close() }()

	return c.clear(ctx, caches)
}

// within returns the names in a folder.
func within(t *testing.T, folder string) []string {
	t.Helper()

	entries, err := os.ReadDir(folder)
	must(t, err)

	var found []string
	for _, entry := range entries {
		found = append(found, entry.Name())
	}

	return found
}

func TestClear(t *testing.T) {
	t.Parallel()

	_, p := caching(t)
	putCache(t, p.to, key, past, "deep/file")
	putCache(t, p.to, other, past, "file")
	putCache(t, p.to, unfinishedName(), past, "file")
	must(t, os.Symlink(p.outside, p.to+"/"+key+"/content/link"), chmod(p.to+"/"+key+"/content/deep", 0o500), os.Symlink(p.outside, p.to+"/"+strings.Repeat("0", 64)))

	// Nothing of this is womm's.
	strangers := []string{"file", "folder/file", key[1:] + "/file", key + "0/file", strings.Repeat("A", 64), unfinished + "left/file", unfinishedName() + ".old/file", "my-" + unfinishedName(), unfinishedName()[:30]}
	for _, name := range strangers {
		write(t, p.to+"/"+name)
	}

	caches, err := os.OpenRoot(p.to)
	must(t, err)

	defer func() { _ = caches.Close() }()

	gittest.AssertUnchanged(t, p.outside, func() {
		gittest.AssertUnchanged(t, p.from, func() {
			must(t, Clear(t.Context(), caches, p.to), Clear(t.Context(), caches, p.to))
		})
	})

	for i, name := range strangers {
		strangers[i], _, _ = strings.Cut(name, "/")

		if _, err := os.Lstat(p.to + "/" + name); err != nil {
			t.Error(err)
		}
	}

	slices.Sort(strangers)
	assertSame(t, "what stays", within(t, p.to), strangers)
}

func (c *Cache) clearUnlessKilled(t *testing.T, ctx context.Context) (err error) { //nolint:revive // As everywhere in tests.
	t.Helper()

	defer func() {
		if killed := recover(); killed != nil {
			err = errTest
		}
	}()

	return c.clearAll(t, ctx)
}

// After a stop or a kill at any point, no key names a part of a cache, and the next call
// removes the rest.
func TestClearIsInterrupted(t *testing.T) {
	t.Parallel()

	for _, killed := range []bool{false, true} {
		last := 1
		for nth := 1; nth <= last; nth++ {
			c, p := caching(t)
			putCache(t, p.to, key, past, "deep/file")
			putCache(t, p.to, other, past, "file")

			ctx, cancel := context.WithCancelCause(t.Context())
			steps := 0

			c.step(func(step int, _ string) {
				steps = step
				if step != nth {
					return
				}

				cancel(errTest)

				if killed {
					panic("killed")
				}
			})

			err := c.clearUnlessKilled(t, ctx)

			cancel(nil)

			left := within(t, p.to)
			if len(left) > 0 && (!errors.Is(err, errTest) || !killed && !strings.Contains(err.Error(), "Try again")) {
				t.Errorf("step %d: error = %v with %q left, want that it was stopped", nth, err, left)
			}

			for _, name := range left {
				if validKey.MatchString(name) {
					readCache(t, p.to+"/"+name)
				}
			}

			c.step(func(int, string) {})
			must(t, c.clearAll(t, t.Context()))
			assertSame(t, "what is left", within(t, p.to), nil)

			if steps >= nth {
				last = nth + 1
			}
		}

		if last < 6 {
			t.Errorf("there were only %d steps", last)
		}
	}
}

func TestClearAfterAStop(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	putCache(t, p.to, key, past, "file")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	gittest.AssertUnchanged(t, p.to, func() {
		if err := c.clearAll(t, ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want that it was stopped", err)
		}
	})
}

func TestClearGoesOn(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	putCache(t, p.to, key, past, "closed/file")
	putCache(t, p.to, other, past, "file")

	c.transfer = func(chosen *choice) *transfer {
		deleting := newTransfer(chosen)
		deleting.device = func(info fs.FileInfo) any { return info.Name() == "closed" }

		return deleting
	}

	err := c.clearAll(t, t.Context())

	left := within(t, p.to)
	if len(left) != 1 || !strings.HasPrefix(left[0], unfinished) {
		t.Fatalf("there is %q, want what is left of one cache", left)
	}

	if whole := filepath.Join(p.to, left[0], "content", "closed"); !errors.Is(err, errMounted) || !strings.Contains(err.Error(), whole) || !strings.Contains(err.Error(), "try again") {
		t.Errorf("error = %v, want one about %s", err, whole)
	}
}

// A folder that is closed too early stands in for a disk with errors.
func TestClearAfterAnError(t *testing.T) {
	t.Parallel()

	for nth, failing := range [][]string{{""}, {"/" + key, "/" + other}} {
		c, p := caching(t)
		putCache(t, p.to, key, past, "file")
		putCache(t, p.to, other, past, "file")

		caches, err := os.OpenRoot(p.to)
		must(t, err)
		c.step(func(step int, _ string) {
			if step == nth+1 {
				must(t, caches.Close())
			}
		})

		gittest.AssertUnchanged(t, p.to, func() { err = c.clear(t.Context(), caches) })

		for _, name := range failing {
			if !errors.Is(err, os.ErrClosed) || !strings.Contains(err.Error(), strconv.Quote(p.to+name)) {
				t.Errorf("step %d: error = %v, want one about %q", nth+1, err, p.to+name)
			}
		}
	}
}

// Another womm that does not know of the lock takes a cache away.
func TestClearWhenACacheGoes(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	putCache(t, p.to, key, past, "file")
	putCache(t, p.to, other, past, "file")
	c.step(func(nth int, _ string) {
		if nth == 2 {
			must(t, os.RemoveAll(p.to+"/"+key), os.RemoveAll(p.to+"/"+other))
		}
	})
	must(t, c.clearAll(t, t.Context()))
	assertSame(t, "what is left", within(t, p.to), nil)
}

func TestClearWithAMount(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	putCache(t, p.to, key, past, "file")

	mounted := func(at string) {
		c.mounts = p.outside + "/mountinfo"
		must(t, os.WriteFile(c.mounts, []byte("1 1 1:1 / /"+mountRest+at+" rw - ext4 /dev/vda rw\n"), 0o600))
	}

	mounted(p.to + "/" + key + "/content")
	gittest.AssertUnchanged(t, p.to, func() {
		err := c.clearAll(t, t.Context())
		if err == nil || !strings.Contains(err.Error(), p.to+"/"+key+"/content") || !strings.Contains(err.Error(), "Unmount it") {
			t.Errorf("error = %v, want that something is mounted", err)
		}
	})

	// A disk for the caches alone is one that a save uses too.
	mounted(p.to)
	must(t, c.clearAll(t, t.Context()))
	assertSame(t, "what is left", within(t, p.to), nil)
}
