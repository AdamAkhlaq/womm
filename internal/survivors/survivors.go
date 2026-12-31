// Package survivors finds what a killed run of womm left running, before the next run
// in the same working folder makes its clean copy at the same path.
//
// Each run has a locked file of its own while it goes on, and hands it to the programs
// that it starts. The operating system keeps the lock for as long as one of them lives.
// The decision note on commands of a killed run says which programs lose the file.
//
// Nothing here stops a program or sends a signal.
package survivors

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/lock"
)

const (
	folderMode = 0o700
	prefix     = "run-"
)

// ownName matches the names of womm's files. Another version of womm finds the runs of
// this one by them, so they must never change.
var ownName = regexp.MustCompile(`^` + prefix + `[A-Z2-7]{26}$`)

// newName returns a name that ownName matches. Go may make its text longer one day.
func newName() string {
	return prefix + rand.Text()[:26]
}

// Run is a run that goes on, until End is called or this process and everything that was
// given its File have ended.
type Run struct {
	path    string
	lock    *lock.Lock
	file    *os.File
	once    sync.Once
	failure error
}

// Begin makes the file of a new run in the folder, which is storage.RunsPath, and makes
// the folder if it is missing. The caller holds the lock of the working folder until
// after End, and calls Begin before it starts anything that could write into the clean
// copy.
//
// If something that an earlier run started is still running, Begin makes no file and
// returns a *StillRunningError. The files of runs that left nothing are removed. After
// any other error too, there is no Run and womm must not go on.
func Begin(folder string) (*Run, error) {
	if err := makeFolder(folder); err != nil {
		return nil, err
	}

	if err := settle(folder); err != nil {
		return nil, err
	}

	path := filepath.Join(folder, newName())

	held, err := lock.Acquire(path)
	if err != nil {
		return nil, err
	}

	file, err := held.File()
	if err != nil {
		return nil, errors.Join(err, remove(path), held.Release())
	}

	return &Run{path: path, lock: held, file: file}, nil
}

// File is what the next run looks for. Give it to every program that could write into
// the clean copy, at a number that programs do not use for themselves. It is closed
// after End.
func (r *Run) File() *os.File {
	return r.file
}

// End says that the run left nothing behind that womm did not leave on purpose, so the
// next run has nothing to look for. Call it once the clean copy has been dealt with. Do
// not call it when womm could not stop something: the next run then finds that.
//
// An error is no more than a warning. Further calls do nothing and return the same.
func (r *Run) End() error {
	r.once.Do(func() {
		// Either of the first two is enough, and a program that keeps the file, such as
		// a daemon that a check started, does not matter after them.
		r.failure = errors.Join(remove(r.path), r.lock.Release(), r.file.Close())
	})

	return r.failure
}

// Look finds what Begin would, and makes, changes and removes nothing. It returns a
// *StillRunningError if something that an earlier run started is still running, and nil
// if there is nothing to be found, also when the folder is missing. Any other error means
// that womm could not look.
//
// The caller holds the lock of the working folder here too. Without it a run that goes
// on would look like one that was killed, and could not begin while Look has its file.
func Look(folder string) error {
	err := confirmAbove(folder)
	if err == nil {
		err = confirmFolder(folder)
	}

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	paths, err := files(folder)
	if err != nil {
		return err
	}

	var inUse []string

	for _, path := range paths {
		held, err := isHeld(path)
		if err != nil {
			return fmt.Errorf("womm could not see whether an earlier run left something running: %w. Make sure that %q is a file of yours, not a link, and try again", err, path)
		}

		if held {
			inUse = append(inUse, path)
		}
	}

	return stillRunning(inUse)
}

// isHeld says whether anybody has the lock on a file. A file that is gone has none.
func isHeld(path string) (bool, error) {
	// Without O_NONBLOCK, opening a named pipe would wait.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // The name is one of womm's own.
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}
	defer file.Close() //nolint:errcheck // It was only read.

	info, err := file.Stat()
	if err != nil {
		return false, err
	}

	if !info.Mode().IsRegular() {
		return false, errors.New("something else has the name of a run's file")
	}

	// A shared lock is refused as long as a run has its own, and two that look at the
	// same time do not find each other.
	err = flock(file, syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}

	if err != nil {
		return false, fmt.Errorf("the file could not be locked: %w", err)
	}

	// Closing alone would leave the lock to a program that is being started.
	return false, flock(file, syscall.LOCK_UN)
}

func flock(file *os.File, how int) error {
	for {
		if err := syscall.Flock(int(file.Fd()), how); !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// files returns the paths of the files of runs.
func files(folder string) ([]string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, cannotUse(folder, err)
	}

	var paths []string

	for _, entry := range entries {
		if ownName.MatchString(entry.Name()) {
			paths = append(paths, filepath.Join(folder, entry.Name()))
		}
	}

	return paths, nil
}

func stillRunning(inUse []string) error {
	if len(inUse) == 0 {
		return nil
	}

	return &StillRunningError{Files: inUse, Processes: holders("/proc", inUse)}
}

// settle removes the files of runs that left nothing running.
func settle(folder string) error {
	paths, err := files(folder)
	if err != nil {
		return err
	}

	var inUse []string

	for _, path := range paths {
		left, err := lock.Acquire(path)
		if _, held := errors.AsType[*lock.HeldError](err); held {
			inUse = append(inUse, path)

			continue
		}

		if err != nil {
			return err
		}

		if err := errors.Join(remove(path), left.Release()); err != nil {
			return err
		}
	}

	return stillRunning(inUse)
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("womm could not remove its file for a run that is over: %w. Make sure that its folder is yours and that you may change it. The next run tries again", err)
	}

	return nil
}

// makeFolder makes the folder, and refuses it or the one above it if it is a link,
// because womm removes files there.
func makeFolder(folder string) error {
	if err := confirmAbove(folder); err != nil {
		return err
	}

	if err := os.Mkdir(folder, folderMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return cannotUse(folder, err)
	}

	return confirmFolder(folder)
}

// confirmAbove checks all of the path but its last part.
func confirmAbove(folder string) error {
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("the folder for womm's runs, %q, is not an absolute path. Give its full path and try again", folder)
	}

	return confirmFolder(filepath.Dir(folder))
}

func confirmFolder(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return cannotUse(path, err)
	}

	if !info.IsDir() {
		return fmt.Errorf("%q: %w", path, ErrLinkedFolder)
	}

	return nil
}

func cannotUse(path string, err error) error {
	return fmt.Errorf("womm cannot use %q, where it notes which runs are going on: %w. Make sure that the folder is yours, that you may write there and that the disk is not full, then try again", path, err)
}
