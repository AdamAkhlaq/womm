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
	default:
		return "Check the folder it belongs in and the disk that holds it, and try again"
	}
}
