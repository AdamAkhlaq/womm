package cleancopy

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// maxFile limits what womm reads of a file. Since 2.43 git passes over a file of
// attributes from this size on.
const maxFile = 100 << 20

var (
	errNotRegular = errors.New("it is not a regular file")
	errTooLarge   = errors.New("the file is too large")
)

// opener is os.OpenFile, or the method of an os.Root.
type opener func(name string, flag int, mode fs.FileMode) (*os.File, error)

// openNow opens something to read it, and says what it opened. Another program
// can put anything there at any moment, and opening a named pipe in the usual
// way would wait for ever, whatever happens to the context. With seen, it opens
// only what that describes.
func openNow(open opener, name string, seen fs.FileInfo) (*os.File, fs.FileInfo, error) {
	file, err := open(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}

	info, err := file.Stat()
	if err == nil && seen != nil && !os.SameFile(info, seen) {
		err = errReplaced
	}

	if err != nil {
		_ = file.Close()

		return nil, nil, err
	}

	return file, info, nil
}

// readRegular reads a regular file that is smaller than the limit.
func readRegular(open opener, name string, seen fs.FileInfo, limit int64) ([]byte, error) {
	file, info, err := openNow(open, name, seen)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	if !info.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "read", Path: name, Err: errNotRegular}
	}

	if info.Size() >= limit {
		return nil, errTooLarge
	}

	// It may grow meanwhile.
	content, err := io.ReadAll(io.LimitReader(file, limit))
	if err == nil && int64(len(content)) == limit {
		err = errTooLarge
	}

	return content, err
}

// openTop opens the top folder of the copy. Nothing that is reached through it
// lies outside, whatever a link in the copy says.
func openTop(path string) (*os.Root, error) {
	// The dot makes this fail, and not wait, for a named pipe.
	return os.OpenRoot(path + "/.")
}

// writeNew writes a file that must not be there yet. If a named pipe is, this
// fails and does not wait.
func writeNew(open opener, name string, content []byte) error {
	file, err := open(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}

	_, err = file.Write(content)

	return errors.Join(err, file.Close())
}
