// Package lock takes exclusive locks on files. The operating system holds each
// lock and ends it when the process that took it ends, however that happens. If
// that process was starting another at that instant, the lock ends a moment later,
// once the new process runs its program or fails to.
//
// A lock file is never deleted, by this package or by its callers. Two processes
// could otherwise each hold a lock on a different file with the same path. The one
// exception is internal/survivors, whose names are never used twice and which another
// lock protects.
package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Lock is a lock that this process holds until it calls Release or ends. It
// stays held even if the caller loses its last reference to the Lock. Only
// Acquire makes a usable one.
type Lock struct {
	path string
	// acquired tells a Lock from its zero value, whose descriptor would be
	// standard input.
	acquired bool
	// fd is a bare descriptor because the garbage collector closes an os.File
	// that nothing refers to, which would end the lock in the middle of a run.
	fd int
	// mu guards what follows, so that File never copies a descriptor that has been
	// closed and may be another file's by now.
	mu       sync.Mutex
	released bool
	failure  error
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

	return &Lock{path: path, acquired: true, fd: fd}, nil
}

// Release ends the lock and leaves its file in place. Further calls do nothing
// and return the same result as the first.
//
// If it fails, the lock may stay held until this process ends, and ends then.
func (l *Lock) Release() error {
	if !l.acquired {
		return errors.New("there is no lock to release, because none was acquired. Call Acquire first and release the lock that it returns")
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.released {
		// Closing is not enough on its own. A process that is being started has a
		// copy of the descriptor for a moment, and the lock lasts as long as any
		// copy does unless it is ended explicitly.
		l.failure = releaseError(l.path, flock(l.fd, syscall.LOCK_UN), syscall.Close(l.fd))
		l.released = true
	}

	return l.failure
}

// File returns a copy of the open lock file, to be handed to programs that this
// process starts. A program that has it keeps the lock after this process has ended,
// until it and all that inherited it from there have ended too. Release ends the lock
// for them all.
//
// The caller closes the copy, which does not end the lock. No program gets it unless
// it is given, as any file that Go opens.
func (l *Lock) File() (*os.File, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.acquired || l.released {
		return nil, errors.New("there is no lock whose file could be handed on, because none is held. Call Acquire first, and File before Release")
	}

	// Until it is marked, a program that starts at this moment would get it.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	fd, err := syscall.Dup(l.fd)
	if err != nil {
		return nil, fmt.Errorf("the open lock file %s could not be copied: %w. %s", l.path, err, adviceOnOpening(err))
	}

	syscall.CloseOnExec(fd)

	return os.NewFile(uintptr(fd), l.path), nil
}

// InPlace returns nil only if the lock is held and its path still leads to the locked file.
// Without that, another process can hold a lock on a new file at the same path, and the two
// do not exclude each other. The error is ErrReplaced if there is another file or none, and
// any other means that womm could not find out.
//
// It tells how things are now, and not whether the file was away in between.
func (l *Lock) InPlace() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.acquired || l.released {
		return errors.New("there is no lock whose file could be looked for, because none is held. Call Acquire first, and InPlace before Release")
	}

	var locked, found syscall.Stat_t

	if err := uninterrupted(func() error { return syscall.Fstat(l.fd, &locked) }); err != nil {
		return cannotLookFor(l.path, err)
	}

	err := uninterrupted(func() error { return syscall.Lstat(l.path, &found) })

	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTDIR):
		return replaced(l.path)
	case err != nil:
		return cannotLookFor(l.path, err)
	case found.Dev != locked.Dev || found.Ino != locked.Ino:
		return replaced(l.path)
	default:
		return nil
	}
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
	return lockError(path, flock(fd, syscall.LOCK_EX|syscall.LOCK_NB))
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
