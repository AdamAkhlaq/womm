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

const maxLinks = 40

// openSource opens a file to read it, with os.OpenFile or the same of a root.
func openSource(open func(name string, flag int, mode fs.FileMode) (*os.File, error), name string) (*os.File, error) {
	// Without O_NONBLOCK, opening a named pipe would wait for a writer.
	return open(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// read reads the file of one entry. Everything inside the working folder is
// reached through c.project, which no link can leave. The only link that is
// followed out is the entry itself, once git has said that it is not the
// repository's.
func (c *copier) read(ctx context.Context, entry string) (*File, error) {
	first, _, _ := strings.Cut(entry, "/")
	if !filepath.IsLocal(entry) || path.Clean(entry) != entry || entry == "." || strings.EqualFold(first, ".git") || strings.Contains(entry, "\x00") {
		return nil, ErrPath
	}

	if err := requireFolders(c.project, entry, ErrBehindLink); err != nil {
		return nil, err
	}

	info, err := c.project.Lstat(entry)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, ErrMissing
	case err != nil:
		return nil, cannotRead(err)
	case info.Mode()&fs.ModeSymlink != 0:
		return c.readLink(ctx, entry)
	case !info.Mode().IsRegular():
		return nil, ErrNotRegularFile
	}

	if err := c.requireIgnored(ctx, entry); err != nil {
		return nil, err
	}

	return c.readFile(entry, func() (*os.File, error) { return openSource(c.project.OpenFile, entry) })
}

// readLink reads the file that an entry links to. It asks git about the link
// between two looks at it, and follows only the target it saw both times.
//
// Git may change the working folder meanwhile, and writes the files before the
// index. So a link that it has just brought still counts as untracked, and one that
// it has just written again is no longer the same file. But git holds index.lock
// from before the first file until the new index is in place. Whatever it did
// between opening the index here and looking for the lock therefore shows, as the
// lock or as another index. So everything else has to happen between those two,
// and the index is compared last.
func (c *copier) readLink(ctx context.Context, entry string) (*File, error) {
	index, err := openIndex(c.repository.GitDir)
	if err != nil {
		return nil, err
	}
	defer index.close()

	target, err := c.readlink(c.project, entry)
	if err != nil {
		return nil, ErrChanged
	}

	if err := c.requireOwnLink(ctx, entry); err != nil {
		return nil, err
	}

	if err := c.requireIgnored(ctx, entry); err != nil {
		return nil, err
	}

	if again, err := c.readlink(c.project, entry); err != nil || again != target {
		return nil, ErrChanged
	}

	lock := filepath.Join(c.repository.GitDir, "index.lock")
	if _, err := os.Lstat(lock); !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%q: %w", lock, ErrIndexLocked)
	}

	if !index.isCurrent() {
		return nil, ErrChanged
	}

	return c.readFile(entry, func() (*os.File, error) { return c.openTarget(entry, target) })
}

// index is git's index as it was at one moment.
type index struct {
	path string
	// file is nil when there was no index. It stays open, because a file number
	// can be used again once nothing refers to the file.
	file *os.File
	info fs.FileInfo
}

func openIndex(gitDir string) (*index, error) {
	name := filepath.Join(gitDir, "index")

	file, err := openSource(os.OpenFile, name)
	if errors.Is(err, fs.ErrNotExist) {
		return &index{path: name}, nil
	}

	if err != nil {
		return nil, cannotReadIndex(err)
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()

		return nil, cannotReadIndex(err)
	}

	return &index{path: name, file: file, info: info}, nil
}

func (i *index) isCurrent() bool {
	now, err := os.Stat(i.path)
	if err != nil || i.file == nil {
		return i.file == nil && errors.Is(err, fs.ErrNotExist)
	}

	return os.SameFile(now, i.info) && now.ModTime().Equal(i.info.ModTime()) && now.Size() == i.info.Size()
}

func (i *index) close() {
	if i.file != nil {
		_ = i.file.Close()
	}
}

func (c *copier) readFile(entry string, open func() (*os.File, error)) (*File, error) {
	source, err := open()

	switch {
	case errors.Is(err, fs.ErrNotExist):
		// A link is still there although its target is not.
		if _, gone := c.project.Lstat(entry); gone != nil {
			return nil, ErrMissing
		}

		return nil, ErrDanglingLink
	case err != nil && errors.Is(err, escapeError(c.project)):
		return nil, ErrLeavesProject
	case err != nil:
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
	content, err := io.ReadAll(io.LimitReader(c.reader(source), maxSize+1))
	if err != nil {
		return nil, cannotRead(err)
	}

	if len(content) > maxSize {
		return nil, ErrTooLarge
	}

	if c.total += len(content); c.total > maxTotal {
		return nil, ErrTotalTooLarge
	}

	return &File{Path: entry, Content: content, Executable: info.Mode()&0o100 != 0}, nil
}

// escapeError returns the error of a root for a path that leaves it, which the
// standard library does not export.
func escapeError(root *os.Root) error {
	_, err := root.Lstat("..")
	if failure, ok := errors.AsType[*fs.PathError](err); ok {
		return failure.Err
	}

	return err
}

// openTarget opens what the entry's own link points to.
func (c *copier) openTarget(entry, target string) (*os.File, error) {
	if filepath.IsAbs(target) {
		return c.openOutside(target)
	}

	if name := path.Join(path.Dir(entry), target); !filepath.IsLocal(name) {
		return c.openOutside(filepath.Join(c.repository.Root, name))
	}

	// Not cleaned, because `a/..` need not lead back when `a` is a link.
	return openSource(c.project.OpenFile, path.Dir(entry)+"/"+target)
}

// openOutside opens an absolute path. It follows the links on the way one by one,
// and when they lead into the working folder, leaves the rest to c.project. A
// comparison of paths would not notice that: a folder can have other names.
func (c *copier) openOutside(target string) (*os.File, error) {
	project, err := c.project.Stat(".")
	if err != nil {
		return nil, err
	}

	at, rest, links := "/", strings.Split(target, "/"), 0

	for {
		info, err := os.Lstat(at)
		if err != nil {
			return nil, err
		}

		if info.Mode()&fs.ModeSymlink != 0 {
			links++
			if links > maxLinks {
				return nil, syscall.ELOOP
			}

			next, err := os.Readlink(at)
			if err != nil {
				return nil, err
			}

			at = filepath.Dir(at)
			if filepath.IsAbs(next) {
				at = "/"
			}

			rest = append(strings.Split(next, "/"), rest...)

			continue
		}

		if os.SameFile(info, project) {
			return openSource(c.project.OpenFile, "./"+strings.Join(rest, "/"))
		}

		if len(rest) == 0 {
			// The developer's own link leads here, and not through the working folder.
			return openSource(os.OpenFile, at)
		}

		// Nothing in `at` is a link, so `..` is the folder above.
		at, rest = filepath.Join(at, rest[0]), rest[1:]
	}
}

// requireOwnLink refuses a link that is one of the links git tracks, whatever name
// git has for it. The file system decides which names are the same: macOS ignores
// capitals and Unicode forms in most scripts, and git only some of them.
func (c *copier) requireOwnLink(ctx context.Context, entry string) error {
	link, err := c.project.Lstat(entry)
	if err != nil {
		return ErrChanged
	}

	records, err := c.git(ctx, "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}

	for record := range strings.SplitSeq(string(records), "\x00") {
		_, name, _ := strings.Cut(record, "\t")
		if !strings.HasPrefix(record, "120000 ") {
			continue
		}

		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		// A tracked link that is not there is not this one.
		if tracked, err := c.project.Lstat(name); err == nil && os.SameFile(tracked, link) {
			return fmt.Errorf("%q: %w", name, ErrTracked)
		}
	}

	return nil
}

// requireIgnored asks whether git ignores an entry and does not track it.
// Check-ignore alone does not say: for a tracked file it treats `*` in the entry
// as a pattern.
func (c *copier) requireIgnored(ctx context.Context, entry string) error {
	if err := c.requireOwnRepository(ctx, entry); err != nil {
		return err
	}

	// On macOS git changes accented letters in its arguments to their composed
	// form unless told not to. The index can hold either form.
	for _, composed := range []string{"false", "true"} {
		tracked, err := c.git(ctx, "-c", "core.precomposeunicode="+composed, "ls-files", "-z", "--", anyCase(entry))
		if err != nil {
			return err
		}

		if len(tracked) > 0 {
			return ErrTracked
		}
	}

	// The ./ keeps git from reading a colon at the start as one of its options.
	_, err := c.git(ctx, "check-ignore", "--quiet", "--no-index", "--", "./"+entry)
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == 1 {
		return ErrNotIgnored
	}

	return err
}

// requireOwnRepository refuses an entry in a submodule or another repository. The
// questions to this repository would say nothing about a link tracked there.
func (c *copier) requireOwnRepository(ctx context.Context, entry string) error {
	above := folders(entry)
	if len(above) == 0 {
		return nil
	}

	for _, folder := range above {
		if _, err := c.project.Lstat(folder + "/.git"); err == nil {
			return ErrOtherRepository
		} else if !errors.Is(err, fs.ErrNotExist) {
			return cannotRead(err)
		}
	}

	// A submodule that was never fetched has no .git.
	records, err := c.git(ctx, "ls-files", "--stage", "-z", "--", anyCase(above[0]))
	if err != nil {
		return err
	}

	for record := range strings.SplitSeq(string(records), "\x00") {
		_, name, _ := strings.Cut(record, "\t")
		if strings.HasPrefix(record, "160000 ") && slices.ContainsFunc(above, func(folder string) bool { return strings.EqualFold(folder, name) }) {
			return ErrOtherRepository
		}
	}

	return nil
}

// anyCase names a path to git as it is, except that capitals do not count.
func anyCase(entry string) string {
	return ":(icase,literal)" + entry
}

func (c *copier) git(ctx context.Context, args ...string) ([]byte, error) {
	return c.repository.Run(ctx, &git.Command{Args: args})
}
