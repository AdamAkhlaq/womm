package setupcache

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

var errTest = errors.New("interrupted by the test")

// fresh puts the project's own files into an empty clean copy.
func fresh(t *testing.T, p places) {
	t.Helper()

	files := []string{p.from + "/src/main.js", p.from + "/packages/a/package.json", p.from + "/packages/a/node_modules/tracked"}
	write(t, files...)

	for _, file := range files {
		must(t, os.Chtimes(file, past, past))
	}
}

// saved returns a cache that was saved from a copy that setup had filled, the copy as it
// was then, and a fresh copy in its place.
func saved(t *testing.T) (*Cache, places, []string) {
	t.Helper()

	c, p := caching(t)
	c.Entries = []string{"**/node_modules"}
	c.LeaveOut = []string{"src/main.js", "packages/a/package.json", "packages/a/node_modules/tracked"}
	fresh(t, p)
	write(t, p.from+"/packages/a/node_modules/made")
	must(t, os.Chtimes(p.from+"/node_modules/a", past, past), chmod(p.from+"/node_modules/a", 0o500))
	c.mustSave(t)

	was := made(t, p)

	c.renew(t, p)

	return c, p, was
}

// renew replaces the copy by a fresh one.
func (c *Cache) renew(t *testing.T, p places) {
	t.Helper()

	old, err := os.MkdirTemp(filepath.Dir(p.from), "old") //nolint:usetesting // A rename needs the same disk.
	must(t, err, os.Rename(p.from, old+"/from"), os.Mkdir(p.from, 0o700))
	fresh(t, p)
}

// made describes the copy without the folders of the project, whose times are nobody's.
func made(t *testing.T, p places) []string {
	t.Helper()

	return slices.DeleteFunc(tree(t, p.from), func(line string) bool {
		return slices.ContainsFunc([]string{"src", "packages", "packages/a", "packages/a/node_modules"}, func(path string) bool {
			return strings.HasPrefix(line, `"`+path+`" d`)
		})
	})
}

func (c *Cache) mustRestore(t *testing.T) Restored {
	t.Helper()

	restored, err := c.Restore(t.Context())
	must(t, err, restored.Left)

	if restored.Why != "" {
		t.Fatalf("nothing was restored: %s", restored.Why)
	}

	return restored
}

func TestRestore(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	c.Entries = []string{"**/node_modules", "dist/*.js", "logs/"}
	c.LeaveOut = []string{"src/main.js", "packages/a/package.json", "packages/a/node_modules/tracked"}
	in := func(name string) string { return p.from + "/node_modules/" + name }

	fresh(t, p)
	write(t, in(".bin/run"), in("read-only/below/file"), in("line\nbreak"), in("git/.git/HEAD"), in("src"), in("a/packages"), p.from+"/packages/a/node_modules/made", p.from+"/dist/out.js")

	if runtime.GOOS != "darwin" {
		write(t, in("caf\xe9"))
	}

	must(t,
		os.Mkdir(in("empty"), 0o700), os.Mkdir(p.from+"/logs", 0o700), os.WriteFile(in("nothing"), nil, 0o600),
		os.Symlink(p.outside, in("out")), os.Symlink("../.bin/run", in("a/run")), os.Symlink("nowhere", in("broken")),
		chmod(in(".bin/run"), 0o755), chmod(in("read-only/below/file"), 0o444), chmod(in("empty"), 0o750),
		os.Chtimes(in(".bin/run"), past, past), os.Chtimes(in("read-only/below"), past, past), os.Chtimes(in("read-only"), past, past),
		chmod(in("read-only/below"), 0o500), chmod(in("read-only"), 0o555),
	)

	putCache(t, p.to, other, past, "file")
	putCache(t, p.to, oldest, past.Add(-time.Hour), "file")
	c.now = func() time.Time { return past.Add(-time.Minute) }
	c.mustSave(t)
	putCache(t, p.to, oldest, past.Add(-time.Hour), "file")
	write(t, p.to+"/another")

	want := made(t, p)
	cache := p.to + "/" + key
	content := tree(t, cache+"/"+contentName)

	c.renew(t, p)

	now := past.Add(time.Hour)
	c.now = func() time.Time { return now }

	var restored Restored

	gittest.AssertUnchanged(t, p.outside, func() { restored = c.mustRestore(t) })

	assertSame(t, "the copy", made(t, p), want)
	assertSame(t, "the content of the cache", tree(t, cache+"/"+contentName), content)
	assertSame(t, "what is unknown", restored.Unknown, []string{"another"})

	if r := readCache(t, cache); restored.Files != r.Total.Files || restored.Bytes != r.Total.Bytes || restored.Files < 8 || restored.Bytes < 40 {
		t.Errorf("Restore = %+v, want what the record says: %+v", restored, r.Total)
	}

	if info, err := os.Stat(cache + "/" + recordName); err != nil || !info.ModTime().Equal(now) {
		t.Errorf("the cache was used at %v (%v), want %v", info, err, now)
	}

	if _, err := os.Lstat(p.to + "/" + oldest); err == nil {
		t.Error("the oldest of three caches is still there")
	}

	// Setup has run already.
	gittest.AssertUnchanged(t, p.from, func() {
		if again, err := c.Restore(t.Context()); err != nil || !strings.Contains(again.Why, errInTheWay.Error()) {
			t.Errorf("Restore = %+v, %v in a full copy, want nothing restored", again, err)
		}
	})
}

// changeRecord writes the record anew, as womm would write it.
func changeRecord(p places, change func(r *record)) error {
	var r record

	path := p.to + "/" + key + "/" + recordName

	text, err := os.ReadFile(path) //nolint:gosec // The test made it.
	if err == nil {
		err = json.Unmarshal(text, &r)
	}

	change(&r)

	text, encodeErr := json.Marshal(r)

	return errors.Join(err, encodeErr, os.WriteFile(path, text, 0o600))
}

// changeText changes the text of the record.
func changeText(p places, before, after string) error {
	path := p.to + "/" + key + "/" + recordName

	text, err := os.ReadFile(path) //nolint:gosec // The test made it.
	if err == nil && !strings.Contains(string(text), before) {
		err = errors.New("the record does not have " + before)
	}

	return errors.Join(err, os.WriteFile(path, []byte(strings.Replace(string(text), before, after, 1)), 0o600)) //nolint:gosec // As above.
}

// Whatever is wrong is found before anything is written, and setup can run.
func TestNoCacheToRestore(t *testing.T) {
	t.Parallel()

	const damaged = "it is damaged"

	differs := errNotSaved.Error()
	notSelected := `no entry in "cache" selects it`
	inTheWay := errInTheWay.Error()

	for name, test := range map[string]struct {
		change func(c *Cache, p places) error
		why    string
	}{
		"none":         {func(_ *Cache, p places) error { return os.Rename(p.to+"/"+key, p.outside+"/moved") }, "no setup cache for this setup yet"},
		"another key":  {func(c *Cache, _ places) error { c.Key = other; return nil }, "no setup cache for this setup yet"},
		"no entries":   {func(c *Cache, _ places) error { c.Entries = nil; return nil }, "lists nothing"},
		"another name": {func(c *Cache, p places) error { c.Key = other; return os.Rename(p.to+"/"+key, p.to+"/"+other) }, "it was saved as"},
		"another path": {func(c *Cache, p places) error { c.Copy += "2"; return os.Rename(p.from, c.Copy) }, "it was made at"},
		"path through a link": {func(c *Cache, p places) error {
			c.Copy = filepath.Dir(p.from) + "/link/from"

			return os.Symlink(".", filepath.Dir(p.from)+"/link")
		}, "it was made at"},

		"cache a link": {func(_ *Cache, p places) error {
			return errors.Join(os.Rename(p.to+"/"+key, p.to+"/moved"), os.Symlink("moved", p.to+"/"+key))
		}, "not a directory"},
		"cache a file": {func(_ *Cache, p places) error {
			return errors.Join(os.Rename(p.to+"/"+key, p.to+"/moved"), os.WriteFile(p.to+"/"+key, nil, 0o600))
		}, "not a directory"},
		"no record": {func(_ *Cache, p places) error { return os.Remove(p.to + "/" + key + "/" + recordName) }, `"record.json": no such file`},
		"record a link": {func(_ *Cache, p places) error {
			record := p.to + "/" + key + "/" + recordName

			return errors.Join(os.Rename(record, p.to+"/"+key+"/moved"), os.Symlink("moved", record))
		}, "it is not a file"},
		"record a folder": {func(_ *Cache, p places) error {
			return errors.Join(os.Remove(p.to+"/"+key+"/"+recordName), os.Mkdir(p.to+"/"+key+"/"+recordName, 0o700))
		}, "it is not a file"},
		"record a pipe": {func(_ *Cache, p places) error {
			return errors.Join(os.Remove(p.to+"/"+key+"/"+recordName), syscall.Mkfifo(p.to+"/"+key+"/"+recordName, 0o600))
		}, "it is not a file"},
		"record too large": {func(c *Cache, p places) error {
			info, err := os.Stat(p.to + "/" + key + "/" + recordName)
			if err == nil {
				c.maxRecord = info.Size() - 1
			}

			return err
		}, "it is too large"},
		"record empty": {func(_ *Cache, p places) error { return os.Truncate(p.to+"/"+key+"/"+recordName, 0) }, damaged},
		"record null": {func(_ *Cache, p places) error {
			return os.WriteFile(p.to+"/"+key+"/"+recordName, []byte("null"), 0o600)
		}, "of version 0"},
		"text after it":  {func(_ *Cache, p places) error { return changeText(p, "]}", "]}{}") }, damaged},
		"line after it":  {func(_ *Cache, p places) error { return changeText(p, "]}", "]}\n") }, damaged},
		"field twice":    {func(_ *Cache, p places) error { return changeText(p, "{", `{"Version":1,`) }, damaged},
		"other capitals": {func(_ *Cache, p places) error { return changeText(p, `"Key"`, `"key"`) }, damaged},
		"unknown field":  {func(_ *Cache, p places) error { return changeText(p, "{", `{"More":1,`) }, damaged},
		"no totals":      {func(_ *Cache, p places) error { return changeText(p, `"Total"`, `"Other"`) }, damaged},

		"version": {func(_ *Cache, p places) error { return changeRecord(p, func(r *record) { r.Version++ }) }, "it is of version 2, and this womm uses version 1"},
		"key":     {func(_ *Cache, p places) error { return changeRecord(p, func(r *record) { r.Key = other }) }, "it was saved as"},
		"copy": {func(_ *Cache, p places) error {
			return changeRecord(p, func(r *record) { r.Copy = append(r.Copy, '/') })
		}, "it was made at"},
		"long key": {func(_ *Cache, p places) error {
			return changeRecord(p, func(r *record) { r.Key = strings.Repeat("0a", 5000) })
		}, "it was saved as"},
		"long copy": {func(_ *Cache, p places) error {
			return changeRecord(p, func(r *record) { r.Copy = bytes.Repeat([]byte("/a"), 5000) })
		}, "it was made at"},
		"files":   {func(_ *Cache, p places) error { return changeRecord(p, func(r *record) { r.Total.Files++ }) }, differs},
		"links":   {func(_ *Cache, p places) error { return changeRecord(p, func(r *record) { r.Total.Links++ }) }, differs},
		"folders": {func(_ *Cache, p places) error { return changeRecord(p, func(r *record) { r.Total.Folders-- }) }, differs},
		"bytes":   {func(_ *Cache, p places) error { return changeRecord(p, func(r *record) { r.Total.Bytes-- }) }, differs},
		"folder that it relies on": {func(_ *Cache, p places) error {
			return changeRecord(p, func(r *record) { r.Relied = append(r.Relied, []byte("../outside")) })
		}, differs},

		"relies on no folder": {func(_ *Cache, p places) error {
			return changeRecord(p, func(r *record) { r.Relied = [][]byte{} })
		}, `"packages": this folder belongs to the project now`},
		"relies on one folder less": {func(_ *Cache, p places) error {
			return changeRecord(p, func(r *record) {
				r.Relied = slices.DeleteFunc(r.Relied, func(path []byte) bool { return string(path) == "packages/a/node_modules" })
			})
		}, `"packages/a/node_modules": this folder belongs to the project now`},
		"null for the folders": {func(_ *Cache, p places) error { return changeRecord(p, func(r *record) { r.Relied = nil }) }, damaged},
		"null for the files":   {func(_ *Cache, p places) error { return changeRecord(p, func(r *record) { r.LeftOut = nil }) }, damaged},

		"no content": {func(_ *Cache, p places) error { return os.Rename(p.to+"/"+key+"/content", p.to+"/moved") }, `"content": no such file`},
		"content a link": {func(_ *Cache, p places) error {
			return errors.Join(os.Rename(p.to+"/"+key+"/content", p.to+"/"+key+"/moved"), os.Symlink("moved", p.to+"/"+key+"/content"))
		}, `"content": not a directory`},
		"content empty": {func(_ *Cache, p places) error {
			return errors.Join(os.Rename(p.to+"/"+key+"/content", p.to+"/moved"), os.Mkdir(p.to+"/"+key+"/content", 0o700))
		}, `so setup runs again: ` + differs},
		"file removed": {func(_ *Cache, p places) error { return os.Remove(p.to + "/" + key + "/content/node_modules/file") }, differs},
		"file added": {func(_ *Cache, p places) error {
			return os.WriteFile(p.to+"/"+key+"/content/node_modules/more", nil, 0o600)
		}, differs},
		"file shorter": {func(_ *Cache, p places) error { return os.Truncate(p.to+"/"+key+"/content/node_modules/file", 1) }, differs},
		"file a link": {func(_ *Cache, p places) error {
			return errors.Join(os.Remove(p.to+"/"+key+"/content/node_modules/file"), os.Symlink("a/file", p.to+"/"+key+"/content/node_modules/file"))
		}, differs},
		"pipe added": {func(_ *Cache, p places) error {
			return syscall.Mkfifo(p.to+"/"+key+"/content/node_modules/pipe", 0o600)
		}, `: reading "node_modules/pipe": ` + differs},
		"a repository": {func(_ *Cache, p places) error {
			return errors.Join(os.Mkdir(p.to+"/"+key+"/content/.git", 0o700), changeRecord(p, func(r *record) { r.Total.Folders++ }))
		}, `: reading ".git": ` + differs},

		// The counts are still what the record says when a file is only moved.
		"file moved out": {func(_ *Cache, p places) error {
			return os.Rename(p.to+"/"+key+"/content/node_modules/file", p.to+"/"+key+"/content/file")
		}, `: reading "file": ` + notSelected},
		"file moved to a folder on the way": {func(_ *Cache, p places) error {
			return os.Rename(p.to+"/"+key+"/content/node_modules/file", p.to+"/"+key+"/content/packages/a/file")
		}, `: reading "packages/a/file": ` + notSelected},
		"link that is not selected": {func(_ *Cache, p places) error {
			return errors.Join(os.Symlink("a", p.to+"/"+key+"/content/packages/link"), changeRecord(p, func(r *record) { r.Total.Links++ }))
		}, `: reading "packages/link": ` + notSelected},
		"folder on the way to nothing": {func(_ *Cache, p places) error {
			return errors.Join(os.MkdirAll(p.to+"/"+key+"/content/more/empty", 0o700), changeRecord(p, func(r *record) { r.Total.Folders += 2 }))
		}, `: reading "more/empty": ` + notSelected},
		"file that is excluded": {func(c *Cache, _ places) error {
			c.Entries = append(c.Entries, "!node_modules/a/file")

			return nil
		}, `: reading "node_modules/a/file": ` + notSelected},
		"file where only a folder is selected": {func(c *Cache, _ places) error {
			c.Entries = append(c.Entries, "!node_modules/file", "node_modules/file/")

			return nil
		}, `: reading "node_modules/file": ` + notSelected},
		"folder on the way that cannot be listed": {func(c *Cache, p places) error {
			lists := 0
			c.failing(func(t *transfer, fails func() bool) {
				readNames := t.readNames
				t.readNames = func(folder *os.File) ([]string, error) {
					if fails() {
						return nil, syscall.EIO
					}

					return readNames(folder)
				}
			}, func() bool { lists++; return lists == 2 })

			return os.Rename(p.to+"/"+key+"/content/node_modules", p.to+"/moved")
		}, `: reading "packages": ` + syscall.EIO.Error()},
		"folder that is excluded": {func(c *Cache, p places) error {
			c.Entries = append(c.Entries, "!node_modules/a")

			return errors.Join(chmod(p.to+"/"+key+"/content/node_modules/a", 0o700), os.Rename(p.to+"/"+key+"/content/node_modules/a/file", p.to+"/"+key+"/content/node_modules/b"))
		}, `: reading "node_modules/a": ` + notSelected},

		"file in the way": {func(_ *Cache, p places) error { return os.WriteFile(p.from+"/node_modules", nil, 0o600) }, `"node_modules": ` + inTheWay},
		"file in the way of a file": {func(_ *Cache, p places) error {
			return os.WriteFile(p.from+"/packages/a/node_modules/made", nil, 0o600)
		}, `"packages/a/node_modules/made": ` + inTheWay},
		"folder in the way":      {func(_ *Cache, p places) error { return os.Mkdir(p.from+"/packages/a/node_modules/made", 0o700) }, inTheWay},
		"link in the way":        {func(_ *Cache, p places) error { return os.Symlink(p.outside, p.from+"/node_modules") }, inTheWay},
		"broken link in the way": {func(_ *Cache, p places) error { return os.Symlink("nowhere", p.from+"/node_modules") }, inTheWay},
		"link above": {func(_ *Cache, p places) error {
			return errors.Join(os.Rename(p.from+"/packages", p.outside+"/packages"), os.Symlink(p.outside+"/packages", p.from+"/packages"))
		}, `"packages": ` + inTheWay},
		"folder of the project gone": {func(_ *Cache, p places) error { return os.RemoveAll(p.from + "/packages") }, `"packages": this folder of the project is not there`},
		"file of the project now": {func(c *Cache, _ places) error {
			c.LeaveOut = append(c.LeaveOut, "node_modules/file")

			return nil
		}, `"node_modules/file" is a file of the project now and was not there as one when it was saved, or the other way round. If this comes back at every run, make sure that setup leaves that file in its place`},
		"file of the project no longer": {func(c *Cache, p places) error {
			c.LeaveOut = c.LeaveOut[:2]

			return os.Remove(p.from + "/packages/a/node_modules/tracked")
		}, `"packages/a/node_modules/tracked" is a file of the project now`},
		"file of the project in the cache": {func(c *Cache, p places) error {
			c.LeaveOut = append(c.LeaveOut, "node_modules/file")

			return errors.Join(os.Mkdir(p.from+"/node_modules", 0o700), changeRecord(p, func(r *record) {
				r.LeftOut = append(r.LeftOut, []byte("node_modules/file"))
				r.Relied = append(r.Relied, []byte("node_modules"))
			}))
		}, `"node_modules/file": ` + inTheWay},

		"content mounted": {func(c *Cache, _ places) error {
			c.onDevice(func(info fs.FileInfo) any { return info.Name() == "a" && info.Mode().Perm() == 0o500 })

			return nil
		}, `reading "node_modules/a": ` + errMounted.Error()},
		"mounted in the copy": {func(c *Cache, p places) error {
			there, err := os.Stat(p.from + "/packages")
			c.onDevice(func(info fs.FileInfo) any { return os.SameFile(info, there) })

			return err
		}, `in the clean copy, "packages": ` + errMounted.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p, _ := saved(t)
			must(t, test.change(c, p))

			gittest.AssertUnchanged(t, filepath.Dir(p.from), func() {
				restored, err := c.Restore(t.Context())
				if err != nil || !strings.Contains(restored.Why, test.why) || restored.Files != 0 || len(restored.Why) > 1000 {
					t.Errorf("Restore = %+v, %v, want a short reason with %q", restored, err, test.why)
				}
			})
		})
	}
}

func (c *Cache) onDevice(device func(info fs.FileInfo) any) {
	c.transfer = func(chosen *choice) *transfer {
		t := newTransfer(chosen)
		t.device = device

		return t
	}
}

// Only the last two of the levels are really there, below the path of the others.
func TestCacheThatIsTooDeep(t *testing.T) {
	t.Parallel()

	// The number is written out to notice a change of the limit.
	const most = 1000

	p := prepared(t)
	must(t, os.MkdirAll(p.from+"/d/d", 0o700))

	from, err := os.OpenRoot(p.from)
	must(t, err)

	defer func() { _ = from.Close() }()

	info, err := from.Stat(".")
	must(t, err)

	ours, err := choose([]string{"d"}, nil)
	must(t, err)

	for above, want := range map[int]error{most - 2: nil, most - 1: errTooDeep} {
		i := &inspection{transfer: newTransfer(nil), ours: ours}
		i.onDevice = i.device(info)

		if err := i.folder(t.Context(), from, nil, strings.Repeat("d/", above-1)+"d", info); !errors.Is(err, want) {
			t.Errorf("error = %v for %d levels, want %v", err, above+2, want)
		}
	}
}

func TestCopyAndCachesOnTwoDevices(t *testing.T) {
	t.Parallel()

	c, p, whole := saved(t)

	var inCopy []fs.FileInfo

	for _, path := range []string{"", "/packages", "/packages/a", "/packages/a/node_modules"} {
		info, err := os.Stat(p.from + path)
		must(t, err)

		inCopy = append(inCopy, info)
	}

	c.onDevice(func(info fs.FileInfo) any {
		return slices.ContainsFunc(inCopy, func(folder fs.FileInfo) bool { return os.SameFile(folder, info) })
	})
	c.mustRestore(t)
	assertSame(t, "the copy", made(t, p), whole)
}

func TestRecordCutShort(t *testing.T) {
	t.Parallel()

	const limit = 1 << 20

	_, p, _ := saved(t)

	cache, err := os.OpenRoot(p.to + "/" + key)
	must(t, err)

	defer func() { _ = cache.Close() }()

	_, err = readRecord(cache, limit)
	must(t, err)

	info, err := cache.Stat(recordName)
	must(t, err)

	for size := info.Size() - 1; size >= 0; size-- {
		must(t, os.Truncate(p.to+"/"+key+"/"+recordName, size))

		if _, err := readRecord(cache, limit); err == nil || !strings.Contains(err.Error(), "it is damaged") {
			t.Fatalf("error = %v with %d bytes of the record", err, size)
		}
	}
}

func TestMountedBeforeARestore(t *testing.T) {
	t.Parallel()

	for name, point := range map[string]func(p places) string{
		"in the copy":      func(p places) string { return p.from + "/data" },
		"among the caches": func(p places) string { return p.to + "/" + key + "/content" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p, _ := saved(t)
			c.mounts = t.TempDir() + "/mountinfo"
			must(t, os.WriteFile(c.mounts, []byte("1 1 1:1 / /"+mountRest+point(p)+" rw - ext4 /dev/vda rw\n"), 0o600))

			gittest.AssertUnchanged(t, filepath.Dir(p.from), func() {
				restored, err := c.Restore(t.Context())
				if err == nil || errors.Is(err, ErrHalfRestored) || !strings.Contains(err.Error(), "Unmount it") {
					t.Errorf("Restore = %+v, %v, want an error about the mount", restored, err)
				}
			})
		})
	}
}

func TestStoppedDuringTheLook(t *testing.T) {
	t.Parallel()

	c, p, _ := saved(t)
	ctx, cancel := context.WithCancelCause(t.Context())
	lists := 0
	c.transfer = func(chosen *choice) *transfer {
		looking := newTransfer(chosen)
		readNames := looking.readNames
		looking.readNames = func(folder *os.File) ([]string, error) {
			lists++

			cancel(errTest)

			return readNames(folder)
		}

		return looking
	}

	gittest.AssertUnchanged(t, filepath.Dir(p.from), func() {
		if _, err := c.Restore(ctx); !errors.Is(err, errTest) || errors.Is(err, ErrHalfRestored) || lists != 1 {
			t.Errorf("error = %v after %d folders, want a stop after the first", err, lists)
		}
	})
}

func TestRestoreOutOfPlace(t *testing.T) {
	t.Parallel()

	c, p, _ := saved(t)
	c.Copy = p.outside + "/none"

	if _, err := c.Restore(t.Context()); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrHalfRestored) || !strings.Contains(err.Error(), "womm restored no setup cache, because") {
		t.Errorf("error = %v, want that there is no copy", err)
	}
}

// assertNeverHalf checks that a copy with a part of a cache is always called one.
func assertNeverHalf(t *testing.T, p places, when string, restored Restored, err error, before, whole []string) {
	t.Helper()

	now := made(t, p)

	switch {
	case errors.Is(err, ErrHalfRestored):
	case err != nil || restored.Why != "":
		if !slices.Equal(now, before) {
			t.Errorf("%s: Restore = %+v, %v, but the copy holds %q", when, restored, err, now)
		}
	case !slices.Equal(now, whole):
		t.Errorf("%s: womm says that the cache was restored, but the copy holds %q", when, now)
	}
}

// interrupted stops or kills a restore at one step, and returns its point, or nothing if
// there are fewer steps. A kill returns no result.
func (c *Cache) interrupted(t *testing.T, last int, killed bool) (point string, restored Restored, err error) {
	t.Helper()

	ctx, cancel := context.WithCancelCause(t.Context())

	defer cancel(nil)
	defer func() { _ = recover() }()

	c.step(func(nth int, name string) {
		if nth == last {
			point = name

			cancel(errTest)

			if killed {
				panic("killed")
			}
		}
	})

	restored, err = c.Restore(ctx)

	return point, restored, err
}

func TestRestoreInterruptedAtEveryStep(t *testing.T) {
	t.Parallel()

	for name, killed := range map[string]bool{"killed": true, "stopped": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p, whole := saved(t)
			before := made(t, p)
			content := tree(t, p.to)[1:]

			var points []string

			for last := 1; ; last++ {
				point, restored, err := c.interrupted(t, last, killed)
				if point == "" {
					must(t, err, restored.Left)
					assertSame(t, "the last copy", made(t, p), whole)

					break
				}

				points = append(points, point)

				if !killed {
					assertNeverHalf(t, p, "stopped at "+point, restored, err, before, whole)
					assertStopped(t, point, restored, err)
				}

				assertSame(t, "the cache", withoutRecord(tree(t, p.to)[1:]), withoutRecord(content))
				c.renew(t, p)
			}

			for _, point := range []string{"places compared", "folder looked at", "cache inspected", "file looked at", "entry copied", "cache marked as used"} {
				if !slices.Contains(points, point) {
					t.Errorf("no step was %q in %q", point, points)
				}
			}
		})
	}
}

func assertStopped(t *testing.T, point string, restored Restored, err error) {
	t.Helper()

	if stopped := errors.Join(err, restored.Left); !errors.Is(stopped, errTest) || restored.Why != "" {
		t.Errorf("Restore = %+v, %v after a stop at %q, want that it says so", restored, err, point)
	}

	isHalf := errors.Is(err, ErrHalfRestored)
	if isHalf && !strings.Contains(err.Error(), "It was stopped first") {
		t.Errorf("error = %v, want that it was stopped", err)
	}

	if point == "cache inspected" && isHalf || point == "file looked at" && !isHalf {
		t.Errorf("error = %v after a stop at %q", err, point)
	}
}

// withoutRecord drops the record, whose time is when the cache was used.
func withoutRecord(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return strings.Contains(line, "/"+recordName+`" `) })
}

func (c *Cache) failing(fail func(t *transfer, fails func() bool), fails func() bool) {
	c.transfer = func(chosen *choice) *transfer {
		t := newTransfer(chosen)
		fail(t, fails)

		return t
	}
}

// assertCause checks what is said of a failure, and returns whether it left half a cache.
func assertCause(t *testing.T, restored Restored, err error, cache string) bool {
	t.Helper()

	if !errors.Is(err, ErrHalfRestored) {
		if err == nil && restored.Why == "" && restored.Left == nil {
			t.Error("nothing is said of a failure")
		}

		return false
	}

	if !errors.Is(err, syscall.EIO) && !errors.Is(err, syscall.ENOSPC) || !strings.Contains(err.Error(), "remove "+strconv.Quote(cache)) {
		t.Errorf("error = %v, want the cause and the cache", err)
	}

	return true
}

func TestEveryCallOfARestoreFails(t *testing.T) {
	t.Parallel()

	for name, fail := range map[string]func(t *transfer, fails func() bool){
		"content": func(t *transfer, fails func() bool) {
			t.copyContent = func(ctx context.Context, to, from *os.File) (int64, error) {
				if fails() {
					_, _ = to.WriteString("i")

					return 1, syscall.ENOSPC
				}

				return copyContent(ctx, to, from)
			}
		},
		"names": func(t *transfer, fails func() bool) {
			readNames := t.readNames
			t.readNames = func(folder *os.File) ([]string, error) {
				if fails() {
					return nil, syscall.EIO
				}

				return readNames(folder)
			}
		},
		"times": func(t *transfer, fails func() bool) {
			t.setTime = func(handle *os.File, changed time.Time) error {
				if fails() {
					return syscall.EIO
				}

				return setTime(handle, changed)
			}
		},
		"modes": func(t *transfer, fails func() bool) {
			t.setMode = func(handle *os.File, mode fs.FileMode) error {
				if fails() {
					return syscall.EIO
				}

				return handle.Chmod(mode)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p, whole := saved(t)
			before := made(t, p)
			half := 0

			for last := 1; ; last++ {
				nth := 0
				c.failing(fail, func() bool {
					nth++

					return nth == last
				})

				restored, err := c.Restore(t.Context())
				assertNeverHalf(t, p, "a failure", restored, err, before, whole)

				if nth < last {
					must(t, err, restored.Left)

					break
				}

				if assertCause(t, restored, err, p.to+"/"+key) {
					half++
				}

				c.renew(t, p)
			}

			if half < 3 {
				t.Errorf("only %d failures left a half restored copy", half)
			}
		})
	}
}

// What another program does after the look is an error, and nothing is written through it
// or over it.
func TestChangedAfterTheLook(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(p places) error{
		"file in the way":       func(p places) error { return os.WriteFile(p.from+"/node_modules", []byte("theirs"), 0o600) },
		"link in the way":       func(p places) error { return os.Symlink(p.outside, p.from+"/node_modules") },
		"file in the project":   func(p places) error { return os.WriteFile(p.from+"/packages/a/node_modules/made", nil, 0o600) },
		"file in the cache":     func(p places) error { return os.WriteFile(p.to+"/"+key+"/content/more", nil, 0o600) },
		"file out of the cache": func(p places) error { return os.Remove(p.to + "/" + key + "/content/node_modules/file") },
		"link above": func(p places) error {
			return errors.Join(os.Rename(p.from+"/packages", p.outside+"/packages"), os.Symlink(p.outside+"/packages", p.from+"/packages"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p, _ := saved(t)

			var outside map[string]string

			c.reached = func(point string) {
				if point == "cache inspected" {
					must(t, change(p))

					outside = gittest.Fingerprint(t, p.outside)
				}
			}

			restored, err := c.Restore(t.Context())
			if !errors.Is(err, ErrHalfRestored) {
				t.Errorf("Restore = %+v, %v, want ErrHalfRestored", restored, err)
			}

			if changes := gittest.Changes(outside, gittest.Fingerprint(t, p.outside)); outside == nil || len(changes) > 0 {
				t.Errorf("this changed outside the copy: %q", changes)
			}

			if text, err := os.ReadFile(p.from + "/node_modules"); name == "file in the way" && string(text) != "theirs" {
				t.Errorf("the file in the way holds %q (%v)", text, err)
			}
		})
	}
}

// Another program moves a link above, or puts one in the place of the copy, after the
// folders were compared.
func TestRestoreStaysInTheFoldersThatWereCompared(t *testing.T) {
	t.Parallel()

	c, p, _ := saved(t)
	link := filepath.Dir(p.from) + "/link"
	must(t, os.Symlink(filepath.Dir(p.from), link), os.MkdirAll(p.outside+"/from", 0o700), os.MkdirAll(p.outside+"/to", 0o700))
	must(t, changeRecord(p, func(r *record) { r.Copy = []byte(link + "/from") }))
	c.Folder, c.Copy = link+"/to", link+"/from"
	whole := tree(t, p.to+"/"+key+"/content/node_modules")

	moved := false
	c.reached = func(point string) {
		if point == "places compared" && !moved {
			moved = true

			must(t, os.Remove(link), os.Symlink(p.outside, link))
		}
	}

	gittest.AssertUnchanged(t, p.outside, func() {
		restored, err := c.Restore(t.Context())
		if err != nil || restored.Why != "" || !moved {
			t.Errorf("Restore = %+v, %v, want the cache restored", restored, err)
		}
	})
	assertSame(t, "the copy", tree(t, p.from+"/node_modules"), whole)

	c, p, _ = saved(t)
	c.reached = func(point string) {
		if point == "places compared" {
			must(t, os.Rename(p.from, p.outside+"/from"), os.Symlink(p.outside+"/from", p.from))
		}
	}

	restored, err := c.Restore(t.Context())
	if err != nil || !strings.Contains(restored.Why, "the clean copy: not a directory") {
		t.Errorf("Restore = %+v, %v, want that the copy is a link now", restored, err)
	}

	if _, err := os.Lstat(p.outside + "/from/node_modules"); err == nil {
		t.Error("this restored through a link")
	}
}

func TestFolderSwappedDuringTheLook(t *testing.T) {
	t.Parallel()

	for name, folder := range map[string]func(p places) string{
		"in the cache": func(p places) string { return p.to + "/" + key + "/content/node_modules" },
		"in the copy":  func(p places) string { return p.from + "/packages" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			noticed, ended := false, false
			for last := 1; !ended; last++ {
				c, p, _ := saved(t)
				path := folder(p)

				c.step(func(nth int, point string) {
					ended = ended || point == "cache inspected"

					if nth == last && !ended {
						must(t, os.Rename(path, path+"2"), os.Mkdir(path+"3", 0o700), os.Symlink(filepath.Base(path)+"3", path))
					}
				})

				restored, err := c.Restore(t.Context())
				noticed = noticed || err == nil && strings.Contains(restored.Why, errChanged.Error())
				ended = ended && restored.Why == ""
			}

			if !noticed {
				t.Error("womm went through a link in the place of a folder that it had looked at")
			}
		})
	}
}

func TestCannotLookIntoTheCopy(t *testing.T) {
	t.Parallel()

	if ignoresPermissions(t) {
		t.Skip("this needs a user whom permission bits stop")
	}

	c, p, _ := saved(t)
	must(t, chmod(p.from+"/packages/a", 0))

	restored, err := c.Restore(t.Context())
	if err != nil || !strings.Contains(restored.Why, `in the clean copy, "packages/a": permission denied`) {
		t.Errorf("Restore = %+v, %v, want that the folder cannot be read", restored, err)
	}

	must(t, chmod(p.from+"/packages/a", 0o700))

	// The copy is open by then, and nothing in it can be looked at.
	c.transfer = func(chosen *choice) *transfer {
		looking := newTransfer(chosen)
		readNames := looking.readNames
		looking.readNames = func(folder *os.File) ([]string, error) {
			must(t, chmod(p.from, 0))

			return readNames(folder)
		}

		return looking
	}

	restored, err = c.Restore(t.Context())
	if err != nil || !strings.Contains(restored.Why, "in the clean copy, ") || !strings.Contains(restored.Why, "permission denied") {
		t.Errorf("Restore = %+v, %v, want that nothing in the copy can be looked at", restored, err)
	}

	must(t, chmod(p.from, 0o700), chmod(p.to+"/"+key+"/"+recordName, 0))

	c.transfer = newTransfer

	restored, err = c.Restore(t.Context())
	if err != nil || !strings.Contains(restored.Why, `"record.json": permission denied`) {
		t.Errorf("Restore = %+v, %v, want that the record cannot be read", restored, err)
	}
}

// expiring is a context that ends after it was asked a number of times.
type expiring struct {
	context.Context //nolint:containedctx // It is one.

	asks int
}

func (e *expiring) Err() error {
	e.asks--
	if e.asks < 0 {
		return context.Canceled
	}

	return nil
}

func TestStoppedInALargeFile(t *testing.T) {
	t.Parallel()

	const size = 2*partSize + 1

	p := prepared(t)
	write(t, p.from+"/a/file")
	must(t, os.Truncate(p.from+"/a/file", size))

	from, err := os.Open(p.from + "/a/file")
	must(t, err)

	defer func() { _ = from.Close() }()

	for asks, want := range map[int]int64{0: 0, 1: partSize, 9: size} {
		_, err := from.Seek(0, 0)
		must(t, err)

		to, err := os.Create(p.to + "/file")
		must(t, err)

		if got, err := copyContent(&expiring{t.Context(), asks}, to, from); err != nil || got != want {
			t.Errorf("%d bytes were copied (%v), want %d", got, err, want)
		}

		must(t, to.Close())

		// At the end of the file there would be nothing to write.
		_, seekErr := from.Seek(0, 0)
		must(t, seekErr)

		if _, err := copyContent(t.Context(), to, from); !errors.Is(err, fs.ErrClosed) {
			t.Errorf("error = %v for a closed file, want that it is closed", err)
		}
	}

	ctx, cancel := context.WithCancelCause(t.Context())
	copying := selecting(t, "a")
	copying.copyContent = func(context.Context, *os.File, *os.File) (int64, error) {
		cancel(errTest)

		return partSize, nil
	}

	if err := copying.run(ctx, p.from, p.to); err != errTest { //nolint:errorlint // It must come as it is.
		t.Errorf("error = %v, want only the cause", err)
	}
}
