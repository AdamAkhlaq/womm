package setupcache

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// assertTaken checks that there are the other cache and as many leftovers as wanted.
func assertTaken(t *testing.T, caches string, leftovers int) {
	t.Helper()

	entries, err := os.ReadDir(caches)
	must(t, err)

	for _, entry := range entries {
		switch name := entry.Name(); {
		case name == other:
			readCache(t, caches+"/"+other)
		case strings.HasPrefix(name, unfinished):
			leftovers--
		default:
			t.Errorf("there is %q", name)
		}
	}

	if leftovers != 0 {
		t.Errorf("there is %v, with %d leftovers missing", entries, leftovers)
	}
}

func TestRemove(t *testing.T) {
	t.Parallel()

	for name, put := range map[string]func(p places, path string) error{
		"a cache":  func(places, string) error { return nil },
		"no cache": func(_ places, path string) error { return os.RemoveAll(path) },
		"read-only": func(_ places, path string) error {
			return errors.Join(chmod(path+"/content", 0o500), chmod(path, 0o500))
		},
		"damaged":   func(_ places, path string) error { return os.WriteFile(path+"/"+recordName, nil, 0o600) },
		"no record": func(_ places, path string) error { return os.Remove(path + "/" + recordName) },
		"a link": func(p places, path string) error {
			return errors.Join(os.RemoveAll(path), os.Symlink(p.outside, path))
		},
		"with a link in it": func(p places, path string) error { return os.Symlink(p.outside, path+"/content/link") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			putCache(t, p.to, key, past, "deep/file")
			// This one was used longest ago, and is not in the way.
			putCache(t, p.to, other, past.Add(-time.Hour), "file")
			must(t, put(p, p.to+"/"+key))

			gittest.AssertUnchanged(t, p.outside, func() {
				gittest.AssertUnchanged(t, p.from, func() {
					must(t, c.Remove(t.Context()))
				})
			})
			assertTaken(t, p.to, 0)

			restored, err := c.Restore(t.Context())
			if err != nil || !strings.Contains(restored.Why, "there is no setup cache") {
				t.Errorf("Restore = %+v, %v, want that there is none", restored, err)
			}
		})
	}
}

// The name goes whenever womm is stopped or killed after the removal has begun.
func TestRemoveIsInterrupted(t *testing.T) {
	t.Parallel()

	for _, at := range []string{"before", "places compared", "name taken away", "folder opened", "entry looked at"} {
		for _, killed := range []bool{false, true} {
			// Killed before the name is gone, it changes nothing, and that is no removal.
			if killed && (at == "before" || at == "places compared") {
				continue
			}

			c, p := caching(t)
			putCache(t, p.to, key, past, "deep/file")
			putCache(t, p.to, other, past, "file")

			ctx, cancel := context.WithCancelCause(t.Context())
			if at == "before" {
				cancel(errTest)
			}

			c.step(func(_ int, point string) {
				if point != at {
					return
				}

				cancel(errTest)

				if killed {
					panic("killed")
				}
			})

			err := func() (err error) {
				defer func() {
					if killed && recover() == nil {
						t.Errorf("%s: nothing was killed", at)
					}
				}()

				return c.Remove(ctx)
			}()

			cancel(nil)

			if !killed && (!errors.Is(err, errTest) || errors.Is(err, ErrNotRemoved) || !strings.Contains(err.Error(), "No run restores it any more")) {
				t.Errorf("%s: error = %v, want that it was stopped and that the cache is gone", at, err)
			}

			assertTaken(t, p.to, 1)

			c.step(func(int, string) {})
			c.mustSave(t)
			assertKeys(t, p.to, key, other)
		}
	}
}

// A stop that comes when everything is deleted leaves nothing to tell the user.
func TestStoppedAfterTheLastFileIsRemoved(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	ctx, cancel := context.WithCancel(t.Context())

	defer cancel()

	last := 0

	for _, stops := range []bool{false, true} {
		putCache(t, p.to, key, past, "deep/file")

		steps := 0
		c.step(func(nth int, _ string) {
			steps = nth
			if stops && nth == last {
				cancel()
			}
		})

		must(t, c.Remove(ctx))
		assertTaken(t, p.to, 0)

		last = steps
	}

	if ctx.Err() == nil {
		t.Error("nothing stopped it")
	}
}

// Files that cannot be deleted are not a cache that can come back.
func TestRemoveLeavesFiles(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	putCache(t, p.to, key, past, "closed/file")
	putCache(t, p.to, other, past, "file")

	c.transfer = func(chosen *choice) *transfer {
		deleting := newTransfer(chosen)
		deleting.device = func(info fs.FileInfo) any { return info.Name() == "closed" }

		return deleting
	}

	err := c.Remove(t.Context())
	if !errors.Is(err, errMounted) || errors.Is(err, ErrNotRemoved) || !strings.Contains(err.Error(), "closed") || !strings.Contains(err.Error(), "no run restores it any more") {
		t.Errorf("error = %v, want only that files are left", err)
	}

	assertTaken(t, p.to, 1)

	c.transfer = newTransfer
	must(t, c.Remove(t.Context()))
	assertTaken(t, p.to, 1)
	c.mustSave(t)
	assertKeys(t, p.to, key, other)
}

// What keeps womm from removing a cache can keep it from replacing it too. The cache is
// whole then, and the error says that it can come back.
func TestNotRemoved(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		hinder      func(c *Cache, p places) error
		want        error
		permissions bool
	}{
		"mounted": {hinder: func(c *Cache, p places) error {
			c.mounts = p.outside + "/mountinfo"

			return os.WriteFile(c.mounts, []byte("1 1 1:1 / /"+mountRest+p.to+"/"+key+"/content rw - ext4 /dev/vda rw\n"), 0o600)
		}},
		"no clean copy": {hinder: func(_ *Cache, p places) error { return os.Rename(p.from, p.outside+"/from") }, want: fs.ErrNotExist},
		"a link for the caches": {hinder: func(c *Cache, p places) error {
			c.Folder = p.outside + "/link"

			return os.Symlink(p.to, c.Folder)
		}},
		"no write permission": {hinder: func(_ *Cache, p places) error { return chmod(p.to, 0o500) }, want: fs.ErrPermission, permissions: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Root may rename in every folder.
			if test.permissions && ignoresPermissions(t) {
				t.Skip("this needs a user whom permission bits stop")
			}

			c, p := caching(t)
			putCache(t, p.to, key, past, "file")
			putCache(t, p.to, other, past, "file")
			must(t, test.hinder(c, p))

			gittest.AssertUnchanged(t, filepath.Dir(p.to), func() {
				err := c.Remove(t.Context())
				if !errors.Is(err, ErrNotRemoved) || test.want != nil && !errors.Is(err, test.want) || !strings.Contains(err.Error(), c.Folder+"/"+key) {
					t.Errorf("error = %v, want ErrNotRemoved and %v", err, test.want)
				}

				if _, repeats := errors.AsType[*fs.PathError](err); repeats {
					t.Errorf("error = %#v, want only the cause", err)
				}

				if _, err := c.Save(t.Context()); err == nil {
					t.Error("a save had no trouble")
				}
			})
			assertKeys(t, p.to, key, other)
		})
	}
}

// Another program moves something above the caches after the folders were compared.
func TestRemoveStaysInTheFolderThatWasCompared(t *testing.T) {
	t.Parallel()

	for _, gone := range []bool{false, true} {
		c, p := caching(t)
		link := p.outside + "/link"
		c.Folder = link + "/to"

		putCache(t, p.to, key, past, "file")
		putCache(t, p.to, other, past, "file")
		putCache(t, p.from+"/to", key, past, "file")
		must(t, os.Symlink(filepath.Dir(p.to), link))

		c.reached = func(point string) {
			if point != "places compared" {
				return
			}

			if gone {
				must(t, os.Rename(p.to, p.outside+"/moved"))
			} else {
				must(t, os.Remove(link), os.Symlink(p.from, link))
			}
		}

		var err error

		gittest.AssertUnchanged(t, p.from, func() { err = c.Remove(t.Context()) })

		if !gone {
			must(t, err)
			assertTaken(t, p.to, 0)

			continue
		}

		if _, repeats := errors.AsType[*fs.PathError](err); repeats || !errors.Is(err, ErrNotRemoved) || !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("error = %#v, want ErrNotRemoved with only the cause", err)
		}

		assertKeys(t, p.outside+"/moved", key, other)
	}
}
