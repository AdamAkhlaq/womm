package cleancopy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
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

func TestWriteNew(t *testing.T) {
	t.Parallel()

	fifo := filepath.Join(t.TempDir(), "pipe")
	must(t, syscall.Mkfifo(fifo, 0o600))

	// With a reader there, code that opens the pipe does not wait either.
	reader, _, err := openNow(os.OpenFile, fifo, nil)
	must(t, err)

	defer func() { _ = reader.Close() }()

	if err = writeNew(fifo, nil); !errors.Is(err, fs.ErrExist) {
		t.Errorf("error = %v, want %v", err, fs.ErrExist)
	}
}

func TestPipeInTheCopy(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	source := sourceOf(t, repo)
	must(t, os.MkdirAll(repo.Dir()+"/.git/info", 0o700))
	pipe(t, repo.Dir()+"/.git/info/attributes")

	if _, err := observe(t.Context(), source.Project); !errors.Is(err, errNotRegular) {
		t.Errorf("observe = %v, want %v", err, errNotRegular)
	}

	top, err := os.OpenRoot(repo.Dir())
	must(t, err)

	defer func() { _ = top.Close() }()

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
	assertSays(t, own.confirm(t.Context(), "", &git.Repository{Root: fifo}, nil), fifo+"/.")
}
