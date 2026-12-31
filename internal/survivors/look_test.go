package survivors

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestLookMakesNoFolder(t *testing.T) {
	t.Parallel()

	above := filepath.Dir(newFolder(t))
	for _, folder := range []string{filepath.Join(above, "runs"), filepath.Join(above, "missing", "runs")} {
		if err := Look(folder); err != nil {
			t.Errorf("Look(%q) = %v, want nil", folder, err)
		}
	}

	if made := runs(t, above); len(made) != 0 {
		t.Errorf("a look made %q", made)
	}
}

func TestLookChangesNothing(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	first, free, last := filepath.Join(folder, named("A")), filepath.Join(folder, named("B")), filepath.Join(folder, named("C"))
	all := []string{first, free, last, filepath.Join(folder, "something else")}

	for _, path := range all {
		write(t, path)
	}

	hold(t, first)
	hold(t, last)
	// A look needs no right to change anything.
	if err := errors.Join(os.Chmod(free, 0o400), os.Chmod(folder, 0o500)); err != nil { //nolint:gosec // A folder needs the x.
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(folder, 0o700) }) //nolint:gosec // A folder needs the x.

	err := Look(folder)
	if running, ok := errors.AsType[*StillRunningError](err); !ok || !slices.Equal(running.Files, []string{first, last}) {
		t.Errorf("Look() = %v, want a *StillRunningError with two files", err)
	}

	if left := runs(t, folder); !slices.Equal(left, all) {
		t.Errorf("after a look there is %q, want %q as before", left, all)
	}

	if err := os.Chmod(free, 0o600); err != nil {
		t.Fatal(err)
	}

	// The look keeps no lock.
	hold(t, free)
}

func TestTwoLooksDoNotFindEachOther(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	path := filepath.Join(folder, named("A"))
	write(t, path)

	other, err := os.Open(path) //nolint:gosec // The test made the path.
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close() //nolint:errcheck // It was only read.

	if err := flock(other, syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}

	if err := Look(folder); err != nil {
		t.Errorf("Look() = %v during another look, want nil", err)
	}
}

func TestAFileThatIsGoneIsNotHeld(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), named("A"))
	if held, err := isHeld(path); held || err != nil {
		t.Errorf("isHeld() = %t, %v, want false and nil", held, err)
	}

	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file gives the error %v, want os.ErrNotExist", err)
	}
}

func TestLookThatIsNotPossible(t *testing.T) {
	t.Parallel()

	target := newFolder(t)
	write(t, filepath.Join(target, named("A")))

	made := map[string]struct {
		make   func(path string) error
		advice string
	}{
		"a link":   {func(path string) error { return os.Symlink(filepath.Join(target, named("A")), path) }, "not a link"},
		"a pipe":   {func(path string) error { return syscall.Mkfifo(path, 0o600) }, "is a file of yours"},
		"a folder": {func(path string) error { return os.Mkdir(path, 0o700) }, "is a file of yours"},
	}
	for name, each := range made {
		folder := newFolder(t)
		if err := errors.Join(os.Mkdir(folder, 0o700), each.make(filepath.Join(folder, named("B")))); err != nil {
			t.Fatal(err)
		}

		err := Look(folder)
		if _, running := errors.AsType[*StillRunningError](err); running || err == nil || !strings.Contains(err.Error(), each.advice) {
			t.Errorf("with %s for a file: Look() = %v, want an error with %q", name, err, each.advice)
		}
	}

	link := target + " linked"
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	for _, folder := range []string{link, filepath.Join(link, "runs"), filepath.Join(target, named("A"))} {
		if err := Look(folder); !errors.Is(err, ErrLinkedFolder) {
			t.Errorf("Look(%q) = %v, want ErrLinkedFolder", folder, err)
		}
	}
}
