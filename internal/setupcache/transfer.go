package setupcache

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
)

const (
	// Only the user may look into a folder or file while it is being filled.
	folderMode = 0o700
	fileMode   = 0o600
	// maxDepth bounds the open files that a copy needs, two for each level.
	maxDepth = 1000
)

var (
	errChanged = errors.New("another program changed it at that moment")
	errTooDeep = errors.New("there are too many folders inside each other")
)

// total is what a tree holds.
type total struct {
	Files, Links, Folders int
	Bytes                 int64
}

func (t *total) add(info fs.FileInfo) {
	switch mode := info.Mode(); {
	case mode.IsRegular():
		t.Files++
		t.Bytes += info.Size()
	case mode.IsDir():
		t.Folders++
	case mode.Type() == fs.ModeSymlink:
		t.Links++
	}
}

// transfer copies a tree from one open folder into another. It follows no link in
// either, and never replaces what is there.
type transfer struct {
	// choice is nil when everything is copied.
	choice *choice

	total total
	// skipped lists the named pipes, sockets and devices that were selected.
	skipped []string
	// at is the path that is being worked on. After an error, it is the culprit.
	at string

	// The rest is replaced in tests.

	copyContent func(to, from *os.File) (int64, error)
	maxDepth    int
	// reached is called at each point where a test may stop womm, or do what
	// another program could do at that moment.
	reached func(point string)
}

func newTransfer(choice *choice) *transfer {
	return &transfer{choice: choice, copyContent: copyContent, maxDepth: maxDepth, reached: func(string) {}}
}

// copyContent is the only place that copies what a file holds.
func copyContent(to, from *os.File) (int64, error) {
	return io.Copy(to, from)
}

// folder copies what is selected in a folder, whose path is below, and says whether
// that was anything. It stops between two entries when the context ends, and returns
// the cause. After an error, what was copied so far stays.
func (t *transfer) folder(ctx context.Context, from, to *os.Root, below string) (bool, error) {
	if strings.Count(below, "/") >= t.maxDepth {
		return false, errTooDeep
	}

	found := false

	err := t.each(ctx, from, below, func(name string, info fs.FileInfo) error {
		copied, err := t.entry(ctx, from, to, name, info)
		if copied && err == nil {
			found = true

			t.total.add(info)
			t.reached("entry copied")
		}

		return err
	})

	return found, err
}

// each calls visit for every entry of a folder, with its path in t.at.
func (t *transfer) each(ctx context.Context, folder *os.Root, below string, visit func(name string, info fs.FileInfo) error) error {
	names, err := list(folder)
	if err != nil {
		return err
	}

	for _, name := range names {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		t.at = path.Join(below, name)

		info, err := folder.Lstat(name)
		if err == nil {
			err = visit(name, info)
		}

		if err != nil {
			return err
		}
	}

	t.at = below

	return nil
}

func (t *transfer) entry(ctx context.Context, from, to *os.Root, name string, info fs.FileInfo) (bool, error) {
	// The repository of the clean copy itself, whatever the entries say.
	if t.at == ".git" {
		return false, nil
	}

	selected := t.choice == nil || t.choice.selects(t.at, info.IsDir())

	switch {
	case info.IsDir():
		if !selected && !t.choice.reaches(t.at) {
			return false, nil
		}

		return t.subfolder(ctx, from, to, name, info, selected)
	case !selected:
		return false, nil
	case info.Mode().IsRegular():
		return true, t.file(from, to, name, info)
	case info.Mode().Type() == fs.ModeSymlink:
		target, err := from.Readlink(name)
		if err == nil {
			err = to.Symlink(target, name)
		}

		return true, err
	default:
		t.skipped = append(t.skipped, t.at)

		return false, nil
	}
}

// subfolder copies a folder. One that is there already keeps its mode and time, and
// one that is only on the way to what is selected is made only when needed.
func (t *transfer) subfolder(ctx context.Context, from, to *os.Root, name string, info fs.FileInfo, selected bool) (bool, error) {
	source, err := t.open(from, name)
	if err != nil {
		return false, err
	}
	defer func() { _ = source.Close() }()

	makeErr := to.Mkdir(name, folderMode)
	if makeErr != nil && !errors.Is(makeErr, fs.ErrExist) {
		return false, makeErr
	}

	target, err := t.open(to, name)
	if err != nil {
		return false, err
	}
	defer func() { _ = target.Close() }()

	found, err := t.folder(ctx, source, target, t.at)

	switch {
	case err != nil:
		return false, err
	case makeErr != nil:
		return found || selected, nil
	case !found && !selected:
		return false, to.Remove(name)
	}

	// The mode comes last, because it may forbid the rest.
	return true, errors.Join(target.Chtimes(".", time.Time{}, info.ModTime()), target.Chmod(".", info.Mode().Perm()))
}

func (t *transfer) file(from, to *os.Root, name string, info fs.FileInfo) error {
	t.reached("file looked at")

	// If a named pipe has taken the place of the file, this does not wait for it.
	source, err := from.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()

	if opened, statErr := source.Stat(); statErr != nil || !os.SameFile(info, opened) {
		return errChanged
	}

	// This fails for anything that has the name already, a link included.
	target, err := to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}

	size, err := t.copyContent(target, source)
	if err == nil && size != info.Size() {
		err = errChanged
	}

	if err == nil {
		err = target.Chmod(info.Mode().Perm())
	}

	err = errors.Join(err, target.Close())
	if err != nil {
		return err
	}

	return to.Chtimes(name, time.Time{}, info.ModTime())
}

// open opens a folder in another, and nothing else: not a link to one either, even
// if that takes the folder's place at this moment.
func (t *transfer) open(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		return nil, syscall.ENOTDIR
	}

	t.reached("folder looked at")

	// The dot makes this fail, and not wait, for a named pipe.
	folder, err := parent.OpenRoot(name + "/.")
	if err != nil {
		return nil, err
	}

	if opened, statErr := folder.Stat("."); statErr != nil || !os.SameFile(info, opened) {
		_ = folder.Close()

		return nil, errChanged
	}

	return folder, nil
}

func list(folder *os.Root) ([]string, error) {
	handle, err := folder.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()

	return handle.Readdirnames(-1)
}
