package setupcache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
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
	partSize = 16 << 20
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
// either, and never replaces what is there. Its errors are failures, or the cause
// when the context ends.
type transfer struct {
	// choice is nil when everything is copied.
	choice *choice

	total total
	// skipped lists the named pipes, sockets and devices that were selected.
	skipped []string
	// at is the path that is being worked on.
	at string

	// onDevice is the device of the tree. Anything on another one is mounted there.
	onDevice any

	// The rest is replaced in tests.

	device      func(info fs.FileInfo) any
	copyContent func(ctx context.Context, to, from *os.File) (int64, error)
	readNames   func(folder *os.File) ([]string, error)
	setTime     func(handle *os.File, changed time.Time) error
	setMode     func(handle *os.File, mode fs.FileMode) error
	// flush is called for each file and folder that is complete, unless it is nil.
	flush func(handle *os.File) error
	// reached is called at each point where a test may stop womm, or do what
	// another program could do at that moment.
	reached func(point string)
}

func newTransfer(choice *choice) *transfer {
	return &transfer{
		choice: choice, device: device, copyContent: copyContent, setTime: setTime, setMode: (*os.File).Chmod,
		readNames: func(folder *os.File) ([]string, error) { return folder.Readdirnames(-1) },
		reached:   func(string) {},
	}
}

// copyContent is the only place that copies what a file holds. It stops between two
// parts of a large one when the context ends.
func copyContent(ctx context.Context, to, from *os.File) (size int64, err error) {
	for err == nil && ctx.Err() == nil {
		var part int64

		part, err = io.CopyN(to, from, partSize)
		size += part
	}

	if errors.Is(err, io.EOF) {
		err = nil
	}

	return size, err
}

// tree copies what is selected. It stops between two entries when the context ends.
// After an error, what was copied so far stays.
func (t *transfer) tree(ctx context.Context, from, to *os.Root) error {
	info, err := from.Stat(".")
	if err != nil {
		return t.reading(err)
	}

	t.onDevice = t.device(info)
	_, err = t.folder(ctx, from, to, "", info)

	return err
}

// folder copies what is selected in a folder, whose path is below, and says whether
// that was anything. info is what the folder was before it was opened.
func (t *transfer) folder(ctx context.Context, from, to *os.Root, below string, info fs.FileInfo) (bool, error) {
	if err := t.enter(below, info); err != nil {
		return false, err
	}

	found := false

	err := t.each(ctx, from, below, func(name string, info fs.FileInfo) error {
		// The repository of the clean copy itself, whatever the entries say.
		if t.at == ".git" {
			return nil
		}

		result, err := t.entry(ctx, from, to, name, info)
		if err != nil {
			return err
		}

		t.choice.account(t.at, info.IsDir(), result)

		if result == copied {
			found = true

			t.total.add(info)
			t.reached("entry copied")
		}

		return nil
	})
	if err != nil {
		return false, err
	}

	// What was added or removed since the folder was listed is not in the copy.
	if now, err := from.Stat("."); err != nil || !now.ModTime().Equal(info.ModTime()) {
		return false, t.reading(errChanged)
	}

	return found, nil
}

// enter refuses a folder that is too deep, or in which something is mounted.
func (t *transfer) enter(below string, info fs.FileInfo) error {
	switch {
	case strings.Count(below, "/") >= maxDepth:
		return t.reading(errTooDeep)
	case t.device(info) != t.onDevice:
		return t.reading(errMounted)
	default:
		return nil
	}
}

// each calls visit for every entry of a folder, with its path in t.at.
func (t *transfer) each(ctx context.Context, folder *os.Root, below string, visit func(name string, info fs.FileInfo) error) error {
	names, err := t.list(folder)
	if err != nil {
		return t.reading(err)
	}

	for _, name := range names {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		t.at = path.Join(below, name)

		info, err := folder.Lstat(name)
		if err != nil {
			return t.reading(err)
		}

		if err := visit(name, info); err != nil {
			return err
		}
	}

	t.at = below

	return nil
}

func (t *transfer) list(folder *os.Root) ([]string, error) {
	handle, err := folder.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()

	return t.readNames(handle)
}

func (t *transfer) entry(ctx context.Context, from, to *os.Root, name string, info fs.FileInfo) (outcome, error) {
	verdict := t.choice.judge(t.at, info.IsDir())

	switch {
	case info.IsDir() && (verdict == copied || t.choice.reaches(t.at)):
		return t.subfolder(ctx, from, to, name, info, verdict)
	case verdict != copied:
		return verdict, nil
	case info.Mode().IsRegular():
		return copied, t.file(ctx, from, to, name, info)
	case info.Mode().Type() == fs.ModeSymlink:
		target, err := from.Readlink(name)
		if err != nil {
			return copied, t.reading(err)
		}

		return copied, t.writing(to.Symlink(target, name))
	default:
		t.skipped = append(t.skipped, t.at)

		return special, nil
	}
}

// subfolder copies a folder. One that is there already gets neither its mode nor its
// time from this one. One that is only on the way to what is selected is made only
// when something in it was copied.
func (t *transfer) subfolder(ctx context.Context, from, to *os.Root, name string, info fs.FileInfo, verdict outcome) (outcome, error) {
	source, err := t.open(from, name)
	if err != nil {
		return verdict, t.reading(err)
	}
	defer func() { _ = source.Close() }()

	makeErr := to.Mkdir(name, folderMode)
	if makeErr != nil && !errors.Is(makeErr, fs.ErrExist) {
		return verdict, t.writing(makeErr)
	}

	target, err := t.open(to, name)
	if err != nil {
		return verdict, t.writing(err)
	}
	defer func() { _ = target.Close() }()

	found, err := t.folder(ctx, source, target, t.at, info)

	switch {
	case err != nil:
		return verdict, err
	case !found && verdict == notSelected:
		return verdict, t.writing(to.Remove(name))
	case !found && !t.choice.keeps(t.at):
		return projectOwned, t.writing(to.Remove(name))
	case makeErr != nil:
		return copied, nil
	}

	handle, err := target.Open(".")
	if err != nil {
		return copied, t.writing(err)
	}
	defer func() { _ = handle.Close() }()

	return copied, t.writing(t.settle(handle, to, name, info))
}

func (t *transfer) file(ctx context.Context, from, to *os.Root, name string, info fs.FileInfo) error {
	t.reached("file looked at")

	source, err := openFile(from, name, info)
	if err != nil {
		return t.reading(err)
	}
	defer func() { _ = source.Close() }()

	// This fails for anything that has the name already, a link included.
	target, err := to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return t.writing(err)
	}

	size, err := t.copyContent(ctx, target, source)

	now, statErr := source.Stat()

	switch {
	case ctx.Err() != nil:
		err = context.Cause(ctx)
	case err != nil:
		err = t.copying(err)
	case statErr != nil || size != info.Size() || now.Size() != size || !now.ModTime().Equal(info.ModTime()):
		err = t.reading(errChanged)
	default:
		err = t.writing(t.settle(target, to, name, info))
	}

	if closeErr := target.Close(); err == nil {
		err = t.writing(closeErr)
	}

	return err
}

// settle makes sure that what was written still has its name, and gives it its time
// and mode. The name comes first, because on macOS nothing leads to a file without
// one. The mode comes last, because it may forbid the rest.
func (t *transfer) settle(handle *os.File, parent *os.Root, name string, info fs.FileInfo) error {
	written, err := handle.Stat()
	if err != nil {
		return err
	}

	if named, err := parent.Lstat(name); err != nil || !os.SameFile(named, written) {
		return errChanged
	}

	if err := t.setTime(handle, info.ModTime()); err != nil {
		return err
	}

	if err := t.setMode(handle, info.Mode().Perm()); err != nil || t.flush == nil {
		return err
	}

	return t.flush(handle)
}

// setTime goes by the open handle and not by a name, which could lead to a hard link
// to another file by now. Go has no such call, but both systems have a path that
// leads to what is open.
func setTime(handle *os.File, changed time.Time) error {
	place := fmt.Sprintf("/proc/self/fd/%d", handle.Fd())

	if runtime.GOOS == "darwin" {
		info, err := handle.Stat()
		if err != nil {
			return err
		}

		// While it is open, no other file can get its number.
		place = fmt.Sprintf("/.vol/%d/%d", system(info).Dev, system(info).Ino)
	}

	if err := os.Chtimes(place, time.Time{}, changed); err != nil {
		return fmt.Errorf("its time could not be set through %s: %w", place, reason(err))
	}

	return nil
}

func device(info fs.FileInfo) any {
	return system(info).Dev
}

func system(info fs.FileInfo) *syscall.Stat_t {
	return info.Sys().(*syscall.Stat_t) //nolint:errcheck,forcetypeassert // Always so on Linux and macOS.
}

// openFile opens the file that info describes, and nothing else.
func openFile(parent *os.Root, name string, info fs.FileInfo) (*os.File, error) {
	// If a named pipe has taken the place of the file, this does not wait for it.
	file, err := parent.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}

	if opened, statErr := file.Stat(); statErr != nil || !os.SameFile(info, opened) {
		_ = file.Close()

		return nil, errChanged
	}

	return file, nil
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
