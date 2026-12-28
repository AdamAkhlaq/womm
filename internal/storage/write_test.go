package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func TestWriteFile(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	path := filepath.Join(must(t)(storage.PassesDir()), "pass")
	long := strings.Repeat("a line of a long record\n", 50_000)

	for _, content := range []string{long, "short", ""} {
		if err := storage.WriteFile(path, []byte(content)); err != nil {
			t.Fatal(err)
		}

		assertContent(t, path, content)
		assertMode(t, path, 0o600)
		assertNothingTemporary(t, storage)
	}

	assertMode(t, filepath.Join(storage.root, "tmp"), privateDir)
}

func TestWriteFileMakesTheFolder(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	folder := filepath.Join(must(t)(storage.PassesDir()), "a", "b")
	path := filepath.Join(folder, "pass")

	if err := storage.WriteFile(path, []byte("content")); err != nil {
		t.Fatal(err)
	}

	assertContent(t, path, "content")
	assertMode(t, folder, privateDir)
	assertMode(t, filepath.Dir(folder), privateDir)
}

// Until the content is on the disk, the file must not have it under its name.
func TestWriteFileSyncsBeforeItReplaces(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	path := filepath.Join(must(t)(storage.PassesDir()), "pass")
	write(t, path, "old")

	// Writing into the file, rather than replacing it, would show here too.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Link(path, link); err != nil {
		t.Fatal(err)
	}

	synced := 0
	storage.sync = func(file *os.File) error {
		synced++

		assertContent(t, file.Name(), "new")
		assertMode(t, file.Name(), 0o600)
		assertContent(t, path, "old")

		// womm clean relies on both parts of the name.
		if folder, name := filepath.Split(file.Name()); filepath.Clean(folder) != filepath.Join(storage.root, "tmp") ||
			!strings.HasPrefix(name, storage.folder+".") {
			t.Errorf("the temporary file is %q, want it in tmp and named after the working folder", file.Name())
		}

		return file.Sync()
	}

	if err := storage.WriteFile(path, []byte("new")); err != nil {
		t.Fatal(err)
	}

	if synced != 1 {
		t.Errorf("the file was synced %d times, want once", synced)
	}

	assertContent(t, path, "new")
	assertContent(t, link, "old")
}

func TestOpenSyncsToTheDisk(t *testing.T) {
	t.Parallel()

	file, err := os.Create(filepath.Join(t.TempDir(), "closed"))
	if err != nil {
		t.Fatal(err)
	}

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	// Only a real sync notices that the file is closed.
	if err := opened(t).sync(file); !errors.Is(err, os.ErrClosed) {
		t.Errorf("syncing a closed file gave %v, want %v", err, os.ErrClosed)
	}
}

func TestWriteFileCleansUpWhenItFails(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	passes := must(t)(storage.PassesDir())

	path := filepath.Join(passes, "pass")
	write(t, path, "old")

	// A folder with something in it cannot be replaced by a file.
	occupied := filepath.Join(passes, "occupied")
	mkdir(t, filepath.Join(occupied, "folder"))

	err := storage.WriteFile(occupied, []byte("new"))
	assertWriteFailed(t, storage, err, occupied)

	storage.write = func(file *os.File, content []byte) (int, error) {
		written, _ := file.Write(content[:1])

		return written, syscall.ENOSPC
	}

	err = storage.WriteFile(path, []byte("new"))
	assertWriteFailed(t, storage, err, path)
	assertContent(t, path, "old")

	storage.write = (*os.File).Write
	storage.sync = func(*os.File) error { return syscall.ENOSPC }

	err = storage.WriteFile(path, []byte("new"))
	assertWriteFailed(t, storage, err, path)
	assertContent(t, path, "old")

	if !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("the error %v does not carry its cause", err)
	}

	// Closing the file early makes the later close fail too.
	storage.sync = (*os.File).Close

	err = storage.WriteFile(path, []byte("new"))
	assertWriteFailed(t, storage, err, path)
	assertContent(t, path, "old")
}

func TestWriteFileOutsideTheRoot(t *testing.T) {
	t.Parallel()

	storage := opened(t)

	for _, path := range []string{
		filepath.Join(filepath.Dir(storage.root), "file"),
		storage.root + "-other/file",
		filepath.Join(t.TempDir(), "file"),
		"file",
	} {
		if err := storage.WriteFile(path, nil); err == nil || !strings.Contains(err.Error(), "report it") {
			t.Errorf("WriteFile(%q) gave %v, want a refusal", path, err)
		}

		assertMissing(t, path)
	}
}

func TestWriteFileManyAtOnce(t *testing.T) {
	t.Parallel()

	const writers = 16

	cacheDir, repository := t.TempDir(), project(t)
	path := filepath.Join(must(t)(openedFor(t, cacheDir, repository).PassesDir()), "pass")
	versions := make([]string, writers)

	var group sync.WaitGroup

	for i := range versions {
		versions[i] = strings.Repeat(fmt.Sprintf("writer %d\n", i), 1000*(i+1))
	}

	for _, version := range versions {
		group.Go(func() {
			storage, err := Open(cacheDir, repository)
			if err != nil {
				t.Error(err)

				return
			}

			for range 10 {
				if err := storage.WriteFile(path, []byte(version)); err != nil {
					t.Error(err)
				}

				got, err := os.ReadFile(path) //nolint:gosec // The path is in the test's own folder.
				if err != nil || !slices.Contains(versions, string(got)) {
					t.Errorf("read %d bytes that no writer wrote, with the error %v", len(got), err)
				}
			}
		})
	}

	group.Wait()
	assertNothingTemporary(t, openedFor(t, cacheDir, repository))
}

func assertWriteFailed(t *testing.T, storage *Storage, err error, path string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "try again") {
		t.Errorf("got the error %v, want one that names %s and gives advice", err, path)
	}

	assertNothingTemporary(t, storage)
}

func assertNothingTemporary(t *testing.T, storage *Storage) {
	t.Helper()

	left, err := os.ReadDir(filepath.Join(storage.root, "tmp"))
	if err != nil {
		t.Error(err)
	}

	for _, entry := range left {
		t.Errorf("%s was left in tmp", entry.Name())
	}
}
