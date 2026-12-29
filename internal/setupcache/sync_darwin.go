package setupcache

import "os"

// syncDisk has nothing left to do: Save hands each file to the disk, and the sync of
// the record makes the disk keep them all.
func syncDisk(*os.File) error {
	return nil
}
