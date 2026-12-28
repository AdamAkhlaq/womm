package cleancopy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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

	must(t, os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600))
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
	must(t, folder.claim())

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

	assertHolds(t, filepath.Dir(folder.path), "project", "project.marker")
	assertHolds(t, folder.path)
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

func TestClaim(t *testing.T) {
	t.Parallel()

	place := opened(t, t.TempDir())

	first, err := Claim(place)
	must(t, err)
	write(t, filepath.Join(first.Path(), "left", "behind"), "by a killed run")

	second, err := Claim(place)
	must(t, err)

	path, err := place.CopyPath()
	must(t, err)

	resolved, err := filepath.EvalSymlinks(path)
	must(t, err)

	if first.Path() != resolved || second.Path() != resolved {
		t.Errorf("paths are %q and %q, want %q", first.Path(), second.Path(), resolved)
	}

	assertHolds(t, second.Path())

	info, err := os.Lstat(second.Path())
	must(t, err)

	if info.Mode() != fs.ModeDir|0o700 {
		t.Errorf("the mode is %v, so others may reach the copy", info.Mode())
	}

	must(t, second.Remove(), second.Remove())
	assertHolds(t, filepath.Dir(second.Path()))
}

func TestClaimResolvesLinks(t *testing.T) {
	t.Parallel()

	place := opened(t, t.TempDir())

	path, err := place.CopyPath()
	must(t, err)

	elsewhere := gittest.TempDir(t)
	must(t, os.Remove(filepath.Dir(path)), os.Symlink(elsewhere, filepath.Dir(path)))

	folder, err := Claim(place)
	must(t, err)

	if want := filepath.Join(elsewhere, filepath.Base(path)); folder.Path() != want {
		t.Errorf("Path = %q, want %q", folder.Path(), want)
	}
}

func TestClaimWithoutRoom(t *testing.T) {
	t.Parallel()

	folder := prepared(t)
	must(t, os.Remove(filepath.Dir(folder.path)))

	if err := folder.claim(); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), strconv.Quote(folder.path)) {
		t.Errorf("error = %v, want one that names the copy", err)
	}
}

// The outside folder stands for the project, which a check can link to.
func TestRemoveStaysInside(t *testing.T) {
	t.Parallel()

	outside := gittest.TempDir(t)
	write(t, filepath.Join(outside, "src", "file"), "the project's own")
	must(t, chmod(filepath.Join(outside, "src", "file"), 0o400), chmod(filepath.Join(outside, "src"), 0o500))
	t.Cleanup(func() { must(t, chmod(filepath.Join(outside, "src"), 0o700)) })

	folder := claimed(t)
	in := func(name string) string { return filepath.Join(folder.path, name) }

	for _, name := range []string{"closed", "read-only", "unlistable", "read-only/deep/er"} {
		write(t, in(name+"/file"), "")
		must(t, os.Symlink(filepath.Join(outside, "src"), in(name+"/link")))
	}

	must(t,
		os.Symlink(outside, in("link")),
		os.Symlink(filepath.Join(outside, "src", "file"), in("file link")),
		os.Symlink("nowhere", in("broken link")),
		os.Link(filepath.Join(outside, "src", "file"), in("read-only/hard link")),
		syscall.Mkfifo(in("pipe\nwith a line break"), 0o600),
		chmod(in("closed"), 0),
		chmod(in("unlistable"), 0o300),
		chmod(in("read-only/deep/er"), 0o500),
		chmod(in("read-only/deep"), 0o500),
		chmod(in("read-only"), 0o500),
		chmod(folder.path, 0),
	)

	gittest.AssertUnchanged(t, outside, func() { must(t, folder.Remove()) })
	assertHolds(t, filepath.Dir(folder.path))
}

func TestOnlyOwnCopyIsRemoved(t *testing.T) {
	t.Parallel()

	for name, disturb := range map[string]func(t *testing.T, folder *Copy) (named string){
		"no marker": func(t *testing.T, folder *Copy) string {
			t.Helper()
			must(t, os.Remove(folder.marker))

			return folder.path
		},
		"empty marker": func(t *testing.T, folder *Copy) string {
			t.Helper()
			write(t, folder.marker, "")

			return folder.path
		},
		"folder in place of the marker": func(t *testing.T, folder *Copy) string {
			t.Helper()
			must(t, os.Remove(folder.marker), os.Mkdir(folder.marker, 0o700))

			return folder.path
		},
		"another folder": func(t *testing.T, folder *Copy) string {
			t.Helper()
			// The old folder stays, or the new one could get its inode number.
			must(t, os.Rename(folder.path, folder.path+".moved"))
			write(t, filepath.Join(folder.path, "mine"), "")

			return folder.path
		},
		"link to the copy": func(t *testing.T, folder *Copy) string {
			t.Helper()
			must(t, os.Rename(folder.path, folder.path+".moved"), os.Symlink(folder.path+".moved", folder.path))

			return folder.path
		},
		"file": func(t *testing.T, folder *Copy) string {
			t.Helper()
			must(t, os.Remove(folder.path))
			write(t, folder.path, "")

			return folder.path
		},
		"file under the first name": func(t *testing.T, folder *Copy) string {
			t.Helper()
			write(t, folder.unclaimed, "")

			return folder.unclaimed
		},
		"folder with files under the first name": func(t *testing.T, folder *Copy) string {
			t.Helper()
			write(t, filepath.Join(folder.unclaimed, "mine"), "")

			return folder.unclaimed
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := claimed(t)
			named := disturb(t, folder)

			gittest.AssertUnchanged(t, filepath.Dir(folder.path), func() {
				for _, err := range []error{folder.Remove(), folder.claim()} {
					if !errors.Is(err, ErrOccupied) || !strings.Contains(err.Error(), strconv.Quote(named)) {
						t.Errorf("error = %v, want ErrOccupied with %s", err, named)
					}
				}
			})

			// What the error says to do is enough.
			must(t, os.RemoveAll(named), folder.claim())

			if _, err := os.Lstat(folder.unclaimed); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the folder is still under its first name (%v)", err)
			}

			assertHolds(t, folder.path)
		})
	}
}

// killed runs an action that ends at its nth step, as if womm were killed there,
// and returns the step. It returns nothing when the action has fewer steps.
func killed(t *testing.T, folder *Copy, nth int, action func() error) (step string) {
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

	must(t, action())

	return ""
}

func TestKilledAtAnyStep(t *testing.T) {
	t.Parallel()

	for name, after := range map[string]func(*testing.T, *Copy){
		"then claimed": func(t *testing.T, folder *Copy) {
			t.Helper()
			must(t, folder.claim())
			assertFresh(t, folder)
		},
		"then removed": func(t *testing.T, folder *Copy) {
			t.Helper()
			must(t, folder.Remove())
			assertHolds(t, filepath.Dir(folder.path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var steps []string

			for nth := 1; ; nth++ {
				folder := claimed(t)
				write(t, filepath.Join(folder.path, "deep", "file"), "")
				write(t, filepath.Join(folder.path, "file"), "")

				step := killed(t, folder, nth, folder.claim)
				if step == "" {
					break
				}

				steps = append(steps, step)

				after(t, folder)
			}

			want := []string{"entry removed", "entry removed", "copy removed", "folder made", "marker written", "folder in place"}
			if !slices.Equal(steps, want) {
				t.Errorf("killed after %q, want %q", steps, want)
			}
		})
	}
}

func TestMountedFolderIsKept(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		folder string
		mount  func(t *testing.T, folder *Copy, path string)
	}{
		"another device": {"src/data", func(_ *testing.T, folder *Copy, path string) {
			folder.device = func(info fs.FileInfo) any { return info.Name() == filepath.Base(path) }
		}},
		"listed":        {"src/data", list},
		"over the copy": {"", list},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := claimed(t)
			mounted := filepath.Join(folder.path, test.folder)
			write(t, filepath.Join(mounted, "file"), "the project's own")
			test.mount(t, folder, mounted)

			gittest.AssertUnchanged(t, mounted, func() {
				if err := folder.Remove(); !errors.Is(err, ErrMounted) || !strings.Contains(err.Error(), strconv.Quote(mounted)) {
					t.Errorf("error = %v, want ErrMounted", err)
				}
			})

			// Unmounted, as the error says.
			folder.device = device
			folder.mounts = filepath.Join(t.TempDir(), "none")

			must(t, folder.claim())
			assertFresh(t, folder)
		})
	}
}

// list puts a mount point in a list like that of Linux, after others that are
// not in the copy, and escapes them as Linux does.
func list(t *testing.T, folder *Copy, point string) {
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
	list(t, folder, filepath.Dir(folder.path))
	must(t, folder.Remove())
}

// A program that outlived its run can put a link where a folder was, between the
// moment womm looks at the folder and the moment it opens it.
func TestFolderReplacedDuringRemoval(t *testing.T) {
	t.Parallel()

	folder := claimed(t)
	other := folder.path + "-of-another-project"

	write(t, filepath.Join(other, "file"), "")

	folder.device = func(info fs.FileInfo) any {
		if info.IsDir() && info.Name() == filepath.Base(folder.path) {
			_ = os.Rename(folder.path, folder.path+".moved")
			_ = os.Symlink(filepath.Base(other), folder.path)
		}

		return true
	}

	gittest.AssertUnchanged(t, other, func() {
		if err := folder.Remove(); err == nil || !strings.Contains(err.Error(), strconv.Quote(folder.path)) {
			t.Errorf("error = %v, want one that names the copy", err)
		}
	})
}

func TestEntryGoneDuringRemoval(t *testing.T) {
	t.Parallel()

	folder := claimed(t)
	last := filepath.Join(folder.path, "b")

	write(t, filepath.Join(folder.path, "a"), "")
	write(t, last, "")

	folder.reached = func(string) { _ = os.Remove(last) }

	must(t, folder.Remove())
	assertHolds(t, filepath.Dir(folder.path))
}
