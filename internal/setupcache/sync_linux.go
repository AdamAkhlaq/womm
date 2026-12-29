package setupcache

import (
	"os"
	"syscall"
)

// syncDisk returns when the file system of the folder has everything on the disk. It
// also reports what could not be written since the folder was opened.
func syncDisk(folder *os.File) error {
	if _, _, errno := syscall.Syscall(syncfs, folder.Fd(), 0, 0); errno != 0 {
		return os.NewSyscallError("syncfs", errno)
	}

	return nil
}
