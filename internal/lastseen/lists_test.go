package lastseen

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

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

// another returns a store for the same project, as another womm has.
func (s *Store) another() *Store {
	other := *s
	other.reached = func(string) {}
	other.pause = func() {}

	return &other
}

// saveAll is a run with one check.
func (s *Store) saveAll(check string, seen *Sight) error {
	err := s.Save(check, seen)
	s.Finish()

	return err
}

// assertLists checks which lists there are, by the files that they are of.
func (s *Store) assertLists(t *testing.T, when string, want ...*Sight) {
	t.Helper()

	var names []string
	for _, seen := range want {
		names = append(names, seen.Parts.Files.String())
	}

	slices.Sort(names)

	entries, err := os.ReadDir(s.lists)
	must(t, err)

	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Name())
	}

	if !slices.Equal(got, names) {
		t.Errorf("%s, the lists are %q, want %q", when, got, names)
	}
}

// assertKnown checks that the list which a check's record names can be used.
func (s *Store) assertKnown(t *testing.T, check string, seen *Sight) {
	t.Helper()

	none := input()
	parts := partsFor(t, none)

	found := s.Compare(check, &parts, none.Files)
	if found.Files == nil || found.Files.Removed.Count != len(seen.Files) || found.Files.Added.Count > 0 {
		t.Errorf("Compare = %+v for %q, want its %d files removed", found, check, len(seen.Files))
	}
}

// at does something the first time that a point is reached.
func (s *Store) at(t *testing.T, point string, do func()) {
	t.Helper()

	done := false
	s.reached = func(at string) {
		if at == point && !done {
			done = true

			do()
		}
	}

	t.Cleanup(func() {
		if !done {
			t.Errorf("%q was never reached", point)
		}
	})
}

func TestListIsStoredOnce(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	write := store.write

	var wrote []string

	store.write = func(path string, content []byte) error {
		wrote = append(wrote, path)

		return write(path, content)
	}

	// The order of the files and the rest of the check make no difference.
	first, second := input(file1("a", "1"), file1("b", "1")), input(file1("b", "1"), file1("a", "1"))
	second.Definition.Run = "make all"
	seen := sight(t, first)

	must(t, store.Save("one", seen), store.Save("two", sight(t, second)), store.Save("one", seen))

	if want := []string{store.listPath(seen.Parts.Files), store.path("one"), store.path("two"), store.path("one")}; !slices.Equal(wrote, want) {
		t.Errorf("Save wrote %q, want %q", wrote, want)
	}

	store.assertLists(t, "after two checks with the same files", seen)
	store.assertKnown(t, "one", seen)
	store.assertKnown(t, "two", seen)

	if info, err := os.Stat(store.lists); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the folder is %v, %v, want it for this user alone", info.Mode(), err)
	}

	for _, name := range []string{"one", "two"} {
		if text := string(readFile(t, store.path(name))); strings.Contains(text, "Path") {
			t.Errorf("the record of %q has files in it: %s", name, text)
		}
	}
}

// Everything that womm notes about a file comes back.
func TestListOfEveryKind(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	files := fingerprint.Files{file1("a", "1"), file1("b \xff\n\"", "2"), file1("c", "3"), file1("d", "4"), file1("e", "5")}
	files[1].Mode, files[1].Kind = "100755", "executable"
	files[2].Mode, files[2].Kind = "120000", "link"
	files[3].Mode, files[3].Kind, files[3].Written = "160000", "", ""
	files[4].Written = files[0].Written
	must(t, store.Save(unit, sight(t, input(files...))))

	now := input(append(slices.Clone(files), file1("f", "1"))...)
	parts := partsFor(t, now)

	found := store.Compare(unit, &parts, now.Files)
	if found.Files == nil || found.Files.Added.Count != 1 || found.Files.Removed.Count+found.Files.Changed.Count > 0 {
		t.Errorf("Compare = %+v, want one file added", found)
	}
}

func TestNoFingerprintOfTheFiles(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	if err := store.Save(unit, &Sight{Files: input(file1("a", "1")).Files}); err == nil || !strings.Contains(err.Error(), "please report it") {
		t.Errorf("error = %v, want that womm has a fault", err)
	}

	if _, err := os.Lstat(store.lists); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("there is a folder for the lists (%v), want nothing written", err)
	}

	store.assertUnknown(t, unit, "not seen a check with this name")
}

func TestListThatIsWrong(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	store.limit = 1 << 16
	seen, other := sight(t, input(file1("a", "1"), file1("b", "1"))), sight(t, input(file1("a", "1"), file1("b", "2")))
	must(t, store.Save(unit, seen), store.Save("other", other))

	path := store.listPath(seen.Parts.Files)
	header := listHeader(seen.Parts.Files)
	whole, others := readFile(t, path), readFile(t, store.listPath(other.Parts.Files))
	content := whole[len(sealOf(header, nil)):]
	put := func(text []byte) func() error { return func() error { return writeFile(path, text) } }
	changed := func(old, now string) []byte { return []byte(strings.Replace(string(content), old, now, 1)) }

	for name, test := range map[string]struct {
		put func() error
		why string
		// stays is set if Save cannot put it right.
		stays bool
		// sealed is set if only the files show that it is wrong, which Save does not look at.
		sealed bool
	}{
		"missing":            {put: func() error { return nil }, why: "is missing"},
		"empty":              {put: put(nil), why: "is damaged"},
		"only a header":      {put: put([]byte(header)), why: "is damaged"},
		"cut short":          {put: put(whole[:len(whole)-1]), why: "is damaged"},
		"longer":             {put: put(append(slices.Clone(whole), ' ')), why: "is damaged"},
		"one other byte":     {put: put([]byte(strings.Replace(string(whole), `"Path":"a"`, `"Path":"c"`, 1))), why: "is damaged"},
		"another list":       {put: put(others), why: "is damaged"},
		"another format":     {put: put([]byte(strings.Replace(string(whole), "files 1", "files 2", 1))), why: "is damaged"},
		"too large":          {put: put(append(slices.Clone(whole), make([]byte, 1<<16)...)), why: "could not be read: it is too large"},
		"pipe":               {put: func() error { return syscall.Mkfifo(path, 0o600) }, why: "could not be read: it is not a file"},
		"link to a list":     {put: func() error { return errors.Join(writeFile(path+"2", whole), os.Symlink(path+"2", path)) }, why: "could not be read"},
		"folder":             {put: func() error { return os.MkdirAll(path+"/more", 0o700) }, why: "could not be read: it is not a file", stays: true},
		"no JSON":            {put: put(seal(header, content[1:])), why: "is damaged", sealed: true},
		"bad path":           {put: put(seal(header, changed(`"Path":"a"`, `"Path":"\\"`))), why: "is damaged", sealed: true},
		"other files":        {put: put(seal(header, changed(`"Path":"a"`, `"Path":"c"`))), why: "is damaged", sealed: true},
		"no files":           {put: put(seal(header, []byte("[]"))), why: "is damaged", sealed: true},
		"what is no file":    {put: put(seal(header, changed("100644", "1"))), why: "is damaged", sealed: true},
		"a file given twice": {put: put(seal(header, changed(`"Path":"a"`, `"Path":"b"`))), why: "is damaged", sealed: true},
	} {
		must(t, os.RemoveAll(path), test.put())
		store.assertUnknown(t, unit, "its list of files "+test.why)

		// It is not needed if the files are the same.
		if found := store.Compare(unit, &seen.Parts, seen.Files); found.Unknown != "" || len(found.Parts) > 0 {
			t.Errorf("%s: Compare = %+v with the same files", name, found)
		}

		if err := store.Save(unit, seen); (err != nil) != test.stays {
			t.Errorf("%s: Save: error = %v", name, err)
		}

		if !test.stays && !test.sealed {
			store.assertKnown(t, unit, seen)
		}

		if t.Failed() {
			t.Fatalf("this was for %q", name)
		}
	}
}

// A record of womm before the lists were stored apart.
func TestOldFormat(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	seen := sight(t, input(file1("a", "1")))
	must(t, store.Save(unit, seen))

	record := string(readFile(t, store.path(unit))[len(sealOf(recordFormat, nil)):])
	record = strings.Replace(record, `"Listed":true`, `"Files":[{"Path":"a","Mode":"100644","Kind":"file","Hash":"1","Written":"1"}]`, 1)
	must(t, writeFile(store.path(unit), seal("womm last seen 1\n", []byte(record))))

	store.assertUnknown(t, unit, "comes from another version of womm")
	must(t, store.Save(unit, seen))
	store.assertKnown(t, unit, seen)
}

func TestListsThatNobodyNamesGo(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	first, second, third := sight(t, input(file1("a", "1"))), sight(t, input(file1("a", "2"))), sight(t, input(file1("a", "3")))

	must(t, store.saveAll("one", first), store.saveAll("two", first), store.saveAll("one", second))
	store.assertLists(t, "while another check still names the first", first, second)

	must(t, store.saveAll("two", second))
	store.assertLists(t, "when no check names the first", second)

	// A run that was killed left one.
	must(t, store.write(store.listPath(first.Parts.Files), []byte("anything")))
	must(t, store.saveAll("one", second))
	store.assertLists(t, "when nothing has changed", first, second)

	unknown := *third
	unknown.Files = nil
	must(t, store.saveAll("one", &unknown))
	store.assertLists(t, "after a check whose files are not known", second)
	must(t, store.saveAll("two", &unknown))
	store.assertLists(t, "after all of them")

	// A record that nobody can use names nothing.
	must(t, store.saveAll("one", first), store.saveAll("two", second), writeFile(store.path("one"), []byte("damaged")), os.Mkdir(store.path("folder"), 0o700), os.Symlink("nothing", store.path("link")))
	must(t, writeFile(store.path("large"), nil), os.Truncate(store.path("large"), maxRecord+1))
	must(t, store.saveAll("two", third))
	store.assertLists(t, "with records that cannot be used", third)

	// After an old record that cannot be used, what it named is not known.
	must(t, store.saveAll("one", first), writeFile(store.path("one"), []byte("damaged")), store.saveAll("one", second))
	store.assertLists(t, "after a damaged record", second, third)
}

func TestOnlyListsGo(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	first, second := sight(t, input(file1("a", "1"))), sight(t, input(file1("a", "2")))
	must(t, store.saveAll(unit, first))

	hash := func(char string) string { return filepath.Join(store.lists, strings.Repeat(char, 64)) }
	outside := filepath.Join(t.TempDir(), "precious")
	must(t, writeFile(outside, nil), writeFile(filepath.Join(store.lists, "notes.txt"), nil), writeFile(hash("a")+"0", nil),
		os.Mkdir(hash("b"), 0o700), os.Symlink(outside, hash("c")), syscall.Mkfifo(hash("d"), 0o600), writeFile(hash("e"), nil))
	must(t, store.saveAll(unit, second))

	entries, err := os.ReadDir(store.lists)
	must(t, err)

	if len(entries) != 6 {
		t.Errorf("there are %v, want the new list and the five that are no lists", entries)
	}

	readFile(t, outside)
}

// womm removes files from the folder of the lists, so it follows no link in its place.
func TestLinkForTheLists(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	outside := t.TempDir()
	file := filepath.Join(outside, strings.Repeat("a", 64))
	must(t, writeFile(file, []byte("precious")), os.Symlink(outside, store.lists))

	if err := store.Save(unit, sight(t, input())); err == nil || !strings.Contains(err.Error(), "not a link") || !strings.Contains(err.Error(), store.lists) {
		t.Errorf("error = %v, want what is wrong and what to do", err)
	}

	store.removeLists()
	store.assertUnknown(t, unit, "not seen a check with this name")

	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 || string(readFile(t, file)) != "precious" {
		t.Errorf("there are %v behind the link (%v), want the one file", entries, err)
	}

	// Nobody waits for the other end of a pipe.
	must(t, os.Remove(store.lists), syscall.Mkfifo(store.lists, 0o600))

	// With this end open, a womm that opens the pipe does not hang here.
	end, err := os.OpenFile(store.lists, os.O_RDWR|syscall.O_NONBLOCK, 0)
	must(t, err)

	if opened, err := store.lock(syscall.LOCK_SH); err == nil {
		unlock(opened)
		t.Error("a pipe was taken for the folder")
	}

	must(t, end.Close())
	store.assertUnknown(t, unit, "not seen a check with this name")

	// The link takes the place of the folder in the middle.
	must(t, os.Remove(store.lists), store.Save(unit, sight(t, input())))
	must(t, writeFile(filepath.Join(store.lists, filepath.Base(file)), nil))
	store.at(t, "lists locked", func() { must(t, os.Rename(store.lists, store.lists+"2"), os.Symlink(outside, store.lists)) })
	store.removeLists()

	if string(readFile(t, file)) != "precious" {
		t.Error("the file behind the link is gone")
	}
}

// One womm has saved a list and not yet the record that names it, when another one removes
// what no record names. The list can be new, or one that was left.
func TestRemovingWhileAnotherSaves(t *testing.T) {
	t.Parallel()

	for _, left := range []bool{false, true} {
		saver := newStore(t)
		remover := saver.another()
		first, second, third := sight(t, input(file1("a", "1"))), sight(t, input(file1("a", "2"))), sight(t, input(file1("a", "3")))
		must(t, remover.Save("other", first))

		remover.pause = func() { t.Error("the removal waits for the one that saves") }

		if left {
			must(t, saver.write(saver.listPath(second.Parts.Files), readList(t, second)))
		}

		saver.at(t, "list saved", func() {
			must(t, remover.saveAll("other", third))
			saver.assertLists(t, "while the other one saves", first, second, third)
		})
		must(t, saver.saveAll(unit, second))
		saver.assertKnown(t, unit, second)
		saver.assertLists(t, "after both", second, third)
	}
}

// readList returns the list as womm writes it.
func readList(t *testing.T, seen *Sight) []byte {
	t.Helper()

	store := newStore(t)
	must(t, store.Save(unit, seen))

	return readFile(t, store.listPath(seen.Parts.Files))
}

// The other way round: one womm is about to remove lists when another one wants to save. It
// waits, and gives up in the end, but never names a list that goes.
func TestSavingWhileAnotherRemoves(t *testing.T) {
	t.Parallel()

	remover := newStore(t)
	first, second := sight(t, input(file1("a", "1"))), sight(t, input(file1("a", "2")))
	must(t, remover.Save("other", first), remover.write(remover.listPath(second.Parts.Files), readList(t, second)))

	saver := remover.another()
	pauses := 0
	saver.pause = func() {
		pauses++
		if pauses > maxPauses {
			t.Fatal("Save waits for longer than it may")
		}
	}

	remover.at(t, "lists locked", func() {
		if err := saver.Save(unit, second); err == nil || !strings.Contains(err.Error(), "Ctrl-Z") || pauses != maxPauses {
			t.Errorf("error = %v after %d pauses, want what to do after %d", err, pauses, maxPauses)
		}

		// The other checks of the run do not wait again, and neither does what compares.
		for _, check := range []string{"second", "third"} {
			if err := saver.Save(check, second); err == nil || !strings.Contains(err.Error(), "Ctrl-Z") {
				t.Errorf("error = %v for %q, want what to do", err, check)
			}
		}

		// Reading does not need the lock.
		saver.assertKnown(t, "other", first)
	})
	remover.removeLists()
	remover.assertLists(t, "after the removal", first)
	remover.assertUnknown(t, unit, "not seen a check with this name")

	// The run can still save once the other one goes on.
	must(t, saver.Save("fourth", second))

	// The next run finds that the other one is done before a second has passed.
	saver = remover.another()
	stopped, err := remover.lock(syscall.LOCK_EX)
	must(t, err)

	saver.pause = func() { unlock(stopped); saver.pause = func() { t.Error("Save waits for nobody") } }
	must(t, saver.Save(unit, second))
	saver.assertKnown(t, unit, second)
}

// Between the reading of a record and of its list, another womm saves the check anew.
func TestSavingWhileAnotherCompares(t *testing.T) {
	t.Parallel()

	reader := newStore(t)
	first, second := sight(t, input(file1("a", "1"))), sight(t, input(file1("a", "2"), file1("b", "2")))
	must(t, reader.Save(unit, first))

	saver := reader.another()

	reader.at(t, "record read", func() { must(t, saver.saveAll(unit, second)) })
	reader.assertKnown(t, unit, first)
	reader.assertKnown(t, unit, second)

	must(t, saver.saveAll("other", first))
	reader.assertLists(t, "after the next change", first, second)
}

// A process that is being started has a copy of the folder for a moment. A lock that was
// given up does not last until that is gone.
func TestLockEndsDespiteACopy(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	must(t, store.Save(unit, sight(t, input())))

	folder, err := store.lock(syscall.LOCK_EX)
	must(t, err)

	copied, err := syscall.Dup(int(folder.Fd()))
	must(t, err)

	defer func() { _ = syscall.Close(copied) }()

	store.pauses = 0
	if second, twice := store.lock(syscall.LOCK_SH); second != nil || !errors.Is(twice, syscall.EWOULDBLOCK) {
		t.Errorf("the lock was given twice (%v)", twice)
	}

	unlock(folder)

	again, err := store.lock(syscall.LOCK_EX)
	must(t, err)
	unlock(again)
}

// A record that is good and cannot be read may name any list.
func TestRecordThatCannotBeRead(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	first, second := sight(t, input(file1("a", "1"))), sight(t, input(file1("a", "2")))
	must(t, store.Save("one", first), store.Save("two", first), os.Chmod(store.path("two"), 0))

	if file, err := os.Open(store.path("two")); err == nil {
		_ = file.Close()

		t.Skip("this user may read everything")
	}

	must(t, store.saveAll("one", second), os.Chmod(store.path("two"), 0o600))
	store.assertLists(t, "after a record that could not be read", first, second)
	store.assertKnown(t, "two", first)
}

func TestListThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	first, second := sight(t, input(file1("a", "1"))), sight(t, input(file1("a", "2")))
	must(t, store.Save(unit, first))

	full := store.another()
	write := full.write
	full.write = func(path string, content []byte) error {
		if filepath.Dir(path) == full.lists {
			return errFull
		}

		return write(path, content)
	}

	if err := full.Save(unit, second); !errors.Is(err, errFull) {
		t.Errorf("error = %v, want that of writing", err)
	}

	store.assertKnown(t, unit, first)

	// The record fails. What it says is still what the earlier run saw.
	full.write = func(path string, content []byte) error {
		if filepath.Dir(path) == full.folder {
			return errFull
		}

		return write(path, content)
	}

	if err := full.Save(unit, second); !errors.Is(err, errFull) {
		t.Errorf("error = %v, want that of writing", err)
	}

	store.assertKnown(t, unit, first)
}

var errFull = errors.New("the disk is full")

// Several womms save at once, with lists that come and go. In the end each record names a
// list that is there, and every other one is gone.
func TestManySaversAtOnce(t *testing.T) {
	t.Parallel()

	const savers, rounds = 4, 40

	store := newStore(t)

	sights := make([]*Sight, 5)
	for i := range sights {
		sights[i] = sight(t, input(file1("a", fmt.Sprint(i+1))))
	}

	done := make(chan error, savers)

	for i := range savers {
		go func() {
			own := store.another()
			own.pause = pause

			var failed error

			check := fmt.Sprint(i)
			none := fingerprint.Files{}
			parts := sights[0].Parts
			parts.Files = parts.Setup

			for round := range rounds {
				seen := sights[(i*3+round)%len(sights)]
				// Each round is a run.
				own.pauses = maxPauses
				failed = errors.Join(failed, own.saveAll(check, seen))

				if found := own.Compare(check, &parts, none); found.Files == nil || found.Files.Removed.Count != 1 {
					failed = errors.Join(failed, fmt.Errorf("Compare = %+v for %q", found, check))
				}
			}

			done <- failed
		}()
	}

	for range savers {
		must(t, <-done)
	}

	var last []*Sight
	for i := range savers {
		last = append(last, sights[(i*3+rounds-1)%len(sights)])
	}

	store.removeLists()
	slices.SortFunc(last, func(a, b *Sight) int { return strings.Compare(a.Files[0].Hash, b.Files[0].Hash) })
	store.assertLists(t, "in the end", slices.Compact(last)...)
}
