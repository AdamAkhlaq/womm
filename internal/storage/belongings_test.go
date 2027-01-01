package storage

import (
	"context"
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

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func belongings(t *testing.T, storage *Storage) *Belongings {
	t.Helper()

	of, err := (&Listing{Root: storage.root}).Belongings(storage.folder)
	if err != nil {
		t.Fatal(err)
	}

	return of
}

// openers has each way to open a folder, with the method of Storage for the same place.
func openers(storage *Storage, of *Belongings) map[string]struct {
	open func() (*os.Root, string, error)
	path func() (string, error)
} {
	return map[string]struct {
		open func() (*os.Root, string, error)
		path func() (string, error)
	}{
		"copies": {of.OpenCopies, storage.CopyPath},
		"setup":  {of.OpenSetupCaches, storage.SetupCachesDir},
		"logs":   {of.OpenLogs, storage.LogsDir},
	}
}

func TestBelongingsAreWhereStorageHasThem(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)

	// Nothing is made for a folder of which nothing is there.
	for name, opener := range openers(storage, of) {
		if folder, _, err := opener.open(); !errors.Is(err, fs.ErrNotExist) || folder != nil {
			t.Errorf("%s: error = %v, want that there is none", name, err)
		}
	}

	for _, kind := range []Kind{SetupCaches, Logs} {
		if stays, err := of.RemoveEmpty(kind); stays != "" || err != nil {
			t.Errorf("RemoveEmpty(%s) = %q, %v", kind, stays, err)
		}
	}

	if err := of.RemoveUnfinished(t.Context()); err != nil {
		t.Error(err)
	}

	if got := tree(t, storage.root); len(got) != 1 {
		t.Errorf("there is %v now", got)
	}

	for range 2 {
		if _, err := of.LockPath(); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("error = %v, want that there is no lock", err)
		}

		// Now the folder for it is there.
		assertMissing(t, must(t)(storage.LockPath()))
	}

	write(t, must(t)(storage.LockPath()), "")

	if got, want := must(t)(of.LockPath()), must(t)(storage.LockPath()); got != want {
		t.Errorf("LockPath() = %q, want %q", got, want)
	}

	if got, want := of.RunsPath(), must(t)(storage.RunsPath()); got != want {
		t.Errorf("RunsPath() = %q, want %q", got, want)
	}

	for name, opener := range openers(storage, of) {
		want := must(t)(opener.path())

		folder, path, err := opener.open()
		if err != nil {
			t.Fatal(err)
		}

		if path != want {
			t.Errorf("%s: the path is %q, want %q", name, path, want)
		}

		if name == "copies" {
			want = filepath.Dir(want)
		}

		itself, err := folder.Stat(".")
		if err != nil {
			t.Fatal(err)
		}

		if info, err := os.Lstat(want); err != nil || !os.SameFile(info, itself) {
			t.Errorf("%s: another folder than %q was opened (%v)", name, want, err)
		}

		if err := folder.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestBelongingsNeedAnID(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"", ".", "..", "../" + aHash, aHash + "/..", aHash + "\n", strings.ToUpper(aHash), "/" + aHash} {
		if of, err := (&Listing{Root: "/"}).Belongings(id); err == nil || of != nil {
			t.Errorf("%q is an id", id)
		}
	}
}

// A link at any step on the way, womm's own folder included.
func TestBelongingsFollowNoLink(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ name, linked string }{
		{"copies", "copies"},
		{"copies", ""},
		{"setup", "v1"},
		{"setup", "v1/folders"},
		{"setup", "v1/folders/ID"},
		{"setup", "v1/folders/ID/setup"},
		{"logs", "v1/folders/ID"},
		{"logs", "v1/folders/ID/logs"},
		{"logs", ""},
	} {
		storage := opened(t)
		of := belongings(t, storage)
		opener := openers(storage, of)[test.name]
		_ = must(t)(opener.path())

		linked := filepath.Join(storage.root, strings.ReplaceAll(test.linked, "ID", storage.folder))
		moved := filepath.Join(gittest.TempDir(t), "moved")

		if err := os.Rename(linked, moved); err != nil {
			t.Fatal(err)
		}

		symlink(t, moved, linked)

		folder, _, err := opener.open()
		if err == nil || folder != nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), linked) || !strings.Contains(err.Error(), "try again") {
			t.Errorf("%s through %q: error = %v, want one that names it", test.name, test.linked, err)
		}
	}
}

func TestBelongingsWithoutWommsFolder(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)

	if err := os.Remove(storage.root); err != nil {
		t.Fatal(err)
	}

	if folder, _, err := of.OpenLogs(); !errors.Is(err, fs.ErrNotExist) || folder != nil {
		t.Errorf("error = %v, want that there is none", err)
	}

	if _, err := of.LockPath(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want that there is none", err)
	}

	assertMissing(t, storage.root)
}

// Otherwise it would look as if there were nothing to remove.
func TestBelongingsWhenWommsFolderIsReplaced(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)
	elsewhere := gittest.TempDir(t)
	_ = must(t)(storage.LogsDir())

	of.reached = func(string) {
		if err := os.Rename(storage.root, storage.root+".moved"); err != nil {
			t.Error(err)
		}

		symlink(t, elsewhere, storage.root)
	}

	folder, _, err := of.OpenLogs()
	if folder != nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want that womm's folder was replaced", err)
	}

	assertRefusal(t, err, errReplaced, "try again")
}

func TestLockThatIsNone(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)
	path := must(t)(storage.LockPath())

	for _, arrange := range []func(){
		func() { symlink(t, must(t)(storage.RunsPath()), path) },
		func() { mkdir(t, path) },
		func() {
			must(t)("", os.Remove(filepath.Dir(path)))
			symlink(t, must(t)(storage.PortsDir()), filepath.Dir(path))
		},
	} {
		arrange()

		if got, err := of.LockPath(); got != "" || err == nil || !strings.Contains(err.Error(), filepath.Dir(path)) || !strings.Contains(err.Error(), "try again") {
			t.Errorf("LockPath() = %q, %v", got, err)
		}

		_ = os.Remove(path)
	}
}

// Nothing is mounted for this. The list is made up.
func TestBelongingsWithAMount(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)
	write(t, must(t)(storage.LockPath()), "")
	mkdir(t, filepath.Join(storage.root, "tmp"))

	opening := func(open func() (*os.Root, string, error)) func() error {
		return func() error {
			folder, _, err := open()
			if folder != nil {
				_ = folder.Close()
			}

			return err
		}
	}

	all := map[string]func() error{
		"locks": func() error { _, err := of.LockPath(); return err },
		"tmp":   func() error { return of.RemoveUnfinished(t.Context()) },
	}

	for name, opener := range openers(storage, of) {
		_ = must(t)(opener.path())
		all[name] = opening(opener.open)
	}

	folder := "v1/folders/" + storage.folder

	for at, refused := range map[string][]string{
		"":                                    nil,
		"/..":                                 nil,
		"-other/copies":                       nil,
		"/ports":                              nil,
		"/v1/projects":                        nil,
		"/copies/" + aHash:                    nil,
		"/copies/" + storage.folder + "2":     nil,
		"/copies":                             {"copies"},
		"/copies/" + storage.folder:           {"copies"},
		"/copies/" + storage.folder + "/deep": {"copies"},
		"/v1":                                 {"logs", "setup"},
		"/" + folder:                          {"logs", "setup"},
		"/" + folder + "/logs":                {"logs"},
		"/" + folder + "/logs/run/file":       {"logs"},
		"/" + folder + "/setup/key":           {"setup"},
		"/tmp":                                {"tmp"},
		"/tmp/file":                           {"tmp"},
		"/locks":                              {"locks"},
	} {
		point := filepath.Clean(storage.root + at)
		if strings.HasPrefix(at, "-") {
			point = storage.root + at
		}

		of.mounted = func() ([]string, error) { return []string{"/", point}, nil }

		for name, use := range all {
			err := use()
			if (err != nil) != slices.Contains(refused, name) {
				t.Errorf("%s with a mount at %q: %v", name, point, err)
			}

			if err != nil && (!strings.Contains(err.Error(), point) || !strings.Contains(err.Error(), "Unmount it, then try again")) {
				t.Errorf("%s: the message is %v", name, err)
			}
		}
	}

	// Without a list nobody can tell, which is not the same as having nothing.
	for _, reason := range []error{fs.ErrPermission, fs.ErrNotExist} {
		of.mounted = func() ([]string, error) { return nil, reason }

		for name, use := range all {
			if err := use(); err == nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), reason.Error()) {
				t.Errorf("%s without a list (%v): %v", name, reason, err)
			}
		}
	}
}

// Something is mounted at /proc on every Linux, and macOS has no list.
func TestBelongingsAskTheSystemForMounts(t *testing.T) {
	t.Parallel()

	of, err := (&Listing{}).Belongings("p-" + aHash)
	if err != nil {
		t.Fatal(err)
	}

	err = of.checkMounts("/proc/womm")
	if found := err != nil && strings.Contains(err.Error(), `something is mounted at "/proc"`); found != (runtime.GOOS == "linux") {
		t.Errorf("error = %v", err)
	}
}

// handles counts what this process has open of womm's folder and the folders in it.
func handles(t *testing.T, storage *Storage) int {
	t.Helper()

	type file struct{ dev, ino any }

	ours := map[file]bool{}

	err := filepath.WalkDir(storage.root, func(path string, _ fs.DirEntry, err error) error {
		var status syscall.Stat_t
		if err == nil {
			err = syscall.Lstat(path, &status)
		}

		ours[file{status.Dev, status.Ino}] = true

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	open := 0

	for number := range 1 << 12 {
		var status syscall.Stat_t
		if syscall.Fstat(number, &status) == nil && ours[file{status.Dev, status.Ino}] {
			open++
		}
	}

	return open
}

func TestBelongingsLeaveNothingOpen(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)
	write(t, must(t)(storage.LockPath()), "")
	mkdir(t, filepath.Join(storage.root, "tmp"))

	for _, opener := range openers(storage, of) {
		_ = must(t)(opener.path())

		folder, path, err := opener.open()
		if err != nil {
			t.Fatal(err)
		}

		if open := handles(t, storage); open != 1 {
			t.Errorf("%d folders are open for %q, want that one", open, path)
		}

		if err = folder.Close(); err != nil {
			t.Error(err)
		}
	}

	_, lockErr := of.LockPath()
	_, emptyErr := of.RemoveEmpty(Logs)

	if err := errors.Join(lockErr, emptyErr, of.RemoveUnfinished(t.Context())); err != nil {
		t.Error(err)
	}

	// Now there are no logs, and something else has the name of the caches.
	caches := must(t)(storage.SetupCachesDir())
	must(t)("", os.Remove(caches))
	write(t, caches, "")

	for _, open := range []func() (*os.Root, string, error){of.OpenLogs, of.OpenSetupCaches} {
		if folder, path, err := open(); err == nil || folder != nil {
			t.Errorf("%q was opened", path)
		}
	}

	if open := handles(t, storage); open != 0 {
		t.Errorf("%d of womm's folders are still open", open)
	}
}

// Nothing in /dev is opened, because it is another disk than / on every system.
func TestOpenFolderOnAnotherDisk(t *testing.T) {
	t.Parallel()

	root, err := os.OpenRoot("/")
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = root.Close() }()

	opened, err := openFolder(root, "dev", func() { t.Error("womm would open it") })
	if opened != nil || !errors.Is(err, errOtherDisk) {
		t.Errorf("error = %v, want that it is another disk", err)
	}
}

// Another program can be quicker.
func TestRemoveFileThatIsGone(t *testing.T) {
	t.Parallel()

	folder, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = folder.Close() }()

	if left, err := RemoveFile(folder, "gone"); left || err != nil {
		t.Errorf("RemoveFile = %t, %v", left, err)
	}
}

func TestRemoveEmpty(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)
	logs, caches := must(t)(storage.LogsDir()), must(t)(storage.SetupCachesDir())
	write(t, filepath.Join(caches, "file"), "")

	if stays, err := of.RemoveEmpty(Logs); stays != "" || err != nil {
		t.Errorf("RemoveEmpty = %q, %v", stays, err)
	}

	assertMissing(t, logs)

	if stays, err := of.RemoveEmpty(SetupCaches); stays != caches || err != nil {
		t.Errorf("RemoveEmpty = %q, %v, want %q", stays, err, caches)
	}

	assertContent(t, filepath.Join(caches, "file"), "")

	if err := of.RemoveEmptyFolder(); err != nil {
		t.Error(err)
	}

	assertContent(t, filepath.Join(caches, "file"), "")

	// It would be removed by its name alone.
	symlink(t, caches, logs)

	if _, err := of.RemoveEmpty(Logs); !errors.Is(err, errNoFolder) || !strings.Contains(err.Error(), logs) {
		t.Errorf("error = %v, want that it is a link", err)
	}

	if target, err := os.Readlink(logs); err != nil || target != caches {
		t.Errorf("the link leads to %q, %v", target, err)
	}

	if err := errors.Join(os.Remove(logs), os.RemoveAll(caches), of.RemoveEmptyFolder(), of.RemoveEmptyFolder()); err != nil {
		t.Error(err)
	}

	assertMissing(t, filepath.Dir(logs))
	assertMode(t, filepath.Dir(filepath.Dir(logs)), fs.ModeDir|0o700)
}

func TestRemoveUnfinished(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)
	tmp := filepath.Join(storage.root, "tmp")
	mkdir(t, tmp)

	// A crash while WriteFile writes leaves this.
	storage.write = func(file *os.File, _ []byte) (int, error) {
		write(t, filepath.Join(tmp, "copy"), "")

		return 0, os.Rename(file.Name(), file.Name()+"0")
	}

	if err := storage.WriteFile(filepath.Join(storage.root, "file"), nil); err == nil {
		t.Fatal("the file was written")
	}

	// The second and third begin with this id, and the others are not womm's.
	others := []string{storage.folder + "-" + aHash + ".1", storage.folder + "2.1", aHash + ".1", storage.folder, storage.folder + ".", storage.folder + ".txt", storage.folder + ".1.txt", "my-" + storage.folder + ".1", "1", ".1"}
	for _, name := range others {
		write(t, filepath.Join(tmp, name), "kept")
	}

	found, err := filepath.Glob(filepath.Join(tmp, storage.folder+".*[0-9]"))
	if err != nil || len(found) != 1 {
		t.Fatalf("there is %q, %v, want one file of a crash", found, err)
	}

	stopped, stop := context.WithCancel(t.Context())
	stop()
	assertRefusal(t, of.RemoveUnfinished(stopped), context.Canceled, "Try again")

	err = of.RemoveUnfinished(t.Context())
	if err != nil {
		t.Error(err)
	}

	assertMissing(t, found[0])

	for _, name := range others {
		assertContent(t, filepath.Join(tmp, name), "kept")
	}

	// The names are womm's, but what has them is not. Each is named.
	elsewhere := gittest.TempDir(t)
	write(t, filepath.Join(elsewhere, "file"), "kept")
	mkdir(t, filepath.Join(tmp, storage.folder+".1"))
	symlink(t, filepath.Join(elsewhere, "file"), filepath.Join(tmp, storage.folder+".2"))
	write(t, filepath.Join(tmp, storage.folder+".3"), "")

	err = of.RemoveUnfinished(t.Context())
	for _, name := range []string{".1", ".2"} {
		assertRefusal(t, err, errNotAFile, filepath.Join(tmp, storage.folder+name))

		if _, err := os.Lstat(filepath.Join(tmp, storage.folder+name)); err != nil {
			t.Error(err)
		}
	}

	assertMissing(t, filepath.Join(tmp, storage.folder+".3"))
	assertContent(t, filepath.Join(elsewhere, "file"), "kept")
}

// A closed folder stands in for a disk with errors.
func TestRemoveUnfinishedAfterAnError(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	of := belongings(t, storage)
	tmp := filepath.Join(storage.root, "tmp")
	mkdir(t, tmp)

	folder, err := os.OpenRoot(tmp)
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{".1", ".2"} {
		write(t, filepath.Join(tmp, storage.folder+name), "")
	}

	var tried []string

	of.reached = func(path string) { tried = append(tried, filepath.Join(storage.root, path)); _ = folder.Close() }
	err = of.removeUnfinished(t.Context(), folder, tmp)

	if want := []string{filepath.Join(tmp, storage.folder+".1"), filepath.Join(tmp, storage.folder+".2")}; !slices.Equal(tried, want) {
		t.Errorf("womm tried to remove %q, want %q", tried, want)
	}

	for _, path := range tried {
		assertRefusal(t, err, os.ErrClosed, strconv.Quote(path))
	}

	assertRefusal(t, of.removeUnfinished(t.Context(), folder, tmp), os.ErrClosed, strconv.Quote(tmp))
}

// What has the name when womm opens it must be what womm looked at.
func TestOpenFolderThatIsReplaced(t *testing.T) {
	t.Parallel()

	above := gittest.TempDir(t)
	for _, name := range []string{"seen", "other"} {
		mkdir(t, filepath.Join(above, name))
	}

	write(t, filepath.Join(above, "file"), "")

	folder, err := os.OpenRoot(above)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = folder.Close() }()

	for _, name := range []string{"other", "file", "missing"} {
		opened, err := openFolder(folder, "seen", func() {
			if err := errors.Join(os.Rename(filepath.Join(above, "seen"), filepath.Join(above, "moved")), os.Rename(filepath.Join(above, name), filepath.Join(above, "seen"))); err != nil && name != "missing" {
				t.Error(err)
			}
		})
		if opened != nil || errors.Is(err, errReplaced) != (name != "missing") || errors.Is(err, fs.ErrNotExist) != (name == "missing") {
			t.Errorf("error = %v with %q in its place", err, name)
		}

		_ = os.Rename(filepath.Join(above, "seen"), filepath.Join(above, name))
		_ = os.Rename(filepath.Join(above, "moved"), filepath.Join(above, "seen"))
	}

	if _, err := OpenFolder(folder, "missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want that there is none", err)
	}

	if _, err := OpenFolder(folder, "file"); !errors.Is(err, errNoFolder) {
		t.Errorf("error = %v, want that it is no folder", err)
	}
}
