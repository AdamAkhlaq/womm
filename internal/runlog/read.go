package runlog

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"syscall"
)

// Commands returns the commands that the run has logs of, in the order in which
// to show them: versions, setup, before, the checks by name, and after. Like
// Open and Tail it needs no lock, and returns a *RemovedError if the run's folder
// is gone.
func (r Run) Commands() ([]Command, error) {
	entries, err := os.ReadDir(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &RemovedError{ID: r.ID}
	}

	if err != nil {
		return nil, cannotRead(r.path, err)
	}

	var commands []Command

	for _, entry := range entries {
		if command, ok := parseFileName(entry.Name()); ok && entry.Type().IsRegular() {
			commands = append(commands, command)
		}
	}

	slices.SortFunc(commands, compareCommands)

	return commands, nil
}

// Open returns the log of a command, byte for byte, up to where it ended at this
// moment, so a command that is still writing cannot keep a reader busy for ever.
// The error is a *NoLogError if the run has no such log. The caller closes the
// log.
func (r Run) Open(command Command) (io.ReadCloser, error) {
	file, size, err := r.open(command)
	if err != nil {
		return nil, err
	}

	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(file, size), file}, nil
}

// Tail returns the last lines of a command's log, at most n and never more than
// 1000, and counts them all. It looks at the log as it was at one moment, and
// holds no more than the shortened lines in memory. Errors are as for Open.
//
// The lines can be printed on a terminal as they are, but may hold secrets.
func (r Run) Tail(command Command, n int) (Excerpt, error) {
	file, size, err := r.open(command)
	if err != nil {
		return Excerpt{}, err
	}
	defer file.Close() //nolint:errcheck // nothing was written to it

	excerpt, err := tail(file, size, n)
	if err != nil {
		return Excerpt{}, cannotRead(file.Name(), err)
	}

	return excerpt, nil
}

func (r Run) open(command Command) (*os.File, int64, error) {
	path, err := r.LogPath(command)
	if err == nil {
		file, size, openErr := openRegular(path)
		if openErr == nil {
			return file, size, nil
		}

		err = cannotRead(path, openErr)
	}

	// Looked up only now, so that no log can vanish between the two steps.
	found, listErr := r.Commands()

	switch {
	case listErr != nil:
		return nil, 0, listErr
	case !slices.Contains(found, command):
		return nil, 0, &NoLogError{Command: command, Found: found}
	default:
		return nil, 0, err
	}
}

// openRegular neither follows a link nor waits for the other end of a named pipe.
func openRegular(path string) (*os.File, int64, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // LogPath made the path.
	if err != nil {
		return nil, 0, err
	}

	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("it is not a regular file")
	}

	if err != nil {
		_ = file.Close()

		return nil, 0, err
	}

	return file, info.Size(), nil
}
