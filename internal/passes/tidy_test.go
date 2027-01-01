package passes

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

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

// ago sets when something in the folder of a pass changed last.
func ago(t *testing.T, path string, age time.Duration) {
	t.Helper()
	must(t, os.Chtimes(path, now.Add(-age), now.Add(-age)))
}

func there(path string) bool {
	_, err := os.Lstat(path)

	return err == nil
}

// saveAs saves a result that started at a time, and lets go of it.
func saveAs(t *testing.T, folder string, of fingerprint.Fingerprint, started time.Time, passed bool) string {
	t.Helper()

	store := New(folder)
	defer store.Close()

	attempt := begin(t, store, of)
	record := result(t, of)
	record.Started = started
	record.Passed = passed

	if saved, err := attempt.Save(record); !saved || err != nil {
		t.Fatalf("Save = %t, %v", saved, err)
	}

	return filepath.Join(attempt.path, passName)
}

func TestRemoveExpired(t *testing.T) {
	t.Parallel()

	overwrite := func(change func(text []byte) []byte) func(path string) error {
		return func(path string) error {
			text, err := os.ReadFile(path) //nolint:gosec // The test made it.

			return errors.Join(err, os.WriteFile(path, change(text), 0o600))
		}
	}

	for name, test := range map[string]struct {
		age    time.Duration
		failed bool
		// change is made to the file.
		change func(path string) error
		// folder is how long ago something changed in the folder.
		folder time.Duration
		limit  time.Duration
		stays  bool
	}{
		"just young enough":      {age: day - 1, folder: 2 * day, limit: day, stays: true},
		"exactly as old":         {age: day, folder: day, limit: day},
		"older":                  {age: 100 * day, folder: 50 * day, limit: day},
		"a failed result":        {age: day, failed: true, folder: day, limit: day},
		"a young failed one":     {age: 1, failed: true, folder: 2 * day, limit: day, stays: true},
		"in the future":          {age: -day, folder: 2 * day, limit: day, stays: true},
		"nothing is reused":      {age: 1, folder: 0, limit: 0},
		"folder changed since":   {age: 2 * day, folder: day - 1, limit: day, stays: true},
		"folder from the future": {age: 2 * day, folder: -day, limit: day, stays: true},
		"damaged":                {change: overwrite(func(text []byte) []byte { return text[1:] }), folder: day, limit: day},
		"empty":                  {change: overwrite(func([]byte) []byte { return nil }), folder: day, limit: day},
		"too large":              {change: overwrite(func(text []byte) []byte { return append(text, make([]byte, maxRecord)...) }), folder: day, limit: day},
		"another version": {change: overwrite(func(text []byte) []byte {
			return seal([]byte(strings.Replace(string(text[65:]), `"Version":2`, `"Version":1`, 1)))
		}), folder: day, limit: day},
		// Another womm may use it.
		"young of another version": {change: overwrite(func([]byte) []byte { return []byte("another") }), folder: day - 1, limit: day, stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := t.TempDir()
			path := saveAs(t, folder, hash(t, "f"), now.Add(-test.age), !test.failed)

			if test.change != nil {
				must(t, test.change(path))
			}

			ago(t, filepath.Dir(path), test.folder)

			before, _, err := New(folder).Find(hash(t, "f"), now, test.limit)
			must(t, err, New(folder).RemoveExpired(t.Context(), now, test.limit))

			if there(path) != test.stays || there(filepath.Dir(path)) != test.stays {
				t.Errorf("the result is there: %t, and its folder: %t, want %t", there(path), there(filepath.Dir(path)), test.stays)
			}

			after, _, err := New(folder).Find(hash(t, "f"), now, test.limit)
			if err != nil || (before == nil) != (after == nil) {
				t.Errorf("Find = %v (%v) after it, and %v before", after, err, before)
			}
		})
	}
}

// both are the two ways to tidy up, when everything is old.
var both = map[string]func(ctx context.Context, store *Store) (int, error){
	"RemoveExpired": func(ctx context.Context, store *Store) (int, error) {
		// Time stands still, or a slow machine would leave some for the next run.
		store.clock = func() time.Time { return now }

		return 0, store.RemoveExpired(ctx, now.AddDate(50, 0, 0), day)
	},
	"RemoveUnused": func(ctx context.Context, store *Store) (int, error) { return store.RemoveUnused(ctx) },
}

func TestWhatARunUsesStays(t *testing.T) {
	t.Parallel()

	for name, tidy := range both {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := t.TempDir()
			unused := saveAs(t, folder, hash(t, "1"), ran, true)
			found := saveAs(t, folder, hash(t, "2"), ran, true)
			run := New(folder)
			run.assertFound(t, hash(t, "2"))
			run.assertFound(t, hash(t, "2"))

			// Nothing can be used of this one.
			failed := saveAs(t, folder, hash(t, "3"), ran, false)
			run.assertNone(t, hash(t, "3"), "did not pass")

			finished := begin(t, run, hash(t, "4"))
			save(t, finished)

			going, discarded := begin(t, run, hash(t, "5")), begin(t, run, hash(t, "6"))
			must(t, discarded.Discard())

			inUse, err := tidy(t.Context(), New(folder))
			if err != nil || (name == "RemoveUnused" && inUse != 3) {
				t.Errorf("%d are in use (%v), want 3", inUse, err)
			}

			for path, stays := range map[string]bool{
				unused: false, found: true, failed: false, filepath.Join(finished.path, passName): true, filepath.Join(going.path, going.mark): true, discarded.path: false,
			} {
				if there(path) != stays {
					t.Errorf("%q is there: %t, want %t", path, !stays, stays)
				}
			}

			if !save(t, going) {
				t.Error("the attempt that was going on lost its right to save")
			}

			run.Close()
			run.Close()

			// The run can go on after that, and uses what it finds then.
			run.assertFound(t, hash(t, "2"))

			if inUse, err := tidy(t.Context(), New(folder)); err != nil || (name == "RemoveUnused" && inUse != 1) || !there(found) {
				t.Errorf("%d are in use (%v), want the one that was found again", inUse, err)
			}

			run.Close()

			if inUse, err := tidy(t.Context(), New(folder)); err != nil || inUse != 0 {
				t.Errorf("%d are in use (%v) after the run, want none", inUse, err)
			}

			if entries, err := os.ReadDir(folder); err != nil || len(entries) > 0 {
				t.Errorf("%v is left (%v), want nothing", entries, err)
			}
		})
	}
}

// Nothing goes that womm did not make, whatever its name is.
func TestOnlyWhatWommMadeGoes(t *testing.T) {
	t.Parallel()

	const mark = "run-ABCDEFGHIJKLMNOPQRSTUVWXYZ"

	for name, tidy := range both {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			top := t.TempDir()
			store := New(filepath.Join(top, "passes"))
			outside := filepath.Join(top, "outside")
			in := func(char string, elements ...string) string {
				return filepath.Join(append([]string{store.folder, strings.Repeat(char, 64)}, elements...)...)
			}

			for _, folder := range []string{outside, in("1", passName), in("1", mark), in("2"), in("3"), filepath.Join(store.folder, "unit"), filepath.Join(store.folder, "empty"), in("a") + "0"} {
				must(t, os.MkdirAll(folder, 0o700))
			}

			for _, file := range []string{
				filepath.Join(outside, passName), filepath.Join(outside, mark), filepath.Join(outside, "notes.txt"),
				in("2", "notes.txt"), in("2", "run-tests.sh"), in("2", mark+"A"), in("2", "a"+mark), in("2", "pass2"),
				in("4"), filepath.Join(store.folder, "unit", passName), filepath.Join(store.folder, "unit", mark), filepath.Join(store.folder, passName), filepath.Join(store.folder, mark), in("a") + "0/" + passName,
			} {
				must(t, os.WriteFile(file, []byte("precious"), 0o600))
			}

			must(t, linkTo(outside, in("5")), linkTo(in("2"), in("6")), linkTo(filepath.Join(outside, passName), in("3", passName)),
				linkTo(filepath.Join(outside, mark), in("3", mark)), os.Symlink("nowhere", in("7")), syscall.Mkfifo(in("8"), 0o600))

			before := listing(t, top)

			// These two are womm's, in a folder that has something else too.
			must(t, os.WriteFile(in("2", passName), nil, 0o600), os.WriteFile(in("2", mark), nil, 0o600))

			if inUse, err := tidy(t.Context(), store); err != nil || inUse != 0 {
				t.Errorf("%d are in use (%v)", inUse, err)
			}

			if after := listing(t, top); !slices.Equal(before, after) {
				t.Errorf("there is\n%q\nand there was\n%q", after, before)
			}
		})
	}
}

func TestUsage(t *testing.T) {
	t.Parallel()

	top := t.TempDir()
	store := New(filepath.Join(top, "passes"))

	if bytes, results, err := store.Usage(t.Context()); bytes != 0 || results != 0 || err != nil {
		t.Errorf("Usage = %d, %d, %v without a store", bytes, results, err)
	}

	outside := filepath.Join(top, "outside")
	must(t, os.Mkdir(outside, 0o700), os.WriteFile(filepath.Join(outside, passName), make([]byte, 1<<20), 0o600))

	var want int64

	for _, char := range []string{"1", "2", "3"} {
		path := saveAs(t, store.folder, hash(t, char), ran, char != "2")

		for _, place := range []string{path, filepath.Dir(path)} {
			info, err := os.Lstat(place)
			must(t, err)

			want += sizeOf(info)
		}
	}

	// A mark takes room and is no result.
	going := begin(t, store, hash(t, "5"))
	must(t, os.WriteFile(filepath.Join(going.path, going.mark), []byte("more"), 0o600))

	for _, place := range []string{filepath.Join(going.path, going.mark), going.path} {
		info, err := os.Lstat(place)
		must(t, err)

		want += sizeOf(info)
	}

	must(t, linkTo(outside, filepath.Join(store.folder, strings.Repeat("4", 64))))

	bytes, results, err := store.Usage(t.Context())
	if bytes != want || results != 3 || err != nil {
		t.Errorf("Usage = %d, %d, %v, want %d and 3", bytes, results, err, want)
	}

	// A disk gives room in blocks, and what the link leads to does not count.
	if bytes%512 != 0 || bytes < 3*512 || bytes > 1<<20 {
		t.Errorf("three results take %d bytes", bytes)
	}
}

func TestTidyingIsStopped(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	path := saveAs(t, folder, hash(t, "f"), ran, true)
	ctx, stop := context.WithCancelCause(t.Context())
	stop(errTest)

	_, _, err := New(folder).Usage(ctx)
	errs := []error{err}

	for _, tidy := range both {
		_, err := tidy(ctx, New(folder))
		errs = append(errs, err)
	}

	for _, err := range errs {
		if !errors.Is(err, errTest) || !strings.Contains(err.Error(), "The next time does the rest") {
			t.Errorf("error = %v, want why it was stopped", err)
		}
	}

	if !there(path) {
		t.Error("the pass is gone")
	}
}

// One folder that cannot be tidied up does not keep the others from it.
func TestTidyingThatFails(t *testing.T) {
	t.Parallel()

	for name, tidy := range both {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := t.TempDir()

			var paths []string
			for _, char := range []string{"1", "2", "3"} {
				paths = append(paths, saveAs(t, folder, hash(t, char), ran, true))
			}

			must(t, os.Chmod(filepath.Dir(paths[1]), 0o500))                  //nolint:gosec // The folder has to be readable.
			t.Cleanup(func() { _ = os.Chmod(filepath.Dir(paths[1]), 0o700) }) //nolint:gosec // The test's own folder can now be removed.

			_, err := tidy(t.Context(), New(folder))
			if there(paths[0]) || there(paths[2]) {
				t.Error("the others are still there")
			}

			if !there(paths[1]) {
				t.Skip("this user may delete everywhere")
			}

			assertAdvice(t, err)

			if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "1 of the folders") {
				t.Errorf("error = %v, want how many and why", err)
			}
		})
	}
}

// An attempt that could not begin or save uses nothing any more.
func TestFailedAttemptUsesNothing(t *testing.T) {
	t.Parallel()

	assertUnused := func(folder string) {
		t.Helper()

		if inUse, err := New(folder).RemoveUnused(t.Context()); inUse != 0 || err != nil {
			t.Errorf("%d are in use (%v), want none", inUse, err)
		}
	}

	store := New(t.TempDir())
	attempt := begin(t, store, hash(t, "f"))
	store.sync = func(*os.File) error { return errTest }

	if _, err := attempt.Save(result(t, hash(t, "f"))); !errors.Is(err, errTest) {
		t.Errorf("Save: error = %v", err)
	}

	assertUnused(store.folder)

	if _, err := store.Begin(hash(t, "f")); !errors.Is(err, errTest) {
		t.Errorf("Begin: error = %v", err)
	}

	assertUnused(store.folder)

	// Only an ordinary user can be kept from making the mark.
	store.reached = func(point string) {
		if point == "folder locked" {
			must(t, os.Chmod(attempt.path, 0o500)) //nolint:gosec // The folder has to be readable.
		}
	}

	stopped, err := store.Begin(hash(t, "f"))
	if stopped != nil {
		t.Error("Begin gave an attempt without a sync")
	}

	must(t, os.Chmod(attempt.path, 0o700)) //nolint:gosec // The test's own folder can now be removed.

	if err == nil {
		t.Error("Begin gave no error")
	}

	assertUnused(store.folder)

	// Somebody removes the folder at every try.
	store.reached = func(point string) {
		if point == "folder locked" {
			must(t, os.RemoveAll(attempt.path), os.Mkdir(attempt.path, 0o700))
		}
	}

	if _, err := store.Begin(hash(t, "f")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Begin: error = %v without a folder to write in", err)
	}

	assertUnused(store.folder)
}

// A process that is being started has a copy of every open file for a moment. A lock that
// was given up does not last until that is gone.
func TestLockEndsDespiteACopy(t *testing.T) {
	t.Parallel()

	of := hash(t, "f")

	for name, use := range map[string]func(store *Store, copied func(*os.File)){
		"found": func(store *Store, copied func(*os.File)) {
			store.assertFound(t, of)
			copied(store.held[filepath.Join(store.folder, of.String())])
			store.Close()
		},
		"discarded": func(store *Store, copied func(*os.File)) {
			attempt := begin(t, store, of)
			copied(attempt.lock)
			must(t, attempt.Discard())
		},
	} {
		folder := t.TempDir()
		saveAs(t, folder, of, ran, true)

		use(New(folder), func(lock *os.File) {
			copied, err := syscall.Dup(int(lock.Fd()))
			must(t, err)
			t.Cleanup(func() { _ = syscall.Close(copied) })
		})

		if inUse, err := New(folder).RemoveUnused(t.Context()); inUse != 0 || err != nil {
			t.Errorf("%s: %d are in use (%v), want none", name, inUse, err)
		}
	}
}

// Two that tidy up at once do not mind each other.
func TestFolderThatGoesWhileItIsTidied(t *testing.T) {
	t.Parallel()

	for name, tidy := range both {
		for _, point := range []string{"folder looked at", "folder listed", "folder looked through", "folder emptied"} {
			store := New(t.TempDir())
			path := saveAs(t, store.folder, hash(t, "f"), ran, true)

			at(store, point, func() { must(t, os.RemoveAll(filepath.Dir(path))) }, func() {
				if _, err := tidy(t.Context(), store); err != nil {
					t.Errorf("%s: error = %v after the folder went at %q", name, err, point)
				}
			})
		}
	}
}

func TestTidyingWithoutAStore(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	must(t, os.WriteFile(file, nil, 0o600))

	for _, tidy := range both {
		if _, err := tidy(t.Context(), New(filepath.Join(filepath.Dir(file), "missing"))); err != nil {
			t.Errorf("error = %v without a store, want none", err)
		}

		_, err := tidy(t.Context(), New(file))
		assertAdvice(t, err)
	}

	_, _, err := New(file).Usage(t.Context())
	assertAdvice(t, err)
}

// Somebody tidies up at any point of what a run does. The run keeps its right to save, and
// a pass that is young is found all the same.
func TestTidyingInTheMiddleOfARun(t *testing.T) {
	t.Parallel()

	of := hash(t, "f")

	for name, tidy := range both {
		tidyIn := func(folder string) func() {
			return func() {
				if _, err := tidy(t.Context(), New(folder)); err != nil {
					t.Error(err)
				}
			}
		}

		for _, point := range []string{"folder looked at", "folder locked", "own mark made", "marks listed", "marks removed", "pass removed"} {
			for _, old := range []bool{false, true} {
				store := New(t.TempDir())
				if old {
					saveAs(t, store.folder, of, ran, true)
				}

				var attempt *Attempt

				at(store, point, tidyIn(store.folder), func() { attempt = begin(t, store, of) })
				store.assertNone(t, of, "no pass")

				if !save(t, attempt) {
					t.Errorf("%s: the attempt was not saved after somebody tidied up at %q", name, point)
				}

				store.assertFound(t, of)
			}
		}

		for _, point := range []string{"folder looked at", "mark opened", "record written"} {
			store := New(t.TempDir())
			attempt := begin(t, store, of)

			at(store, point, tidyIn(store.folder), func() {
				if !save(t, attempt) {
					t.Errorf("%s: the attempt was not saved after somebody tidied up at %q", name, point)
				}
			})
			tidyIn(store.folder)()
			store.assertFound(t, of)
		}

		for _, point := range []string{"folder looked at", "record looked at"} {
			folder := t.TempDir()
			saveAs(t, folder, of, ran, true)

			store := New(folder)
			at(store, point, func() { must(t, New(folder).RemoveExpired(t.Context(), now.AddDate(50, 0, 0), 100*365*day)) }, func() { store.assertFound(t, of) })
		}
	}
}

// Between two steps of opening a folder, somebody tidies it away and somebody else makes it
// again.
func TestFolderThatIsMadeAgain(t *testing.T) {
	t.Parallel()

	of := hash(t, "f")
	store := New(t.TempDir())
	again := func() { saveAs(t, store.folder, of, ran, true) }
	replace := func() {
		// The first one still exists under another name, so the new one is not the same.
		must(t, os.Rename(filepath.Join(store.folder, of.String()), filepath.Join(t.TempDir(), "old")))
		again()
	}

	again()
	at(store, "folder looked at", replace, func() { store.assertFound(t, of) })

	var attempt *Attempt

	at(store, "folder looked at", replace, func() { attempt = begin(t, store, of) })
	store.assertNone(t, of, "no pass")
	at(store, "folder looked at", replace, func() { must(t, attempt.Discard()) })
	store.assertNone(t, of, "no pass")

	// It does not go on for ever.
	again()

	looks, old := 0, t.TempDir()
	store.reached = func(point string) {
		if point == "folder looked at" {
			looks++

			path := filepath.Join(store.folder, of.String())
			must(t, os.Rename(path, filepath.Join(old, strconv.Itoa(looks))), os.Mkdir(path, 0o700))
		}
	}

	if _, err := store.Begin(of); err == nil || looks != tries {
		t.Errorf("error = %v after %d looks, want one after %d", err, looks, tries)
	}
}

// A run does something at any point of tidying up, and does not wait for it. So the locks
// protect nothing here, and all the same no pass is left that should not be.
func TestARunInTheMiddleOfTidying(t *testing.T) {
	t.Parallel()

	of := hash(t, "f")

	for name, tidy := range both {
		for _, point := range []string{"folder looked at", "folder listed", "folder locked alone", "folder looked through", "folder emptied"} {
			folder := t.TempDir()
			run, tidier := New(folder), New(folder)
			run.pause = func() {}

			var early, late *Attempt

			// There is the pass of the later of two attempts. No lock is held, as if the run
			// had gone on without one.
			do := func(action func()) {
				early, late = begin(t, run, of), begin(t, run, of)
				save(t, late)
				early.unlock()
				run.Close()

				hit := false

				at(tidier, point, func() { hit = true; action() }, func() {
					if _, err := tidy(t.Context(), tidier); err != nil {
						t.Errorf("%s: %v at %q", name, err, point)
					}
				})

				if !hit {
					t.Errorf("%s never came to %q", name, point)
				}
			}

			do(func() { late = begin(t, run, of) })
			run.assertNone(t, of, "no pass")

			if save(t, early) {
				t.Errorf("%s at %q let an earlier attempt save", name, point)
			}

			// It may have lost its right, and then the next one has it.
			save(t, late)

			do(func() { must(t, early.Discard()) })
			run.assertNone(t, of, "no pass")

			if save(t, late) || save(t, early) {
				t.Errorf("%s at %q let an attempt save that had ended", name, point)
			}

			do(func() { save(t, begin(t, run, of)) })

			if !save(t, begin(t, run, of)) {
				t.Errorf("%s at %q keeps the next attempt from saving", name, point)
			}

			run.assertFound(t, of)
		}
	}
}

// A womm that was stopped while it tidied up keeps nobody waiting for ever.
func TestLockThatStays(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	path := saveAs(t, folder, hash(t, "f"), ran, true)

	stopped, err := os.Open(filepath.Dir(path))
	must(t, err)

	defer func() { _ = stopped.Close() }()

	must(t, flock(stopped, syscall.LOCK_EX))

	paused := 0
	store := New(folder)
	store.pause = func() { paused++ }
	store.assertFound(t, hash(t, "f"))

	if !save(t, begin(t, store, hash(t, "f"))) {
		t.Error("the attempt was not saved")
	}

	if paused != 2*tries {
		t.Errorf("there were %d pauses, want %d", paused, 2*tries)
	}

	// It waits as long as it has to, and no longer.
	paused = 0
	store = New(folder)
	store.pause = func() {
		paused++

		if paused == 3 {
			must(t, flock(stopped, syscall.LOCK_UN))
		}
	}

	store.assertFound(t, hash(t, "f"))

	if inUse, err := New(folder).RemoveUnused(t.Context()); paused != 3 || inUse != 1 || err != nil {
		t.Errorf("there were %d pauses, and %d are in use (%v), want 3 and 1", paused, inUse, err)
	}
}

// The folder of a fingerprint can have been removed with an old pass in it, without a sync.
// So an attempt syncs the folder above as well, when it begins and when it ends.
func TestFolderThatWasTidiedAwayStaysAway(t *testing.T) {
	t.Parallel()

	store := New(t.TempDir())

	var synced []string

	store.sync = func(file *os.File) error {
		info, err := file.Stat()
		must(t, err)

		for _, name := range []string{store.folder, filepath.Join(store.folder, strings.Repeat("f", 64))} {
			if place, err := os.Stat(name); err == nil && os.SameFile(place, info) {
				synced = append(synced, fmt.Sprintf("%t", name == store.folder))
			}
		}

		return nil
	}

	attempt := begin(t, store, hash(t, "f"))
	must(t, attempt.Discard(), os.RemoveAll(attempt.path), attempt.Discard())

	if want := []string{"false", "true", "false", "true", "true"}; !slices.Equal(synced, want) {
		t.Errorf("the store itself was synced: %q, want %q", synced, want)
	}

	store.sync = func(*os.File) error { return errTest }

	if err := attempt.Discard(); !errors.Is(err, errTest) {
		t.Errorf("error = %v, want that of the sync", err)
	}
}

// A run does not wait for a large number of old passes, and those that follow do the rest.
func TestRemoveExpiredTakesNotTooLong(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	for _, char := range "123456789b" {
		ago(t, filepath.Dir(saveAs(t, folder, hash(t, string(char)), now.Add(-day), true)), day)
	}

	young := saveAs(t, folder, hash(t, "a"), now, true)

	left := func() int {
		entries, err := os.ReadDir(folder)
		must(t, err)

		return len(entries)
	}

	store := New(folder)
	at, asked := ran, 0
	store.clock = func() time.Time {
		at = at.Add(longestRemoval / 4)
		asked++

		return at
	}

	// Each folder takes a quarter of the time. The young one can be among the first.
	for before := left(); before > 1; {
		asked = 0
		must(t, store.RemoveExpired(t.Context(), now, day))

		after := left()
		if removed := before - after; removed > 4 || removed < 3 && after > 1 || asked > 5 {
			t.Errorf("%d of %d folders went, want 3 or 4, and womm looked at %d", removed, before, asked)

			break
		}

		before = after
	}

	if !there(young) {
		t.Error("the young pass went too")
	}

	// Whoever is asked to remove everything does so, however long it takes.
	for _, char := range "123456789b" {
		saveAs(t, folder, hash(t, string(char)), ran, true)
	}

	if _, err := store.RemoveUnused(t.Context()); err != nil || left() > 0 {
		t.Errorf("%d folders are left (%v), want none", left(), err)
	}
}

// The user waits no longer than two seconds, also where nothing is old enough to go.
func TestRemoveExpiredLooksAtTheClock(t *testing.T) {
	t.Parallel()

	for name, age := range map[string]time.Duration{"old": day, "young": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store := New(t.TempDir())
			for _, char := range "1234" {
				ago(t, filepath.Dir(saveAs(t, store.folder, hash(t, string(char)), now.Add(-age), true)), age)
			}

			at, asked := ran, 0
			store.clock = func() time.Time {
				at = at.Add(2 * time.Second)
				asked++

				return at
			}

			must(t, store.RemoveExpired(t.Context(), now, day))

			if asked != 2 {
				t.Errorf("womm asked for the time %d times, want 2: at the first folder and at the second, where it stops", asked)
			}
		})
	}
}

// What failed before that is still said.
func TestRemoveExpiredFailsAndTakesLong(t *testing.T) {
	t.Parallel()

	store := New(t.TempDir())
	for _, char := range "123" {
		saveAs(t, store.folder, hash(t, string(char)), ran, true)
	}

	at := ran
	store.clock = func() time.Time {
		at = at.Add(longestRemoval)

		return at
	}
	store.reached = func(point string) {
		if point != "folder emptied" {
			return
		}

		// Not even root removes a folder that is a file by now.
		for _, char := range "123" {
			folder := filepath.Join(store.folder, hash(t, string(char)).String())
			if !there(filepath.Join(folder, passName)) {
				must(t, os.Remove(folder), os.WriteFile(folder, nil, 0o600))
			}
		}
	}

	if err := store.RemoveExpired(t.Context(), now.AddDate(50, 0, 0), day); err == nil || !strings.Contains(err.Error(), "1 of the folders were not tidied up") {
		t.Errorf("RemoveExpired = %v, want that one folder is left", err)
	}
}
