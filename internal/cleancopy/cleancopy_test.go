package cleancopy

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

func must(t *testing.T, errs ...error) {
	t.Helper()

	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()

	must(t, os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)) //nolint:gosec // Tests choose the paths.
}

func chmod(path string, mode fs.FileMode) error {
	return os.Chmod(path, mode)
}

// prepared returns a copy that is not claimed yet, in a folder of its own. Linux
// escapes most of these characters in its list of mounts, and the last is one
// that Go takes for white space.
func prepared(t *testing.T) *Copy {
	t.Helper()

	folder := newCopy(gittest.TempDir(t) + "/a b\tc\nd\\e\u00a0f/project")
	must(t, os.Mkdir(filepath.Dir(folder.path), 0o700))

	return folder
}

func claimed(t *testing.T) *Copy {
	t.Helper()

	folder := prepared(t)
	must(t, folder.claim(t.Context()))

	return folder
}

func assertHolds(t *testing.T, dir string, want ...string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	must(t, err)

	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}

	if !slices.Equal(names, want) {
		t.Errorf("%s holds %q, want %q", dir, names, want)
	}
}

func assertFresh(t *testing.T, folder *Copy) {
	t.Helper()

	assertHolds(t, filepath.Dir(folder.path), filepath.Base(folder.path))
	assertHolds(t, folder.path)
}

func assertSays(t *testing.T, err error, want ...string) {
	t.Helper()

	if err == nil {
		t.Fatalf("no error, want one with %q", want)
	}

	for _, part := range want {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error = %v, want it to say %q", err, part)
		}
	}
}

func opened(t *testing.T, cacheDir string) *storage.Storage {
	t.Helper()

	repo := gittest.New(t)

	found, err := git.Find(t.Context(), repo.Environ())
	must(t, err)

	project, err := found.Discover(t.Context(), repo.Dir())
	must(t, err)

	place, err := storage.Open(cacheDir, project)
	must(t, err)

	return place
}

// The cache folder is behind a link, as it is when a user keeps it on another
// disk. The storage package resolves that.
func TestClaim(t *testing.T) {
	t.Parallel()

	linked := filepath.Join(t.TempDir(), "cache")
	must(t, os.Symlink(t.TempDir(), linked))

	place := opened(t, linked)

	first, err := Claim(t.Context(), place)
	must(t, err)
	write(t, filepath.Join(first.Path(), "left", "behind"), "by a killed run")

	second, err := Claim(t.Context(), place)
	must(t, err)

	path, err := place.CopyPath()
	must(t, err)

	resolved, err := filepath.EvalSymlinks(path)
	must(t, err)

	if first.Path() != resolved || second.Path() != resolved || path != resolved {
		t.Errorf("paths are %q and %q, want %q, which is %q resolved", first.Path(), second.Path(), resolved, path)
	}

	assertFresh(t, second)

	info, err := os.Lstat(second.Path())
	must(t, err)

	if info.Mode() != fs.ModeDir|0o700 {
		t.Errorf("the mode is %v, so others may reach the copy", info.Mode())
	}

	must(t, second.Remove(t.Context()), second.Remove(t.Context()))
	assertHolds(t, filepath.Dir(second.Path()))

	must(t, os.Remove(filepath.Dir(second.Path())), second.Remove(t.Context()))
}

func TestClaimFails(t *testing.T) {
	t.Parallel()

	place := opened(t, t.TempDir())
	stopped, cancel := context.WithCancel(t.Context())

	folder, err := Claim(t.Context(), place)
	must(t, err)
	cancel()

	got, err := Claim(stopped, place)
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Claim = %v, %v, want no copy and the context's error", got, err)
	}

	must(t, os.Remove(folder.path))

	got, err = Claim(stopped, place)
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Claim = %v, %v with nothing to remove, want no copy and the context's error", got, err)
	}

	assertSays(t, err, strconv.Quote(folder.path), "The next run")
	assertHolds(t, filepath.Dir(folder.path))

	must(t, os.Remove(filepath.Dir(folder.path)))
	write(t, filepath.Dir(folder.path), "")

	got, err = Claim(t.Context(), place)
	if got != nil {
		t.Errorf("Claim = %v, want no copy", got)
	}

	assertSays(t, err, "womm cannot use", filepath.Dir(folder.path))
}

// project returns a folder outside the copy, which a check could link to.
func project(t *testing.T) string {
	t.Helper()

	outside := gittest.TempDir(t)
	write(t, filepath.Join(outside, "src", "file"), "the project's own")
	must(t, chmod(filepath.Join(outside, "src", "file"), 0o400), chmod(filepath.Join(outside, "src"), 0o500))
	t.Cleanup(func() { must(t, chmod(filepath.Join(outside, "src"), 0o700)) })

	return outside
}

func TestFolderOfAllCopiesIsReal(t *testing.T) {
	t.Parallel()

	outside := project(t)
	write(t, filepath.Join(outside, "project", "file"), "")

	for name, put := range map[string]func(path string) error{
		"link": func(path string) error { return os.Symlink(outside, path) },
		"file": func(path string) error { return os.WriteFile(path, nil, 0o600) },
		"pipe": func(path string) error { return syscall.Mkfifo(path, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := prepared(t)
			parent := filepath.Dir(folder.path)
			must(t, os.Remove(parent), put(parent))

			gittest.AssertUnchanged(t, outside, func() {
				for _, err := range []error{folder.Remove(t.Context()), folder.claim(t.Context())} {
					if !errors.Is(err, ErrLinkedFolder) {
						t.Errorf("error = %v, want ErrLinkedFolder", err)
					}

					assertSays(t, err, strconv.Quote(parent))
				}
			})
		})
	}
}

// Whatever a program made in the copy's place after a run, the next run clears.
func TestAnythingInPlaceIsRemoved(t *testing.T) {
	t.Parallel()

	outside := project(t)

	for name, put := range map[string]func(path string) error{
		"folder made again": func(path string) error { return os.MkdirAll(path+"/node_modules/.cache", 0o700) },
		"link to a folder":  func(path string) error { return os.Symlink(outside, path) },
		"broken link":       func(path string) error { return os.Symlink("nowhere", path) },
		"file":              func(path string) error { return os.WriteFile(path, nil, 0) },
		"hard link":         func(path string) error { return os.Link(filepath.Join(outside, "src", "file"), path) },
		"pipe":              func(path string) error { return syscall.Mkfifo(path, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := claimed(t)

			gittest.AssertUnchanged(t, outside, func() {
				must(t, os.Remove(folder.path), put(folder.path), folder.claim(t.Context()))
				assertFresh(t, folder)
				must(t, os.Remove(folder.path), put(folder.path), folder.Remove(t.Context()))
				assertHolds(t, filepath.Dir(folder.path))
			})
		})
	}
}

func TestRemoveStaysInside(t *testing.T) {
	t.Parallel()

	outside := project(t)
	folder := claimed(t)
	in := func(name string) string { return filepath.Join(folder.path, name) }

	for _, name := range []string{"closed", "read-only", "unlistable", "no search", "read-only/deep/er"} {
		write(t, in(name+"/file"), "")
		must(t, os.Symlink(filepath.Join(outside, "src"), in(name+"/link")))
	}

	must(t,
		os.Symlink(outside, in("link")),
		os.Symlink(filepath.Join(outside, "src", "file"), in("file link")),
		os.Symlink("nowhere", in("broken link")),
		os.Symlink(".", in("endless link")),
		os.Link(filepath.Join(outside, "src", "file"), in("read-only/hard link")),
		syscall.Mkfifo(in("pipe\nwith a line break"), 0o600),
		chmod(in("closed"), 0),
		chmod(in("unlistable"), 0o300),
		chmod(in("no search"), 0o600),
		chmod(in("read-only/deep/er"), 0o500),
		chmod(in("read-only/deep"), 0o500),
		chmod(in("read-only"), 0o500),
		chmod(folder.path, 0),
	)

	gittest.AssertUnchanged(t, outside, func() { must(t, folder.Remove(t.Context())) })
	assertHolds(t, filepath.Dir(folder.path))
}

// at runs an action the first time the removal reaches a point.
func (c *Copy) at(point string, action func()) {
	c.reached = func(name string) {
		if name == point {
			c.reached = func(string) {}

			action()
		}
	}
}

// A program that outlived its run can put anything where a folder was, between
// two steps of the removal. The folder it moved away stays as it was, and so does
// what it put there.
func TestFolderReplacedDuringRemoval(t *testing.T) {
	t.Parallel()

	for name, put := range map[string]func(outside, path string) error{
		"link outside": os.Symlink,
		"link inside":  func(_, path string) error { return os.Symlink("other", path) },
		"hard link":    func(outside, path string) error { return os.Link(filepath.Join(outside, "src", "file"), path) },
		"pipe":         func(_, path string) error { return syscall.Mkfifo(path, 0o600) },
		"folder":       func(_, path string) error { return os.Rename(filepath.Join(filepath.Dir(path), "other"), path) },
	} {
		for point, mode := range map[string]fs.FileMode{"folder looked at": 0o700, "folder is closed": 0, "folder compared": 0, "folder unlocked": 0} {
			t.Run(name+", "+point, func(t *testing.T) {
				t.Parallel()

				if mode == 0 && ignoresPermissions(t) {
					t.Skip("this user can open every folder")
				}

				outside := project(t)
				folder := prepared(t)
				parent := filepath.Dir(folder.path)

				write(t, filepath.Join(folder.path, "file"), "")
				write(t, filepath.Join(parent, "other", "file"), "")
				must(t, chmod(folder.path, mode), chmod(filepath.Join(parent, "other"), 0o750))

				folder.at(point, func() { must(t, os.Rename(folder.path, folder.path+".moved"), put(outside, folder.path)) })

				gittest.AssertUnchanged(t, outside, func() { assertSays(t, folder.Remove(t.Context()), strconv.Quote(folder.path)) })

				must(t, chmod(folder.path+".moved", 0o700))
				assertHolds(t, folder.path+".moved", "file")

				kept := filepath.Join(parent, "other")
				if name == "folder" {
					kept = folder.path
				}

				assertHolds(t, kept, "file")

				if info, err := os.Lstat(kept); err != nil || info.Mode().Perm() != 0o750 {
					t.Errorf("the other folder is %v (%v), want its mode unchanged", info, err)
				}
			})
		}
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

func TestParentReplacedDuringRemoval(t *testing.T) {
	t.Parallel()

	folder := claimed(t)
	parent := filepath.Dir(folder.path)
	other := gittest.TempDir(t)
	write(t, filepath.Join(other, "project", "file"), "")

	folder.at("parent looked at", func() { must(t, os.Rename(parent, parent+".moved"), os.Symlink(other, parent)) })

	gittest.AssertUnchanged(t, other, func() {
		assertSays(t, folder.Remove(t.Context()), strconv.Quote(parent), errReplaced.Error())
	})
}

func TestEntryGoneDuringRemoval(t *testing.T) {
	t.Parallel()

	folder := claimed(t)
	write(t, filepath.Join(folder.path, "a"), "")
	write(t, filepath.Join(folder.path, "b"), "")

	folder.at("entry removed", func() {
		_ = os.Remove(filepath.Join(folder.path, "a"))
		_ = os.Remove(filepath.Join(folder.path, "b"))
	})
	must(t, folder.Remove(t.Context()))

	must(t, folder.claim(t.Context()))
	folder.at("folder looked at", func() { must(t, os.Remove(folder.path)) })
	must(t, folder.Remove(t.Context()))
	assertHolds(t, filepath.Dir(folder.path))
}

// killed runs an action that ends at its nth step, as if womm were killed there,
// and returns the step. It returns nothing when the action has fewer steps.
func killed(t *testing.T, folder *Copy, nth int, action func(context.Context) error) (step string) {
	t.Helper()

	folder.reached = func(name string) {
		nth--
		if nth == 0 {
			panic(name)
		}
	}

	defer func() {
		folder.reached = func(string) {}

		if name, ok := recover().(string); ok {
			step = name
		}
	}()

	must(t, action(t.Context()))

	return ""
}

func TestKilledAtAnyStep(t *testing.T) {
	t.Parallel()

	for name, after := range map[string]func(*testing.T, *Copy){
		"then claimed": func(t *testing.T, folder *Copy) {
			t.Helper()
			must(t, folder.claim(t.Context()))
			assertFresh(t, folder)
		},
		"then removed": func(t *testing.T, folder *Copy) {
			t.Helper()
			must(t, folder.Remove(t.Context()))
			assertHolds(t, filepath.Dir(folder.path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var steps []string

			for nth := 1; ; nth++ {
				folder := claimed(t)
				write(t, filepath.Join(folder.path, "deep", "file"), "")

				step := killed(t, folder, nth, folder.claim)
				if step == "" {
					break
				}

				steps = append(steps, step)

				after(t, folder)
			}

			want := []string{
				"parent looked at", "folder looked at", "folder looked at", "entry removed", "entry removed", "entry removed", "folder made",
			}
			if !slices.Equal(steps, want) {
				t.Errorf("killed after %q, want %q", steps, want)
			}
		})
	}
}

func TestRemoveWithoutMaking(t *testing.T) {
	t.Parallel()

	folder := claimed(t)
	above := filepath.Dir(folder.path)
	outside := gittest.TempDir(t)
	write(t, filepath.Join(outside, "file"), "")
	write(t, filepath.Join(folder.path, "deep", "file"), "")
	must(t, os.Symlink(outside, filepath.Join(folder.path, "link")), chmod(filepath.Join(folder.path, "deep"), 0o500))
	// Another copy, and a file that is not womm's.
	write(t, folder.path+"-2/file", "")
	write(t, filepath.Join(above, "file"), "")

	copies, err := os.OpenRoot(above)
	must(t, err)

	defer func() { _ = copies.Close() }()

	stopped, stop := context.WithCancel(t.Context())
	stop()

	if err := Remove(stopped, copies, folder.path); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want that it was stopped", err)
	}

	gittest.AssertUnchanged(t, outside, func() {
		// The second time there is none.
		must(t, Remove(t.Context(), copies, folder.path), Remove(t.Context(), copies, folder.path))
	})
	assertHolds(t, above, "file", filepath.Base(folder.path)+"-2")
}

func TestStoppedBetweenEntries(t *testing.T) {
	t.Parallel()

	folder := claimed(t)
	for _, name := range []string{"a", "b", "c"} {
		write(t, filepath.Join(folder.path, name), "")
	}

	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())

	folder.at("entry removed", func() { cancel(cause) })

	err := folder.Remove(ctx)
	if !errors.Is(err, cause) {
		t.Errorf("error = %v, want the cause", err)
	}

	assertSays(t, err, strconv.Quote(folder.path), "The next run in the same working folder removes the rest")

	if left, err := os.ReadDir(folder.path); err != nil || len(left) != 2 {
		t.Errorf("%v is left (%v), want two of three files", left, err)
	}

	must(t, folder.claim(t.Context()))
	assertFresh(t, folder)
}

func TestTooDeep(t *testing.T) {
	t.Parallel()

	const limit = 5

	// The error must not shorten this path, so it is long enough to be shortened.
	folder := prepared(t)
	folder.path = filepath.Join(filepath.Dir(folder.path), strings.Repeat("p", 2*maxShown))
	folder.maxDepth = limit

	allowed := filepath.Join(folder.path, strings.Repeat("d/", limit-1))
	must(t, os.MkdirAll(allowed, 0o700))

	for i := range 2 * limit {
		must(t, os.Mkdir(filepath.Join(folder.path, strconv.Itoa(i)), 0o700))
	}

	must(t, folder.claim(t.Context()))

	// A path on macOS cannot have more than 1,024 bytes.
	long := strings.Repeat("d", 110)
	must(t, os.MkdirAll(filepath.Join(folder.path, strings.Repeat(long+"/", limit)), 0o700))

	err := folder.Remove(t.Context())
	if !errors.Is(err, ErrTooDeep) || strings.Contains(err.Error(), long) {
		t.Errorf("error = %v, want ErrTooDeep with the deep path shortened", err)
	}

	assertSays(t, err, strconv.Quote(folder.path)+": ", "nothing is mounted", "`rm -rf`", `One of them is "`)

	folder.maxDepth = maxDepth
	must(t, folder.claim(t.Context()))
	assertFresh(t, folder)
}

func TestDeepestCopy(t *testing.T) {
	t.Parallel()

	// The numbers are written out to notice a change of the limit.
	const levels, openFiles = 1024, 1024 + 256

	var limit syscall.Rlimit
	must(t, syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit))

	if limit.Cur < openFiles {
		t.Skipf("this needs %d open files, and the limit here is %d", openFiles, limit.Cur)
	}

	folder := claimed(t)
	top, err := os.OpenRoot(folder.path)
	must(t, err)

	// Too long for one path, so each folder is made from the one above.
	for range levels {
		must(t, top.Mkdir("folder", 0o700))

		next, err := top.OpenRoot("folder")
		must(t, err, top.Close())

		top = next
	}

	must(t, top.Close())

	if err := folder.Remove(t.Context()); !errors.Is(err, ErrTooDeep) {
		t.Errorf("error = %v for one folder more than %d, want ErrTooDeep", err, levels)
	}

	inner := folder.path + ".inner"
	must(t, os.Rename(filepath.Join(folder.path, "folder"), inner), os.Remove(folder.path), os.Rename(inner, folder.path))
	must(t, folder.Remove(t.Context()))
	assertHolds(t, filepath.Dir(folder.path))
}

func TestPermissionsStayWhenTheyAreNoObstacle(t *testing.T) {
	t.Parallel()

	folder := claimed(t)
	must(t, chmod(folder.path, 0o500))

	// It still shows the folder after the removal.
	handle, err := os.Open(folder.path)
	must(t, err)

	defer func() { must(t, handle.Close()) }()

	must(t, folder.Remove(t.Context()))

	info, err := handle.Stat()
	must(t, err)

	if info.Mode().Perm() != 0o500 {
		t.Errorf("the mode of an empty folder became %v before its removal", info.Mode())
	}
}

// On macOS this happens where a disk has no /.vol.
func TestPermissionsCannotBeChanged(t *testing.T) {
	t.Parallel()

	if ignoresPermissions(t) {
		t.Skip("this user can open every folder")
	}

	folder := claimed(t)
	write(t, filepath.Join(folder.path, "file"), "")
	must(t, chmod(folder.path, 0))

	folder.chmod = func(path string, _ fs.FileMode) error {
		return &fs.PathError{Op: "chmod", Path: path, Err: syscall.ENOENT}
	}

	err := folder.Remove(t.Context())
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want one caused by the missing path", err)
	}

	assertSays(t, err, strconv.Quote(folder.path), "its permissions could not be changed through /")

	folder.chmod = os.Chmod
	must(t, folder.claim(t.Context()))
	assertFresh(t, folder)
}

func TestMountedFolderIsKept(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("d", 250)

	for name, test := range map[string]struct {
		folder string
		mount  func(t *testing.T, folder *Copy, path string)
	}{
		"another device": {long + "/data", func(_ *testing.T, folder *Copy, path string) {
			folder.device = func(info fs.FileInfo) any { return info.Name() == filepath.Base(path) }
		}},
		// This is all that protects it on macOS.
		"another device in place of the copy": {"", func(_ *testing.T, folder *Copy, path string) {
			folder.device = func(info fs.FileInfo) any { return info.Name() == filepath.Base(path) }
		}},
		"listed":        {long + "/data", listMount},
		"over the copy": {"", listMount},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := claimed(t)
			mounted := filepath.Join(folder.path, test.folder)
			write(t, filepath.Join(mounted, "file"), "the project's own")
			test.mount(t, folder, mounted)

			gittest.AssertUnchanged(t, mounted, func() {
				for _, err := range []error{folder.Remove(t.Context()), folder.claim(t.Context())} {
					if !errors.Is(err, ErrMounted) {
						t.Errorf("error = %v, want ErrMounted", err)
					}

					assertSays(t, err, strconv.Quote(mounted))
				}
			})

			// Unmounted, as the error says.
			folder.device, folder.mounts = device, newCopy("").mounts

			must(t, folder.claim(t.Context()))
			assertFresh(t, folder)
		})
	}
}

// listMount puts a mount point in a list like that of Linux, after others that
// are not in the copy, and escapes them as Linux does.
func listMount(t *testing.T, folder *Copy, point string) {
	t.Helper()

	escape := strings.NewReplacer(" ", `\040`, "\t", `\011`, "\n", `\012`, `\`, `\134`)

	folder.mounts = filepath.Join(t.TempDir(), "mountinfo")
	write(t, folder.mounts, "22 1 0:21 / / rw,relatime shared:1 - ext4 /dev/vda rw\n"+
		"too short\n"+
		"40 22 0:33 / "+escape.Replace(folder.path)+"-2 rw - tmpfs none rw\n"+
		"41 22 0:21 /home/user/project "+escape.Replace(point)+" rw,relatime shared:1 - ext4 /dev/vda rw\n")
}

func TestOtherMountsDoNotMatter(t *testing.T) {
	t.Parallel()

	folder := claimed(t)
	listMount(t, folder, filepath.Dir(folder.path))
	must(t, folder.Remove(t.Context()))

	// The longest line, with its line break, is 1 MiB.
	must(t, folder.claim(t.Context()))
	write(t, folder.mounts, strings.Repeat("x", 1<<20-1)+"\n")
	must(t, folder.Remove(t.Context()))
}

func TestUnknownMounts(t *testing.T) {
	t.Parallel()

	for name, list := range map[string]func(t *testing.T, path string){
		"missing": func(*testing.T, string) {},
		"folder": func(t *testing.T, path string) {
			t.Helper()
			must(t, os.Mkdir(path, 0o700))
		},
		"endless line": func(t *testing.T, path string) {
			t.Helper()
			write(t, path, strings.Repeat("x", maxMountLine+1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := claimed(t)
			folder.mounts = filepath.Join(t.TempDir(), "mountinfo")
			list(t, folder.mounts)

			gittest.AssertUnchanged(t, folder.path, func() {
				err := folder.Remove(t.Context())
				if !errors.Is(err, ErrUnknownMounts) {
					t.Errorf("error = %v, want ErrUnknownMounts", err)
				}

				assertSays(t, err, folder.mounts)
			})
		})
	}
}

// Without this, a wrong name for the list would show nowhere.
func TestSystemMountList(t *testing.T) {
	t.Parallel()

	mounts := newCopy("").mounts

	if runtime.GOOS != "linux" {
		if mounts != "" {
			t.Errorf("the list is %q, and only Linux has one", mounts)
		}

		return
	}

	folder := newCopy("/")
	if err := folder.checkMounts(); !errors.Is(err, ErrMounted) {
		t.Errorf("error = %v for the top folder, want ErrMounted, because %s lists it", err, mounts)
	}
}

func TestErrorsNameCauseAndAdvice(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 90) + strings.Repeat("é", 80) + "b"

	for name, test := range map[string]struct {
		disturb func(t *testing.T, folder *Copy)
		cause   error
		advice  []string
	}{
		"closed folder of all copies": {
			func(t *testing.T, folder *Copy) { t.Helper(); must(t, chmod(filepath.Dir(folder.path), 0)) },
			fs.ErrPermission,
			[]string{"where it keeps its clean copies", "Make sure that the folder is yours"},
		},
		"unsearchable folder of all copies": {
			func(t *testing.T, folder *Copy) { t.Helper(); must(t, chmod(filepath.Dir(folder.path), 0o400)) },
			fs.ErrPermission,
			[]string{"where it keeps its clean copies", "Make sure that the folder is yours"},
		},
		"read-only folder of all copies": {
			func(t *testing.T, folder *Copy) { t.Helper(); must(t, chmod(filepath.Dir(folder.path), 0o500)) },
			fs.ErrPermission,
			[]string{"could not remove", "no program is still using", "nothing is mounted", "by hand"},
		},
		"copy that cannot be looked at": {
			func(_ *testing.T, folder *Copy) { folder.path += strings.Repeat("a", 300) },
			syscall.ENAMETOOLONG,
			[]string{"could not remove", "no program is still using"},
		},
		"new file while removing": {
			func(t *testing.T, folder *Copy) {
				t.Helper()
				write(t, folder.path+"/"+long+"/"+long+"/file", "")

				folder.at("entry removed", func() { write(t, folder.path+"/"+long+"/"+long+"/new", "") })
			},
			syscall.ENOTEMPTY,
			[]string{"could not remove", "no program is still using", "nothing is mounted", "by hand"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if errors.Is(test.cause, fs.ErrPermission) && ignoresPermissions(t) {
				t.Skip("this user can open every folder")
			}

			folder := claimed(t)
			test.disturb(t, folder)

			err := folder.claim(t.Context())
			must(t, chmod(filepath.Dir(folder.path), 0o700))

			if !errors.Is(err, test.cause) {
				t.Errorf("error = %v, want one caused by %v", err, test.cause)
			}

			assertSays(t, err, test.advice...)

			if strings.Contains(err.Error(), ": open") {
				t.Errorf("error = %v, want the path once", err)
			}

			if strings.Count(err.Error(), long) > 0 || strings.ContainsRune(err.Error(), '\uFFFD') || strings.Contains(err.Error(), `\x`) {
				t.Errorf("error = %v, want the long path cut between two letters", err)
			}
		})
	}
}

func TestTooManyOpenFiles(t *testing.T) {
	t.Parallel()

	folder := newCopy("/copies/project")
	err := folder.cannotRemove("/copies/project/deep", &fs.PathError{Op: "openat", Path: "deep", Err: syscall.EMFILE})

	if !errors.Is(err, syscall.EMFILE) || strings.Contains(err.Error(), "program") {
		t.Errorf("error = %v, want one caused by the limit, and not to blame a program", err)
	}

	assertSays(t, err, `"/copies/project/deep"`, "ulimit -Hn", `nothing is mounted in "/copies/project"`)
}

func TestShorten(t *testing.T) {
	t.Parallel()

	short := strings.Repeat("a", 2*maxShown)
	long := strings.Repeat("a", maxShown-1) + "é" + "é" + strings.Repeat("b", maxShown-1)

	if got := shorten(short); got != short {
		t.Errorf("shorten(%q) = %q, want no change", short, got)
	}

	if got, want := shorten(long), strings.Repeat("a", maxShown-1)+"..."+strings.Repeat("b", maxShown-1); got != want {
		t.Errorf("shorten(%q) = %q, want %q", long, got, want)
	}
}

func TestCannotMake(t *testing.T) {
	t.Parallel()

	folder := claimed(t)

	folder.at("entry removed", func() { must(t, os.Mkdir(folder.path, 0o700)) })
	assertSays(t, folder.claim(t.Context()), strconv.Quote(folder.path), "another program", "Stop it")

	if ignoresPermissions(t) {
		return
	}

	parent := filepath.Dir(folder.path)
	folder.at("entry removed", func() { must(t, chmod(parent, 0o500)) })

	err := folder.claim(t.Context())
	must(t, chmod(parent, 0o700))

	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("error = %v, want one caused by the mode", err)
	}

	assertSays(t, err, strconv.Quote(folder.path), "Make sure that you may write there and that the disk is not full")

	if strings.Contains(err.Error(), "mkdirat") {
		t.Errorf("error = %v, want the path once", err)
	}
}

// openFiles counts what the test's process has open.
func openFiles(t *testing.T) int {
	t.Helper()

	entries, err := os.ReadDir("/dev/fd")
	must(t, err)

	return len(entries)
}

func TestNothingStaysOpen(t *testing.T) { //nolint:paralleltest // Other tests open files too.
	// Go closes files that nothing refers to when it collects garbage.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	folder := claimed(t)

	// Go opens files of its own the first time that it needs them.
	must(t, folder.claim(t.Context()))

	before := openFiles(t)

	for range 5 {
		for _, name := range []string{"open", "closed", "read-only"} {
			write(t, filepath.Join(folder.path, name, "file"), "")
		}

		must(t, chmod(filepath.Join(folder.path, "closed"), 0), chmod(filepath.Join(folder.path, "read-only"), 0o500))
		must(t, folder.claim(t.Context()))

		// The ways out after another program has interfered.
		for _, point := range []string{"parent looked at", "folder looked at", "folder is closed", "folder compared", "folder unlocked"} {
			path := folder.path
			if point == "parent looked at" {
				path = filepath.Dir(path)
			}

			must(t, chmod(folder.path, 0))
			folder.at(point, func() { must(t, os.Rename(path, path+".moved"), os.Mkdir(path, 0o700)) })

			if err := folder.Remove(t.Context()); err == nil && !ignoresPermissions(t) {
				t.Errorf("no error although the folder was replaced when %s", point)
			}

			folder.reached = func(string) {}

			if _, err := os.Lstat(path + ".moved"); err == nil {
				must(t, os.Remove(path), os.Rename(path+".moved", path))
			}

			must(t, folder.claim(t.Context()))
		}
	}

	if after := openFiles(t); after != before {
		t.Errorf("%d files are open after the removals, and %d were before", after, before)
	}
}
