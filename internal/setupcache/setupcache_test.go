package setupcache

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

var (
	key   = strings.Repeat("0a", 32)
	other = strings.Repeat("0b", 32)
)

// caching returns a cache of node_modules in p.to for the copy in p.from, which has
// some files.
func caching(t *testing.T) (*Cache, places) {
	t.Helper()

	p := prepared(t)
	write(t, p.from+"/node_modules/a/file", p.from+"/node_modules/file", p.from+"/src/main.js")

	c, err := New(&Options{Folder: p.to, Key: key, Copy: p.from, Entries: []string{"node_modules"}, LeaveOut: []string{"src/main.js"}})
	must(t, err)

	// It takes long on a busy machine.
	c.sync = func(*os.File) error { return nil }

	return c, p
}

func (c *Cache) mustSave(t *testing.T) Saved {
	t.Helper()

	saved, err := c.Save(t.Context())
	must(t, err)

	if saved.Why != "" {
		t.Fatalf("nothing was saved: %s", saved.Why)
	}

	return saved
}

// readCache checks a cache as a reader must, and returns its record.
func readCache(t *testing.T, folder string) *record {
	t.Helper()

	text, err := os.ReadFile(folder + "/" + recordName) //nolint:gosec // The test made it.
	must(t, err)

	var (
		r     record
		found total
	)

	must(t, json.Unmarshal(text, &r), filepath.WalkDir(folder+"/"+contentName, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == folder+"/"+contentName {
			return err
		}

		info, err := entry.Info()
		if err == nil {
			found.add(info)
		}

		return err
	}))

	if r.Version != 1 || r.Total != found {
		t.Errorf("the record is %+v, and the cache holds %+v", r, found)
	}

	return &r
}

// assertKeys checks what is in the folder of all caches, and that each cache is whole.
func assertKeys(t *testing.T, folder string, want ...string) {
	t.Helper()

	entries, err := os.ReadDir(folder)
	must(t, err)

	var found []string

	for _, entry := range entries {
		found = append(found, entry.Name())

		if validKey.MatchString(entry.Name()) {
			readCache(t, folder+"/"+entry.Name())
		}
	}

	assertSame(t, "the folder of all caches", found, want)
}

func TestNewRefuses(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*Options){
		"no key":             func(o *Options) { o.Key = "" },
		"short key":          func(o *Options) { o.Key = key[1:] },
		"long key":           func(o *Options) { o.Key = key + "0" },
		"capitals":           func(o *Options) { o.Key = strings.ToUpper(key) },
		"path as a key":      func(o *Options) { o.Key = "../" + key[3:] },
		"line break":         func(o *Options) { o.Key = key + "\n" },
		"relative folder":    func(o *Options) { o.Folder = "caches" },
		"relative copy":      func(o *Options) { o.Copy = "copy" },
		"unclean folder":     func(o *Options) { o.Folder = "/caches/../copy" },
		"unclean copy":       func(o *Options) { o.Copy = "/copy/" },
		"folder in the copy": func(o *Options) { o.Folder = "/copy/caches" },
		"copy in the folder": func(o *Options) { o.Copy = "/caches/copy" },
		"one for both":       func(o *Options) { o.Copy = "/caches" },
		"malformed entry":    func(o *Options) { o.Entries = []string{"a**"} },
	} {
		options := Options{Folder: "/caches", Key: key, Copy: "/copy", Entries: []string{"a"}}
		if _, err := New(&options); err != nil {
			t.Fatal(err)
		}

		change(&options)

		if c, err := New(&options); c != nil || err == nil || !strings.Contains(err.Error(), "please report it") {
			t.Errorf("%s: New = %v, %v, want a fault in womm", name, c, err)
		}
	}
}

func TestSave(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	c.Entries = []string{"node_modules", "src"}
	c.LeaveOut = []string{"src/main.js", "src/deep/tracked"}
	write(t, p.from+"/src/made", p.from+"/src/deep/tracked", p.from+"/other/file", p.from+"/.git/HEAD")

	synced := false
	c.sync = func(*os.File) error {
		if synced {
			return nil
		}

		synced = true

		if slices.ContainsFunc(names(t, p.to), func(name string) bool { return strings.HasSuffix(name, recordName) }) {
			t.Error("the cache is whole before its content is on the disk")
		}

		return nil
	}

	if runtime.GOOS != "darwin" {
		write(t, p.from+"/src/\xff")
		c.LeaveOut = append(c.LeaveOut, "src/\xff")
	}

	must(t, syscall.Mkfifo(p.from+"/node_modules/pipe", 0o600), chmod(p.from+"/node_modules/a", 0o500))

	gittest.AssertUnchanged(t, p.outside, func() {
		gittest.AssertUnchanged(t, p.from, func() {
			assertSame(t, "skipped", c.mustSave(t).Skipped, []string{"node_modules/pipe"})
		})
	})

	assertKeys(t, p.to, key)
	assertSame(t, "the content", names(t, p.to+"/"+key+"/"+contentName), []string{
		"node_modules/", "node_modules/a/", "node_modules/a/file", "node_modules/file", "src/", "src/made",
	})

	want := []string{"src/deep/tracked", "src/main.js"}
	if runtime.GOOS != "darwin" {
		want = append(want, "src/\xff")
	}

	r := readCache(t, p.to+"/"+key)
	slices.SortFunc(r.LeftOut, slices.Compare)

	if string(r.Copy) != p.from || !reflect.DeepEqual(r.LeftOut, inBytes(want)) || !reflect.DeepEqual(r.Relied, inBytes([]string{"src"})) {
		t.Errorf("the record names %q, %q and %q", r.Copy, r.LeftOut, r.Relied)
	}

	for path, mode := range map[string]fs.FileMode{"": 0o700, "/" + contentName: 0o700, "/" + recordName: 0o600} {
		if info, err := os.Stat(p.to + "/" + key + path); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%q is %v (%v), want mode %v", path, info, err, mode)
		}
	}

	if !synced {
		t.Error("nothing made sure that the content is on the disk")
	}

	// The read-only folder in the old cache must not stop this.
	must(t, os.Remove(p.from+"/node_modules/file"))
	c.mustSave(t)
	assertKeys(t, p.to, key)
	assertSame(t, "the new content", names(t, p.to+"/"+key+"/"+contentName), []string{
		"node_modules/", "node_modules/a/", "node_modules/a/file", "src/", "src/made",
	})
}

// Everything that New chooses is used here.
func TestSaveWithTheRealSystem(t *testing.T) {
	t.Parallel()

	old, p := caching(t)

	c, err := New(&old.Options)
	must(t, err)

	var used *transfer

	c.transfer = func(chosen *choice) *transfer {
		if chosen == nil {
			return newTransfer(nil)
		}

		used = newTransfer(chosen)

		return used
	}

	c.mustSave(t)
	assertKeys(t, p.to, key)

	if (used.flush != nil) != (runtime.GOOS == "darwin") {
		t.Errorf("each file is flushed: %t, on %s", used.flush != nil, runtime.GOOS)
	}

	closed, err := os.Open(p.to)
	must(t, err, closed.Close())

	if err := c.sync(closed); (err != nil) != (runtime.GOOS == "linux") {
		t.Errorf("error = %v for a closed folder: only on Linux is there a call that can fail", err)
	}

	if (c.mounts != "") != (runtime.GOOS == "linux") {
		t.Errorf("the list of mounts is %q", c.mounts)
	}

	// A wrong name or a wrong place in the list would show nowhere else.
	c.Folder, c.Copy = "/", "/nowhere"
	if err := c.checkMounts(); (err != nil) != (runtime.GOOS == "linux") {
		t.Errorf("error = %v for the top folder, below which every system has mounts", err)
	}
}

func TestNothingToSave(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	c.mustSave(t)

	before := tree(t, p.to)

	for why, entries := range map[string][]string{"lists nothing": {}, `matches "typo"`: {"node_modules", "typo"}, `"!" entries`: {"src", "!src"}} {
		c.Entries = entries

		saved, err := c.Save(t.Context())
		must(t, err)

		if !strings.Contains(saved.Why, why) {
			t.Errorf("why = %q, want it to say %q", saved.Why, why)
		}

		assertSame(t, "the caches", tree(t, p.to), before)
	}

	c.Entries, c.Folder = nil, p.to+"/none"
	if saved, err := c.Save(t.Context()); err != nil || saved.Why == "" {
		t.Errorf("Save = %+v, %v without entries, want nothing looked at", saved, err)
	}
}

// step calls an action at each point that a save reaches, with the number of the point.
func (c *Cache) step(action func(nth int, point string)) {
	nth := 0
	reached := func(point string) {
		nth++
		action(nth, point)
	}

	c.reached = reached
	c.transfer = func(chosen *choice) *transfer {
		t := newTransfer(chosen)
		t.reached = reached

		return t
	}
}

// prepareOld makes an old cache with the same key and content of its own, another
// cache, and what a killed save left.
func prepareOld(t *testing.T) (*Cache, places) {
	t.Helper()

	c, p := caching(t)
	write(t, p.from+"/node_modules/old")
	c.mustSave(t)
	must(t, os.Rename(p.to+"/"+key, p.to+"/"+other))
	c.mustSave(t)
	must(t, os.Remove(p.from+"/node_modules/old"))
	write(t, p.to+"/"+unfinished+"left/content/file")

	return c, p
}

// assertLeft checks what an interrupted save left: what is there under a key is whole,
// and the other cache still is there.
func assertLeft(t *testing.T, caches, point string) {
	t.Helper()

	readCache(t, caches+"/"+other)

	if _, err := os.Lstat(caches + "/" + key); err == nil {
		readCache(t, caches+"/"+key)
	}

	if left := names(t, caches); point == "record written" && !slices.ContainsFunc(left, func(name string) bool {
		return strings.HasPrefix(name, unfinished) && strings.HasSuffix(name, "/"+recordName)
	}) {
		t.Errorf("the interrupted save left only %q", left)
	}
}

func TestInterruptedAtEveryStep(t *testing.T) {
	t.Parallel()

	for name, interrupt := range map[string]func(cancel func()){
		// Save cleans nothing up once the context has ended, so this leaves what a kill does.
		"killed": func(cancel func()) {
			cancel()
			panic("killed")
		},
		"stopped": func(cancel func()) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var points []string

			for last := 1; ; last++ {
				c, p := prepareOld(t)
				ctx, cancel := context.WithCancel(t.Context())
				point := ""

				c.step(func(nth int, name string) {
					if nth == last {
						point = name

						interrupt(cancel)
					}
				})

				err := func() (err error) {
					defer func() { _ = recover() }()

					_, err = c.Save(ctx)

					return err
				}()

				cancel()

				if point == "" {
					must(t, err)

					break
				}

				if name == "stopped" && (!errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "It was stopped first")) {
					t.Errorf("error = %v after a stop at step %d, %s", err, last, point)
				}

				points = append(points, point)

				assertLeft(t, p.to, point)

				c.step(func(int, string) {})
				c.mustSave(t)
				assertKeys(t, p.to, key, other)
			}

			for _, point := range []string{"name taken away", "entry looked at", "file looked at", "content written", "content on the disk", "record written", "old cache removed"} {
				if !slices.Contains(points, point) {
					t.Errorf("no step was %q in %q", point, points)
				}
			}
		})
	}
}

// Without the lock, the first save may fail and take the cache of the second with it.
// What is there is still whole, and no other cache suffers.
func TestAnotherSaveAtEveryStep(t *testing.T) {
	t.Parallel()

	for last := 1; ; last++ {
		c, p := prepareOld(t)
		second := *c
		done := false

		c.step(func(nth int, point string) {
			if nth == last {
				done = true

				if _, err := second.Save(t.Context()); err != nil {
					t.Errorf("the save that nothing disturbs failed at step %d, %s: %v", nth, point, err)
				}
			}
		})

		_, err := c.Save(t.Context())
		if !done {
			must(t, err)

			break
		}

		if _, statErr := os.Lstat(p.to + "/" + key); statErr == nil {
			assertKeys(t, p.to, key, other)
		} else {
			assertKeys(t, p.to, other)

			if err == nil {
				t.Errorf("the save that was disturbed at step %d says that it saved a cache, and there is none", last)
			}
		}
	}
}

func TestSavesSideBySide(t *testing.T) {
	t.Parallel()

	c, p := prepareOld(t)

	var both sync.WaitGroup
	for range 2 {
		both.Go(func() {
			for range 10 {
				// Either may fail.
				_, _ = c.Save(t.Context())
			}
		})
	}

	both.Wait()
	c.mustSave(t)
	assertKeys(t, p.to, key, other)
}

func TestSaveFails(t *testing.T) {
	t.Parallel()

	const goesOn = "womm saved no setup cache, so setup runs again next time. "

	for name, test := range map[string]struct {
		change func(t *transfer, p places) error
		cause  error
		says   []string
	}{
		"full disk": {func(t *transfer, _ places) error {
			t.copyContent = func(*os.File, *os.File) (int64, error) { return 0, syscall.ENOSPC }

			return nil
		}, syscall.ENOSPC, []string{"In its folder ", `writing "node_modules/`, "disk is not full"}},
		"changed copy": {func(t *transfer, p places) error {
			t.reached = func(point string) {
				if point == "file looked at" {
					_ = os.Mkdir(p.from+"/late", 0o700)
				}
			}

			return os.Chtimes(p.from, past, past)
		}, errChanged, []string{"In its clean copy, reading", "leaves nothing running"}},
		"folder on another device": {func(t *transfer, _ places) error {
			t.device = func(info fs.FileInfo) any { return info.Name() == "a" }

			return nil
		}, errMounted, []string{`reading "node_modules/a"`}},
		"flush": {func(t *transfer, _ places) error {
			t.setMode = func(*os.File, fs.FileMode) error {
				t.flush = func(*os.File) error { return syscall.EIO }

				return nil
			}

			return nil
		}, syscall.EIO, []string{"writing"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := prepareOld(t)
			before := tree(t, p.to+"/"+key)

			c.transfer = func(chosen *choice) *transfer {
				copying := newTransfer(chosen)
				if chosen != nil {
					must(t, test.change(copying, p))
				}

				return copying
			}

			_, err := c.Save(t.Context())
			if !errors.Is(err, test.cause) {
				t.Fatalf("error = %v, want %v", err, test.cause)
			}

			for _, part := range append(test.says, goesOn) {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error = %v, want it to say %q", err, part)
				}
			}

			assertKeys(t, p.to, key, other)
			assertSame(t, "the old cache", tree(t, p.to+"/"+key), before)
		})
	}
}

func TestSaveNotOnTheDisk(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(c *Cache) error{
		"content": func(c *Cache) error {
			c.sync = func(*os.File) error { return syscall.EIO }

			return syscall.EIO
		},
		// Nothing can be written to it.
		"record not written": func(c *Cache) error {
			c.create = func(caches *os.Root, path string) (*os.File, error) {
				file, err := create(caches, path)
				must(t, err, file.Close())

				return caches.Open(path)
			}

			return syscall.EBADF
		},
		// It takes what is written, and cannot be synced. The error depends on the system.
		"record not synced": func(c *Cache) error {
			c.create = func(*os.Root, string) (*os.File, error) {
				reader, writer, err := os.Pipe()
				t.Cleanup(func() { _ = reader.Close() })

				return writer, err
			}

			return nil
		},
		// Another program was there first.
		"record in the way": func(c *Cache) error {
			c.sync = func(caches *os.File) error {
				left, err := caches.Readdirnames(-1)
				must(t, err)

				for _, name := range left {
					if strings.HasPrefix(name, unfinished) {
						write(t, c.Folder+"/"+name+"/"+recordName)
					}
				}

				return nil
			}

			return fs.ErrExist
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := prepareOld(t)
			before := tree(t, p.to+"/"+key)
			want := change(c)

			if _, err := c.Save(t.Context()); err == nil || want != nil && !errors.Is(err, want) || !strings.Contains(err.Error(), "womm saved no setup cache") {
				t.Errorf("error = %v, want %v", err, want)
			}

			assertKeys(t, p.to, key, other)
			assertSame(t, "the old cache", tree(t, p.to+"/"+key), before)
		})
	}
}

func TestSaveOnAnOldSystem(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	c.sync = func(*os.File) error { return os.NewSyscallError("syncfs", syscall.ENOSYS) }

	if _, err := c.Save(t.Context()); !errors.Is(err, syscall.ENOSYS) || !strings.Contains(err.Error(), "lacks a call") {
		t.Errorf("error = %v, want one about the system", err)
	}

	assertKeys(t, p.to)
}

func TestUnknownLeftovers(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	c.transfer = func(chosen *choice) *transfer {
		listing := newTransfer(chosen)
		if chosen == nil {
			listing.readNames = func(*os.File) ([]string, error) { return nil, syscall.EIO }
		}

		return listing
	}

	if _, err := c.Save(t.Context()); !errors.Is(err, syscall.EIO) || !strings.Contains(err.Error(), "In its folder") {
		t.Errorf("error = %v, want one about the folder of all caches", err)
	}

	assertKeys(t, p.to)
}

func TestNameNotTakenAway(t *testing.T) {
	t.Parallel()

	c, p := prepareOld(t)

	caches, err := os.OpenRoot(p.to)
	must(t, err)

	// The folder cannot be used any more when the rename comes.
	c.transfer = func(chosen *choice) *transfer {
		must(t, caches.Close())

		return newTransfer(chosen)
	}

	if err := c.discard(t.Context(), caches, key); !errors.Is(err, os.ErrClosed) || !strings.Contains(err.Error(), "could not be removed") {
		t.Errorf("error = %v, want that the cache could not be removed", err)
	}
}

func TestFolderOfAllCachesIsReal(t *testing.T) {
	t.Parallel()

	for name, put := range map[string]func(p places) error{
		"link": func(p places) error { return os.Symlink(p.outside, p.to) },
		"link in the same folder": func(p places) error {
			return errors.Join(os.Mkdir(p.to+"2", 0o700), os.Symlink(filepath.Base(p.to)+"2", p.to))
		},
		"file":    func(p places) error { return os.WriteFile(p.to, nil, 0o600) },
		"missing": func(places) error { return nil },
		"link for the copy": func(p places) error {
			return errors.Join(os.Mkdir(p.to, 0o700), os.Rename(p.from, p.from+".moved"), os.Symlink(p.from+".moved", p.from))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			write(t, p.outside+"/"+unfinished+"canary", p.outside+"/"+key+"/canary")
			must(t, os.Remove(p.to), put(p))

			gittest.AssertUnchanged(t, p.outside, func() {
				if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), p.to) && !strings.Contains(err.Error(), "clean copy") {
					t.Errorf("error = %v, want one that says where", err)
				}
			})

			if name == "link for the copy" {
				assertKeys(t, p.to)
			}
		})
	}
}

func TestRemovalStaysInside(t *testing.T) {
	t.Parallel()

	for name, put := range map[string]func(p places, path string) error{
		"link":      func(p places, path string) error { return os.Symlink(p.outside, path) },
		"file":      func(_ places, path string) error { return os.WriteFile(path, nil, 0) },
		"hard link": func(p places, path string) error { return os.Link(p.outside+"/canary", path) },
		"pipe":      func(_ places, path string) error { return syscall.Mkfifo(path, 0o600) },
		"link inside": func(p places, path string) error {
			return errors.Join(os.MkdirAll(path+"/content", 0o700), os.Symlink(p.outside, path+"/content/out"), os.Symlink("..", path+"/content/up"))
		},
		"read-only": func(p places, path string) error {
			return errors.Join(os.MkdirAll(path+"/a/b", 0o700), os.Link(p.outside+"/canary", path+"/a/b/file"), chmod(p.outside+"/canary", 0o400), chmod(path+"/a/b", 0o500), chmod(path+"/a", 0o500))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			must(t, put(p, p.to+"/"+key), put(p, p.to+"/"+unfinished+"left"), put(p, p.to+"/kept"))

			gittest.AssertUnchanged(t, p.outside, func() { c.mustSave(t) })
			assertKeys(t, p.to, key, "kept")
		})
	}
}

// Nothing is mounted here: the tests use a list in the kernel's format and made-up
// device numbers.
func TestMounted(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		points func(p places) string
		stops  bool
	}{
		"in the copy":      {func(p places) string { return p.from + "/data" }, true},
		"among the caches": {func(p places) string { return p.to + `/a\040b` }, true},
		"at both":          {func(p places) string { return p.from + "\n1 1 1:1 / " + p.to }, false},
		"beside":           {func(p places) string { return p.from + "2/data\n1 1 1:1 / " + p.outside }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := prepareOld(t)

			// The list has no links in its paths, and the folder may be behind one.
			must(t, os.Symlink(filepath.Dir(p.to), p.outside+"/link"))
			c.Folder = p.outside + "/link/to"
			c.mounts = t.TempDir() + "/mountinfo"
			must(t, os.WriteFile(c.mounts, []byte("too short\n1 1 1:1 / "+test.points(p)+" rw - ext4 /dev/vda rw\n"), 0o600))

			if !test.stops {
				c.mustSave(t)

				return
			}

			before := tree(t, p.to)

			if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), "Unmount it") {
				t.Errorf("error = %v, want one about the mount", err)
			}

			assertSame(t, "the caches", tree(t, p.to), before)
		})
	}
}

func TestMountedAtAnOddPath(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	c.Copy = p.outside + "/a b\tc\nd\\e"
	c.mounts = t.TempDir() + "/mountinfo"
	must(t, os.Rename(p.from, c.Copy), os.WriteFile(c.mounts,
		[]byte(strings.Repeat("x", 1<<17)+"\n1 1 1:1 / "+p.outside+`/a\040b\011c\012d\134e/data rw - ext4 /dev/vda rw`), 0o600))

	if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), "Unmount it") {
		t.Errorf("error = %v, want one about the mount", err)
	}
}

// Another program puts a link in the place of a folder that is being deleted.
func TestFolderSwappedWhileRemoved(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	write(t, p.to+"/"+unfinished+"left/a/file", p.to+"/canary/file")

	c.transfer = func(chosen *choice) *transfer {
		deleting := newTransfer(chosen)
		deleting.reached = func(point string) {
			left := names(t, p.to)
			for _, name := range left {
				if chosen == nil && point == "folder looked at" && strings.HasPrefix(name, unfinished) && strings.HasSuffix(name, "/a/") {
					folder := p.to + "/" + strings.TrimSuffix(name, "/a/")
					must(t, os.Rename(folder, p.outside+"/moved"), os.Symlink("canary", folder))
				}
			}
		}

		return deleting
	}

	gittest.AssertUnchanged(t, p.to+"/canary", func() {
		if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), "could not be removed") {
			t.Errorf("error = %v, want one about the folder", err)
		}
	})

	// The save stopped there.
	assertSame(t, "the caches", slices.DeleteFunc(names(t, p.to), func(name string) bool { return strings.HasPrefix(name, unfinished) }), []string{"canary/", "canary/file"})
}

func TestUnknownMounts(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{"missing": "", "endless line": strings.Repeat("x", maxMountLine+1)} {
		c, p := caching(t)
		c.mounts = t.TempDir() + "/mountinfo"

		if content != "" {
			must(t, os.WriteFile(c.mounts, []byte(content), 0o600))
		}

		if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), "Make /proc available") || !strings.Contains(err.Error(), c.mounts) {
			t.Errorf("%s: error = %v, want one that names the list", name, err)
		}

		assertKeys(t, p.to)
	}
}

func TestOldCacheOnAnotherDevice(t *testing.T) {
	t.Parallel()

	c, p := prepareOld(t)
	c.transfer = func(chosen *choice) *transfer {
		deleting := newTransfer(chosen)
		deleting.device = func(info fs.FileInfo) any { return chosen == nil && info.Name() == contentName }

		return deleting
	}

	if _, err := c.Save(t.Context()); !errors.Is(err, errMounted) || !strings.Contains(err.Error(), "/"+contentName+`" could not be removed`) {
		t.Errorf("error = %v, want errMounted", err)
	}

	if kept := names(t, p.to); !slices.ContainsFunc(kept, func(name string) bool { return strings.HasSuffix(name, "/content/file") }) {
		t.Errorf("what is mounted was deleted: %q", kept)
	}
}
