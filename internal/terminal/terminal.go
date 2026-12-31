// Package terminal finds out whether something is a terminal, and how large it is.
package terminal

import (
	"cmp"
	"os"
	"syscall"
	"unsafe"
)

// These are for a terminal that does not know its own size.
const (
	DefaultColumns = 80
	DefaultRows    = 24
)

// size is struct winsize of the kernel, the same on Linux and on macOS.
type size struct {
	rows, columns, _, _ uint16
}

// Size returns how many columns and rows a terminal has at this moment, which changes when
// its window does. It reports false if the file is no terminal, or if womm cannot find out,
// and then there is no size.
func Size(file *os.File) (columns, rows int, isTerminal bool) {
	var found size

	// Only a terminal has an answer to this. Others, /dev/null included, refuse it.
	if err := control(file, syscall.TIOCGWINSZ, unsafe.Pointer(&found)); err != nil { //nolint:gosec // The kernel fills or reads exactly this.
		return 0, 0, false
	}

	return cmp.Or(int(found.columns), DefaultColumns), cmp.Or(int(found.rows), DefaultRows), true
}

// IsBehind reports whether another job has the terminal, so that a shell or another program
// may have printed since this one last did. It is false for a file that is not the terminal
// of this session, because that has no jobs that could be asked for.
func IsBehind(file *os.File) bool {
	var front int32

	err := control(file, syscall.TIOCGPGRP, unsafe.Pointer(&front)) //nolint:gosec // The kernel fills exactly this.

	return err == nil && int(front) != syscall.Getpgrp()
}

// control does not use Fd, which can change how the file behaves for everybody.
func control(file *os.File, request uintptr, argument unsafe.Pointer) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}

	var failure syscall.Errno

	err = raw.Control(func(fd uintptr) {
		_, _, failure = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(argument))
	})
	if err == nil && failure != 0 {
		err = failure
	}

	return err
}
