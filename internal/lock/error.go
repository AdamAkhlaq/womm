package lock

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"syscall"
)

// HeldError means that the lock is held already.
type HeldError struct {
	// Path is the lock file.
	Path string
}

// Error names no process, because the operating system does not say which one
// holds the lock. It gives a command that lists those with the file open.
func (e *HeldError) Error() string {
	quoted := "'" + strings.ReplaceAll(e.Path, "'", `'\''`) + "'"

	return fmt.Sprintf("the lock file %s is in use, most likely by another womm run. Wait for that run to finish, or stop it, and try again. To see which process has the file open, run: lsof %s", e.Path, quoted)
}

// ErrReplaced means that the path of a held lock no longer leads to the locked file.
var ErrReplaced = errors.New("the lock file was removed or replaced while womm held the lock")

func replaced(path string) error {
	return fmt.Errorf("%s: %w, so another womm run could have used the same folder at the same time. Do not empty womm's folder while it runs. When no womm is running, run it again", path, ErrReplaced)
}

func cannotLookFor(path string, err error) error {
	return fmt.Errorf("womm could not find out whether the lock file %s is still in its place: %w. Check that you may read its folder and that the disk is working, then try again", path, err)
}

// lockError turns the outcome of the attempt to lock into what Acquire returns.
// Only success counts as acquired, and only the one refusal as held.
func lockError(path string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return &HeldError{Path: path}
	default:
		return fmt.Errorf("the file %s could not be locked: %w. Check that its file system supports file locks, as a local disk does, and try again", path, err)
	}
}

func releaseError(path string, unlocking, closing error) error {
	if unlocking != nil {
		unlocking = fmt.Errorf("unlocking it failed: %w", unlocking)
	}

	if closing != nil {
		closing = fmt.Errorf("closing it failed: %w", closing)
	}

	err := errors.Join(unlocking, closing)
	if err == nil {
		return nil
	}

	return fmt.Errorf("the lock file %s could not be released: %w. The lock ends when this womm process does, so wait for that before starting another run", path, err)
}

func adviceOnOpening(err error) string {
	switch {
	case errors.Is(err, syscall.ELOOP):
		return "A lock file may not be a symbolic link. Remove the link and try again"
	case errors.Is(err, syscall.EISDIR):
		return "There is a folder in its place. Remove the folder and try again"
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return "The folder it belongs in is missing. Create that folder and try again"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return "Check that you own the file and its folder and may write to both, and try again"
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		return "Close programs that have many files open, or raise the limit that `ulimit -n` shows, and try again"
	case errors.Is(err, syscall.ENXIO), errors.Is(err, syscall.EOPNOTSUPP):
		return "Something other than a regular file, such as a socket, is in its place. Remove it and try again"
	default:
		return "Check the folder it belongs in and the disk that holds it, and try again"
	}
}
