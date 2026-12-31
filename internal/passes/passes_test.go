package passes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

const day = 24 * time.Hour

var (
	errTest = errors.New("the disk is broken")
	ran     = time.Date(2026, 12, 30, 12, 0, 0, 5, time.FixedZone("", 3600))
	now     = ran.Add(time.Hour)
)

// hash returns a fingerprint that is different for each character from 1 to f.
func hash(t *testing.T, char string) fingerprint.Fingerprint {
	t.Helper()

	made, err := fingerprint.Parse(strings.Repeat(char, 64))
	must(t, err)

	return made
}

func must(t *testing.T, errs ...error) {
	t.Helper()

	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func result(t *testing.T, of fingerprint.Fingerprint) *Record {
	t.Helper()

	return &Record{
		Name: "unit",
		Check: fingerprint.Check{
			Fingerprint: of, Definition: hash(t, "1"), Files: hash(t, "2"), Setup: hash(t, "3"), Versions: hash(t, "4"),
			Machine: hash(t, "5"), Environment: hash(t, "6"), Copied: hash(t, "7"),
		},
		Passed: true,
		Tree:   strings.Repeat("a", 40), Commit: strings.Repeat("b", 40), Base: strings.Repeat("c", 64),
		Started: ran, Took: 90 * time.Second, Womm: "0.1.0",
	}
}

func begin(t *testing.T, store *Store, of fingerprint.Fingerprint) *Attempt {
	t.Helper()

	attempt, err := store.Begin(of)
	must(t, err)

	return attempt
}

func save(t *testing.T, attempt *Attempt) bool {
	t.Helper()

	saved, err := attempt.Save(result(t, attempt.of))
	must(t, err)

	return saved
}

// saved returns a store with a pass, and the pass's path.
func saved(t *testing.T) (store *Store, path string) {
	t.Helper()

	store = New(filepath.Join(t.TempDir(), "passes"))
	attempt := begin(t, store, hash(t, "f"))

	if !save(t, attempt) {
		t.Fatal("the pass was not saved")
	}

	return store, filepath.Join(attempt.path, passName)
}

func (s *Store) assertFound(t *testing.T, of fingerprint.Fingerprint) {
	t.Helper()

	if record, why, err := s.Find(of, now, day); err != nil || record == nil || why != "" {
		t.Errorf("Find = %v, %q, %v, want its pass", record, why, err)
	}
}

func (s *Store) assertNone(t *testing.T, of fingerprint.Fingerprint, want string) {
	t.Helper()

	if record, why, err := s.Find(of, now, day); err != nil || record != nil || !strings.Contains(why, want) {
		t.Errorf("Find = %v, %q, %v, want nothing because %q", record, why, err, want)
	}
}

func TestSaveAndFind(t *testing.T) {
	t.Parallel()

	store, path := saved(t)
	want := result(t, hash(t, "f"))

	found, why, err := New(store.folder).Find(hash(t, "f"), now, day)
	must(t, err)

	if why != "" || !found.Started.Equal(want.Started) {
		t.Fatalf("Find = %+v, %q", found, why)
	}

	want.Started = found.Started
	if *found != *want {
		t.Errorf("Find = %+v, want %+v", found, want)
	}

	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
		t.Errorf("the folder holds %v (%v), want only the pass", entries, err)
	}

	for _, place := range []string{store.folder, filepath.Dir(path), path} {
		if info, err := os.Stat(place); err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%q is %v (%v), want it closed to others", place, info, err)
		}
	}

	// A project without a base has none.
	attempt := begin(t, store, hash(t, "e"))
	record := result(t, hash(t, "e"))
	record.Base = ""

	if saved, err := attempt.Save(record); !saved || err != nil {
		t.Errorf("Save = %t, %v without a base", saved, err)
	}

	store.assertFound(t, hash(t, "e"))
}

// The name plays no part. If it did, a check that fails under another name would leave the
// pass that it had under the first one.
func TestKey(t *testing.T) {
	t.Parallel()

	store, _ := saved(t)
	store.assertNone(t, hash(t, "e"), "no pass")
	save(t, begin(t, store, hash(t, "e")))

	for _, name := range []string{"lint", "../unit", "a\x00b", strings.Repeat("long", 1000)} {
		record := result(t, hash(t, "f"))
		record.Name = name

		if saved, err := begin(t, store, hash(t, "f")).Save(record); !saved || err != nil {
			t.Fatalf("Save = %t, %v for the name %q", saved, err, name)
		}

		if found, why, err := store.Find(hash(t, "f"), now, day); err != nil || found == nil || found.Name != name {
			t.Errorf("Find = %v, %q, %v, want the pass of %q", found, why, err, name)
		}
	}

	begin(t, store, hash(t, "f"))
	store.assertNone(t, hash(t, "f"), "no pass")
	store.assertFound(t, hash(t, "e"))

	entries, err := os.ReadDir(store.folder)
	must(t, err)

	if len(entries) != 2 || entries[0].Name() != strings.Repeat("e", 64) || entries[1].Name() != strings.Repeat("f", 64) {
		t.Errorf("the store has %v, want a folder for each fingerprint", entries)
	}
}

func TestAge(t *testing.T) {
	t.Parallel()

	store, _ := saved(t)

	for name, test := range map[string]struct {
		now    time.Time
		maxAge time.Duration
		why    string
	}{
		"just young enough":     {ran.Add(day - 1), day, ""},
		"at once":               {ran, 1, ""},
		"exactly as old":        {ran.Add(day), day, "too old"},
		"older":                 {ran.Add(100 * day), day, "too old"},
		"never reused":          {ran, 0, "too old"},
		"below zero":            {ran, -1, "too old"},
		"a moment ahead":        {ran.Add(-1), day, "in the future"},
		"a year ahead":          {ran.AddDate(-1, 0, 0), day, "in the future"},
		"no time was given":     {time.Time{}, day, "in the future"},
		"in another time zone":  {ran.Add(day - 1).UTC(), day, ""},
		"longer than time goes": {ran.AddDate(900, 0, 0), 1<<63 - 1, "too old"},
	} {
		record, why, err := store.Find(hash(t, "f"), test.now, test.maxAge)
		if err != nil || (record != nil) != (test.why == "") || !strings.Contains(why, test.why) || (why == "") != (test.why == "") {
			t.Errorf("%s: Find = %v, %q, %v, want %q", name, record, why, err, test.why)
		}
	}
}

// Whichever way an attempt ends without a pass, no pass is left, and no other attempt that
// had begun can save one.
func TestEndWithoutAPass(t *testing.T) {
	t.Parallel()

	failure := result(t, hash(t, "f"))
	failure.Passed = false

	for name, test := range map[string]struct {
		end func(t *testing.T, attempt *Attempt)
		why string
	}{
		"discarded": {func(t *testing.T, attempt *Attempt) { t.Helper(); must(t, attempt.Discard()) }, "no pass"},
		"saved": {func(t *testing.T, attempt *Attempt) {
			t.Helper()

			if saved, err := attempt.Save(failure); !saved || err != nil {
				t.Errorf("Save = %t, %v", saved, err)
			}
		}, "did not pass"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The later attempt saves before the earlier one ends.
			store := New(t.TempDir())
			early := begin(t, store, hash(t, "f"))
			save(t, begin(t, store, hash(t, "f")))
			store.assertFound(t, hash(t, "f"))
			test.end(t, early)
			store.assertNone(t, hash(t, "f"), test.why)

			// It would save after that.
			early = begin(t, store, hash(t, "f"))
			late := begin(t, store, hash(t, "f"))
			test.end(t, early)

			if save(t, late) || save(t, early) {
				t.Error("an attempt was saved after another one had ended without a pass")
			}

			store.assertNone(t, hash(t, "f"), test.why)

			// What begins now can save.
			if !save(t, begin(t, store, hash(t, "f"))) {
				t.Error("a new attempt was not saved")
			}

			store.assertFound(t, hash(t, "f"))
		})
	}
}

func TestNotAFile(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		put func(path string) error
		// stays is set if it cannot be deleted, so that nothing can be saved.
		stays bool
	}{
		"link to the pass": {put: func(path string) error { return errors.Join(os.Rename(path, path+"2"), os.Symlink(passName+"2", path)) }},
		"broken link":      {put: func(path string) error { return errors.Join(os.Remove(path), os.Symlink("nowhere", path)) }},
		"pipe":             {put: func(path string) error { return errors.Join(os.Remove(path), syscall.Mkfifo(path, 0o600)) }},
		"empty folder":     {put: func(path string) error { return errors.Join(os.Remove(path), os.Mkdir(path, 0o700)) }},
		"full folder":      {put: func(path string) error { return errors.Join(os.Remove(path), os.MkdirAll(path+"/more", 0o700)) }, stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, path := saved(t)
			must(t, test.put(path))
			store.assertNone(t, hash(t, "f"), "it is not a file")

			// The check runs all the same.
			attempt := begin(t, store, hash(t, "f"))
			store.assertNone(t, hash(t, "f"), "")

			if saved, err := attempt.Save(result(t, hash(t, "f"))); saved == test.stays || (err != nil) != test.stays {
				t.Errorf("Save = %t, %v", saved, err)
			}

			if !test.stays {
				store.assertFound(t, hash(t, "f"))
			}
		})
	}
}

func TestReplacedWhileItIsRead(t *testing.T) {
	t.Parallel()

	for name, replace := range map[string]func(path string) error{
		"by a pipe": func(path string) error { return errors.Join(os.Rename(path, path+"2"), syscall.Mkfifo(path, 0o600)) },
		"by another file": func(path string) error {
			return errors.Join(os.Rename(path, path+"2"), os.WriteFile(path, nil, 0o600))
		},
		"by nothing": os.Remove,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, path := saved(t)
			store.reached = func(point string) {
				if point == "record looked at" {
					must(t, replace(path))
				}
			}

			want := "changed it at that moment"
			if name == "by nothing" {
				want = "no pass"
			}

			store.assertNone(t, hash(t, "f"), want)
		})
	}
}

// A store that cannot be used is an error from each method, and Begin gives no attempt.
func TestStoreCannotBeUsed(t *testing.T) {
	t.Parallel()

	for name, put := range map[string]func(path string) error{
		"file for the store": func(path string) error {
			return errors.Join(os.RemoveAll(filepath.Dir(path)), os.WriteFile(filepath.Dir(path), nil, 0o600))
		},
		"file for the folder": func(path string) error { return errors.Join(os.RemoveAll(path), os.WriteFile(path, nil, 0o600)) },
		"pipe for the store": func(path string) error {
			return errors.Join(os.RemoveAll(filepath.Dir(path)), syscall.Mkfifo(filepath.Dir(path), 0o600))
		},
		"pipe for the folder": func(path string) error { return errors.Join(os.RemoveAll(path), syscall.Mkfifo(path, 0o600)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, path := saved(t)
			attempt := begin(t, store, hash(t, "f"))
			must(t, put(filepath.Dir(path)))

			record, why, err := store.Find(hash(t, "f"), now, day)
			assertAdvice(t, err)

			if record != nil || why != "" {
				t.Errorf("Find = %v, %q beside its error", record, why)
			}

			another, err := store.Begin(hash(t, "f"))
			assertAdvice(t, err)

			if another != nil {
				t.Error("Begin gave an attempt beside its error")
			}

			saved, err := attempt.Save(result(t, hash(t, "f")))
			assertAdvice(t, err)

			if saved {
				t.Error("Save says that it saved")
			}

			failure := result(t, hash(t, "f"))
			failure.Passed = false
			_, err = attempt.Save(failure)
			assertAdvice(t, err)
			assertAdvice(t, attempt.Discard())
		})
	}
}

func assertAdvice(t *testing.T, err error) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), "womm cannot") || !strings.Contains(err.Error(), "Make sure that it is a folder") {
		t.Errorf("error = %v, want what is wrong and what to do", err)
	}
}

func TestDeleteThatFails(t *testing.T) {
	t.Parallel()

	store, path := saved(t)
	synced := ""
	store.sync = func(file *os.File) error {
		info, err := file.Stat()
		must(t, err)

		folder, err := os.Stat(filepath.Dir(path))
		must(t, err)

		if _, err := os.Lstat(path); os.SameFile(info, folder) && errors.Is(err, fs.ErrNotExist) {
			synced = "after the deletion"
		}

		return errTest
	}

	attempt, err := store.Begin(hash(t, "f"))
	if attempt != nil || !errors.Is(err, errTest) || !strings.Contains(err.Error(), `did not run the check`) {
		t.Errorf("Begin = %v, %v, want the error", attempt, err)
	}

	if synced == "" {
		t.Error("the folder was not synced after the deletion")
	}

	// Another womm may have deleted the pass and be killed before this.
	if _, err := store.Begin(hash(t, "f")); !errors.Is(err, errTest) {
		t.Errorf("error = %v with nothing to delete, want that of the sync", err)
	}

	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) > 0 {
		t.Errorf("%v is left (%v), want nothing", entries, err)
	}
}

// Only an ordinary user can be kept from deleting.
func TestDeleteThatIsNotAllowed(t *testing.T) {
	t.Parallel()

	for point, left := range map[string]string{"marks listed": "run-another", "marks removed": passName} {
		t.Run(left, func(t *testing.T) {
			t.Parallel()

			store, path := saved(t)
			folder := filepath.Dir(path)

			if left != passName {
				must(t, os.Rename(path, filepath.Join(folder, left)))
			}

			store.reached = func(reached string) {
				if reached == point {
					must(t, os.Chmod(folder, 0o500)) //nolint:gosec // The folder has to be readable.
				}
			}

			t.Cleanup(func() { _ = os.Chmod(folder, 0o700) }) //nolint:gosec // The test's own folder can now be removed.

			attempt, err := store.Begin(hash(t, "f"))
			if _, lookErr := os.Lstat(filepath.Join(folder, left)); lookErr != nil {
				t.Skip("this user may delete everywhere")
			}

			if attempt != nil || !errors.Is(err, fs.ErrPermission) {
				t.Errorf("Begin = %v, %v, want that it may not delete", attempt, err)
			}
		})
	}
}

func TestSaveThatFails(t *testing.T) {
	t.Parallel()

	store := New(t.TempDir())
	attempt := begin(t, store, hash(t, "f"))
	store.sync = func(*os.File) error { return errTest }

	if saved, err := attempt.Save(result(t, hash(t, "f"))); saved || !errors.Is(err, errTest) || !strings.Contains(err.Error(), "so it runs again next time") {
		t.Errorf("Save = %t, %v, want the error", saved, err)
	}

	if entries, err := os.ReadDir(attempt.path); err != nil || len(entries) > 0 {
		t.Errorf("%v is left (%v), want nothing", entries, err)
	}
}

// A result that is no pass is an error if the pass of another attempt may be left.
func TestEndWithoutAPassThatFails(t *testing.T) {
	t.Parallel()

	store := New(t.TempDir())
	early := begin(t, store, hash(t, "f"))
	failure := result(t, hash(t, "f"))
	failure.Passed = false
	store.sync = func(*os.File) error { return errTest }

	if err := early.Discard(); !errors.Is(err, errTest) || !strings.Contains(err.Error(), "an old pass of it may still be there") {
		t.Errorf("Discard: error = %v", err)
	}

	if saved, err := early.Save(failure); saved || !errors.Is(err, errTest) || !strings.Contains(err.Error(), "a pass of it may still be there") {
		t.Errorf("Save = %t, %v, want the error", saved, err)
	}
}

// After a failure that could not be saved, the attempt cannot save a pass either, whichever
// of the syncs fails.
func TestNoPassAfterAFailureThatWasNotSaved(t *testing.T) {
	t.Parallel()

	// Two are of the deletion, and two of the new beginning.
	for fails := range 4 {
		store := New(t.TempDir())
		attempt := begin(t, store, hash(t, "f"))
		failure := result(t, hash(t, "f"))
		failure.Passed = false
		synced := 0

		store.sync = func(*os.File) error {
			synced++

			if synced == fails+1 {
				return errTest
			}

			return nil
		}

		if saved, err := attempt.Save(failure); saved || !errors.Is(err, errTest) {
			t.Errorf("Save = %t, %v, want the error of sync %d", saved, err, fails)
		}

		if attempt.mark != noMark {
			t.Errorf("the attempt still has a mark after sync %d failed", fails)
		}

		if save(t, attempt) {
			t.Errorf("a pass was saved after sync %d failed", fails)
		}

		store.assertNone(t, hash(t, "f"), "no pass")

		if entries, err := os.ReadDir(attempt.path); err != nil || len(entries) > 0 {
			t.Errorf("%v is left (%v), want nothing", entries, err)
		}
	}
}

// A link in place of a fingerprint's folder is not followed, because womm deletes what it
// finds there.
func TestLinkForTheFolder(t *testing.T) {
	t.Parallel()

	failure := result(t, hash(t, "f"))
	failure.Passed = false

	calls := map[string]func(attempt *Attempt) error{
		"Find": func(attempt *Attempt) error {
			record, _, err := attempt.store.Find(attempt.of, now, day)
			if record != nil {
				t.Error("a pass was found behind a link")
			}

			return err
		},
		"Begin": func(attempt *Attempt) error {
			_, err := attempt.store.Begin(attempt.of)

			return err
		},
		"Save": func(attempt *Attempt) error {
			_, err := attempt.Save(result(t, attempt.of))

			return err
		},
		"Save of a failure": func(attempt *Attempt) error {
			_, err := attempt.Save(failure)

			return err
		},
		"Discard": (*Attempt).Discard,
	}

	// Each is made in the temporary folder that also has the store in it.
	targets := map[string]string{
		"outside": "canary", "inside the store": filepath.Join("passes", strings.Repeat("e", 64)), "the folder of all passes": "passes", "nowhere": "missing",
	}

	for call, do := range calls {
		for name, place := range targets {
			t.Run(call+" "+name, func(t *testing.T) {
				t.Parallel()

				top := t.TempDir()
				store := New(filepath.Join(top, "passes"))
				attempt := begin(t, store, hash(t, "f"))
				target := filepath.Join(top, place)

				if name != "nowhere" {
					must(t, os.MkdirAll(filepath.Join(target, "empty"), 0o700))
				}

				// The folder with the mark is behind the link, as after a swap in the middle.
				if name == "outside" || name == "inside the store" {
					must(t, os.Rename(filepath.Join(attempt.path, attempt.mark), filepath.Join(target, attempt.mark)),
						os.WriteFile(filepath.Join(target, passName), []byte("precious"), 0o600), os.WriteFile(filepath.Join(target, "notes.txt"), nil, 0o600))
				}

				must(t, os.RemoveAll(attempt.path), linkTo(target, attempt.path))
				before := listing(t, top)

				err := do(attempt)
				assertAdvice(t, err)

				if name != "nowhere" && (err == nil || !strings.Contains(err.Error(), "it is a link or a file")) {
					t.Errorf("error = %v, want that it is a link", err)
				}

				if after := listing(t, top); !slices.Equal(before, after) {
					t.Errorf("there is\n%q\nand there was\n%q", after, before)
				}
			})
		}
	}
}

// linkTo makes a relative link, because womm's own check has to refuse one that stays in the
// store. Go refuses the others.
func linkTo(target, path string) error {
	leads, err := filepath.Rel(filepath.Dir(path), target)

	return errors.Join(err, os.Symlink(leads, path))
}

// A pipe takes the place of the folder just after womm has looked, and womm does not wait.
func TestPipeAtThatMoment(t *testing.T) {
	t.Parallel()

	store := New(t.TempDir())
	attempt := begin(t, store, hash(t, "f"))

	at(store, "folder looked at", func() { must(t, os.RemoveAll(attempt.path), syscall.Mkfifo(attempt.path, 0o600)) }, func() {
		assertAdvice(t, attempt.Discard())
	})
}

// The link takes the place of the folder just after womm has looked.
func TestLinkAtThatMoment(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"outside", "passes/inside"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			top := t.TempDir()
			store := New(filepath.Join(top, "passes"))
			attempt := begin(t, store, hash(t, "f"))
			target := filepath.Join(top, name)
			must(t, os.Mkdir(target, 0o700), os.WriteFile(filepath.Join(target, "notes.txt"), nil, 0o600))

			at(store, "folder looked at", func() { must(t, os.RemoveAll(attempt.path), linkTo(target, attempt.path)) }, func() {
				assertAdvice(t, attempt.Discard())
			})

			if _, err := os.Lstat(filepath.Join(target, "notes.txt")); err != nil {
				t.Errorf("a file behind the link is gone: %v", err)
			}
		})
	}
}

// listing returns every path below a folder, with the size of the files.
func listing(t *testing.T, top string) []string {
	t.Helper()

	var found []string

	must(t, filepath.WalkDir(top, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() {
			path = fmt.Sprintf("%s: %d", path, info.Size())
		}

		found = append(found, path)

		return err
	}))

	return found
}

// The folder of all passes may be a link, for a person who keeps it on another disk.
func TestLinkForTheStore(t *testing.T) {
	t.Parallel()

	top := t.TempDir()
	link := filepath.Join(top, "link")
	must(t, os.Mkdir(filepath.Join(top, "real"), 0o700), os.Symlink("real", link))

	store := New(link)
	if !save(t, begin(t, store, hash(t, "f"))) {
		t.Error("the pass was not saved")
	}

	store.assertFound(t, hash(t, "f"))
}

// On a full disk nothing can be written, and the pass has to go all the same.
func TestFailureDeletesBeforeItWrites(t *testing.T) {
	t.Parallel()

	store := New(t.TempDir())
	early := begin(t, store, hash(t, "f"))
	save(t, begin(t, store, hash(t, "f")))

	failure := result(t, hash(t, "f"))
	failure.Passed = false

	at(store, "own mark made", func() { store.assertNone(t, hash(t, "f"), "no pass") }, func() {
		if saved, err := early.Save(failure); !saved || err != nil {
			t.Errorf("Save = %t, %v", saved, err)
		}
	})
}

func TestDiscard(t *testing.T) {
	t.Parallel()

	store := New(t.TempDir())
	attempt := begin(t, store, hash(t, "f"))
	must(t, attempt.Discard(), attempt.Discard())

	if entries, err := os.ReadDir(attempt.path); err != nil || len(entries) > 0 {
		t.Errorf("%v is left (%v), want nothing", entries, err)
	}

	must(t, os.RemoveAll(store.folder))

	if save(t, attempt) {
		t.Error("an attempt was saved without a folder")
	}

	must(t, attempt.Discard())
	store.assertNone(t, hash(t, "f"), "no pass")
}

func TestFaults(t *testing.T) {
	t.Parallel()

	store := New(t.TempDir())

	if _, _, err := store.Find(fingerprint.Fingerprint{}, now, day); err == nil || !strings.Contains(err.Error(), "report it") {
		t.Errorf("Find: error = %v, want a fault in womm", err)
	}

	if _, err := store.Begin(fingerprint.Fingerprint{}); err == nil || !strings.Contains(err.Error(), "report it") {
		t.Errorf("Begin: error = %v, want a fault in womm", err)
	}

	for name, change := range map[string]func(r *Record){
		"no name":             func(r *Record) { r.Name = "" },
		"another fingerprint": func(r *Record) { r.Check.Fingerprint = hash(t, "e") },
		"no commit":           func(r *Record) { r.Commit = "" },
		"short tree":          func(r *Record) { r.Tree = r.Tree[1:] },
		"name of a base":      func(r *Record) { r.Base = "main" },
		"no start":            func(r *Record) { r.Started = time.Time{} },
		"year 10000":          func(r *Record) { r.Started = r.Started.AddDate(8000, 0, 0) },
		"less than no time":   func(r *Record) { r.Took = -1 },
		"no version":          func(r *Record) { r.Womm = "" },
		"too large":           func(r *Record) { r.Womm = strings.Repeat("0", maxRecord) },
		"no part":             func(r *Record) { r.Check.Machine = fingerprint.Fingerprint{} },
	} {
		attempt := begin(t, store, hash(t, "f"))
		record := result(t, hash(t, "f"))
		change(record)

		if saved, err := attempt.Save(record); saved || err == nil || !strings.Contains(err.Error(), "report it") {
			t.Errorf("%s: Save = %t, %v, want a fault in womm", name, saved, err)
		}

		if entries, err := os.ReadDir(attempt.path); err != nil || len(entries) > 0 {
			t.Errorf("%s: %v is left (%v), want nothing", name, entries, err)
		}
	}
}

// points returns the points that an action reaches.
func points(store *Store, action func()) []string {
	var found []string

	store.reached = func(point string) { found = append(found, point) }

	action()

	store.reached = func(string) {}

	return found
}

// at does something at one point of an action.
func at(store *Store, point string, do, action func()) {
	store.reached = func(reached string) {
		if reached == point {
			store.reached = func(string) {}

			do()
		}
	}

	action()
}

// If the pass went first, whoever still had a mark could make another one.
func TestMarksGoBeforeThePass(t *testing.T) {
	t.Parallel()

	store, path := saved(t)
	another := filepath.Join(filepath.Dir(path), "run-another")
	must(t, os.WriteFile(another, nil, 0o600))

	there := func(path string) bool {
		_, err := os.Lstat(path)

		return err == nil
	}

	want := map[string][2]bool{"folder looked at": {true, true}, "folder locked": {true, true}, "own mark made": {true, true}, "marks listed": {true, true}, "marks removed": {false, true}, "pass removed": {false, false}}
	store.reached = func(point string) {
		if got := [2]bool{there(another), there(path)}; got != want[point] {
			t.Errorf("at %q, another mark and the pass are there: %v, want %v", point, got, want[point])
		}
	}

	begin(t, store, hash(t, "f"))
}

// What began last decides, wherever another run of the same check is by then.
func TestEveryMeetingOfTwoAttempts(t *testing.T) {
	t.Parallel()

	of := hash(t, "f")
	probe := New(t.TempDir())

	var first *Attempt

	beginning := points(probe, func() { first = begin(t, probe, of) })
	saving := points(probe, func() { save(t, first) })

	if !slices.Equal(beginning, []string{"folder looked at", "folder locked", "own mark made", "marks listed", "marks removed", "pass removed"}) || !slices.Equal(saving, []string{"folder looked at", "mark opened", "record written"}) {
		t.Fatalf("the points are %q and %q", beginning, saving)
	}

	for _, point := range beginning {
		// The earlier attempt saves while the later one begins.
		store := New(t.TempDir())
		early := begin(t, store, of)

		var late *Attempt

		at(store, point, func() { save(t, early) }, func() { late = begin(t, store, of) })
		store.assertNone(t, of, "no pass")

		if save(t, early) {
			t.Errorf("the earlier attempt was saved after the later one had begun, and it met it at %q", point)
		}

		if !save(t, late) {
			t.Errorf("the later attempt was not saved, and it met the other at %q", point)
		}

		// Both begin at once. Neither is the later one, but no more than one is saved.
		for _, inOrder := range []bool{true, false} {
			store = New(t.TempDir())

			var inner, outer *Attempt

			at(store, point, func() { inner = begin(t, store, of) }, func() { outer = begin(t, store, of) })

			if !inOrder {
				inner, outer = outer, inner
			}

			if save(t, inner) && save(t, outer) {
				t.Errorf("both attempts were saved, and they met at %q", point)
			}
		}

		// The other one begins and is saved as a whole.
		store = New(t.TempDir())

		var outer *Attempt

		at(store, point, func() { save(t, begin(t, store, of)) }, func() { outer = begin(t, store, of) })

		if _, why, err := store.Find(of, now, day); why == "" && save(t, outer) {
			t.Errorf("both attempts were saved, and one was at %q (%v)", point, err)
		}
	}

	for _, point := range saving {
		store := New(t.TempDir())
		early := begin(t, store, of)

		at(store, point, func() { begin(t, store, of) }, func() {
			if save(t, early) {
				t.Errorf("the earlier attempt was saved, and a later one began at %q", point)
			}
		})
		store.assertNone(t, of, "no pass")
	}
}

// An attempt ends without a pass while a later one saves, at any point of either.
func TestEndWithoutAPassMeetsASave(t *testing.T) {
	t.Parallel()

	of := hash(t, "f")

	probe := New(t.TempDir())
	first := begin(t, probe, of)

	ending := points(probe, func() { must(t, first.Discard()) })
	if !slices.Equal(ending, []string{"folder looked at", "marks listed", "marks removed", "pass removed"}) {
		t.Fatalf("the points are %q, and nothing may be written", ending)
	}

	for _, point := range ending {
		store := New(t.TempDir())
		early, late := begin(t, store, of), begin(t, store, of)

		at(store, point, func() { save(t, late) }, func() { must(t, early.Discard()) })
		store.assertNone(t, of, "no pass")

		if save(t, late) {
			t.Errorf("the later attempt was saved after the other had ended, and they met at %q", point)
		}
	}

	for _, point := range []string{"folder looked at", "mark opened", "record written"} {
		store := New(t.TempDir())
		early, late := begin(t, store, of), begin(t, store, of)

		at(store, point, func() { must(t, early.Discard()) }, func() {
			if save(t, late) {
				t.Errorf("the later attempt was saved, and the other had ended at %q", point)
			}
		})
		store.assertNone(t, of, "no pass")
	}
}
