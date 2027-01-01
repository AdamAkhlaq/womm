package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/mounts"
)

// unfinishedFile matches the end of the names that WriteFile uses, after the id.
var unfinishedFile = regexp.MustCompile(`^\.\d+$`)

var (
	errOtherDisk = errors.New("it is on another disk than the folder that it is in")
	errNoFolder  = errors.New("it is a link, or no folder. womm follows no link when it removes files, and left this alone")
	errReplaced  = errors.New("another program replaced it at that moment")
	errNotAFile  = errors.New("it has the name of a file that womm was writing, but it is something else, so womm left it alone")
)

// Belongings is what womm keeps for one working folder, for whoever removes it. Unlike
// Storage it needs no project. Nothing in it uses a path of the Listing: each folder is
// opened from womm's own, one step at a time, and no link is followed.
//
// The caller holds the lock at LockPath for everything else here.
type Belongings struct {
	root string
	id   string
	// mounted is mounts.Points.
	mounted func() ([]string, error)
	// reached is as for list, and is called before each unfinished file too.
	reached func(path string)
}

// Belongings returns those of the working folder with an ID of this Listing.
func (l *Listing) Belongings(id string) (*Belongings, error) {
	if !folderName.MatchString("/" + id) {
		return nil, fmt.Errorf("womm tried to use %q as the id of a working folder. This is a fault in womm, so please report it", id)
	}

	return &Belongings{root: l.Root, id: id, mounted: mounts.Points, reached: func(string) {}}, nil
}

// LockPath is as in Storage, but makes nothing. The error is fs.ErrNotExist if there is no
// lock file, or no folder for one. A run makes one before anything else and womm never
// removes it, so nothing says then that womm made what has this id.
func (b *Belongings) LockPath() (string, error) {
	path := filepath.Join(b.root, "locks", b.id)
	if err := b.checkMounts(path); err != nil {
		return "", err
	}

	locks, _, err := b.open("locks")
	if err != nil {
		return "", err
	}

	defer func() { _ = locks.Close() }()

	info, err := locks.Lstat(b.id)
	if err != nil {
		return "", cannotUse(path, err)
	}

	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("womm removed nothing of the working folder %q: %q has the name of a lock file, but it is something else. Look at what is there and move it away, then try again", b.id, path)
	}

	return path, nil
}

// RunsPath is as in Storage, but makes nothing.
func (b *Belongings) RunsPath() string { return filepath.Join(b.root, "runs", b.id) }

// OpenCopies opens the folder of all clean copies, and returns the path of this one in it.
// The error is fs.ErrNotExist if there is no such folder, as for the next two.
func (b *Belongings) OpenCopies() (copies *os.Root, path string, err error) {
	path = filepath.Join(b.root, "copies", b.id)

	err = b.checkMounts(path)
	if err != nil {
		return nil, path, err
	}

	copies, _, err = b.open("copies")

	return copies, path, err
}

// OpenSetupCaches opens the folder of the setup caches, and returns its path.
func (b *Belongings) OpenSetupCaches() (caches *os.Root, path string, err error) {
	return b.openAlone(version, "folders", b.id, "setup")
}

// OpenLogs opens the folder of the logs, and returns its path.
func (b *Belongings) OpenLogs() (logs *os.Root, path string, err error) {
	return b.openAlone(version, "folders", b.id, "logs")
}

// RemoveEmpty removes the folder of the setup caches or of the logs if nothing is in it. It
// returns the path if the folder stays because something is.
func (b *Belongings) RemoveEmpty(kind Kind) (stays string, err error) {
	name := "logs"
	if kind == SetupCaches {
		name = "setup"
	}

	return b.removeEmpty(name, version, "folders", b.id)
}

// RemoveEmptyFolder removes the folder that held those two, if nothing is left in it.
func (b *Belongings) RemoveEmptyFolder() error {
	_, err := b.removeEmpty(b.id, version, "folders")

	return err
}

func (b *Belongings) removeEmpty(name string, within ...string) (stays string, err error) {
	above, path, err := b.open(within...)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", err
	}

	defer func() { _ = above.Close() }()

	path = filepath.Join(path, name)

	info, err := above.Lstat(name)
	if err == nil && !info.IsDir() {
		err = errNoFolder
	}

	if err == nil {
		err = above.Remove(name)
	}

	switch {
	case errors.Is(err, fs.ErrExist):
		return path, nil
	case err == nil, errors.Is(err, fs.ErrNotExist):
		return "", nil
	default:
		return "", cannotRemove(path, err)
	}
}

// RemoveUnfinished removes the files that a killed run was writing with WriteFile.
func (b *Belongings) RemoveUnfinished(ctx context.Context) error {
	folder, path, err := b.openAlone("tmp")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	defer func() { _ = folder.Close() }()

	return b.removeUnfinished(ctx, folder, path)
}

func (b *Belongings) removeUnfinished(ctx context.Context, folder *os.Root, path string) error {
	names, err := namesIn(folder)

	failed := []error{err}
	if err != nil {
		failed = []error{cannotRemove(path, err)}
	}

	for _, name := range names {
		// No id holds a dot, so one that only begins like this one does not match.
		if rest, found := strings.CutPrefix(name, b.id); !found || !unfinishedFile.MatchString(rest) {
			continue
		}

		if ctx.Err() != nil {
			return fmt.Errorf("womm was stopped before it had removed every file in %q that a killed run left: %w. Try again to remove the rest", path, context.Cause(ctx))
		}

		b.reached(filepath.Join("tmp", name))

		if left, err := RemoveFile(folder, name); err != nil {
			failed = append(failed, cannotRemove(filepath.Join(path, name), err))
		} else if left {
			failed = append(failed, cannotRemove(filepath.Join(path, name), errNotAFile))
		}
	}

	return errors.Join(failed...)
}

// openAlone opens a folder if nothing is mounted in it or above it.
func (b *Belongings) openAlone(names ...string) (*os.Root, string, error) {
	path := filepath.Join(b.root, filepath.Join(names...))
	if err := b.checkMounts(path); err != nil {
		return nil, path, err
	}

	return b.open(names...)
}

// checkMounts returns an error if something is mounted at a path, in it, or between womm's
// own folder and it. womm's own folder may be a mount.
func (b *Belongings) checkMounts(path string) error {
	points, err := b.mounted()
	if err != nil {
		// A list that is missing must not look like a folder that is.
		return fmt.Errorf("womm removed nothing in %q: %s", path, err.Error())
	}

	for _, point := range points {
		if point != b.root && isWithin(point, b.root) && (isWithin(point, path) || isWithin(path, point)) {
			return fmt.Errorf("womm removed nothing in %q: something is mounted at %q. Unmount it, then try again", path, point)
		}
	}

	return nil
}

// isWithin is also true for the folder itself.
func isWithin(path, folder string) bool {
	return path == folder || strings.HasPrefix(path, folder+"/")
}

// open returns the path also after an error.
func (b *Belongings) open(names ...string) (*os.Root, string, error) {
	path := b.root

	folder, _, err := openPrivate(path, b.reached)
	if errors.Is(err, fs.ErrNotExist) {
		err = cannotRemove(path, errReplaced)
	} else if err == nil && folder == nil {
		err = fs.ErrNotExist
	}

	for _, name := range names {
		if err != nil {
			break
		}

		above := folder
		path = filepath.Join(path, name)
		folder, err = OpenFolder(above, name)
		_ = above.Close()

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			err = cannotRemove(path, err)
		}
	}

	return folder, path, err
}

// OpenFolder opens a folder in another one, and nothing else that has its name, such as a
// link. The error is fs.ErrNotExist only if nothing has it.
func OpenFolder(parent *os.Root, name string) (*os.Root, error) {
	return openFolder(parent, name, func() {})
}

// openFolder calls reached between looking at the folder and opening it.
func openFolder(parent *os.Root, name string, reached func()) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		return nil, errNoFolder
	}

	above, err := parent.Stat(".")
	if err != nil {
		return nil, err
	}

	if system(above).Dev != system(info).Dev {
		return nil, errOtherDisk
	}

	reached()

	folder, err := enter(parent, name, info)
	if errors.Is(err, fs.ErrNotExist) {
		if _, lookErr := parent.Lstat(name); lookErr == nil {
			return nil, errReplaced
		}
	}

	return folder, err
}

// RemoveFile removes a regular file. It leaves anything else that has its name, and says so.
// A file that is gone already is no error.
func RemoveFile(folder *os.Root, name string) (left bool, err error) {
	info, err := folder.Lstat(name)
	if err == nil && !info.Mode().IsRegular() {
		return true, nil
	}

	if err == nil {
		err = folder.Remove(name)
	}

	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}

	return false, err
}

func cannotRemove(path string, err error) error {
	return fmt.Errorf("womm could not remove %q, or what it holds: %w. Look at what is there. Make sure that nothing is mounted there and that it is yours to change, then try again, or remove it by hand", path, err)
}
