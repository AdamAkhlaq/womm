package copyfiles

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// copierFor returns what Copy uses, for a test to replace a part of.
func copierFor(t *testing.T, repo *gittest.Repo) *copier {
	t.Helper()

	return &copier{
		repository: discover(t, repo),
		reader:     func(source *os.File) io.Reader { return source },
		write:      (*os.File).Write,
	}
}

func TestSizeLimits(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)

	var entries []string

	for name := 'a'; len(entries) < maxTotal/maxSize; name++ {
		entry := ".env." + string(name)
		repo.Write(entry, strings.Repeat("a", maxSize))
		entries = append(entries, entry)
	}

	files, err := Copy(t.Context(), discover(t, repo), entries, cleanCopy)
	if err != nil || len(files) != len(entries) || len(files[0].Content) != maxSize {
		t.Fatalf("%d files of %d bytes gave %d files and error %v", len(entries), maxSize, len(files), err)
	}

	repo.Write(".env.larger", strings.Repeat("a", maxSize+1))
	assertRefused(t, repo, gittest.TempDir(t), ErrTooLarge, ".env.larger")

	repo.Write(".env.one", "1")
	assertRefused(t, repo, gittest.TempDir(t), ErrTotalTooLarge, append(entries, ".env.one")...)
}

// A file that never ends is read only as far as the limit.
func TestReadingIsBounded(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.local", "")

	c := copierFor(t, repo)
	c.reader = func(*os.File) io.Reader {
		return io.MultiReader(strings.NewReader(strings.Repeat("a", 2*maxSize)), iotest.ErrReader(errors.New("read too far")))
	}

	if _, err := c.copy(t.Context(), []string{".env.local"}, cleanCopy); !errors.Is(err, ErrTooLarge) {
		t.Errorf("error = %v, want %v", err, ErrTooLarge)
	}
}

func TestFileGrowsWhileItIsRead(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.local", "old")

	c := copierFor(t, repo)
	c.reader = func(source *os.File) io.Reader {
		repo.Write(".env.local", "longer than before")

		return source
	}

	files, err := c.copy(t.Context(), []string{".env.local"}, cleanCopy)
	if err != nil || string(files[0].Content) != "longer than before" {
		t.Errorf("files = %v and error %v, want the whole new content", files, err)
	}
}

func TestFailedReadLeavesNoFile(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.local", secret)

	c := copierFor(t, repo)
	c.reader = func(source *os.File) io.Reader {
		return io.MultiReader(io.LimitReader(source, 3), iotest.ErrReader(syscall.EIO))
	}

	files, err := c.copy(t.Context(), []string{".env.local"}, cleanCopy)
	if !errors.Is(err, syscall.EIO) || files != nil {
		t.Errorf("Copy = %d files and error %v, want %v", len(files), err, syscall.EIO)
	}

	assertHolds(t, cleanCopy, nil)
}

func TestFailedWriteLeavesNoFile(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name  string
		write func(*os.File, []byte) (int, error)
		want  error
	}{
		{"while writing", func(file *os.File, content []byte) (int, error) {
			written, err := file.Write(content[:len(content)/2])

			return written, errors.Join(err, syscall.ENOSPC)
		}, syscall.ENOSPC},
		// Closing the file again fails, as it can when a network drive is full.
		{"while closing", func(file *os.File, content []byte) (int, error) {
			written, err := file.Write(content)

			return written, errors.Join(err, file.Close())
		}, os.ErrClosed},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo, cleanCopy := project(t)
			repo.Write("new/.env", secret)

			c := copierFor(t, repo)
			c.write = test.write

			files, err := c.copy(t.Context(), []string{"new/.env"}, cleanCopy)
			if !errors.Is(err, test.want) || files != nil {
				t.Errorf("Copy = %d files and error %v, want %v", len(files), err, test.want)
			}

			assertHolds(t, cleanCopy, nil)
		})
	}
}

// What is returned must be what was written, even when the project's file
// changes at the last moment. Both files are closed afterwards.
func TestSourceChangesDuringCopy(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.local", "old")

	var opened []*os.File

	c := copierFor(t, repo)
	c.reader = func(source *os.File) io.Reader {
		opened = append(opened, source)

		return source
	}
	c.write = func(target *os.File, content []byte) (int, error) {
		opened = append(opened, target)

		repo.Write(".env.local", "newer")

		return target.Write(content)
	}

	files, err := c.copy(t.Context(), []string{".env.local"}, cleanCopy)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(files[0].Content, []byte("old")) {
		t.Errorf("content = %q, want the old one", files[0].Content)
	}

	assertHolds(t, cleanCopy, map[string]string{".env.local": "old"})

	for _, file := range opened {
		if err := file.Close(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("%s was left open", file.Name())
		}
	}
}

// The clean copy's path leads somewhere else by the time a file is written. Only
// the folder that was opened at the start is touched.
func TestCleanCopyIsReplaced(t *testing.T) {
	t.Parallel()

	for _, failure := range []error{nil, syscall.ENOSPC} {
		repo, parent := project(t)
		repo.Write("new/.env", secret)

		cleanCopy, outside := filepath.Join(parent, "copy"), gittest.TempDir(t)
		write(t, filepath.Join(cleanCopy, "a"), "a")
		write(t, filepath.Join(outside, "new", ".env"), "untouched")

		c := copierFor(t, repo)
		c.repository = discover(t, repo, gitThen(t, "check-ignore", "mv '"+cleanCopy+"' '"+cleanCopy+".moved' && ln -s '"+outside+"' '"+cleanCopy+"'"))
		c.write = func(file *os.File, content []byte) (int, error) {
			written, err := file.Write(content)

			return written, errors.Join(err, failure)
		}

		if _, err := c.copy(t.Context(), []string{"new/.env"}, cleanCopy); !errors.Is(err, failure) {
			t.Fatalf("error = %v, want %v", err, failure)
		}

		want := map[string]string{"a": "a", "new/.env": secret}
		if failure != nil {
			delete(want, "new/.env")
		}

		assertHolds(t, cleanCopy+".moved", want)
		assertHolds(t, outside, map[string]string{"new/.env": "untouched"})
	}
}

func TestInterrupted(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.a", "a")

	cause := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())

	c := copierFor(t, repo)
	c.write = func(file *os.File, content []byte) (int, error) {
		cancel(cause)

		return file.Write(content)
	}

	// The second file is missing, which must not hide the interruption.
	files, err := c.copy(ctx, []string{".env.a", ".env.b"}, cleanCopy)
	if !errors.Is(err, cause) || files != nil {
		t.Errorf("Copy = %d files and error %v, want %v", len(files), err, cause)
	}
}
