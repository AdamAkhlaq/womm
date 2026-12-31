package terminaltest

import (
	"bytes"
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// other unlocks the other side of a new pair and returns its path.
func other(pair *os.File) (string, error) {
	var name [128]byte

	err := errors.Join(
		control(pair, syscall.TIOCPTYGRANT, nil),
		control(pair, syscall.TIOCPTYUNLK, nil),
		control(pair, syscall.TIOCPTYGNAME, unsafe.Pointer(&name)), //nolint:gosec // The kernel fills or reads exactly this.
	)
	path, _, _ := bytes.Cut(name[:], []byte{0})

	return string(path), err
}
