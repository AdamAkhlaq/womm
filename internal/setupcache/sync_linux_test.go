package setupcache

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// The pipe shows that the number is that of syncfs: fsync and fdatasync refuse a pipe.
func TestSyncDisk(t *testing.T) {
	t.Parallel()

	folder, err := os.Open(t.TempDir())
	must(t, err, syncDisk(folder), folder.Close())

	if closedErr := syncDisk(folder); !errors.Is(closedErr, syscall.EBADF) {
		t.Errorf("error = %v for a closed folder, want EBADF", closedErr)
	}

	reader, writer, err := os.Pipe()
	must(t, err, syncDisk(reader), reader.Close(), writer.Close())
}
