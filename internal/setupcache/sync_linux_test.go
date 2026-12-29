package setupcache

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// Only this shows that the number of the system call is right.
func TestSyncDisk(t *testing.T) {
	t.Parallel()

	folder, err := os.Open(t.TempDir())
	must(t, err, syncDisk(folder), folder.Close())

	if err := syncDisk(folder); !errors.Is(err, syscall.EBADF) {
		t.Errorf("error = %v for a closed folder, want EBADF", err)
	}
}
