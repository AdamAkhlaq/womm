package setupcache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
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

	return t.tree(ctx, source, target)
}

// assertFails checks the side, the path and the cause that an error names.
func assertFails(t *testing.T, err error, side, path string, cause error) {
	t.Helper()

	if err == nil || !errors.Is(err, cause) || !strings.HasPrefix(err.Error(), fmt.Sprintf("%s %q: ", side, path)) {
		t.Errorf("error = %v, want %v from %s %q", err, cause, side, path)
	}

	// It would repeat the text of the link, which can be long.
	if _, long := errors.AsType[*os.LinkError](err); long {
		t.Errorf("error = %#v, want only the cause", err)
	}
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
		os.Symlink(p.outside, in("out")), os.Symlink("./x//y/../z", in(".bin/a")), os.Symlink("nowhere", in("broken")),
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
	copying.copyContent = func(ctx context.Context, to, from *os.File) (int64, error) {
		file, err := to.Stat()
		must(t, err)

		folder, err := os.Stat(p.to + "/a")
		must(t, err)

		if file.Mode().Perm() != 0o600 || folder.Mode().Perm() != 0o700 {
			t.Errorf("modes are %v and %v while the file is filled", file.Mode(), folder.Mode())
		}

		return copyContent(ctx, to, from)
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
				assertFails(t, copying.run(t.Context(), p.from, p.to), "writing", test.at, test.cause)
			})
		})
	}
}

func TestFolderThatIsThereKeepsItsMode(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/vendor/made", p.to+"/vendor/tracked")
	must(t, os.Mkdir(p.from+"/vendor/both", 0o700), os.Mkdir(p.to+"/vendor/both", 0o700))
	must(t, chmod(p.to+"/vendor", 0o750), os.Chtimes(p.to+"/vendor/both", past, past), os.Chtimes(p.from+"/vendor", past, past))

	copying := newTransfer(nil)
	must(t, copying.run(t.Context(), p.from, p.to))
	assertSame(t, "the copy", names(t, p.to), []string{"vendor/", "vendor/both/", "vendor/made", "vendor/tracked"})

	folder, err := os.Stat(p.to + "/vendor")
	must(t, err)

	both, err := os.Stat(p.to + "/vendor/both")
	must(t, err)

	// Writing into it gave the first a new time, and the other had nothing written.
	if folder.Mode().Perm() != 0o750 || folder.ModTime().Equal(past) || !both.ModTime().Equal(past) {
		t.Errorf("the folders became %v of %v, and one of %v", folder.Mode(), folder.ModTime(), both.ModTime())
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

// releasePipe ends a wait for a named pipe, so that a broken copy cannot hang the
// tests. The pipe must exist already. It returns a function that stops this and says
// whether anyone had the pipe open for reading.
func releasePipe(path string) func() bool {
	finished, wasRead := make(chan struct{}), make(chan bool, 1)

	go func() {
		again := time.NewTicker(10 * time.Second)
		defer again.Stop()

		found := false

		for {
			select {
			case <-finished:
				wasRead <- found

				return
			case <-again.C:
			}

			// This fails while nobody reads.
			if pipe, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil { //nolint:gosec // The test made it.
				_ = pipe.Close()
				found = true
			}
		}
	}()

	return func() bool { close(finished); return <-wasRead }
}

// Whether a file is opened without waiting shows in how it is open, so this needs no
// pipe and no clock.
func TestFileIsOpenedWithoutWaiting(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/file")

	copying := selecting(t, "a")
	copying.copyContent = func(ctx context.Context, to, from *os.File) (int64, error) {
		raw, err := from.SyscallConn()
		must(t, err, raw.Control(func(fd uintptr) {
			flags, _, failed := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
			if failed != 0 || flags&syscall.O_NONBLOCK == 0 {
				t.Errorf("flags are %#x (%v), want O_NONBLOCK in them", flags, failed)
			}
		}))

		return copyContent(ctx, to, from)
	}

	must(t, copying.run(t.Context(), p.from, p.to))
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
				copying.when(replaced.point, replaced.path, func() {
					must(t, os.Rename(path, path+".moved"), put(p, path))

					if name != "pipe" {
						return
					}

					stop := releasePipe(path)

					// A file is opened to see what it is. In place of a folder, the pipe
					// itself is never opened.
					t.Cleanup(func() {
						if wasRead := stop(); wasRead && where == "folder" {
							t.Error("a named pipe was opened as a folder")
						}
					})
				})

				gittest.AssertUnchanged(t, p.outside, func() {
					err := copying.run(t.Context(), p.from, p.to)
					if err == nil || !strings.HasPrefix(err.Error(), fmt.Sprintf("reading %q: ", replaced.path)) {
						t.Errorf("error = %v, want one from reading %q", err, replaced.path)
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

	assertFails(t, copying.run(t.Context(), p.from, p.to), "writing", "a", syscall.ENOTEMPTY)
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
		copied func(ctx context.Context, to, from *os.File) (int64, error)
		side   string
		cause  error
	}{
		"full disk": {func(context.Context, *os.File, *os.File) (int64, error) {
			return 0, &fs.PathError{Op: "write", Err: syscall.ENOSPC}
		}, "writing", syscall.ENOSPC},
		"bad disk at the end": {func(ctx context.Context, to, from *os.File) (int64, error) {
			size, err := copyContent(ctx, to, from)

			return size, errors.Join(err, &fs.PathError{Op: "read", Err: syscall.EIO})
		}, "reading", syscall.EIO},
		"bad disk": {func(context.Context, *os.File, *os.File) (int64, error) {
			return 0, &fs.PathError{Op: "read", Err: syscall.EIO}
		}, "reading", syscall.EIO},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			write(t, p.from+"/a/file")

			copying := selecting(t, "a")
			copying.copyContent = test.copied

			assertFails(t, copying.run(t.Context(), p.from, p.to), test.side, "a/file", test.cause)

			if copying.total.Files != 0 {
				t.Errorf("%d files were counted, want none", copying.total.Files)
			}
		})
	}
}

// Of what changes while it is copied, the copy holds a mixture.
func TestChangedDuringCopy(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		point, at string
		change    func(p places) error
		want      string
		cause     error
	}{
		"added to a folder":     {"entry copied", "a/deep/file", func(p places) error { return os.Mkdir(p.from+"/a/late", 0o700) }, "a", errChanged},
		"added to a parent":     {"entry copied", "a/deep/file", func(p places) error { return os.Mkdir(p.from+"/late", 0o700) }, "", errChanged},
		"added to a listed one": {"entry copied", "a/deep/file", func(p places) error { return os.Mkdir(p.from+"/a/deep/late", 0o700) }, "a/deep", errChanged},
		"gone after the list":   {"folder listed", "a/deep", func(p places) error { return os.Remove(p.from + "/a/deep/file") }, "a/deep/file", fs.ErrNotExist},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			write(t, p.from+"/a/deep/file")
			must(t, os.Chtimes(p.from+"/a/deep", past, past), os.Chtimes(p.from+"/a", past, past), os.Chtimes(p.from, past, past))

			copying := selecting(t, "**")
			copying.when(test.point, test.at, func() { must(t, test.change(p)) })
			copying.readNames = func(folder *os.File) ([]string, error) {
				names, err := folder.Readdirnames(-1)
				copying.reached("folder listed")

				return names, err
			}

			assertFails(t, copying.run(t.Context(), p.from, p.to), "reading", test.want, test.cause)
		})
	}
}

func TestFileChangedDuringCopy(t *testing.T) {
	t.Parallel()

	const old = "old content"

	for name, test := range map[string]struct {
		content string
		// before says whether the change comes before the rest is read, and kept
		// whether the file then gets its old time back.
		before, kept bool
	}{
		"rewritten":         {"new content", true, false},
		"rewritten at last": {"new content", false, false},
		"shrinks":           {"new", true, true},
		"grows":             {"new content, and more", true, true},
		"grows at last":     {"new content, and more", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			path := p.from + "/a/file"
			write(t, path)
			must(t, os.WriteFile(path, []byte(old), 0o600), os.Chtimes(path, past, past))

			change := func() {
				must(t, os.WriteFile(path, []byte(test.content), 0o600))

				if test.kept {
					must(t, os.Chtimes(path, past, past))
				}
			}

			copying := selecting(t, "a")
			copying.copyContent = func(ctx context.Context, to, from *os.File) (int64, error) {
				size, err := io.CopyN(to, from, 2)

				if test.before {
					change()
				}

				rest, restErr := copyContent(ctx, to, from)

				if !test.before {
					change()
				}

				return size + rest, errors.Join(err, restErr)
			}

			assertFails(t, copying.run(t.Context(), p.from, p.to), "reading", "a/file", errChanged)
		})
	}
}

// A program puts a hard link to another file where womm has just made one.
func TestCopiedFileLosesItsName(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/file")

	copying := selecting(t, "a")
	copying.copyContent = func(ctx context.Context, to, from *os.File) (int64, error) {
		must(t, os.Remove(p.to+"/a/file"), os.Link(p.outside+"/canary", p.to+"/a/file"))

		return copyContent(ctx, to, from)
	}

	before := tree(t, p.outside)

	assertFails(t, copying.run(t.Context(), p.from, p.to), "writing", "a/file", errChanged)
	assertSame(t, "outside", tree(t, p.outside), before)
}

func TestCopiedFileIsGone(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/file")

	copying := selecting(t, "a")
	copying.copyContent = func(ctx context.Context, to, from *os.File) (int64, error) {
		must(t, os.Remove(p.to+"/a/file"))

		return copyContent(ctx, to, from)
	}

	assertFails(t, copying.run(t.Context(), p.from, p.to), "writing", "a/file", errChanged)
}

// After the name was compared, only what is open counts.
func TestNameIsSwappedBeforeTheTimeIsSet(t *testing.T) {
	t.Parallel()

	for name, link := range map[string]func(old, path string) error{"hard link": os.Link, "symbolic link": os.Symlink} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			write(t, p.from+"/a/file")
			must(t, chmod(p.from+"/a/file", 0o755), os.Chtimes(p.from+"/a/file", past, past))

			copying := selecting(t, "a/file")
			copying.setTime = func(handle *os.File, changed time.Time) error {
				if info, err := handle.Stat(); err != nil || info.IsDir() {
					return errors.Join(err, setTime(handle, changed))
				}

				// The file keeps a name, which macOS needs to find it.
				must(t, os.Rename(p.to+"/a/file", p.to+"/moved"), link(p.outside+"/canary", p.to+"/a/file"))

				return setTime(handle, changed)
			}

			before := tree(t, p.outside)

			must(t, copying.run(t.Context(), p.from, p.to))
			assertSame(t, "outside", tree(t, p.outside), before)

			info, err := os.Stat(p.to + "/moved")
			must(t, err)

			if info.Mode() != 0o755 || !info.ModTime().Equal(past) {
				t.Errorf("the copied file is %v of %v", info.Mode(), info.ModTime())
			}
		})
	}
}

func TestSystemRefuses(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		refuse     func(t *transfer, refused func(*os.File) error)
		side, path string
		isFolder   bool
	}{
		"time of a file": {func(t *transfer, refused func(*os.File) error) {
			t.setTime = func(handle *os.File, _ time.Time) error { return refused(handle) }
		}, "writing", "a/file", false},
		"mode of a file": {func(t *transfer, refused func(*os.File) error) {
			t.setMode = func(handle *os.File, _ fs.FileMode) error { return refused(handle) }
		}, "writing", "a/file", false},
		"time of a folder": {func(t *transfer, refused func(*os.File) error) {
			t.setTime = func(handle *os.File, _ time.Time) error { return refused(handle) }
		}, "writing", "a", true},
		"mode of a folder": {func(t *transfer, refused func(*os.File) error) {
			t.setMode = func(handle *os.File, _ fs.FileMode) error { return refused(handle) }
		}, "writing", "a", true},
		"list of a folder": {func(t *transfer, refused func(*os.File) error) {
			t.readNames = func(folder *os.File) ([]string, error) {
				if t.at == "" {
					return []string{"a"}, nil
				}

				return nil, refused(folder)
			}
		}, "reading", "a", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			write(t, p.from+"/a/file")

			copying := selecting(t, "a")
			test.refuse(copying, func(handle *os.File) error {
				info, err := handle.Stat()
				must(t, err)

				if info.IsDir() == test.isFolder {
					return &fs.PathError{Op: "refuse", Path: "somewhere", Err: syscall.EIO}
				}

				return nil
			})

			assertFails(t, copying.run(t.Context(), p.from, p.to), test.side, test.path, syscall.EIO)
		})
	}
}

func TestSpecialBitsAreDropped(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	write(t, p.from+"/a/file")
	must(t, chmod(p.from+"/a/file", 0o755|fs.ModeSetuid), chmod(p.from+"/a", 0o750|fs.ModeSticky))
	must(t, selecting(t, "a").run(t.Context(), p.from, p.to))

	file, err := os.Stat(p.to + "/a/file")
	must(t, err)

	folder, err := os.Stat(p.to + "/a")
	must(t, err)

	if file.Mode() != 0o755 || folder.Mode() != fs.ModeDir|0o750 {
		t.Errorf("modes are %v and %v, want only the permission bits", file.Mode(), folder.Mode())
	}
}

// The other tests wait while this one runs, so all that it counts is its own.
func TestFilesAreClosed(t *testing.T) { //nolint:paralleltest // See above.
	p := prepared(t)
	for i := range 50 {
		write(t, fmt.Sprintf("%s/a/%d/file", p.from, i))
		must(t, os.MkdirAll(fmt.Sprintf("%s/b/%d", p.from, i), 0o700))
	}

	// The garbage collector would close what was forgotten.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	open := func() int {
		entries, err := os.ReadDir("/dev/fd")
		must(t, err)

		return len(entries)
	}

	before := open()

	must(t, selecting(t, "a", "b/*/none*").run(t.Context(), p.from, p.to))

	swapped := selecting(t, "a")
	swapped.when("folder looked at", "a/1", func() {
		must(t, os.Rename(p.from+"/a/1", p.from+"/moved"), os.Rename(p.from+"/a/2", p.from+"/a/1"))
	})
	must(t, os.Mkdir(p.to+" again", 0o700))
	assertFails(t, swapped.run(t.Context(), p.from, p.to+" again"), "reading", "a/1", errChanged)

	if after := open(); after != before {
		t.Errorf("%d files are open after the copy, and %d were before", after, before)
	}
}

func TestLongPathsMakeShortErrors(t *testing.T) {
	t.Parallel()

	p := prepared(t)
	long := strings.Repeat("é", 100)

	top, err := os.OpenRoot(p.from)
	must(t, err)

	// Too long for one path, so each folder is made from the one above.
	for range 30 {
		must(t, top.Mkdir(long, 0o700))

		next, openErr := top.OpenRoot(long)
		must(t, openErr, top.Close())

		top = next
	}

	must(t, top.WriteFile("file", nil, 0o600), top.Close())

	copying := newTransfer(nil)
	copying.copyContent = func(_ context.Context, to, _ *os.File) (int64, error) {
		return 0, &fs.PathError{Op: "write", Path: to.Name(), Err: syscall.ENOSPC}
	}

	err = copying.run(t.Context(), p.from, p.to)
	if !errors.Is(err, syscall.ENOSPC) || len(err.Error()) > 1000 || !strings.HasSuffix(err.Error(), `/file": no space left on device`) {
		t.Errorf("error = %v, want a short one that names the file", err)
	}
}

// Only the last levels are really there. A copy of all of them has 2,000 files open at
// once, so this counts instead what each level takes.
//
//nolint:paralleltest // Other tests would open files too, and this counts the open ones.
func TestDeepestCopy(t *testing.T) {
	// The numbers are written out to notice a change of the limit.
	const most, levels, filesPerLevel, openFiles = 1000, 20, 2, 2*1000 + 256

	var limit syscall.Rlimit
	must(t, syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit))

	if limit.Cur < openFiles && os.Getenv("CI") != "" {
		t.Errorf("the deepest copy needs %d open files, and CI allows %d, so it would not work there", openFiles, limit.Cur)
	}

	p := prepared(t)
	top, err := os.OpenRoot(p.from)
	must(t, err)

	// Together the names are too long for one path, on both systems.
	name := strings.Repeat("d", 250)
	last := top

	for range levels {
		must(t, last.Mkdir(name, 0o700))

		next, openErr := last.OpenRoot(name)
		must(t, openErr)

		if last != top {
			must(t, last.Close())
		}

		last = next
	}

	info, err := top.Stat(".")
	must(t, err)

	above := strings.Repeat("d/", most-levels-1) + "d"
	copyInto := func(folder string) (*transfer, []int, error) {
		target, openErr := os.OpenRoot(folder)
		must(t, openErr)

		var open []int

		copying := newTransfer(nil)
		copying.onDevice = copying.device(info)
		list := copying.readNames
		copying.readNames = func(folder *os.File) ([]string, error) {
			open = append(open, countOpenFiles(t))

			return list(folder)
		}

		_, copyErr := copying.folder(t.Context(), top, target, above, info)
		must(t, target.Close())

		return copying, open, copyErr
	}

	copying, open, err := copyInto(p.to)
	must(t, err)

	if copying.total.Folders != levels || len(open) != levels+1 {
		t.Fatalf("%d folders were copied and %d were listed, want %d and %d", copying.total.Folders, len(open), levels, levels+1)
	}

	for level, files := range open {
		if files > open[0]+level*filesPerLevel {
			t.Fatalf("%d files are open %d levels down and %d at the top, want at most %d more for each level", files, level, open[0], filesPerLevel)
		}
	}

	must(t, last.Mkdir("d", 0o700))

	if _, _, err := copyInto(p.outside); !errors.Is(err, errTooDeep) {
		t.Errorf("error = %v for one folder more, want errTooDeep", err)
	}

	must(t, last.Close(), top.Close())
}

// countOpenFiles counts one more, which is the list itself.
func countOpenFiles(t *testing.T) int {
	t.Helper()

	list, err := os.Open("/dev/fd")
	must(t, err)

	names, err := list.Readdirnames(-1)
	must(t, err, list.Close())

	return len(names)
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
			assertFails(t, copying.run(t.Context(), p.from, p.to), "reading", "data", fs.ErrPermission)

			for i, entries := range [][]string{{"node_modules"}, {"**/node_modules", "!data"}, {"**", "!data/**"}} {
				again := fmt.Sprintf("%s %d", p.to, i)
				must(t, os.Mkdir(again, 0o700), selecting(t, entries...).run(t.Context(), p.from, again))
				assertSame(t, "the copy", names(t, again), []string{"node_modules/", "node_modules/file"})
			}

			// The other side. The folder is there already, so nothing opens it up.
			closed := p.to + " closed"
			must(t, os.MkdirAll(closed+"/node_modules", 0o700), chmod(closed+"/node_modules", 0o500))
			assertFails(t, selecting(t, "node_modules").run(t.Context(), p.from, closed), "writing", "node_modules/file", fs.ErrPermission)

			write(t, p.from+"/node_modules/deep/file")
			must(t, os.Remove(p.from+"/node_modules/file"))
			assertFails(t, selecting(t, "node_modules").run(t.Context(), p.from, closed), "writing", "node_modules/deep", fs.ErrPermission)
		})
	}
}
