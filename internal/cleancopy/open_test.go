package cleancopy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// The pipes of the helper let go of whoever waits, as empty files would. So code that
// opens one in the usual way gets no error and fails its test.

func TestReadRegular(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	file, other, fifo := filepath.Join(folder, "file"), filepath.Join(folder, "other"), filepath.Join(folder, "pipe")
	write(t, file, "content")
	write(t, other, "content")
	pipe(t, fifo)

	seen, err := os.Lstat(file)
	must(t, err)

	for name, test := range map[string]struct {
		path  string
		seen  fs.FileInfo
		limit int64
		want  error
	}{
		"file":         {file, seen, 8, nil},
		"at the limit": {file, seen, 7, errTooLarge},
		"other file":   {other, seen, 8, errReplaced},
		"pipe":         {fifo, nil, 8, errNotRegular},
		"folder":       {folder, nil, 8, errNotRegular},
		"missing":      {filepath.Join(folder, "missing"), nil, 8, fs.ErrNotExist},
	} {
		content, readErr := readRegular(os.OpenFile, test.path, test.seen, test.limit)
		if !errors.Is(readErr, test.want) || test.want == nil && string(content) != "content" {
			t.Errorf("%s: %q, %v, want %v", name, content, readErr, test.want)
		}
	}

	// Linux gives the size of this file as 0, like one that grows after womm looked.
	if content, readErr := readRegular(os.OpenFile, "/proc/self/status", nil, 8); !errors.Is(readErr, errTooLarge) && !errors.Is(readErr, fs.ErrNotExist) {
		t.Errorf("a file that grows: %q, %v, want %v", content, readErr, errTooLarge)
	}
}

// opening returns an opener that opens the path with these flags instead. The
// file is what it opened last.
func opening(path string, flags int, file **os.File) opener {
	return func(string, int, fs.FileMode) (opened *os.File, err error) {
		opened, err = os.OpenFile(path, flags, 0) //nolint:gosec // The test made it.
		*file = opened

		return opened, err
	}
}

func TestReadError(t *testing.T) {
	t.Parallel()

	var file *os.File

	path := filepath.Join(t.TempDir(), "file")
	write(t, path, "content")

	if content, err := readRegular(opening(path, os.O_WRONLY, &file), path, nil, 8); !errors.Is(err, syscall.EBADF) {
		t.Errorf("readRegular = %q, %v, want %v", content, err, syscall.EBADF)
	}
}

func TestRefusedFileIsClosed(t *testing.T) {
	t.Parallel()

	var file *os.File

	path := filepath.Join(t.TempDir(), "file")
	write(t, path, "content")

	other, err := os.Lstat(filepath.Dir(path))
	must(t, err)

	if _, _, openErr := openNow(opening(path, os.O_RDONLY, &file), path, other); !errors.Is(openErr, errReplaced) {
		t.Errorf("openNow = %v, want %v", openErr, errReplaced)
	}

	if _, statErr := file.Stat(); !errors.Is(statErr, os.ErrClosed) {
		t.Errorf("Stat = %v, want %v", statErr, os.ErrClosed)
	}
}

func TestWriteNew(t *testing.T) {
	t.Parallel()

	fifo := filepath.Join(t.TempDir(), "pipe")
	must(t, syscall.Mkfifo(fifo, 0o600))

	// With a reader there, code that opens the pipe does not wait either.
	reader, _, err := openNow(os.OpenFile, fifo, nil)
	must(t, err)

	defer func() { _ = reader.Close() }()

	if err = writeNew(os.OpenFile, fifo, nil); !errors.Is(err, fs.ErrExist) {
		t.Errorf("error = %v, want %v", err, fs.ErrExist)
	}

	var file *os.File

	path := filepath.Join(t.TempDir(), "file")
	write(t, path, "")

	if err = writeNew(opening(path, os.O_RDONLY, &file), path, []byte("content")); !errors.Is(err, syscall.EBADF) {
		t.Errorf("error = %v, want %v", err, syscall.EBADF)
	}

	if _, err = file.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Stat = %v, want %v", err, os.ErrClosed)
	}
}

// Another program can put a link where womm is about to write.
func TestWritesStayInTheCopy(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	write(t, repo.Dir()+"/.git/shallow", "")

	carried := &conversion{attributes: []byte("a text\n")}

	for _, path := range []string{".git/objects/info", ".git/objects/info/alternates", ".git/shallow", ".git/info", ".git/info/attributes"} {
		outside := gittest.TempDir(t)

		folder, err := Claim(t.Context(), source.Storage)
		must(t, err)

		planted := filepath.Join(folder.path, path)
		must(t, os.MkdirAll(filepath.Dir(planted), 0o700))

		target := outside
		if filepath.Base(path) != "info" {
			target += "/file"
		}

		must(t, os.Symlink(target, planted))

		if err := source.fill(t.Context(), plain.commit, nil, carried, folder); err == nil {
			t.Errorf("%s: no error", path)
		}

		assertHolds(t, outside)
		must(t, folder.Remove(t.Context()))
	}
}

func TestPipeInTheCopy(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	source := sourceOf(t, repo)
	must(t, os.MkdirAll(repo.Dir()+"/.git/info", 0o700))
	pipe(t, repo.Dir()+"/.git/info/attributes")

	top := topOf(t, repo.Dir())

	if _, err := observe(t.Context(), source.Project, top); !errors.Is(err, errNotRegular) {
		t.Errorf("observe = %v, want %v", err, errNotRegular)
	}

	// Everything else is as it was, and this file was empty.
	own := &observation{files: map[string][]byte{".git/info/attributes": nil}}

	for _, name := range []string{".git/HEAD", ".git/config"} {
		content, readErr := os.ReadFile(filepath.Join(repo.Dir(), name)) //nolint:gosec // The names are constant.
		must(t, readErr)

		own.files[name] = content
	}

	assertSays(t, own.confirmOwn(top), ".git/info/attributes")

	// A link to a file that says the same is not the file either.
	attributes := repo.Dir() + "/.git/info/attributes"
	write(t, repo.Dir()+"/.git/empty", "")
	must(t, os.Remove(attributes), os.Symlink("../empty", attributes))
	assertSays(t, own.confirmOwn(top), ".git/info/attributes")

	fifo := filepath.Join(gittest.TempDir(t), "pipe")
	pipe(t, fifo)

	// The dot is what keeps the opening from waiting.
	_, err := openTop(fifo)
	assertSays(t, err, fifo+"/.")
}
