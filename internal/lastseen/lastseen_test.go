package lastseen

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const unit = "unit"

var ran = time.Date(2026, 12, 30, 12, 0, 0, 5, time.FixedZone("", 3600))

func must(t *testing.T, errs ...error) {
	t.Helper()

	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // The test made it.
	must(t, err)

	return text
}

func writeFile(path string, text []byte) error {
	return os.WriteFile(path, text, 0o600)
}

// open returns womm's folder for a project of plain folders.
func open(t *testing.T) *storage.Storage {
	t.Helper()

	root := filepath.Join(gittest.TempDir(t), "project")
	gitDir := filepath.Join(root, ".git")
	must(t, os.MkdirAll(gitDir, 0o700))

	opened, err := storage.Open(t.TempDir(), &git.Repository{Root: root, GitDir: gitDir, CommonDir: gitDir})
	must(t, err)

	return opened
}

func newStore(t *testing.T) *Store {
	t.Helper()

	store, err := New(open(t))
	must(t, err)

	return store
}

// input returns what a check depends on. Every part of it can be changed alone.
func input(files ...fingerprint.File) *fingerprint.CheckInput {
	return &fingerprint.CheckInput{
		Definition:  fingerprint.CheckDefinition{Run: "make", Timeout: time.Minute},
		Files:       append(fingerprint.Files{}, files...),
		Setup:       fingerprint.NoSetup(),
		Versions:    fingerprint.Versions{},
		Machine:     fingerprint.Machine{OS: "linux", Arch: "amd64"},
		Environment: fingerprint.Environment{},
		Copied:      fingerprint.CopiedFiles{},
	}
}

func file1(path, char string) fingerprint.File {
	return fingerprint.File{Path: path, Mode: "100644", Kind: "file", Hash: strings.Repeat(char, 40), Written: strings.Repeat(char, 40)}
}

func partsFor(t *testing.T, from *fingerprint.CheckInput) fingerprint.Check {
	t.Helper()

	made, err := fingerprint.OfCheck(from)
	must(t, err)

	return made
}

func sight(t *testing.T, from *fingerprint.CheckInput) *Sight {
	t.Helper()

	return &Sight{Parts: partsFor(t, from), Files: from.Files, At: ran, Womm: "0.1.0"}
}

// compare returns the difference between two inputs, without what is the same each time.
func compare(t *testing.T, before, now *fingerprint.CheckInput) Difference {
	t.Helper()

	store := newStore(t)
	must(t, store.Save(unit, sight(t, before)))

	parts := partsFor(t, now)
	found := store.Compare(unit, &parts, now.Files)

	if found.Unknown != "" || !found.At.Equal(ran) || found.Womm != "0.1.0" {
		t.Fatalf("Compare = %+v, want what changed since %v", found, ran)
	}

	return found
}

func TestEachPartAlone(t *testing.T) {
	t.Parallel()

	for part, change := range map[Part]func(in *fingerprint.CheckInput){
		"":         func(*fingerprint.CheckInput) {},
		Definition: func(in *fingerprint.CheckInput) { in.Definition.Run = "make all" },
		Files:      func(in *fingerprint.CheckInput) { in.Files[0] = file1("a", "2") },
		Setup:      func(in *fingerprint.CheckInput) { in.Setup = withSetup(t) },
		Versions: func(in *fingerprint.CheckInput) {
			in.Versions = fingerprint.Versions{{Command: "go version", Output: strings.Repeat("a", 64)}}
		},
		Machine: func(in *fingerprint.CheckInput) { in.Machine.Arch = "arm64" },
		Environment: func(in *fingerprint.CheckInput) {
			in.Environment.Set = []fingerprint.Variable{{Name: "A", Value: fingerprint.SetTo("b")}}
		},
		Copied: func(in *fingerprint.CheckInput) {
			in.Copied = fingerprint.CopiedFiles{{Path: ".env", Content: fingerprint.ContentOf(nil)}}
		},
	} {
		now := input(file1("a", "1"))
		change(now)

		var want []Part
		if part != "" {
			want = []Part{part}
		}

		found := compare(t, input(file1("a", "1")), now)
		if !slices.Equal(found.Parts, want) || (found.Files != nil) != (part == Files) {
			t.Errorf("the parts are %q with files %v, want %q", found.Parts, found.Files, want)
		}
	}
}

func withSetup(t *testing.T) fingerprint.CheckSetup {
	t.Helper()

	setup, err := fingerprint.OfSetup(&fingerprint.SetupInput{
		Definition: fingerprint.SetupDefinition{Run: "make deps"}, Machine: fingerprint.Machine{OS: "linux", Arch: "amd64"},
	})
	must(t, err)

	return fingerprint.WithSetup(&setup)
}

func TestSeveralParts(t *testing.T) {
	t.Parallel()

	now := input(file1("a", "2"))
	now.Machine.Arch = "arm64"
	now.Definition.Run = "make all"

	if found := compare(t, input(file1("a", "1")), now); !slices.Equal(found.Parts, []Part{Definition, Files, Machine}) {
		t.Errorf("the parts are %q", found.Parts)
	}
}

func TestFilesThatChanged(t *testing.T) {
	t.Parallel()

	odd := []string{"a\nb", "\xff\xfe", "\\xff", `"`, "\u202e", "\ufffd", strings.Repeat("long/", 1000), "<&>", "é", "e\u0301", "\x7f\x01"}
	slices.Sort(odd)

	change := func(edit func(changed *fingerprint.File)) fingerprint.File {
		changed := file1("b", "1")
		edit(&changed)

		return changed
	}

	var oddFiles, oddChanged []fingerprint.File
	for _, path := range odd {
		oddFiles = append(oddFiles, file1(path, "1"))
		oddChanged = append(oddChanged, file1(path, "2"))
	}

	same := file1("same", "1")

	for name, test := range map[string]struct {
		before, now []fingerprint.File
		want        FileChanges
	}{
		"added":    {nil, []fingerprint.File{file1("b", "1")}, FileChanges{Added: Paths{1, []string{"b"}}}},
		"removed":  {[]fingerprint.File{file1("b", "1")}, nil, FileChanges{Removed: Paths{1, []string{"b"}}}},
		"content":  {[]fingerprint.File{file1("b", "1")}, []fingerprint.File{file1("b", "2")}, FileChanges{Changed: Paths{1, []string{"b"}}}},
		"mode":     {[]fingerprint.File{file1("b", "1")}, []fingerprint.File{change(func(f *fingerprint.File) { f.Mode = "100755" })}, FileChanges{Changed: Paths{1, []string{"b"}}}},
		"kind":     {[]fingerprint.File{file1("b", "1")}, []fingerprint.File{change(func(f *fingerprint.File) { f.Kind = "executable" })}, FileChanges{Changed: Paths{1, []string{"b"}}}},
		"hash":     {[]fingerprint.File{file1("b", "1")}, []fingerprint.File{change(func(f *fingerprint.File) { f.Hash = strings.Repeat("3", 40) })}, FileChanges{Changed: Paths{1, []string{"b"}}}},
		"written":  {[]fingerprint.File{file1("b", "1")}, []fingerprint.File{change(func(f *fingerprint.File) { f.Written = strings.Repeat("3", 40) })}, FileChanges{Changed: Paths{1, []string{"b"}}}},
		"renamed":  {[]fingerprint.File{file1("b", "1")}, []fingerprint.File{file1("B", "1")}, FileChanges{Added: Paths{1, []string{"B"}}, Removed: Paths{1, []string{"b"}}}},
		"odd ones": {oddFiles, oddChanged, FileChanges{Changed: Paths{len(odd), odd[:maxPaths]}}},
		"odd gone": {oddFiles, nil, FileChanges{Removed: Paths{len(odd), odd[:maxPaths]}}},
	} {
		// The order of the lists does not matter.
		before := append([]fingerprint.File{same}, test.before...)
		now := append(slices.Clone(test.now), same)
		slices.Reverse(now)

		found := compare(t, input(before...), input(now...))
		if !slices.Equal(found.Parts, []Part{Files}) || found.Files == nil {
			t.Fatalf("%s: Compare = %+v", name, found)
		}

		for kind, pair := range map[string][2]Paths{
			"added": {found.Files.Added, test.want.Added}, "removed": {found.Files.Removed, test.want.Removed}, "changed": {found.Files.Changed, test.want.Changed},
		} {
			if pair[0].Count != pair[1].Count || !slices.Equal(pair[0].First, pair[1].First) {
				t.Errorf("%s: %s is %+v, want %+v", name, kind, pair[0], pair[1])
			}
		}
	}
}

func TestFilesThatAreNotKnown(t *testing.T) {
	t.Parallel()

	before, now := sight(t, input(file1("a", "1"))), partsFor(t, input())
	store := newStore(t)
	must(t, store.Save(unit, before))

	if found := store.Compare(unit, &now, nil); !slices.Equal(found.Parts, []Part{Files}) || found.Files != nil {
		t.Errorf("Compare = %+v without a list now", found)
	}

	before.Files = nil
	must(t, store.Save(unit, before))

	if found := store.Compare(unit, &now, fingerprint.Files{}); !slices.Equal(found.Parts, []Part{Files}) || found.Files != nil {
		t.Errorf("Compare = %+v without a list before", found)
	}

	// A list that is too long by one byte is left out, and the parts are kept.
	from := input()
	for i := range 50 {
		from.Files = append(from.Files, file1(fmt.Sprint(i), "1"))
	}

	long := sight(t, from)
	must(t, store.Save(unit, long))
	store.limit = len(readFile(t, store.listPath(long.Parts.Files)))

	for _, short := range []int{0, 1} {
		store.limit -= short
		must(t, os.Remove(store.listPath(long.Parts.Files)), store.Save(unit, long))

		if found := store.Compare(unit, &now, fingerprint.Files{}); found.Unknown != "" || !slices.Equal(found.Parts, []Part{Files}) || (found.Files == nil) != (short > 0) {
			t.Errorf("Compare = %+v after a list that is too long by %d", found, short)
		}
	}

	store.limit = maxRecord

	// An empty list is known.
	must(t, store.Save(unit, sight(t, input())))

	full := input(file1("a", "1"))
	now = partsFor(t, full)

	if found := store.Compare(unit, &now, full.Files); found.Files == nil || found.Files.Added.Count != 1 {
		t.Errorf("Compare = %+v after an empty list", found)
	}
}

func (s *Store) assertUnknown(t *testing.T, check, want string) {
	t.Helper()

	from := input(file1("a", "2"))
	parts := partsFor(t, from)

	if found := s.Compare(check, &parts, from.Files); !strings.Contains(found.Unknown, want) || !reflect.DeepEqual(found, Difference{Unknown: found.Unknown}) {
		t.Errorf("Compare = %+v for %q, want nothing known because %q", found, check, want)
	}
}

// Each name has its own record, whatever is in it, and the latest one counts.
func TestNamesOfChecks(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	names := []string{unit, "Unit", "", ".", "..", "../unit", "/", "a\nb", "a\x00b", "\xff", "\ufffd", strings.Repeat("long", 1250)}

	for i, name := range names {
		store.assertUnknown(t, name, "not seen a check with this name")

		seen := sight(t, input(file1("a", "1")))
		must(t, store.Save(name, seen))
		seen.Womm = fmt.Sprint(i)
		must(t, store.Save(name, seen))
	}

	parts := partsFor(t, input(file1("a", "1")))
	for i, name := range names {
		if found := store.Compare(name, &parts, nil); found.Unknown != "" || found.Womm != fmt.Sprint(i) || len(found.Parts) != 0 {
			t.Errorf("Compare = %+v for %q, want the record %d", found, name, i)
		}
	}

	if entries, err := os.ReadDir(store.folder); err != nil || len(entries) != len(names) {
		t.Errorf("there are %d records (%v), want %d", len(entries), err, len(names))
	}
}

func TestNothingIsKnown(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	must(t, store.Save(unit, sight(t, input(file1("a", "1")))))

	path := store.path(unit)
	whole := readFile(t, path)

	store.limit = 1 << 16
	content := string(whole[len(sealOf(recordFormat, nil)):])
	copied := func(text []byte) func() error { return func() error { return writeFile(path, text) } }

	for name, test := range map[string]struct {
		put func() error
		why string
	}{
		"empty":          {copied(nil), "damaged or comes from another version"},
		"another format": {copied([]byte(strings.Replace(string(whole), "seen 2", "seen 3", 1))), "damaged or comes from another version"},
		"only a format":  {copied([]byte(recordFormat)), "it is damaged"},
		"cut short":      {copied(whole[:len(whole)-1]), "it is damaged"},
		"longer":         {copied(append(slices.Clone(whole), '\n')), "it is damaged"},
		"one other byte": {copied([]byte(strings.Replace(string(whole), "0.1.0", "0.1.1", 1))), "it is damaged"},
		"no JSON":        {copied(seal(recordFormat, []byte(content[1:]))), "it is damaged"},
		"another check":  {copied(seal(recordFormat, []byte(strings.Replace(content, unit, "lint", 1)))), "it belongs to another check"},
		"too large":      {copied(append(slices.Clone(whole), make([]byte, 1<<16)...)), "it is too large"},
		"folder":         {func() error { return os.Mkdir(path, 0o700) }, "it is not a file"},
		"pipe":           {func() error { return syscall.Mkfifo(path, 0o600) }, "it is not a file"},
		"link to a record": {func() error {
			return errors.Join(writeFile(path+"2", whole), os.Symlink(path+"2", path))
		}, "cannot be used"},
	} {
		must(t, os.RemoveAll(path), test.put())

		store.assertUnknown(t, unit, test.why)

		if t.Failed() {
			t.Fatalf("this was for %q", name)
		}
	}

	must(t, os.Remove(path), writeFile(path, whole))

	parts := partsFor(t, input(file1("a", "1")))
	if found := store.Compare(unit, &parts, nil); found.Unknown != "" {
		t.Errorf("Compare = %+v for the whole record", found)
	}
}

// After an upgrade that makes fingerprints in another way, no part is the same.
func TestEveryPartIsDifferent(t *testing.T) {
	t.Parallel()

	other := partsFor(t, input()).Fingerprint
	seen := sight(t, input(file1("a", "1")))
	seen.Parts = fingerprint.Check{
		Fingerprint: other, Definition: other, Files: other, Setup: other, Versions: other, Machine: other, Environment: other, Copied: other,
	}

	store := newStore(t)
	must(t, store.Save(unit, seen))
	store.assertUnknown(t, unit, "after an upgrade of womm")
}

func TestSaveThatFails(t *testing.T) {
	t.Parallel()

	store := newStore(t)

	if err := store.Save(unit, &Sight{At: ran}); err == nil || !strings.Contains(err.Error(), "report it") {
		t.Errorf("error = %v without fingerprints, want a fault in womm", err)
	}

	store.assertUnknown(t, unit, "not seen a check with this name")

	must(t, os.MkdirAll(filepath.Join(store.path(unit), "more"), 0o700))

	if err := store.Save(unit, sight(t, input())); err == nil || !strings.Contains(err.Error(), "try again") {
		t.Errorf("error = %v with a folder in its place, want what to do", err)
	}

	blocked := open(t)
	folder, err := blocked.LastSeenDir()
	must(t, err, os.Remove(folder), os.WriteFile(folder, nil, 0o600))

	if store, err := New(blocked); store != nil || err == nil {
		t.Errorf("New = %v, %v with a file for its folder", store, err)
	}
}

// Saving replaces a link and leaves what it leads to as it is.
func TestLinkInItsPlace(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	canary := filepath.Join(t.TempDir(), "precious")
	must(t, os.WriteFile(canary, []byte("precious"), 0o600), os.Symlink(canary, store.path(unit)))
	must(t, store.Save(unit, sight(t, input())))

	if text := readFile(t, canary); string(text) != "precious" {
		t.Errorf("the file behind the link has %q", text)
	}

	if info, err := os.Lstat(store.path(unit)); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Errorf("the record is %v (%v), want a file of its own", info, err)
	}
}

// Two runs in worktrees of one project write the same record, and a reader always finds one
// of the two as a whole.
func TestTwoWriters(t *testing.T) {
	t.Parallel()

	const rounds = 50

	store := newStore(t)
	sights := []*Sight{sight(t, input(file1("a", "1"))), sight(t, input(file1("a", "2"), file1("b", "2")))}
	sights[1].Womm = "0.2.0"
	must(t, store.Save(unit, sights[0]))

	var writers sync.WaitGroup

	for _, seen := range sights {
		own := store.another()

		writers.Go(func() {
			for range rounds {
				if err := own.Save(unit, seen); err != nil {
					t.Error(err)
				}
			}
		})
	}

	writers.Go(func() {
		for range 4 * rounds {
			found := store.Compare(unit, &sights[0].Parts, sights[0].Files)
			first := found.Womm == "0.1.0" && len(found.Parts) == 0
			second := found.Womm == "0.2.0" && found.Files != nil && found.Files.Changed.Count == 1 && found.Files.Removed.Count == 1

			if found.Unknown != "" || first == second {
				t.Errorf("Compare = %+v, want one of the two", found)
			}
		}
	})

	writers.Wait()
}

// What this package keeps is never a pass, not even in the place of one, and what it returns
// has no fingerprint to look one up with.
func TestItCannotDecideReuse(t *testing.T) {
	t.Parallel()

	opened := open(t)
	store, err := New(opened)
	must(t, err)

	seen := sight(t, input(file1("a", "1")))
	must(t, store.Save(unit, seen))

	text := readFile(t, store.path(unit))

	folder, err := opened.PassesDir()
	must(t, err)

	if inside, err := filepath.Rel(folder, store.folder); err != nil || filepath.IsLocal(inside) {
		t.Errorf("%q is inside %q (%v)", store.folder, folder, err)
	}

	of := seen.Parts.Fingerprint
	place := filepath.Join(folder, of.String(), "pass")
	must(t, os.MkdirAll(filepath.Dir(place), 0o700))

	for name, planted := range map[string][]byte{"none": nil, "record": text, "its content": text[len(sealOf(recordFormat, nil)):]} {
		if planted != nil {
			must(t, os.WriteFile(place, planted, 0o600))
		}

		if pass, _, err := passes.New(folder).Find(of, ran, time.Hour); pass != nil || err != nil {
			t.Errorf("%s: Find = %v, %v, want no pass", name, pass, err)
		}
	}

	assertNoFingerprint(t, reflect.TypeFor[Difference]())
}

func assertNoFingerprint(t *testing.T, in reflect.Type) {
	t.Helper()

	switch in.Kind() {
	case reflect.Pointer, reflect.Slice:
		assertNoFingerprint(t, in.Elem())
	case reflect.Struct:
		if in == reflect.TypeFor[time.Time]() {
			return
		}

		if !strings.HasSuffix(in.PkgPath(), "/lastseen") {
			t.Errorf("a Difference has a %v", in)
		}

		for field := range in.Fields() {
			assertNoFingerprint(t, field.Type)
		}
	case reflect.String, reflect.Int:
	default:
		t.Errorf("a Difference has a %v, which this test does not know", in)
	}
}

func TestNoFileIsLeft(t *testing.T) {
	t.Parallel()

	store := newStore(t)
	must(t, store.Save(unit, sight(t, input())))

	must(t, filepath.WalkDir(filepath.Dir(store.folder), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && path != store.path(unit) && path != store.listPath(partsFor(t, input()).Files) {
			t.Errorf("%q was left", path)
		}

		return err
	}))
}
