package storage

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const aHash = "abcdefghijklmn23"

// What the packages make beside what Storage names, and what womm does not know.
func TestListNames(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	folder, project := storage.folder, storage.project

	type what struct {
		of   Of
		id   string
		kind Kind
	}

	want := map[string]what{
		"tmp/" + folder + ".123":                       {Folder, folder, Unfinished},
		"tmp/" + folder + "x1":                         {Shared, "", Unknown},
		"tmp/" + folder + ".":                          {Shared, "", Unknown},
		"tmp/" + folder + ".txt":                       {Shared, "", Unknown},
		"tmp/stray":                                    {Shared, "", Unknown},
		"v1/projects/" + project + "/git.new-123":      {Project, project, Unfinished},
		"v1/projects/" + project + "/gitxnew-1":        {Project, project, Unknown},
		"v1/projects/" + project + "/last-seen-files":  {Project, project, Results},
		"v1/projects/" + project + "/last-seen-others": {Project, project, Unknown},
		"v1/projects/" + project + "/two\nlines":       {Project, project, Unknown},
		"v1/folders/" + folder + "/git":                {Folder, folder, Unknown},
		"v1/projects/stray":                            {Shared, "", Unknown},
		"v1/stray":                                     {Shared, "", Unknown},
		"v2":                                           {Shared, "", Unknown},
		".DS_Store":                                    {Shared, "", Unknown},
		"ports":                                        {Shared, "", Bookkeeping},
		"copies/" + aHash:                              {Folder, aHash, CleanCopy},
		"copies/a-2-" + aHash:                          {Folder, "a-2-" + aHash, CleanCopy},
		"copies/" + aHash + ".old":                     {Shared, "", Unknown},
		"copies/-" + aHash:                             {Shared, "", Unknown},
		"copies/" + strings.ToUpper("b"+aHash[1:]):     {Shared, "", Unknown},
		// It is found later than others, and comes before them.
		"locks/2-" + aHash: {Folder, "2-" + aHash, Bookkeeping},
		// The same id as that of a working folder.
		"v1/projects/" + aHash + "/git": {Project, aHash, Snapshots},
		"locks/" + aHash[1:]:            {Shared, "", Unknown},
		// A file where womm has a folder.
		"runs": {Shared, "", Unknown},
	}
	for path := range want {
		mkdir(t, filepath.Dir(filepath.Join(storage.root, path)))
		write(t, filepath.Join(storage.root, path), "")
	}

	got := map[string]what{}

	for _, owner := range listed(t, storage).Owners {
		for _, item := range owner.Items {
			if item.Files != len(item.Paths) {
				t.Errorf("%s of %q has %d files, want %d", item.Kind, owner.ID, item.Files, len(item.Paths))
			}

			for _, path := range item.Paths {
				relative, err := filepath.Rel(storage.root, path)
				if err != nil {
					t.Fatal(err)
				}

				got[relative] = what{owner.Of, owner.ID, item.Kind}
			}
		}
	}

	if !maps.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// Every exported method of Storage must be known here, so that a new place is not forgotten.
func TestListKnowsEveryPlace(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	want := map[string]struct {
		of   Of
		id   string
		kind Kind
	}{
		"CopyPath":       {Folder, storage.folder, CleanCopy},
		"LockPath":       {Folder, storage.folder, Bookkeeping},
		"RunsPath":       {Folder, storage.folder, Bookkeeping},
		"LogsDir":        {Folder, storage.folder, Logs},
		"SetupCachesDir": {Folder, storage.folder, SetupCaches},
		"SnapshotsPath":  {Project, storage.project, Snapshots},
		"PassesDir":      {Project, storage.project, Results},
		"LastSeenDir":    {Project, storage.project, Results},
		"PortsDir":       {Shared, "", Bookkeeping},
	}

	// These return no place of their own.
	others := []string{"Root", "WriteFile"}

	paths := map[string]string{}

	for method, value := range reflect.ValueOf(storage).Methods() {
		if place, ok := reflect.TypeAssert[func() (string, error)](value); ok {
			paths[method.Name] = must(t)(place())
			mkdir(t, paths[method.Name])
			fill(t, filepath.Join(paths[method.Name], "file"))
		} else if !slices.Contains(others, method.Name) {
			t.Errorf("this test does not know Storage.%s. If it gives a place, let it return a string and an error like the others, and add it to want here. If not, add it to others", method.Name)
		}
	}

	before := tree(t, storage.root)
	listing := listed(t, storage)

	if after := tree(t, storage.root); !maps.Equal(before, after) {
		t.Errorf("the listing changed womm's folder from %v to %v", before, after)
	}

	for name, path := range paths {
		place, known := want[name]
		if !known {
			t.Errorf("Storage.%s is a place that this test does not know. Decide which Of and Kind it has, add a row for it to places in list.go, so that `womm clean` finds it, and then a line to this test and to the table in the decision note on the storage layout", name)

			continue
		}

		item := itemOf(t, listing, place.of, place.id, place.kind)
		if !slices.Contains(item.Paths, path) {
			t.Errorf("%s is not in %q. Correct its row in places in list.go, or `womm clean` takes it for something else", name, item.Paths)
		}

		if item.Files != len(item.Paths) || item.Err != nil {
			t.Errorf("%s: %d files and the error %v, want %d and none", name, item.Files, item.Err, len(item.Paths))
		}
	}

	if len(paths) != len(want) {
		t.Errorf("Storage has %d places, want %d", len(paths), len(want))
	}

	if len(listing.Owners) != 3 {
		t.Errorf("got %d owners, want 3", len(listing.Owners))
	}
}

func TestListCountsWhatIsOnTheDisk(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	other := openedFor(t, filepath.Dir(storage.root), project(t))
	caches, logs := must(t)(storage.SetupCachesDir()), must(t)(other.LogsDir())

	mkdir(t, filepath.Join(caches, "a", "b"))
	fill(t, filepath.Join(caches, "a", "b", "file"))
	fill(t, filepath.Join(logs, "log"))

	outside := filepath.Join(t.TempDir(), "outside")
	fill(t, outside)

	// Another file with two names, which is not the same one.
	if err := os.Link(filepath.Join(caches, "a", "b", "file"), filepath.Join(caches, "again")); err != nil {
		t.Fatal(err)
	}

	symlink(t, filepath.Dir(outside), filepath.Join(caches, "link"))
	// A link in the place of an item.
	symlink(t, caches, must(t)(storage.CopyPath()))

	for _, name := range []string{"first", "second"} {
		for _, folder := range []string{caches, logs} {
			if err := os.Link(outside, filepath.Join(folder, name)); err != nil {
				t.Fatal(err)
			}
		}
	}

	listing := listed(t, storage)
	all, names := onDisk(t, storage.root), 0

	if listing.Bytes != all {
		t.Errorf("everything takes %d bytes, want %d", listing.Bytes, all)
	}

	var items int64

	for _, owner := range listing.Owners {
		for _, item := range owner.Items {
			items += item.Bytes
			names += item.Files
		}
	}

	// Some disks say that a folder takes nothing.
	if items > all || items < onDisk(t, filepath.Join(caches, "a"))+size(t, outside) {
		t.Errorf("the items take %d bytes of %d", items, all)
	}

	// The first of the two to be listed has the file with several names.
	sum := itemOf(t, listing, Folder, storage.folder, SetupCaches).Bytes + itemOf(t, listing, Folder, other.folder, Logs).Bytes
	if want := onDisk(t, caches, logs); sum != want {
		t.Errorf("the caches and the logs take %d bytes, want %d", sum, want)
	}

	if names != 9 {
		t.Errorf("there are %d files, want 9", names)
	}

	if len(listing.Owners) != 2 {
		t.Errorf("got %d owners, want the two working folders", len(listing.Owners))
	}
}

func TestListWhileARunGoesOn(t *testing.T) {
	t.Parallel()

	for name, replace := range map[string]func(t *testing.T, path, other string){
		"gone":             func(*testing.T, string, string) {},
		"a file":           func(t *testing.T, path, _ string) { t.Helper(); write(t, path, "") },
		"a link":           func(t *testing.T, path, other string) { t.Helper(); symlink(t, other, path) },
		"a link that ends": func(t *testing.T, path, _ string) { t.Helper(); symlink(t, "nowhere", path) },
		"a link to outside": func(t *testing.T, path, _ string) {
			t.Helper()
			symlink(t, t.TempDir(), path)
		},
		"a named pipe": func(t *testing.T, path, _ string) { t.Helper(); pipeToAvoid(t, path) },
		"another folder": func(t *testing.T, path, _ string) {
			t.Helper()
			mkdir(t, path)
			write(t, filepath.Join(path, "new"), "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			storage := opened(t)
			logs, caches := must(t)(storage.LogsDir()), must(t)(storage.SetupCachesDir())
			changed := filepath.Join(caches, "one")
			mkdir(t, changed)
			fill(t, filepath.Join(changed, "file"))
			fill(t, filepath.Join(logs, "log"))

			var reached []string

			listing, err := list(t.Context(), filepath.Dir(storage.root), func(path string) {
				reached = append(reached, path)

				if filepath.Join(storage.root, path) == changed {
					// It keeps its number, which a new folder would get otherwise.
					if err := os.Rename(changed, filepath.Join(filepath.Dir(storage.root), "moved")); err != nil {
						t.Error(err)
					}

					replace(t, changed, logs)
				}
			})
			if err != nil || listing.Err != nil {
				t.Fatalf("got the errors %v and %v", err, listing)
			}

			if !slices.Contains(reached, filepath.Join("v1", "folders", storage.folder, "setup", "one")) {
				t.Fatalf("the folder was not reached, only %q", reached)
			}

			if got := itemOf(t, listing, Folder, storage.folder, SetupCaches); got.Files != 0 {
				t.Errorf("counted %d files in a folder that has gone", got.Files)
			}

			if got := itemOf(t, listing, Folder, storage.folder, Logs); got.Files != 1 {
				t.Errorf("counted %d logs, want 1", got.Files)
			}
		})
	}
}

// Root may look into every folder, so this needs an ordinary user.
func TestListGoesOnAfterAnError(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("permission bits do not stop root")
	}

	storage := opened(t)
	closed := filepath.Join(must(t)(storage.SetupCachesDir()), "closed")
	fill(t, filepath.Join(must(t)(storage.SetupCachesDir()), "file"))
	fill(t, filepath.Join(must(t)(storage.LogsDir()), "log"))

	// What cannot be told apart is not hidden.
	project := filepath.Dir(must(t)(storage.PassesDir()))
	ports := must(t)(storage.PortsDir())
	folder := filepath.Join(storage.root, "v1", "folders", aHash)

	mkdir(t, closed)
	mkdir(t, folder)

	for _, path := range []string{closed, folder, project, ports} {
		chmod(t, path, 0)
		t.Cleanup(func() { chmod(t, path, 0o700) })
	}

	listing := listed(t, storage)

	for _, test := range []struct {
		of     Of
		id     string
		kind   Kind
		path   string
		files  int
		failed bool
	}{
		{Folder, storage.folder, SetupCaches, closed, 1, true},
		{Folder, storage.folder, Logs, "", 1, false},
		{Folder, aHash, Unknown, folder, 0, true},
		{Project, storage.project, Unknown, project, 0, true},
		{Shared, "", Bookkeeping, ports, 0, true},
	} {
		item := itemOf(t, listing, test.of, test.id, test.kind)
		if item.Files != test.files || errors.Is(item.Err, fs.ErrPermission) != test.failed || (item.Err != nil) != test.failed {
			t.Errorf("%s: %d files and the error %v", test.kind, item.Files, item.Err)
		}

		if test.failed {
			assertRefusal(t, item.Err, fs.ErrPermission, test.path)
			assertRefusal(t, item.Err, fs.ErrPermission, "Make sure that it is yours")
		}
	}

	if !errors.Is(listing.Err, fs.ErrPermission) {
		t.Errorf("the whole listing has the error %v", listing.Err)
	}
}

// Nothing is mounted for this. The number of the disk is made up.
func TestListStaysOnOneDisk(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	fill(t, filepath.Join(must(t)(storage.PortsDir()), "1"))
	fill(t, filepath.Join(must(t)(storage.LogsDir()), "log"))
	fill(t, filepath.Join(storage.root, "stray"))

	info, err := os.Lstat(storage.root)
	if err != nil {
		t.Fatal(err)
	}

	folder, err := os.OpenRoot(storage.root)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = folder.Close() }()

	listing := &Listing{Root: storage.root}
	l := &lister{listing: listing, top: &syscall.Stat_t{Dev: system(info).Dev + 1}, seen: map[syscall.Stat_t]bool{}, reached: func(path string) {
		t.Errorf("womm went into %q", path)
	}}

	if err := l.walk(t.Context(), folder, "", nil); err != nil {
		t.Fatal(err)
	}

	if got := itemOf(t, listing, Shared, "", Bookkeeping); got.Err == nil || got.Files != 0 {
		t.Errorf("the ports have %d files and the error %v", got.Files, got.Err)
	}

	got := itemOf(t, listing, Shared, "", Unknown)
	if want := []string{filepath.Join(storage.root, "stray"), filepath.Join(storage.root, "v1")}; !slices.Equal(got.Paths, want) || got.Files != 1 {
		t.Errorf("unknown are %q with %d files, want %q with 1", got.Paths, got.Files, want)
	}

	// The first error stays.
	if listing.Err == nil || !strings.Contains(listing.Err.Error(), "ports") || !strings.Contains(got.Err.Error(), "another disk") {
		t.Errorf("got the errors %v and %v", listing.Err, got.Err)
	}
}

func TestListStops(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	logs := must(t)(storage.LogsDir())
	fill(t, filepath.Join(logs, "log"))

	stopped := errors.New("stopped by the test")
	ctx, stop := context.WithCancelCause(t.Context())

	listing, err := list(ctx, filepath.Dir(storage.root), func(path string) {
		if filepath.Join(storage.root, path) == logs {
			stop(stopped)
		}
	})
	if listing != nil {
		t.Errorf("got %+v after a stop", listing)
	}

	assertRefusal(t, err, stopped, "Try again")
}

func TestListWithoutAFolder(t *testing.T) {
	t.Parallel()

	cacheDir := filepath.Join(gittest.TempDir(t), "missing", "cache")

	listing, err := List(t.Context(), cacheDir)
	if err != nil {
		t.Fatal(err)
	}

	if want := filepath.Join(cacheDir, "womm"); listing.Root != want || listing.Bytes != 0 || len(listing.Owners) != 0 {
		t.Errorf("got %+v, want nothing in %q", listing, want)
	}

	assertMissing(t, filepath.Dir(cacheDir))
}

func TestListRefuses(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		arrange func(t *testing.T, root string)
		want    error
		advice  string
	}{
		"a link":         {func(t *testing.T, root string) { t.Helper(); symlink(t, t.TempDir(), root) }, ErrSymbolicLink, "Remove the link"},
		"a file":         {func(t *testing.T, root string) { t.Helper(); write(t, root, "") }, ErrNotFolder, "Move it away"},
		"open to others": {withMode(0o755), ErrOpenToOthers, "Remove the folder"},
	} {
		cacheDir := t.TempDir()
		test.arrange(t, filepath.Join(cacheDir, "womm"))

		listing, err := List(t.Context(), cacheDir)
		if listing != nil {
			t.Errorf("%s: got %+v", name, listing)
		}

		assertRefusal(t, err, test.want, test.advice)
	}

	_, err := List(t.Context(), "relative")
	assertRefusal(t, err, ErrNoCacheDir, "Set HOME")

	elsewhere := t.TempDir()
	write(t, filepath.Join(elsewhere, "file"), "")

	// It is replaced after womm looked at it.
	for _, test := range []struct {
		replace func(path string)
		want    error
	}{
		{func(path string) { symlink(t, elsewhere, path) }, fs.ErrNotExist},
		{func(path string) { pipeToAvoid(t, path) }, syscall.ENOTDIR},
	} {
		storage := opened(t)

		listing, err := list(t.Context(), filepath.Dir(storage.root), func(path string) {
			if path == "" {
				if moveErr := os.Rename(storage.root, storage.root+".moved"); moveErr != nil {
					t.Error(moveErr)
				}

				test.replace(storage.root)
			}
		})
		if listing != nil {
			t.Errorf("got %+v", listing)
		}

		assertRefusal(t, err, test.want, "try again")
	}
}

// A folder that is closed stands for a disk that fails.
func TestListKeepsErrors(t *testing.T) {
	t.Parallel()

	folder, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := folder.Close(); err != nil {
		t.Fatal(err)
	}

	for name, look := range map[string]func(l *lister, path string) error{
		"what a folder holds":  func(l *lister, path string) error { return l.walk(t.Context(), folder, path, nil) },
		"what has a name here": func(l *lister, path string) error { return l.look(t.Context(), folder, "logs", path, nil) },
	} {
		l := &lister{listing: &Listing{Root: "/cache/womm"}}
		if err := look(l, "v1/folders/"+aHash+"/logs"); err != nil {
			t.Errorf("%s: %v", name, err)
		}

		assertRefusal(t, l.listing.Err, fs.ErrClosed, "/cache/womm/v1/folders/"+aHash+"/logs")
		assertRefusal(t, itemOf(t, l.listing, Folder, aHash, Logs).Err, fs.ErrClosed, "try again")
	}
}

// pipeToAvoid makes a named pipe, and the test fails if anyone waits for somebody to write
// to it. Such a wait is ended, so that the test cannot hang.
func pipeToAvoid(t *testing.T, path string) {
	t.Helper()

	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	finished, met := make(chan struct{}), make(chan bool, 1)

	go func() {
		again := time.NewTicker(50 * time.Millisecond)
		defer again.Stop()

		found := false

		for {
			select {
			case <-finished:
				met <- found

				return
			case <-again.C:
			}

			// This fails while nobody waits.
			if pipe, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil { //nolint:gosec // The path is in the test's own folder.
				found = true
				_ = pipe.Close()
			}
		}
	}()

	t.Cleanup(func() {
		close(finished)

		if <-met {
			t.Errorf("womm waited for the named pipe %s", path)
		}
	})
}

func listed(t *testing.T, storage *Storage) *Listing {
	t.Helper()

	listing, err := List(t.Context(), filepath.Dir(storage.root))
	if err != nil {
		t.Fatal(err)
	}

	if listing.Root != storage.root {
		t.Errorf("the root is %q, want %q", listing.Root, storage.root)
	}

	if !slices.IsSortedFunc(listing.Owners, func(a, b *Owner) int {
		return cmp.Or(strings.Compare(string(a.Of), string(b.Of)), strings.Compare(a.ID, b.ID))
	}) {
		t.Error("the owners are not in order")
	}

	return listing
}

func itemOf(t *testing.T, listing *Listing, of Of, id string, kind Kind) *Item {
	t.Helper()

	for _, owner := range listing.Owners {
		for _, item := range owner.Items {
			if owner.Of == of && owner.ID == id && item.Kind == kind {
				return item
			}
		}
	}

	t.Errorf("there is no %s of the %s %q", kind, of, id)

	return &Item{}
}

// fill writes a file, and then the disk has decided what it takes.
func fill(t *testing.T, path string) {
	t.Helper()

	file, err := os.Create(path) //nolint:gosec // The path is in the test's own folder.
	if err != nil {
		t.Fatal(err)
	}

	_, err = file.WriteString(strings.Repeat("womm ", 2000))
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		t.Fatal(err)
	}
}

func size(t *testing.T, path string) int64 {
	t.Helper()

	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}

	return system(info).Blocks * 512
}

// onDisk returns what everything in some folders takes, with each file counted once.
func onDisk(t *testing.T, folders ...string) int64 {
	t.Helper()

	var (
		bytes int64
		seen  []fs.FileInfo
	)

	for _, folder := range folders {
		err := filepath.WalkDir(folder, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			info, err := os.Lstat(path)
			if err != nil || slices.ContainsFunc(seen, func(other fs.FileInfo) bool { return os.SameFile(info, other) }) {
				return err
			}

			seen = append(seen, info)
			bytes += system(info).Blocks * 512

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	return bytes
}

// tree returns the time and mode of each path.
func tree(t *testing.T, folder string) map[string]string {
	t.Helper()

	found := map[string]string{}

	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		info, err := entry.Info()
		if err == nil {
			found[path] = info.ModTime().String() + info.Mode().String()
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return found
}
