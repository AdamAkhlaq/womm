package setupcache

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
)

const (
	// A cache is a folder named by its key. It holds the record and the content.
	recordName  = "record.json"
	contentName = "content"
	// layoutVersion is raised when a cache is written in a way that an older womm
	// would misread, or when an older cache must not be used any more.
	layoutVersion = 1
)

// record is what a whole cache says of itself. The time at which its file was changed
// is when the cache was last used. Paths are bytes, because JSON text cannot hold every
// name.
type record struct {
	Version int
	// Key is the name of the folder.
	Key string
	// Copy is the top folder of the clean copy that the cache was made from. Files in
	// the cache may name it.
	Copy []byte
	// Total is what the content holds.
	Total total
	// LeftOut holds the project's own files and links that the entries select. The
	// cache lacks them.
	LeftOut [][]byte
	// Relied holds the folders of the content that belong to the snapshot. A restore
	// must find them and never make one.
	Relied [][]byte
}

// inBytes also sorts, so that the record does not depend on how the disk lists names.
func inBytes(paths []string) [][]byte {
	found := make([][]byte, len(paths))
	for i, path := range slices.Sorted(slices.Values(paths)) {
		found[i] = []byte(path)
	}

	return found
}

func create(caches *os.Root, path string) (*os.File, error) {
	return caches.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
}

// writeRecord makes a cache whole.
func (c *Cache) writeRecord(caches *os.Root, name string, r *record) error {
	text, err := json.Marshal(r)
	if err != nil {
		return err
	}

	file, err := c.create(caches, name+"/"+recordName)
	if err != nil {
		return err
	}

	_, err = file.Write(text)
	if err == nil {
		err = c.syncRecord(file)
	}

	return errors.Join(err, file.Close())
}
