// Package copyfiles copies the files listed under `copy` in womm.yml from the
// working folder into the clean copy. Git ignores these files, and they usually
// hold secrets.
package copyfiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	maxSize  = 10 << 20
	maxTotal = 50 << 20

	fileMode       = 0o600
	executableMode = 0o700
	folderMode     = 0o700
)

// File is a file that was copied.
type File struct {
	// Path is the entry in womm.yml.
	Path string
	// Content is exactly what was written to the clean copy. It usually holds
	// secrets, so never print it, and let go of it once it has been used.
	Content []byte
	// Executable is true when the file's owner may run it. The clean copy's file
	// is the same.
	Executable bool
}

// Copy copies each entry from the repository's working folder to the same path
// in the clean copy, in order, and returns them in that order. It writes nothing
// to the project, never writes outside the clean copy and never replaces
// anything in it. It reads outside the working folder only where an entry is
// itself a link that leads there and that git ignores and does not track.
//
// It stops at the first problem. The files before that one stay in the clean
// copy, so the caller must remove the clean copy as a whole.
func Copy(ctx context.Context, repository *git.Repository, entries []string, cleanCopy string) ([]File, error) {
	return newCopier(repository).copy(ctx, entries, cleanCopy)
}

type copier struct {
	repository  *git.Repository
	project     *os.Root
	destination *os.Root
	// total is the size of the files read so far.
	total int

	// Tests replace these three.
	readlink func(root *os.Root, name string) (string, error)
	reader   func(source *os.File) io.Reader
	write    func(target *os.File, content []byte) (int, error)
}

func newCopier(repository *git.Repository) *copier {
	return &copier{
		repository: repository,
		readlink:   (*os.Root).Readlink,
		reader:     func(source *os.File) io.Reader { return source },
		write:      (*os.File).Write,
	}
}

func (c *copier) copy(ctx context.Context, entries []string, cleanCopy string) ([]File, error) {
	root := c.repository.Root

	// A bare repository has no root, and an empty path would mean the current
	// folder.
	if !filepath.IsAbs(root) || !filepath.IsAbs(cleanCopy) {
		return nil, fmt.Errorf("womm tried to copy files from %q to %q, which are not both absolute paths. This is a fault in womm, so please report it", root, cleanCopy)
	}

	var err error

	if c.project, err = os.OpenRoot(root); err != nil {
		return nil, fmt.Errorf("womm could not open the working folder: %w. Make sure that it exists and that you may read it, then try again", err)
	}
	defer c.project.Close() //nolint:errcheck // Nothing is written through it.

	if c.destination, err = os.OpenRoot(cleanCopy); err != nil {
		return nil, fmt.Errorf("womm could not open the clean copy: %w. Try again", err)
	}
	defer c.destination.Close() //nolint:errcheck // Each file is closed, and checked, on its own.

	files := make([]File, 0, len(entries))

	for i, entry := range entries {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("copying the `copy` files was stopped before it finished: %w", context.Cause(ctx))
		}

		if slices.Contains(entries[:i], entry) {
			return nil, fmt.Errorf("%q: %w", entry, ErrDuplicate)
		}

		file, err := c.read(ctx, entry)
		if err != nil {
			return nil, fmt.Errorf("%q in %q: %w", entry, root, err)
		}

		if err := c.put(file); err != nil {
			return nil, fmt.Errorf("%q in the clean copy: %w", entry, err)
		}

		files = append(files, *file)
	}

	return files, nil
}

// put writes a file to the clean copy, whole or not at all.
func (c *copier) put(file *File) error {
	if err := requireFolders(c.destination, file.Path, ErrBehindCommittedLink); err != nil {
		return err
	}

	if err := c.destination.MkdirAll(path.Dir(file.Path), folderMode); err != nil {
		return cannotWrite(err)
	}

	mode := fs.FileMode(fileMode)
	if file.Executable {
		mode = executableMode
	}

	target, err := c.destination.OpenFile(file.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if errors.Is(err, fs.ErrExist) {
		return ErrExists
	}

	if err != nil {
		return cannotWrite(err)
	}

	_, err = c.write(target, file.Content)
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return cannotWrite(errors.Join(err, c.destination.Remove(file.Path)))
	}

	return nil
}

// requireFolders refuses a path that leads through a symbolic link or a file. A
// folder that does not exist is left to the caller, which also says how to put a
// link right.
func requireFolders(root *os.Root, entry string, behindLink error) error {
	for _, folder := range folders(entry) {
		info, err := root.Lstat(folder)

		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return cannotRead(err)
		case info.Mode()&fs.ModeSymlink != 0:
			return fmt.Errorf("%q: %w", folder, behindLink)
		case !info.IsDir():
			return fmt.Errorf("%q: %w", folder, ErrNotFolder)
		}
	}

	return nil
}

// folders returns the folders above an entry, from the top.
func folders(entry string) []string {
	var above []string

	for i, character := range entry {
		if character == '/' {
			above = append(above, entry[:i])
		}
	}

	return above
}
