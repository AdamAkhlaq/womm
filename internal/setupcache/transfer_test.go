package setupcache

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

var past = time.Date(2020, 1, 2, 3, 4, 5, 678_000_000, time.UTC)

func must(t *testing.T, errs ...error) {
	t.Helper()

	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, paths ...string) {
	t.Helper()

	for _, path := range paths {
		must(t, os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("in "+filepath.Base(path)), 0o600))
	}
}

func chmod(path string, mode fs.FileMode) error {
	return os.Chmod(path, mode)
}

// places are the folders of one copy, with a canary beside them.
type places struct {
	from, to, outside string
}

func prepared(t *testing.T) places {
	t.Helper()

	top := gittest.TempDir(t)
	p := places{top + "/from", top + "/to", top + "/outside"}
	must(t, os.Mkdir(p.from, 0o700), os.Mkdir(p.to, 0o700))
	write(t, p.outside+"/canary", p.outside+"/deep/file")

	// A test may leave folders that cannot be emptied.
	t.Cleanup(func() {
		_ = filepath.WalkDir(top, func(path string, entry fs.DirEntry, _ error) error {
			if entry != nil && entry.IsDir() {
				_ = chmod(path, 0o700)
			}

			return nil
		})
	})

	return p
}

func selecting(t *testing.T, entries ...string) *transfer {
	t.Helper()

	c, err := choose(entries, nil)
	must(t, err)

	return newTransfer(c)
}

func (t *transfer) run(ctx context.Context, from, to string) error {
	source, err := os.OpenRoot(from)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()

	target, err := os.OpenRoot(to)
	if err != nil {
		return err
	}
	defer func() { _ = target.Close() }()

	_, err = t.folder(ctx, source, target, "")

	return err
}

// tree describes everything below a folder. Times of links are not copied, so they
// are not in it.
func tree(t *testing.T, dir string) []string {
	t.Helper()

	var found []string

	must(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}

		info, err := entry.Info()
		if err != nil {
			return err
		}

		var content []byte

		target := ""
		changed := info.ModTime().UTC().String()

		switch {
		case info.Mode().IsRegular():
			content, err = os.ReadFile(path) //nolint:gosec // The test made it.
		case info.Mode().Type() == fs.ModeSymlink:
			target, err = os.Readlink(path)
			changed = ""
		}

		found = append(found, fmt.Sprintf("%q %v %q %s %s", strings.TrimPrefix(path, dir+"/"), info.Mode(), content, target, changed))

		return err
	}))

	return found
}

func names(t *testing.T, dir string) []string {
	t.Helper()

	var found []string

	must(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		name := strings.TrimPrefix(path, dir+"/")
		if entry.IsDir() {
			name += "/"
		}

		if path != dir {
			found = append(found, name)
		}

		return err
	}))

	return found
}

func assertSame(t *testing.T, what string, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Errorf("%s:\n%s\nwant:\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCopyIsTheSame(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	in := func(name string) string { return p.from + "/node_modules/" + name }

	write(t, in(".bin/run"), in("read-only/file"), in("read-only/below/file"), in("a/node_modules/b"), in("line\nbreak"), in("closed to others/file"))
	must(t,
		os.Mkdir(in("empty"), 0o700),
		os.Symlink(p.outside, in("out")), os.Symlink("../a", in(".bin/a")), os.Symlink("nowhere", in("broken")),
		os.Link(in("a/node_modules/b"), in("hard link")),
		chmod(in(".bin/run"), 0o755), chmod(in("read-only/file"), 0o444), chmod(in("empty"), 0o750),
		os.Chtimes(in(".bin/run"), past, past), os.Chtimes(in("read-only/file"), past.Add(time.Hour), past.Add(time.Hour)),
		os.Chtimes(in("empty"), past, past), os.Chtimes(in("read-only/below"), past, past), os.Chtimes(in("read-only"), past, past),
		os.Chtimes(p.from+"/node_modules", past, past),
		chmod(in("read-only/below"), 0o500), chmod(in("read-only"), 0o555),
	)

	want := tree(t, p.from)

	first := selecting(t, "node_modules")
	must(t, first.run(t.Context(), p.from, p.to))
	assertSame(t, "the copy", tree(t, p.to), want)

	back := p.to + " and back"
	must(t, os.Mkdir(back, 0o700))

	second := newTransfer(nil)
	must(t, second.run(t.Context(), p.to, back))
	assertSame(t, "the copy of the copy", tree(t, back), want)

	expected := total{Files: 7, Links: 3, Folders: 8, Bytes: int64(len("in run" + "in file" + "in file" + "in b" + "in line\nbreak" + "in file" + "in b"))}
	if first.total != expected || second.total != expected {
		t.Errorf("totals are %+v and %+v, want %+v", first.total, second.total, expected)
	}

	// A change to one name of a hard link must not show in the other.
	one, err := os.Stat(p.to + "/node_modules/hard link")
	must(t, err)

	other, err := os.Stat(p.to + "/node_modules/a/node_modules/b")
	must(t, err)

	if os.SameFile(one, other) {
		t.Error("a hard link was copied as one")
	}
}

func TestNameThatIsNotUTF8(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "darwin" {
		t.Skip("file systems on macOS refuse such a name")
	}

	p := prepared(t)
	write(t, p.from+"/a/\xff/caf\xe9", p.from+"/b\xff")

	copying := selecting(t, "a", "b?")
	copying.choice.leaveOut["b\xff"] = true
	must(t, copying.run(t.Context(), p.from, p.to))
	assertSame(t, "the copy", names(t, p.to), []string{"a/", "a/\xff/", "a/\xff/caf\xe9"})
	assertSame(t, "left out", copying.choice.leftOut, []string{"b\xff"})
}

func TestFilledInPrivate(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/file")
	must(t, chmod(p.from+"/a/file", 0o644), chmod(p.from+"/a", 0o755))

	copying := selecting(t, "a")
	copying.copyContent = func(to, from *os.File) (int64, error) {
		file, err := to.Stat()
		must(t, err)

		folder, err := os.Stat(p.to + "/a")
		must(t, err)

		if file.Mode().Perm() != 0o600 || folder.Mode().Perm() != 0o700 {
			t.Errorf("modes are %v and %v while the file is filled", file.Mode(), folder.Mode())
		}

		return copyContent(to, from)
	}

	must(t, copying.run(t.Context(), p.from, p.to))
	assertSame(t, "the copy", tree(t, p.to), tree(t, p.from))
}

func TestSpecialFilesAreSkipped(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/file")
	must(t, syscall.Mkfifo(p.from+"/a/pipe", 0o600), syscall.Mkfifo(p.from+"/other", 0o600))

	copying := selecting(t, "a")
	must(t, copying.run(t.Context(), p.from, p.to))
	assertSame(t, "the copy", names(t, p.to), []string{"a/", "a/file"})
	assertSame(t, "skipped", copying.skipped, []string{"a/pipe"})
}

func TestWhatIsThereStays(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		put   func(p places) error
		cause error
		at    string
	}{
		"file":               {func(p places) error { return os.WriteFile(p.to+"/conf/made/file", nil, 0o600) }, fs.ErrExist, "conf/made/file"},
		"link for a file":    {func(p places) error { return os.Symlink(p.outside+"/new", p.to+"/conf/made/file") }, fs.ErrExist, "conf/made/file"},
		"file for a link":    {func(p places) error { return os.WriteFile(p.to+"/conf/made/link", nil, 0o600) }, fs.ErrExist, "conf/made/link"},
		"file for a folder":  {func(p places) error { return os.WriteFile(p.to+"/conf/made/deep", nil, 0o600) }, syscall.ENOTDIR, "conf/made/deep"},
		"link for a folder":  {func(p places) error { return os.Symlink(p.outside, p.to+"/conf/made/deep") }, syscall.ENOTDIR, "conf/made/deep"},
		"link to one inside": {func(p places) error { return os.Symlink("..", p.to+"/conf/made/deep") }, syscall.ENOTDIR, "conf/made/deep"},
		"link for a parent": {func(p places) error {
			return errors.Join(os.RemoveAll(p.to+"/conf"), os.Symlink(p.outside, p.to+"/conf"))
		}, syscall.ENOTDIR, "conf"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			write(t, p.from+"/conf/made/file", p.from+"/conf/made/deep/file")
			must(t, os.Symlink("file", p.from+"/conf/made/link"), os.MkdirAll(p.to+"/conf/made", 0o700), test.put(p))

			copying := newTransfer(nil)

			gittest.AssertUnchanged(t, p.outside, func() {
				if err := copying.run(t.Context(), p.from, p.to); !errors.Is(err, test.cause) || copying.at != test.at {
					t.Errorf("error = %v at %q, want %v at %q", err, copying.at, test.cause, test.at)
				}
			})
		})
	}
}

func TestFolderThatIsThereKeepsItsMode(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/vendor/made", p.to+"/vendor/tracked")
	must(t, os.Mkdir(p.from+"/vendor/both", 0o700), os.Mkdir(p.to+"/vendor/both", 0o700))
	must(t, chmod(p.to+"/vendor", 0o750), os.Chtimes(p.to+"/vendor/both", past, past))

	copying := newTransfer(nil)
	must(t, copying.run(t.Context(), p.from, p.to))
	assertSame(t, "the copy", names(t, p.to), []string{"vendor/", "vendor/both/", "vendor/made", "vendor/tracked"})

	folder, err := os.Stat(p.to + "/vendor")
	must(t, err)

	both, err := os.Stat(p.to + "/vendor/both")
	must(t, err)

	if folder.Mode().Perm() != 0o750 || !both.ModTime().Equal(past) {
		t.Errorf("the folders became %v and %v", folder.Mode(), both.ModTime())
	}

	if copying.total.Folders != 2 {
		t.Errorf("%d folders were counted, want 2", copying.total.Folders)
	}
}

// when runs an action the first time the copy reaches a point at a path.
func (t *transfer) when(point, path string, action func()) {
	t.reached = func(name string) {
		if name == point && t.at == path {
			t.reached = func(string) {}

			action()
		}
	}
}

// A process that setup left behind can put anything where a file or a folder was,
// between two steps of the copy.
func TestReplacedDuringCopy(t *testing.T) {
	t.Parallel()

	for name, put := range map[string]func(p places, path string) error{
		"link outside": func(p places, path string) error { return os.Symlink(p.outside+"/"+filepath.Base(path), path) },
		"link inside":  func(_ places, path string) error { return os.Symlink("other "+filepath.Base(path), path) },
		"pipe":         func(_ places, path string) error { return syscall.Mkfifo(path, 0o600) },
		"another": func(_ places, path string) error {
			return os.Rename(filepath.Dir(path)+"/other "+filepath.Base(path), path)
		},
		"nothing": func(places, string) error { return nil },
	} {
		for where, replaced := range map[string]struct{ point, path string }{
			"folder": {"folder looked at", "a/deep"},
			"file":   {"file looked at", "a/file"},
		} {
			t.Run(where+", "+name, func(t *testing.T) {
				t.Parallel()

				p := prepared(t)
				write(t, p.outside+"/file", p.from+"/a/file", p.from+"/a/other file", p.from+"/a/deep/file", p.from+"/a/other deep/file")

				path := p.from + "/" + replaced.path
				copying := selecting(t, replaced.path)
				copying.when(replaced.point, replaced.path, func() { must(t, os.Rename(path, path+".moved"), put(p, path)) })

				gittest.AssertUnchanged(t, p.outside, func() {
					if err := copying.run(t.Context(), p.from, p.to); err == nil || copying.at != replaced.path {
						t.Errorf("error = %v at %q, want one at %q", err, copying.at, replaced.path)
					}
				})
				assertSame(t, "the copy", slices.DeleteFunc(names(t, p.to), func(name string) bool { return strings.HasSuffix(name, "/") }), nil)
			})
		}
	}
}

// The same in the folder that is written to.
func TestTargetReplacedDuringCopy(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/file")

	copying := selecting(t, "a")
	looked := 0
	copying.reached = func(name string) {
		if name != "folder looked at" {
			return
		}

		looked++

		// The first is the folder that is read.
		if looked == 2 {
			must(t, os.Remove(p.to+"/a"), os.Symlink(p.outside, p.to+"/a"))
		}
	}

	gittest.AssertUnchanged(t, p.outside, func() {
		if err := copying.run(t.Context(), p.from, p.to); err == nil {
			t.Error("no error, want one for the link")
		}
	})
}

// A folder that was only on the way, and holds nothing selected, is removed again.
func TestFolderOnTheWayCannotBeRemoved(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/b/file")

	copying := selecting(t, "**/node_modules")
	copying.when("folder looked at", "a/b", func() { write(t, p.to+"/a/file") })

	if err := copying.run(t.Context(), p.from, p.to); !errors.Is(err, syscall.ENOTEMPTY) || copying.at != "a" {
		t.Errorf("error = %v at %q, want one at the folder that is not empty", err, copying.at)
	}
}

func TestStoppedInTheMiddle(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/b/1", p.from+"/a/b/2", p.from+"/a/b/3")

	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())
	copying := selecting(t, "a")
	copying.reached = func(name string) {
		if name == "entry copied" {
			cancel(cause)
		}
	}

	if err := copying.run(ctx, p.from, p.to); !errors.Is(err, cause) {
		t.Errorf("error = %v, want the cause", err)
	}

	if copied := names(t, p.to); len(copied) != 3 || copying.total.Files != 1 {
		t.Errorf("the copy holds %q, want one of three files", copied)
	}
}

func TestContentCannotBeCopied(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		copied func(to, from *os.File) (int64, error)
		cause  error
	}{
		"full disk": {func(*os.File, *os.File) (int64, error) { return 0, syscall.ENOSPC }, syscall.ENOSPC},
		"file grows": {func(to, from *os.File) (int64, error) {
			size, err := copyContent(to, from)

			return size + 1, err
		}, errChanged},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			write(t, p.from+"/a/file")

			copying := selecting(t, "a")
			copying.copyContent = test.copied

			if err := copying.run(t.Context(), p.from, p.to); !errors.Is(err, test.cause) || copying.at != "a/file" || copying.total.Files != 0 {
				t.Errorf("error = %v at %q with %+v, want %v", err, copying.at, copying.total, test.cause)
			}
		})
	}
}

func TestDeepestCopy(t *testing.T) {
	t.Parallel()

	// The numbers are written out to notice a change of the limit.
	const levels, openFiles = 1000, 2*1000 + 256

	var limit syscall.Rlimit
	must(t, syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit))

	if limit.Cur < openFiles {
		t.Skipf("this needs %d open files, and the limit here is %d", openFiles, limit.Cur)
	}

	p := prepared(t)
	top, err := os.OpenRoot(p.from)
	must(t, err)

	// Too long for one path, so each folder is made from the one above.
	for range levels {
		must(t, top.Mkdir("d", 0o700))

		next, err := top.OpenRoot("d")
		must(t, err, top.Close())

		top = next
	}

	copying := newTransfer(nil)
	must(t, copying.run(t.Context(), p.from, p.to))

	if copying.total.Folders != levels {
		t.Errorf("%d folders were copied, want %d", copying.total.Folders, levels)
	}

	must(t, top.Mkdir("d", 0o700), top.Close(), os.Mkdir(p.to+" again", 0o700))

	if err := newTransfer(nil).run(t.Context(), p.from, p.to+" again"); !errors.Is(err, errTooDeep) {
		t.Errorf("error = %v for one folder more, want errTooDeep", err)
	}
}

// ignoresPermissions says whether the tests run as a user whom permission bits do
// not stop, such as root.
func ignoresPermissions(t *testing.T) bool {
	t.Helper()

	folder := t.TempDir()
	must(t, chmod(folder, 0))

	_, err := os.ReadDir(folder)
	must(t, chmod(folder, 0o700))

	return err == nil
}

func TestClosedFolder(t *testing.T) {
	t.Parallel()

	if ignoresPermissions(t) {
		t.Skip("this user can open every folder")
	}

	for name, mode := range map[string]fs.FileMode{"closed": 0, "unlistable": 0o300, "no search": 0o600} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			write(t, p.from+"/node_modules/file", p.from+"/data/file")
			must(t, chmod(p.from+"/data", mode))

			// A match could be in there, so leaving the folder out could make a cache
			// that lacks something.
			copying := selecting(t, "**/node_modules")
			if err := copying.run(t.Context(), p.from, p.to); !errors.Is(err, fs.ErrPermission) || !strings.HasPrefix(copying.at, "data") {
				t.Errorf("error = %v at %q, want one at the closed folder", err, copying.at)
			}

			must(t, os.Mkdir(p.to+" again", 0o700), selecting(t, "node_modules").run(t.Context(), p.from, p.to+" again"))
			assertSame(t, "the copy", names(t, p.to+" again"), []string{"node_modules/", "node_modules/file"})
		})
	}
}
