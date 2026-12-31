// Package terminal finds out whether something is a terminal, and how wide it is.
package terminal

import (
	"os"
	"syscall"
	"unsafe"
)

// DefaultWidth is that of a terminal that does not know its own.
const DefaultWidth = 80

// size is struct winsize of the kernel, the same on Linux and on macOS.
type size struct {
	rows, columns, _, _ uint16
}

// Width returns how many columns a terminal has at this moment, which changes when its
// window does. It reports false if the file is no terminal, or if womm cannot find out,
// and then there is no width.
func Width(file *os.File) (columns int, isTerminal bool) {
	var found size

	// Only a terminal has an answer to this. Others, /dev/null included, refuse it.
	if err := control(file, syscall.TIOCGWINSZ, unsafe.Pointer(&found)); err != nil { //nolint:gosec // The kernel fills or reads exactly this.
		return 0, false
	}

	if found.columns == 0 {
		return DefaultWidth, true
	}

	return int(found.columns), true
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
