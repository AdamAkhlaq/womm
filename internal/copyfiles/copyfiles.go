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
	"strings"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	maxSize = 10 << 20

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
// anything in it.
//
// It stops at the first problem. The files before that one stay in the clean
// copy, so the caller must remove the clean copy as a whole.
func Copy(ctx context.Context, repository *git.Repository, entries []string, cleanCopy string) ([]File, error) {
	return copyWith(ctx, repository, entries, cleanCopy, (*os.File).Write)
}

type writeFunc func(*os.File, []byte) (int, error)

func copyWith(ctx context.Context, repository *git.Repository, entries []string, cleanCopy string, write writeFunc) ([]File, error) {
	// A bare repository has no root, and an empty path would mean the current
	// folder.
	if !filepath.IsAbs(repository.Root) || !filepath.IsAbs(cleanCopy) {
		return nil, fmt.Errorf("womm tried to copy files from %q to %q, which are not both absolute paths. This is a fault in womm, so please report it", repository.Root, cleanCopy)
	}

	project, err := os.OpenRoot(repository.Root)
	if err != nil {
		return nil, fmt.Errorf("womm could not open the working folder: %w. Make sure that it exists and that you may read it, then try again", err)
	}
	defer project.Close() //nolint:errcheck // Nothing is written through it.

	destination, err := os.OpenRoot(cleanCopy)
	if err != nil {
		return nil, fmt.Errorf("womm could not open the clean copy: %w. Try again", err)
	}
	defer destination.Close() //nolint:errcheck // Each file is closed, and checked, on its own.

	files := make([]File, 0, len(entries))

	for i, entry := range entries {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("copying the `copy` files was stopped before it finished: %w", context.Cause(ctx))
		}

		if slices.Contains(entries[:i], entry) {
			return nil, fmt.Errorf("%q: %w", entry, ErrDuplicate)
		}

		file, err := read(ctx, repository, project, entry)
		if err != nil {
			return nil, fmt.Errorf("%q in %q: %w", entry, repository.Root, err)
		}

		if err := put(destination, file, write); err != nil {
			return nil, fmt.Errorf("%q in the clean copy: %w", entry, err)
		}

		files = append(files, *file)
	}

	return files, nil
}

func read(ctx context.Context, repository *git.Repository, project *os.Root, entry string) (*File, error) {
	first, _, _ := strings.Cut(entry, "/")
	if !filepath.IsLocal(entry) || path.Clean(entry) != entry || entry == "." || strings.EqualFold(first, ".git") {
		return nil, ErrPath
	}

	if err := requireFolders(project, entry); err != nil {
		return nil, err
	}

	info, err := project.Lstat(entry)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, ErrMissing
	case err != nil:
		return nil, cannotRead(err)
	case info.Mode()&fs.ModeSymlink != 0:
		if err := requireExactName(project, entry); err != nil {
			return nil, err
		}
	case !info.Mode().IsRegular():
		return nil, ErrNotRegularFile
	}

	// This comes before opening the file. A link that git tracks could lead
	// anywhere, but one that it ignores was made on this machine.
	if err := requireIgnored(ctx, repository, entry); err != nil {
		return nil, err
	}

	return readFile(filepath.Join(repository.Root, entry), entry)
}

func readFile(full, entry string) (*File, error) {
	// Without O_NONBLOCK, opening a named pipe would wait for a writer.
	source, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // The entry is a clean path inside the project, and only its last part may be a link.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrDanglingLink
	}

	if err != nil {
		return nil, cannotRead(err)
	}
	defer source.Close() //nolint:errcheck // It is only read.

	info, err := source.Stat()
	if err != nil {
		return nil, cannotRead(err)
	}

	if !info.Mode().IsRegular() {
		return nil, ErrNotRegularFile
	}

	// The size is not trusted, because the file may grow while it is read.
	content, err := io.ReadAll(io.LimitReader(source, maxSize+1))
	if err != nil {
		return nil, cannotRead(err)
	}

	if len(content) > maxSize {
		return nil, ErrTooLarge
	}

	return &File{Path: entry, Content: content, Executable: info.Mode()&0o100 != 0}, nil
}

// requireFolders refuses a path that leads through a symbolic link or a file. A
// folder that does not exist is left to the caller.
func requireFolders(root *os.Root, entry string) error {
	for i, character := range entry {
		if character != '/' {
			continue
		}

		info, err := root.Lstat(entry[:i])

		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return cannotRead(err)
		case info.Mode()&fs.ModeSymlink != 0:
			return fmt.Errorf("%q: %w", entry[:i], ErrBehindLink)
		case !info.IsDir():
			return fmt.Errorf("%q: %w", entry[:i], ErrNotFolder)
		}
	}

	return nil
}

// requireExactName refuses a link that the file system found under another
// spelling. Git compares names exactly, so it could call the entry ignored while
// the link itself is tracked.
func requireExactName(root *os.Root, entry string) error {
	folder, err := root.Open(path.Dir(entry))
	if err != nil {
		return cannotRead(err)
	}
	defer folder.Close() //nolint:errcheck // It is only read.

	names, err := folder.Readdirnames(-1)
	if err != nil {
		return cannotRead(err)
	}

	if !slices.Contains(names, path.Base(entry)) {
		return ErrOtherName
	}

	return nil
}

// requireIgnored asks git two questions, because the answer that check-ignore
// gives for a tracked file treats `*` in the entry as a pattern.
func requireIgnored(ctx context.Context, repository *git.Repository, entry string) error {
	tracked, err := repository.Run(ctx, &git.Command{Args: []string{"--literal-pathspecs", "ls-files", "-z", "--", entry}})
	if err != nil {
		return err
	}

	if len(tracked) > 0 {
		return ErrTracked
	}

	// The ./ keeps git from reading a colon at the start as one of its options.
	_, err = repository.Run(ctx, &git.Command{Args: []string{"check-ignore", "--quiet", "--no-index", "--", "./" + entry}})
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == 1 {
		return ErrNotIgnored
	}

	return err
}

// put writes a file to the clean copy, whole or not at all.
func put(destination *os.Root, file *File, write writeFunc) error {
	if err := requireFolders(destination, file.Path); err != nil {
		return err
	}

	if err := destination.MkdirAll(path.Dir(file.Path), folderMode); err != nil {
		return cannotWrite(err)
	}

	mode := fs.FileMode(fileMode)
	if file.Executable {
		mode = executableMode
	}

	target, err := destination.OpenFile(file.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if errors.Is(err, fs.ErrExist) {
		return ErrExists
	}

	if err != nil {
		return cannotWrite(err)
	}

	_, err = write(target, file.Content)
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return cannotWrite(errors.Join(err, destination.Remove(file.Path)))
	}

	return nil
}

func cannotRead(err error) error {
	return fmt.Errorf("womm could not read this `copy` file: %w. Make sure that you may read it and the folders above it, then try again", err)
}

func cannotWrite(err error) error {
	return fmt.Errorf("womm could not write this `copy` file: %w. Make sure that the disk is not full, then try again", err)
}
