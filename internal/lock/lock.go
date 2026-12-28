// Package lock takes exclusive locks on files. The operating system holds each
// lock, so it ends with the process that took it, however that process ends.
//
// A lock file is never deleted, by this package or by its callers. Two processes
// could otherwise each hold a lock on a different file with the same path.
package lock

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"syscall"
)

// Lock is a lock that this process holds until it calls Release or ends. It
// stays held even if the caller loses its last reference to the Lock.
type Lock struct {
	path string
	// fd is a bare descriptor because the garbage collector closes an os.File
	// that nothing refers to, which would end the lock in the middle of a run.
	fd      int
	once    sync.Once
	failure error
}

// Acquire locks the file at an absolute path without waiting. It makes the file
// if there is none, but not its folder, and never changes what a file holds.
//
// If the lock is held already, by another process or by this one, the error is a
// *HeldError. After any other error too, the lock was not acquired.
func Acquire(path string) (*Lock, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("the lock file's path %q is not absolute. Give its full path and try again", path)
	}

	fd, err := open(path)
	if err != nil {
		return nil, err
	}

	if err := take(fd, path); err != nil {
		_ = syscall.Close(fd)

		return nil, err
	}

	return &Lock{path: path, fd: fd}, nil
}

// Release ends the lock and leaves its file in place. Further calls do nothing
// and return the same result as the first.
//
// If it fails, the lock may stay held until this process ends, and ends then.
func (l *Lock) Release() error {
	l.once.Do(func() {
		// Closing is not enough on its own. A process that is being started has a
		// copy of the descriptor for a moment, and the lock lasts as long as any
		// copy does unless it is ended explicitly.
		err := errors.Join(flock(l.fd, syscall.LOCK_UN), syscall.Close(l.fd))
		if err != nil {
			l.failure = fmt.Errorf("the lock file %s could not be released: %w. The lock ends when this womm process does, so wait for that before starting another run", l.path, err)
		}
	})

	return l.failure
}

func open(path string) (int, error) {
	// O_RDWR is needed because NFS refuses an exclusive lock on a file that is
	// open only for reading.
	const flags = syscall.O_RDWR | syscall.O_CREAT | syscall.O_CLOEXEC | syscall.O_NOFOLLOW

	var fd int

	err := uninterrupted(func() (err error) {
		fd, err = syscall.Open(path, flags, 0o600)

		return err
	})
	if err != nil {
		return -1, fmt.Errorf("the lock file %s could not be opened: %w. %s", path, err, adviceOnOpening(err))
	}

	var stat syscall.Stat_t

	err = uninterrupted(func() error { return syscall.Fstat(fd, &stat) })
	if err != nil {
		_ = syscall.Close(fd)

		return -1, fmt.Errorf("the lock file %s could not be examined: %w. Check the disk that holds it and try again", path, err)
	}

	if stat.Mode&syscall.S_IFMT != syscall.S_IFREG {
		_ = syscall.Close(fd)

		return -1, fmt.Errorf("the lock file %s is not a regular file. Remove what is there and try again", path)
	}

	return fd, nil
}

func take(fd int, path string) error {
	err := flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)

	switch {
	case err == nil:
		return nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return &HeldError{Path: path}
	default:
		return fmt.Errorf("the file %s could not be locked: %w. Check that its file system supports file locks, as a local disk does, and try again", path, err)
	}
}

func flock(fd, how int) error {
	return uninterrupted(func() error { return syscall.Flock(fd, how) })
}

// uninterrupted repeats a system call that a signal cut short.
func uninterrupted(call func() error) error {
	for {
		if err := call(); !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
