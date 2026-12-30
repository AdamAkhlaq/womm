package setupcache

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

var (
	key    = strings.Repeat("0a", 32)
	other  = strings.Repeat("0b", 32)
	oldest = strings.Repeat("0c", 32)
)

// caching returns a cache of node_modules in p.to for the copy in p.from, which has
// some files.
func caching(t *testing.T) (*Cache, places) {
	t.Helper()

	p := prepared(t)
	write(t, p.from+"/node_modules/a/file", p.from+"/node_modules/file", p.from+"/src/main.js")

	c, err := New(&Options{Folder: p.to, Key: key, Copy: p.from, Entries: []string{"node_modules"}, LeaveOut: []string{"src/main.js"}})
	must(t, err)

	// These take long, and TestSaveWithTheRealSystem does without this.
	c.sync = func(*os.File) error { return nil }
	c.syncRecord = c.sync
	c.flush = nil

	return c, p
}

func (c *Cache) mustSave(t *testing.T) Saved {
	t.Helper()

	saved, err := c.Save(t.Context())
	must(t, err, saved.Left)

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

	if at := filepath.Base(folder); r.Version != 1 || r.Total != found || r.Key != at && at != other {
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

	var flushed []string

	c, p := caching(t)
	c.Entries = []string{"node_modules", "src"}
	c.LeaveOut = []string{"src/main.js", "src/deep/tracked"}
	c.flush = func(handle *os.File) error {
		flushed = append(flushed, filepath.Base(handle.Name()))

		return nil
	}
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

	if string(r.Copy) != p.from || !reflect.DeepEqual(r.LeftOut, inBytes(want)) || !reflect.DeepEqual(r.Relied, inBytes([]string{"src"})) {
		t.Errorf("the record names %q, %q and %q", r.Copy, r.LeftOut, r.Relied)
	}

	for path, mode := range map[string]fs.FileMode{"": 0o700, "/" + contentName: 0o700, "/" + recordName: 0o600} {
		if info, err := os.Stat(p.to + "/" + key + path); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%q is %v (%v), want mode %v", path, info, err, mode)
		}
	}

	// Folders are opened as ".".
	slices.Sort(flushed)
	assertSame(t, "what was flushed", flushed, []string{".", ".", ".", "file", "file", "made"})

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

	if used.flush == nil && runtime.GOOS == "darwin" || used.flush != nil && runtime.GOOS != "darwin" {
		t.Errorf("each file is flushed: %t, on %s", used.flush != nil, runtime.GOOS)
	}

	closed, err := os.Open(p.to)
	must(t, err, closed.Close())

	if err := c.sync(closed); (err != nil) != (runtime.GOOS == "linux") {
		t.Errorf("error = %v for a closed folder: only on Linux is there a call that can fail", err)
	}

	if start := time.Now(); c.now().Before(start) {
		t.Error("the clock is wrong")
	}

	if err := c.syncRecord(closed); err == nil {
		t.Error("the record is not synced")
	}

	if (c.mounts != "") != (runtime.GOOS == "linux") {
		t.Errorf("the list of mounts is %q", c.mounts)
	}

	// A wrong name or a wrong place in the list would show nowhere else.
	if err := c.checkMounts("/", "/nowhere"); (err != nil) != (runtime.GOOS == "linux") {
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

// A restore would refuse each of these caches.
func TestOwnFileIsLost(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		lose func(p places, vendor string) error
		// copies is what is named when only the copying can tell.
		copies string
	}{
		"removed":        {func(_ places, vendor string) error { return os.Remove(vendor + "/own") }, ""},
		"folder removed": {func(_ places, vendor string) error { return os.RemoveAll(vendor) }, ""},
		"now a folder": {func(_ places, vendor string) error {
			return errors.Join(os.Remove(vendor+"/own"), os.Mkdir(vendor+"/own", 0o700))
		}, ""},
		"folder now a file": {func(_ places, vendor string) error {
			return errors.Join(os.RemoveAll(vendor), os.WriteFile(vendor, nil, 0o600))
		}, ""},
		"folder now a link": {func(_ places, vendor string) error {
			return errors.Join(os.Rename(vendor, vendor+"2"), os.Symlink("vendor2", vendor))
		}, "vendor"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			c.Entries = []string{"node_modules", "vendor", "!vendor/other"}
			c.LeaveOut = append(c.LeaveOut, "vendor/other", "vendor/own", "vendor/z")
			write(t, p.from+"/vendor/own", p.from+"/vendor/made")

			// The project's own links may lead nowhere, and what is not selected may be gone.
			must(t, os.Symlink("nowhere", p.from+"/vendor/z"))
			c.mustSave(t)
			must(t, test.lose(p, p.from+"/vendor"))

			copies := false
			c.step(func(_ int, point string) { copies = copies || point == "entry copied" })

			gittest.AssertUnchanged(t, p.to+"/"+key, func() {
				saved, err := c.Save(t.Context())
				if err != nil || !strings.Contains(saved.Why, strconv.Quote(cmp.Or(test.copies, "vendor/own"))+" belongs to the project") || copies != (test.copies != "") {
					t.Errorf("Save = %+v, %v, and it copied: %t", saved, err, copies)
				}
			})
			assertKeys(t, p.to, key)
		})
	}
}

// No restore reads a larger record than a save writes.
func TestRecordLimit(t *testing.T) {
	t.Parallel()

	c, p, _ := saved(t)

	// The number is written out to notice a change of the limit.
	if c.maxRecord != 64<<20 {
		t.Errorf("a record may hold %d bytes, want 64 MiB", c.maxRecord)
	}

	write(t, p.from+"/node_modules/made", p.from+"/packages/a/node_modules/made")
	c.mustSave(t)

	text, err := os.ReadFile(p.to + "/" + key + "/" + recordName) //nolint:gosec // The test made it.
	must(t, err)

	c.maxRecord = int64(len(text))
	c.mustSave(t)
	c.renew(t, p)
	c.mustRestore(t)

	c.maxRecord--

	gittest.AssertUnchanged(t, p.to+"/"+key, func() {
		saved, err := c.Save(t.Context())
		if err != nil || !strings.Contains(saved.Why, "holds 4 files and folders of the project") {
			t.Errorf("Save = %+v, %v, want that the record is too large", saved, err)
		}
	})
	assertKeys(t, p.to, key)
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

// putCache makes a whole cache with some files, used at a given time, in far fewer steps
// than a save.
func putCache(t *testing.T, caches, name string, used time.Time, files ...string) {
	t.Helper()

	folder := caches + "/" + name
	r := record{Version: layoutVersion, Key: name}
	folders := map[string]bool{}

	must(t, os.MkdirAll(folder+"/"+contentName, 0o700))

	for _, file := range files {
		write(t, folder+"/"+contentName+"/"+file)

		r.Total.Files++
		r.Total.Bytes += int64(len("in " + filepath.Base(file)))

		for above := filepath.Dir(file); above != "."; above = filepath.Dir(above) {
			folders[above] = true
		}
	}

	r.Total.Folders = len(folders)

	text, err := json.Marshal(r)
	must(t, err, os.WriteFile(folder+"/"+recordName, text, 0o600), os.Chtimes(folder+"/"+recordName, used, used))
}

// prepareOld makes an old cache with the same key and content of its own, another
// cache, and what a killed save left.
func prepareOld(t *testing.T) (*Cache, places) {
	t.Helper()

	c, p := caching(t)
	for _, name := range []string{key, other} {
		putCache(t, p.to, name, past, "node_modules/a/file", "node_modules/file", "node_modules/old")
	}

	write(t, p.to+"/"+unfinished+"left/content/file")

	return c, p
}

// assertLeft checks what an interrupted save left. The key holds the whole old cache,
// the whole new one, or nothing if womm was killed between the two renames. It is the
// new one exactly when Save says so.
func assertLeft(t *testing.T, caches, point string, killed bool, err error) {
	t.Helper()

	readCache(t, caches+"/"+other)

	if _, statErr := os.Lstat(caches + "/" + key); statErr != nil {
		if !killed || point != "old cache out of the way" {
			t.Errorf("there is no cache after %q", point)
		}
	} else if isNew := readCache(t, caches+"/"+key).Total.Files == 2; !killed && isNew != (err == nil) {
		t.Errorf("error = %v after %q, and the new cache is there: %t", err, point, isNew)
	}

	if !killed && err == nil && slices.Contains([]string{"content written", "content on the disk", "record written"}, point) {
		t.Errorf("the save went on after it was stopped at %q", point)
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
				putCache(t, p.to, oldest, past.Add(-time.Hour), "file")

				ctx, cancel := context.WithCancel(t.Context())
				point := ""

				c.step(func(nth int, name string) {
					if nth == last {
						point = name

						interrupt(cancel)
					}
				})

				saved, err := func() (saved Saved, err error) {
					defer func() { _ = recover() }()

					return c.Save(ctx)
				}()

				cancel()

				if point == "" {
					must(t, err)

					break
				}

				must(t, saved.Left)

				if err != nil && (!errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "It was stopped first")) {
					t.Errorf("error = %v after a stop at step %d, %s", err, last, point)
				}

				points = append(points, point)

				assertLeft(t, p.to, point, name == "killed", err)

				c.step(func(int, string) {})
				c.mustSave(t)
				assertKeys(t, p.to, key, other)
			}

			for _, point := range []string{"name taken away", "entry looked at", "file looked at", "content written", "content on the disk", "record written", "old cache out of the way", "cache in place", "cache marked as used", "old cache taken away"} {
				if !slices.Contains(points, point) {
					t.Errorf("no step was %q in %q", point, points)
				}
			}
		})
	}
}

func TestStoppedBeforeTheSaveBegins(t *testing.T) {
	t.Parallel()

	c, p := prepareOld(t)

	ctx, cancel := context.WithCancel(t.Context())
	c.reached = func(string) { cancel() }

	gittest.AssertUnchanged(t, p.to, func() {
		if _, err := c.Save(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want context.Canceled", err)
		}
	})
}

// Without the lock, the first save may fail. A whole cache is there all the same, and
// no other cache suffers.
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

		assertKeys(t, p.to, key, other)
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
			t.copyContent = func(context.Context, *os.File, *os.File) (int64, error) { return 0, syscall.ENOSPC }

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
		"file": func(c *Cache) error {
			c.flush = func(*os.File) error { return syscall.EIO }

			return syscall.EIO
		},
		"interrupted without end": func(c *Cache) error {
			c.sync = func(*os.File) error { return syscall.EINTR }

			return syscall.EINTR
		},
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
			c.syncRecord = (*os.File).Sync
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

func TestInterruptedCalls(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	calls := 0
	everyThird := func(*os.File) error {
		calls++
		if calls%3 != 0 {
			return os.NewSyscallError("sync", syscall.EINTR)
		}

		return nil
	}
	c.sync, c.flush = everyThird, everyThird

	c.mustSave(t)
	assertKeys(t, p.to, key)

	// Two files, two folders and the whole.
	if calls != 15 {
		t.Errorf("the system was called %d times, want 15", calls)
	}

	calls = 0
	c.flush = nil
	c.sync = func(*os.File) error {
		calls++

		return syscall.EIO
	}

	if _, err := c.Save(t.Context()); !errors.Is(err, syscall.EIO) || calls != 1 {
		t.Errorf("error = %v after %d calls, want the first", err, calls)
	}
}

func TestRenameFails(t *testing.T) {
	t.Parallel()

	c, p := prepareOld(t)
	before := tree(t, p.to+"/"+key)

	// Another program takes the new cache away.
	c.reached = func(point string) {
		if point == "old cache out of the way" {
			for _, name := range names(t, p.to) {
				if folder, found := strings.CutSuffix(name, "/content/node_modules/file"); found && strings.HasPrefix(name, unfinished) {
					if _, err := os.Lstat(p.to + "/" + folder + "/content/node_modules/old"); err != nil {
						must(t, os.Rename(p.to+"/"+folder, p.outside+"/taken"))
					}
				}
			}
		}
	}

	if _, err := c.Save(t.Context()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want that there is no such folder", err)
	}

	assertKeys(t, p.to, key, other)
	assertSame(t, "the old cache", tree(t, p.to+"/"+key), before)
}

// A path may lead through a link, or differ in capitals only.
func TestInsideEachOther(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(c *Cache, p places) error{
		"caches in the copy": func(c *Cache, p places) error {
			c.Folder = p.outside + "/link/caches"

			return errors.Join(os.Mkdir(p.from+"/caches", 0o700), os.Symlink(p.from, p.outside+"/link"))
		},
		"caches in the cached folder": func(c *Cache, p places) error {
			c.Folder = p.outside + "/link/a"

			return os.Symlink(p.from+"/node_modules", p.outside+"/link")
		},
		"copy in the caches": func(c *Cache, p places) error {
			c.Copy = p.outside + "/link/copy"

			return errors.Join(os.Rename(p.from, p.to+"/copy"), os.Symlink(p.to, p.outside+"/link"))
		},
		"the same": func(c *Cache, p places) error {
			c.Folder = p.outside + "/link/from"

			return os.Symlink(filepath.Dir(p.from), p.outside+"/link")
		},
		"caches cannot be found": func(c *Cache, p places) error {
			c.Folder = p.outside + "/none/caches"

			return nil
		},
		"copy cannot be found": func(c *Cache, p places) error {
			c.Copy = p.outside + "/none/copy"

			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			must(t, change(c, p))

			want := "inside each other"
			if strings.Contains(name, "cannot") {
				want = "no such file"
			}

			gittest.AssertUnchanged(t, filepath.Dir(p.from), func() {
				if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want it to say %q", err, want)
				}
			})
		})
	}
}

// Another program moves a link above one of the two folders after they were compared.
func TestLinkMovedAfterTheComparison(t *testing.T) {
	t.Parallel()

	for name, move := range map[string]func(c *Cache, p places, link string) error{
		"above the caches": func(c *Cache, p places, link string) error {
			c.Folder = link + "/to"

			return os.Mkdir(p.from+"/to", 0o700)
		},
		"above the copy": func(c *Cache, p places, link string) error {
			c.Copy = link + "/from"

			return errors.Join(os.Mkdir(p.from+"/from", 0o700), os.Mkdir(p.from+"/from/node_modules", 0o700), os.WriteFile(p.from+"/from/node_modules/wrong", nil, 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			link := p.outside + "/link"
			must(t, os.Symlink(filepath.Dir(p.to), link), move(c, p, link))

			c.reached = func(point string) {
				if point == "places compared" {
					must(t, os.Remove(link), os.Symlink(p.from, link))
				}
			}

			gittest.AssertUnchanged(t, p.from, func() { c.mustSave(t) })
			assertKeys(t, p.to, key)

			if _, err := os.Lstat(p.to + "/" + key + "/" + contentName + "/node_modules/wrong"); err == nil {
				t.Error("the cache holds what is in another folder")
			}
		})
	}
}

func TestCapitalsLeadToTheSameFolder(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	must(t, os.Mkdir(p.from+"/caches", 0o700))

	c.Folder = filepath.Dir(p.from) + "/FROM/caches"
	if _, err := os.Stat(c.Folder); err != nil {
		t.Skip("this disk tells capitals apart")
	}

	gittest.AssertUnchanged(t, filepath.Dir(p.from), func() {
		if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), "inside each other") {
			t.Errorf("error = %v, want that they are inside each other", err)
		}
	})
}

func TestFolderAboveCannotBeRead(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	if inside, err := isReallyWithin(p.outside+"/none/folder", p.to); inside || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("isReallyWithin = %t, %v, want an error", inside, err)
	}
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

	saved, err := c.Save(t.Context())
	must(t, err)

	if !errors.Is(saved.Left, syscall.EIO) || !strings.Contains(saved.Left.Error(), "In its folder") {
		t.Errorf("left = %v, want one about the folder of all caches", saved.Left)
	}

	assertKeys(t, p.to, key)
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
				want := "its folder " + strconv.Quote(p.to) + " is not one"
				if name == "link for the copy" {
					want = "womm cannot use the clean copy"
				}

				if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), want) {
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
			must(t, put(p, p.to+"/"+key), put(p, p.to+"/"+unfinished+"left"), put(p, p.to+"/kept"), put(p, p.to+"/x-"+unfinished+"y"))

			gittest.AssertUnchanged(t, p.outside, func() { c.mustSave(t) })
			assertKeys(t, p.to, key, "kept", "x-"+unfinished+"y")
		})
	}
}

// mountRest ends a line in the list of mounts and begins the next one.
const mountRest = " rw shared:1 master:2 - ext4 /dev/vda rw\n1 1 1:1 / "

// Nothing is mounted here: the tests use a list in the kernel's format and made-up
// device numbers.
func TestMounted(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		points func(p places) string
		stops  bool
	}{
		"in the copy":      {func(p places) string { return p.from + "/data" }, true},
		"second":           {func(p places) string { return "/" + mountRest + p.from + "/data" }, true},
		"among the caches": {func(p places) string { return p.to + `/a\040b` }, true},
		"at both":          {func(p places) string { return p.from + mountRest + p.to }, false},
		"beside":           {func(p places) string { return p.from + "2/data" + mountRest + p.outside }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := prepareOld(t)

			// The list has no links in its paths, and the folder may be behind one.
			must(t, os.Symlink(filepath.Dir(p.to), p.outside+"/link"))
			c.Folder, c.Copy = p.outside+"/link/to", p.outside+"/link/from"
			c.mounts = t.TempDir() + "/mountinfo"
			must(t, os.WriteFile(c.mounts, []byte("1 1 1:1 / "+test.points(p)+" rw - ext4 /dev/vda rw\n"), 0o600))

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
		[]byte("1 1 1:1 / /"+strings.Repeat("x", 1<<17)+mountRest+p.outside+`/a\040b\011c\012d\134e/data rw - ext4 /dev/vda rw`), 0o600))

	if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), "Unmount it") {
		t.Errorf("error = %v, want one about the mount", err)
	}
}

// Another program puts a link in the place of a folder that is being deleted.
func TestFolderSwappedWhileRemoved(t *testing.T) {
	t.Parallel()

	for _, at := range []string{"folder looked at", "folder opened"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			write(t, p.to+"/"+unfinished+"left/a/file", p.to+"/canary/file")
			must(t, chmod(p.to+"/"+unfinished+"left", 0o500), chmod(p.to+"/canary", 0o500))

			c.transfer = func(chosen *choice) *transfer {
				deleting := newTransfer(chosen)
				deleting.reached = func(point string) {
					for _, name := range names(t, p.to) {
						if folder, found := strings.CutSuffix(name, "/a/"); found && strings.HasPrefix(folder, unfinished) && chosen == nil && point == at {
							must(t, os.Rename(p.to+"/"+folder, p.to+"/moved"), os.Symlink("canary", p.to+"/"+folder))
						}
					}
				}

				return deleting
			}

			gittest.AssertUnchanged(t, p.to+"/canary", func() {
				saved, err := c.Save(t.Context())
				must(t, err)

				// The second look finds only the link.
				if saved.Left != nil {
					t.Errorf("left = %v", saved.Left)
				}
			})

			if info, err := os.Lstat(p.to + "/canary"); err != nil || info.Mode().Perm() != 0o500 {
				t.Errorf("the folder is %v (%v), want mode 0500", info, err)
			}
		})
	}
}

func TestStoppedWhileRemoving(t *testing.T) {
	t.Parallel()

	for _, folder := range []string{unfinished + "left/", unfinished} {
		stopWhileRemoving(t, folder)
	}
}

func stopWhileRemoving(t *testing.T, before string) {
	t.Helper()

	c, p := caching(t)
	write(t, p.to+"/"+before+"a", p.to+"/"+before+"b", p.to+"/"+before+"c")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	c.step(func(_ int, point string) {
		if point == "entry looked at" {
			cancel()
		}
	})

	if _, err := c.Save(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}

	if left := slices.DeleteFunc(names(t, p.to), func(name string) bool { return strings.HasSuffix(name, "/") }); len(left) != 2 {
		t.Errorf("there is %q, want two files", left)
	}
}

// This only reads. Something is mounted at /dev on Linux and on macOS.
func TestDevice(t *testing.T) {
	t.Parallel()

	top, err := os.Stat("/")
	must(t, err)

	mounted, err := os.Stat("/dev")
	must(t, err)

	if device(top) == device(mounted) {
		t.Errorf("/ and /dev are both on device %v", device(top))
	}
}

func TestUnknownMounts(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{
		"missing":        "none",
		"empty":          "",
		"endless line":   "1 1 1:1 / / rw - ext4 /dev/vda rw\n" + strings.Repeat("x", maxMountLine+1),
		"garbage":        "garbage\n",
		"too short":      "1 1 1:1 / /",
		"tabs":           "1\t1\t1:1\t/\t/\trw\t-\text4\t/dev/vda\trw\n",
		"no dash":        "1 1 1:1 / / rw shared:1 ext4 /dev/vda rw\n",
		"early dash":     "1 1 1:1 / / - shared:1 ext4 /dev/vda rw\n",
		"no path":        "1 1 1:1 / x rw - ext4 /dev/vda rw\n",
		"garbage at end": "1 1 1:1 / / rw - ext4 /dev/vda rw\ngarbage",
	} {
		c, p := caching(t)
		c.mounts = t.TempDir() + "/mountinfo"

		if name != "missing" {
			must(t, os.WriteFile(c.mounts, []byte(content), 0o600))
		}

		if _, err := c.Save(t.Context()); err == nil || !strings.Contains(err.Error(), "Make /proc available") || !strings.Contains(err.Error(), c.mounts) {
			t.Errorf("%s: error = %v, want one that names the list", name, err)
		}

		assertKeys(t, p.to)
	}
}

// Another program writes in the old cache when nothing but its own folder is left.
func TestOldCacheIsFilledAgain(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	c.mustSave(t)

	c.transfer = func(chosen *choice) *transfer {
		deleting := newTransfer(chosen)
		deleting.reached = func(point string) {
			if left := names(t, p.to); chosen == nil && point == "entry looked at" && strings.HasPrefix(left[len(left)-1], unfinished) && strings.Count(left[len(left)-1], "/") == 1 {
				write(t, p.to+"/"+left[len(left)-1]+"late")
			}
		}

		return deleting
	}

	saved, err := c.Save(t.Context())
	must(t, err)

	if !errors.Is(saved.Left, syscall.ENOTEMPTY) {
		t.Errorf("left = %v, want that the folder is not empty", saved.Left)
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

	saved, err := c.Save(t.Context())
	must(t, err)

	if !errors.Is(saved.Left, errMounted) || !strings.Contains(saved.Left.Error(), "womm saved the setup cache") || strings.Count(saved.Left.Error(), "/"+contentName+`" could not be removed`) != 2 {
		t.Errorf("left = %v, want errMounted for both", saved.Left)
	}

	isKept := func(file string) {
		if kept := names(t, p.to); !slices.ContainsFunc(kept, func(name string) bool {
			return strings.HasPrefix(name, unfinished) && strings.HasSuffix(name, "/content/"+file)
		}) {
			t.Errorf("what is mounted was deleted: %q", kept)
		}
	}

	isKept("file")

	isKept("node_modules/old")

	if readCache(t, p.to+"/"+key).Total.Files != 2 {
		t.Error("the new cache is not there")
	}
}
