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

	"github.com/AdamAkhlaq/womm/internal/lock"
)

const (
	folderMode = 0o700
	prefix     = "run-"
)

// ownName matches the names of womm's files. Another version of womm finds the runs of
// this one by them, so they must never change.
var ownName = regexp.MustCompile(`^` + prefix + `[A-Z2-7]{26}$`)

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

	path := filepath.Join(folder, prefix+rand.Text())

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

// settle removes the files of runs that left nothing running.
func settle(folder string) error {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return cannotUse(folder, err)
	}

	var inUse []string

	for _, entry := range entries {
		if !ownName.MatchString(entry.Name()) {
			continue
		}

		path := filepath.Join(folder, entry.Name())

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

	if len(inUse) > 0 {
		return &StillRunningError{Files: inUse, Processes: holders("/proc", inUse)}
	}

	return nil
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
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("the folder for womm's runs, %q, is not an absolute path. Give its full path and try again", folder)
	}

	if err := confirmFolder(filepath.Dir(folder)); err != nil {
		return err
	}

	if err := os.Mkdir(folder, folderMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return cannotUse(folder, err)
	}

	return confirmFolder(folder)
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
