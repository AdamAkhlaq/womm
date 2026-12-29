package setupcache

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// numbered is the key of one of many caches. The one with the smallest number is first
// in every sorted list, and key comes after a few of them.
func numbered(n int) string {
	return fmt.Sprintf("%064d", n)
}

// use calls Used at a given time and checks what is there afterwards.
func (c *Cache) use(t *testing.T, now time.Time, want ...string) []string {
	t.Helper()

	c.now = func() time.Time { return now }

	unknown, err := c.Used(t.Context())
	must(t, err)
	assertKeys(t, c.Folder, want...)

	return unknown
}

func TestTwoAreKept(t *testing.T) {
	t.Parallel()

	const day = 24 * time.Hour

	for name, test := range map[string]struct {
		// ages says how long ago each cache was used.
		ages []time.Duration
		kept int
	}{
		"one":              {[]time.Duration{day}, 0},
		"two":              {[]time.Duration{2 * day, day}, 1},
		"three":            {[]time.Duration{2 * day, day, 3 * day}, 1},
		"nine":             {[]time.Duration{9 * day, 8 * day, 3 * day, 4 * day, 2 * day, 5 * day, 7 * day, 6 * day, 10 * day}, 4},
		"same time":        {[]time.Duration{day, day, day}, 0},
		"in the future":    {[]time.Duration{day, -day, -2 * day}, 2},
		"in this second":   {[]time.Duration{day, time.Millisecond, 2 * day}, 1},
		"at this moment":   {[]time.Duration{day, 0, 2 * day}, 1},
		"a fraction apart": {[]time.Duration{day, day - time.Millisecond}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, saves := range []bool{false, true} {
				c, p := caching(t)
				for i, age := range test.ages {
					putCache(t, p.to, numbered(i), past.Add(-age), "file")
				}

				if saves {
					c.now = func() time.Time { return past }
					if saved := c.mustSave(t); saved.Unknown != nil {
						t.Errorf("unknown = %q", saved.Unknown)
					}

					assertKeys(t, p.to, numbered(test.kept), key)
				} else {
					putCache(t, p.to, key, past.Add(-365*day), "file")

					if unknown := c.use(t, past, numbered(test.kept), key); unknown != nil {
						t.Errorf("unknown = %q", unknown)
					}
				}

				used, err := os.Stat(p.to + "/" + key + "/" + recordName)
				must(t, err)

				last, err := os.Stat(p.to + "/" + numbered(test.kept) + "/" + recordName)
				must(t, err)

				if !used.ModTime().After(last.ModTime()) || test.ages[test.kept] >= day && !used.ModTime().Equal(past) {
					t.Errorf("the cache was used at %v, and the other at %v", used.ModTime(), last.ModTime())
				}
			}
		})
	}
}

// The order in which caches were used counts, even when the clock goes back each time.
func TestClockGoesBack(t *testing.T) {
	t.Parallel()

	c, _ := caching(t)
	want := []string{}

	for i := range 4 {
		c.Key = numbered(i)
		c.now = func() time.Time { return past.Add(-time.Duration(i) * time.Hour) }
		c.mustSave(t)

		want = append(want, c.Key)
		assertKeys(t, c.Folder, want[max(0, len(want)-2):]...)
	}

	c.Key = numbered(2)
	c.use(t, past.Add(-time.Hour*24), numbered(2), numbered(3))

	c.Key = numbered(4)
	c.now = func() time.Time { return past.Add(-time.Hour * 48) }
	c.mustSave(t)
	assertKeys(t, c.Folder, numbered(2), numbered(4))
}

// On a disk that keeps whole seconds, the present time could be stored as the same one.
func TestWholeSeconds(t *testing.T) {
	t.Parallel()

	second := past.Truncate(time.Second)

	for name, test := range map[string]struct{ now, want time.Duration }{
		"same second": {700 * time.Millisecond, time.Second},
		"next second": {1200 * time.Millisecond, 1200 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			putCache(t, p.to, key, second.Add(-time.Hour), "file")
			putCache(t, p.to, other, second, "file")
			c.use(t, second.Add(test.now), key, other)

			if info, err := os.Stat(p.to + "/" + key + "/" + recordName); err != nil || !info.ModTime().Equal(second.Add(test.want)) {
				t.Errorf("the cache was used at %v (%v), want %v after the other", info, err, test.want)
			}
		})
	}
}

// Another program moves a link above the caches after the folders were compared.
func TestUsedStaysInTheFolderThatWasCompared(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	link := p.outside + "/link"
	elsewhere := p.from + "/to"
	c.Folder = link + "/to"

	for _, caches := range []string{p.to, elsewhere} {
		for i, name := range []string{key, other, oldest} {
			putCache(t, caches, name, past.Add(-time.Duration(i)*time.Hour), "file")
		}
	}

	must(t, os.Symlink(filepath.Dir(p.to), link))

	moved := false
	c.reached = func(point string) {
		if point == "places compared" {
			moved = true

			must(t, os.Remove(link), os.Symlink(p.from, link))
		}
	}

	gittest.AssertUnchanged(t, p.from, func() {
		_, err := c.Used(t.Context())
		must(t, err)
	})
	assertKeys(t, p.to, key, other)

	if !moved {
		t.Error("nothing moved the link")
	}
}

func TestNamesGoBeforeAnythingIsDeleted(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	putCache(t, p.to, key, past, "file")

	for i := range 4 {
		putCache(t, p.to, numbered(i), past.Add(-time.Duration(i)*time.Hour), "file")
	}

	deleting := false

	c.step(func(_ int, point string) {
		if point == "entry looked at" && !deleting {
			deleting = true

			for i := 1; i < 4; i++ {
				if _, err := os.Lstat(p.to + "/" + numbered(i)); err == nil {
					t.Errorf("%q still has its name when the deleting starts", numbered(i))
				}
			}
		}
	})

	c.use(t, past, numbered(0), key)

	if !deleting {
		t.Error("nothing was deleted")
	}
}

// assertStuck checks an error about a folder named closed, and that there are only these
// caches and one leftover.
func assertStuck(t *testing.T, caches string, err, cause error, says string, want ...string) {
	t.Helper()

	if !errors.Is(err, cause) || !strings.Contains(err.Error(), says) || !strings.Contains(err.Error(), "closed") {
		t.Errorf("error = %v, want one that says %q", err, says)
	}

	left, err := os.ReadDir(caches)
	must(t, err)

	if len(left) != len(want)+1 || !strings.HasPrefix(left[len(want)].Name(), unfinished) {
		t.Fatalf("there is %v, want the caches %q and one leftover", left, want)
	}

	for i, name := range want {
		if left[i].Name() != name {
			t.Errorf("there is %q, want %q", left[i].Name(), name)
		}

		readCache(t, caches+"/"+name)
	}
}

// What can never be removed does not keep womm from saving, and is never a cache.
func TestStuckLeftover(t *testing.T) {
	t.Parallel()

	for name, stuck := range map[string]struct {
		stick, free func(c *Cache, p places) error
		want        error
	}{
		"mounted": {func(c *Cache, _ places) error {
			c.transfer = func(chosen *choice) *transfer {
				deleting := newTransfer(chosen)
				deleting.device = func(info fs.FileInfo) any { return info.Name() == "closed" }

				return deleting
			}

			return nil
		}, func(c *Cache, _ places) error {
			c.transfer = newTransfer

			return nil
		}, errMounted},
		"without permissions": {func(_ *Cache, p places) error {
			return chmod(p.to+"/"+key+"/content/closed", 0)
		}, func(_ *Cache, p places) error {
			found, err := filepath.Glob(p.to + "/" + unfinished + "*/content/closed")
			if err != nil || len(found) != 1 {
				return errors.Join(err, errors.New("there is no such folder"))
			}

			return chmod(found[0], 0o700)
		}, fs.ErrPermission},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if errors.Is(stuck.want, fs.ErrPermission) && ignoresPermissions(t) {
				t.Skip("this needs a user whom permission bits stop")
			}

			c, p := caching(t)
			putCache(t, p.to, key, past, "closed/file")
			must(t, stuck.stick(c, p))

			for _, saves := range [][]string{{key}, {key}, {key, other}, {other, oldest}} {
				c.Key = saves[len(saves)-1]
				saved, err := c.Save(t.Context())
				must(t, err)
				assertStuck(t, p.to, saved.Left, stuck.want, "womm saved the setup cache, but", saves...)
			}

			c.Entries = []string{"typo"}

			saved, err := c.Save(t.Context())
			must(t, err)

			if saved.Why == "" {
				t.Error("a typo was saved")
			}

			assertStuck(t, p.to, saved.Left, stuck.want, "womm saved no setup cache, but", other, oldest)

			c.Entries = []string{"node_modules"}
			c.sync = func(*os.File) error { return syscall.EIO }

			_, err = c.Save(t.Context())
			if !errors.Is(err, syscall.EIO) {
				t.Errorf("error = %v, want EIO too", err)
			}

			assertStuck(t, p.to, err, stuck.want, "womm saved no setup cache, so", other, oldest)
			must(t, stuck.free(c, p))
			c.use(t, past, other, oldest)
		})
	}
}

// What may be a cache and cannot be looked at is not called something else.
func TestCacheThatCannotBeLookedAt(t *testing.T) {
	t.Parallel()

	if ignoresPermissions(t) {
		t.Skip("this needs a user whom permission bits stop")
	}

	c, p := caching(t)
	for i, name := range []string{key, other, oldest, numbered(1)} {
		putCache(t, p.to, name, past.Add(-time.Duration(i)*time.Hour), "file")
	}

	must(t, chmod(p.to+"/"+numbered(1), 0))

	unknown, err := c.Used(t.Context())
	if unknown != nil || !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), numbered(1)+`" could not be looked at`) {
		t.Errorf("Used = %q, %v, want an error about the cache", unknown, err)
	}

	must(t, chmod(p.to+"/"+numbered(1), 0o700))
	assertKeys(t, p.to, numbered(1), key, other)
}

func TestLookAtACacheFails(t *testing.T) {
	t.Parallel()

	for _, failing := range []string{numbered(1), numbered(1) + "/" + recordName} {
		c, p := caching(t)
		for i, name := range []string{key, other, numbered(1)} {
			putCache(t, p.to, name, past.Add(-time.Duration(i)*time.Hour), "file")
		}

		c.lstat = func(caches *os.Root, path string) (os.FileInfo, error) {
			if path == failing {
				return nil, &fs.PathError{Op: "lstat", Path: path, Err: syscall.EIO}
			}

			return caches.Lstat(path)
		}

		unknown, err := c.Used(t.Context())
		if unknown != nil || !errors.Is(err, syscall.EIO) || !strings.Contains(err.Error(), numbered(1)+`" could not be looked at`) {
			t.Errorf("Used = %q, %v, want an error about the cache", unknown, err)
		}

		assertKeys(t, p.to, numbered(1), key, other)
	}
}

// What is not a cache stays as it is, is named, and does not count as one of the two.
func TestWhatIsNoCacheStays(t *testing.T) {
	t.Parallel()

	const planted = 5

	for name, test := range map[string]struct {
		put     func(p places, path string) error
		isCache bool
	}{
		"no record":    {func(_ places, path string) error { return os.Remove(path + "/" + recordName) }, false},
		"empty folder": {func(_ places, path string) error { return errors.Join(os.RemoveAll(path), os.Mkdir(path, 0o700)) }, false},
		"file": {func(_ places, path string) error {
			return errors.Join(os.RemoveAll(path), os.WriteFile(path, nil, 0o600))
		}, false},
		"record a link": {func(p places, path string) error {
			return errors.Join(os.Remove(path+"/"+recordName), os.Symlink(p.outside+"/canary", path+"/"+recordName))
		}, false},
		"record a link to a cache": {func(_ places, path string) error {
			return errors.Join(os.Remove(path+"/"+recordName), os.Symlink("../"+other+"/"+recordName, path+"/"+recordName))
		}, false},
		"record a folder": {func(_ places, path string) error {
			return errors.Join(os.Remove(path+"/"+recordName), os.Mkdir(path+"/"+recordName, 0o700))
		}, false},
		"record a pipe": {func(_ places, path string) error {
			return errors.Join(os.Remove(path+"/"+recordName), syscall.Mkfifo(path+"/"+recordName, 0o600))
		}, false},
		"record unreadable": {func(_ places, path string) error { return chmod(path+"/"+recordName, 0) }, true},
		"record damaged": {func(_ places, path string) error {
			return errors.Join(os.WriteFile(path+"/"+recordName, []byte(`{"Version":2`), 0o600), os.Chtimes(path+"/"+recordName, past, past.Add(-3*time.Hour)))
		}, true},
		"read-only folders": {func(_ places, path string) error {
			return errors.Join(chmod(path+"/content/deep/er", 0o500), chmod(path+"/content/deep", 0o500), chmod(path+"/content", 0o500), chmod(path, 0o500))
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			path := p.to + "/" + numbered(planted)
			write(t, p.to+"/file of another program", p.to+"/x-"+unfinished+"y/file")
			putCache(t, p.to, "copy of a cache", past.Add(time.Hour), "file")
			putCache(t, p.to, other, past.Add(-time.Hour), "file")
			putCache(t, p.to, oldest, past.Add(-2*time.Hour), "file")
			putCache(t, p.to, numbered(planted), past.Add(-3*time.Hour), "deep/er/file")
			putCache(t, p.to, key, past.Add(-4*time.Hour), "file")
			must(t, test.put(p, path))

			before, err := os.Lstat(path)
			must(t, err)

			c.now = func() time.Time { return past }

			var unknown []string

			gittest.AssertUnchanged(t, p.outside, func() {
				unknown, err = c.Used(t.Context())
				must(t, err)
			})

			want := []string{numbered(planted), "copy of a cache", "file of another program", "x-" + unfinished + "y"}
			if test.isCache {
				want = want[1:]
			}

			assertSame(t, "what is unknown", unknown, want)

			// Whole caches are key and other. No other cache may be left.
			var there []string

			entries, err := os.ReadDir(p.to)
			must(t, err)

			for _, entry := range entries {
				there = append(there, entry.Name())
			}

			all := append([]string{key, other}, want...)
			slices.Sort(all)
			assertSame(t, "the folder of all caches", there, all)

			if after, err := os.Lstat(path); !test.isCache && (err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime())) {
				t.Errorf("%q was changed: %v", path, err)
			}
		})
	}
}

// A link in the place of a cache goes, even when there are few caches. What it leads to
// stays.
func TestLinkInThePlaceOfACache(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	putCache(t, p.outside, "cache", past.Add(time.Hour), "file")
	putCache(t, p.to, key, past, "file")
	must(t,
		os.Symlink(p.outside+"/cache", p.to+"/"+numbered(1)), os.Symlink(key, p.to+"/"+numbered(2)),
		os.Symlink("nowhere", p.to+"/"+numbered(3)), os.Symlink(p.outside, p.to+"/"+unfinished+"left"), os.Symlink(p.outside, p.to+"/another"),
	)

	gittest.AssertUnchanged(t, p.outside, func() {
		assertSame(t, "what is unknown", c.use(t, past, key, "another"), []string{"another"})
	})
}

func TestUsedFindsNoCache(t *testing.T) {
	t.Parallel()

	for name, put := range map[string]func(p places) error{
		"nothing": func(places) error { return nil },
		"link":    func(p places) error { return os.Symlink(p.outside+"/cache", p.to+"/"+key) },
		"no record": func(p places) error {
			return os.Mkdir(p.to+"/"+key, 0o700)
		},
		"record a link": func(p places) error {
			return errors.Join(os.Mkdir(p.to+"/"+key, 0o700), os.Symlink(p.outside+"/cache/"+recordName, p.to+"/"+key+"/"+recordName))
		},
		"record a link to a cache": func(p places) error {
			return errors.Join(os.Mkdir(p.to+"/"+key, 0o700), os.Symlink("../"+numbered(0)+"/"+recordName, p.to+"/"+key+"/"+recordName))
		},
		"link for the caches": func(p places) error { return errors.Join(os.Rename(p.to, p.to+"2"), os.Symlink(p.to+"2", p.to)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			putCache(t, p.outside, "cache", past, "file")

			for i := range 3 {
				putCache(t, p.to, numbered(i), past, "file")
			}

			must(t, put(p))

			gittest.AssertUnchanged(t, filepath.Dir(p.to), func() {
				want := "womm removed no old setup cache in " + strconv.Quote(p.to) + ", because it found none to mark as used"
				if name == "link for the caches" {
					want = "womm removed no old setup cache, because its folder " + strconv.Quote(p.to)
				}

				_, err := c.Used(t.Context())
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want %q", err, want)
				}

				if _, repeats := errors.AsType[*fs.PathError](err); repeats {
					t.Errorf("error = %#v, want only the cause", err)
				}

				if name == "nothing" && !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("error = %v, want that there is nothing", err)
				}
			})
		})
	}
}

// A stop between taking old caches away and deleting them leaves the rest to the next
// call.
func TestStoppedWhilePruning(t *testing.T) {
	t.Parallel()

	for _, at := range []string{"cache marked as used", "old cache taken away", "name taken away", "entry looked at"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()

			c, p := prepareOld(t)
			putCache(t, p.to, oldest, past.Add(-time.Hour), "file")

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			c.step(func(_ int, point string) {
				if point == at {
					cancel()
				}
			})

			if _, err := c.Used(ctx); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "womm was stopped") {
				t.Errorf("error = %v, want context.Canceled", err)
			}

			if left := names(t, p.to); !slices.ContainsFunc(left, func(name string) bool { return strings.HasPrefix(name, unfinished) }) {
				t.Errorf("nothing is left to remove: %q", left)
			}

			c.step(func(int, string) {})
			c.use(t, past, key, other)
		})
	}
}

// One thing that cannot be removed does not keep the others, and does not fail a save.
func TestPruningFails(t *testing.T) {
	t.Parallel()

	for _, saves := range []bool{false, true} {
		c, p := caching(t)
		write(t, p.to+"/another")
		putCache(t, p.to, key, past, "file")

		for i := range 4 {
			putCache(t, p.to, numbered(i), past.Add(-time.Duration(i)*time.Hour), fmt.Sprintf("folder%d/file", i))
		}

		c.transfer = func(chosen *choice) *transfer {
			deleting := newTransfer(chosen)
			deleting.device = func(info fs.FileInfo) any { return info.Name() == "folder2" }

			return deleting
		}

		var (
			err     error
			unknown []string
		)

		if saves {
			var saved Saved

			saved, err = c.Save(t.Context())
			must(t, err)

			err, unknown = saved.Left, saved.Unknown
		} else {
			unknown, err = c.Used(t.Context())
		}

		assertSame(t, "what is unknown", unknown, []string{"another"})

		if !errors.Is(err, errMounted) || !strings.Contains(err.Error(), "folder2") || strings.Contains(err.Error(), "womm saved") != saves {
			t.Errorf("error = %v, want one about folder2", err)
		}

		left := slices.DeleteFunc(names(t, p.to), func(name string) bool {
			return !strings.HasSuffix(name, "/file") || strings.HasPrefix(name, key)
		})
		if len(left) != 2 || left[0] != numbered(0)+"/content/folder0/file" || !strings.HasPrefix(left[1], unfinished) || !strings.HasSuffix(left[1], "/content/folder2/file") {
			t.Errorf("there is %q, want the last cache and what is mounted", left)
		}
	}
}

func TestCachesCannotBeListed(t *testing.T) {
	t.Parallel()

	c, p := prepareOld(t)
	lists := 0
	c.transfer = func(chosen *choice) *transfer {
		listing := newTransfer(chosen)
		readNames := listing.readNames
		listing.readNames = func(folder *os.File) ([]string, error) {
			lists++
			if lists == 1 {
				return nil, syscall.EIO
			}

			return readNames(folder)
		}

		return listing
	}

	gittest.AssertUnchanged(t, p.to, func() {
		if _, err := c.Used(t.Context()); !errors.Is(err, syscall.EIO) {
			t.Errorf("error = %v, want EIO", err)
		}
	})
}

// The errors of the os package name paths, and only one of them would be shown.
func TestTwoFaultsAtOnce(t *testing.T) {
	t.Parallel()

	c, p := prepareOld(t)
	listed := false
	c.transfer = func(chosen *choice) *transfer {
		failing := newTransfer(chosen)
		if chosen != nil {
			failing.copyContent = func(context.Context, *os.File, *os.File) (int64, error) { return 0, syscall.ENOSPC }

			return failing
		}

		readNames := failing.readNames
		failing.readNames = func(folder *os.File) ([]string, error) {
			if listed {
				return readNames(folder)
			}

			listed = true

			return nil, &fs.PathError{Op: "readdirent", Path: folder.Name(), Err: syscall.EIO}
		}

		return failing
	}

	_, err := c.Save(t.Context())
	if !errors.Is(err, syscall.ENOSPC) || !errors.Is(err, syscall.EIO) || !strings.Contains(err.Error(), `writing "node_modules/`) || !strings.Contains(err.Error(), "could not be listed") || strings.Contains(err.Error(), "readdirent") {
		t.Errorf("error = %v, want both faults", err)
	}

	readCache(t, p.to+"/"+key)
	readCache(t, p.to+"/"+other)

	c.transfer = newTransfer
	c.create = func(*os.Root, string) (*os.File, error) {
		return nil, &fs.PathError{Op: "openat", Path: "/path", Err: syscall.ENOSPC}
	}

	if _, err := c.Save(t.Context()); !errors.Is(err, syscall.ENOSPC) || strings.Contains(err.Error(), "openat") {
		t.Errorf("error = %v, want only the cause", err)
	}

	for _, cause := range []error{syscall.ENOSPC, errMounted} {
		joined := errors.Join(&fs.PathError{Op: "sync", Path: "/path", Err: cause}, errors.Join(nil, &os.LinkError{Op: "rename", Old: "/path", New: "/other", Err: syscall.EIO}))
		if got := reason(joined); !errors.Is(got, cause) || !errors.Is(got, syscall.EIO) || strings.Contains(got.Error(), "path") {
			t.Errorf("reason = %v, want both causes without a path", got)
		}
	}
}

func TestUseCannotBeRecorded(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	write(t, p.to+"/another")

	for i, name := range []string{key, other, oldest} {
		putCache(t, p.to, name, past.Add(-time.Duration(i)*time.Hour), "file")
	}

	looks := 0
	c.lstat = func(caches *os.Root, path string) (os.FileInfo, error) {
		info, err := caches.Lstat(path)

		// The cache goes when it was looked at and before it is marked.
		looks++
		if looks == 2 {
			must(t, os.Rename(p.to+"/"+key, p.outside+"/"+key))
		}

		return info, err
	}

	unknown, err := c.Used(t.Context())
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "could not be marked as used") {
		t.Errorf("error = %v, want that the use was not recorded", err)
	}

	assertSame(t, "what is unknown", unknown, []string{"another"})

	for _, name := range []string{other, oldest} {
		readCache(t, p.to+"/"+name)
	}
}

// Root may rename in every folder.
func TestCachesCannotBeTakenAway(t *testing.T) {
	t.Parallel()

	if ignoresPermissions(t) {
		t.Skip("this needs a user whom permission bits stop")
	}

	c, p := caching(t)
	putCache(t, p.to, key, past.Add(-time.Hour), "file")

	for i := range 3 {
		putCache(t, p.to, numbered(i), past, "file")
	}

	must(t, chmod(p.to, 0o500))

	_, err := c.Used(t.Context())
	if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), numbered(1)) || !strings.Contains(err.Error(), numbered(2)) {
		t.Errorf("error = %v, want one that names both", err)
	}

	assertKeys(t, p.to, numbered(0), numbered(1), numbered(2), key)
}

func TestSaveNamesWhatIsUnknown(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	write(t, p.to+"/another")
	assertSame(t, "what is unknown", c.mustSave(t).Unknown, []string{"another"})
}
