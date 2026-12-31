package terminaltest

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// other unlocks the other side of a new pair and returns its path.
func other(pair *os.File) (string, error) {
	var unlock, number int32
	if err := control(pair, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil { //nolint:gosec // The kernel fills or reads exactly this.
		return "", err
	}

	err := control(pair, syscall.TIOCGPTN, unsafe.Pointer(&number)) //nolint:gosec // The kernel fills or reads exactly this.

	return "/dev/pts/" + strconv.Itoa(int(number)), err
}
