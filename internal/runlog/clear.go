package runlog

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/storage"
)

// Clear removes the logs of every run, and the last attempt. The logs folder is open
// already, and its path is only for messages. Only files with the names that womm gives
// them are removed, and then the folders of runs in which nothing is left.
//
// The last attempt goes first and the most recent run last. If the last attempt cannot be
// removed, every run stays, so that it never speaks of logs that are gone. After any other
// error that is no stop, Clear goes on. The caller holds the lock of the working folder.
func Clear(ctx context.Context, logs *os.Root, folder string) error {
	return clearAll(ctx, logs, folder, func(string, *os.Root) {})
}

type clearing struct {
	ctx    context.Context //nolint:containedctx // It lasts for one call of Clear.
	logs   *os.Root
	folder string
	// reached is called before each use of an open folder, with the path that it is about.
	reached  func(path string, in *os.Root)
	failures []error
}

func clearAll(ctx context.Context, logs *os.Root, folder string, reached func(path string, in *os.Root)) error {
	c := &clearing{ctx: ctx, logs: logs, folder: folder, reached: reached}

	if !c.remove(logs, filepath.Join(folder, attemptName)) {
		return errors.Join(append(c.failures, fmt.Errorf("womm left the logs of every run in %q, because the last attempt could still speak of them", folder))...)
	}

	c.remove(logs, filepath.Join(folder, attemptName+newSuffix))

	runs, err := runsAmong(c.list(logs, folder), folder)
	c.note(folder, err)

	for _, run := range slices.Backward(runs) {
		if ctx.Err() != nil || !c.clear(run) {
			return fmt.Errorf("womm was stopped before it had removed all logs in %q: %w. Try again to remove the rest", folder, context.Cause(ctx))
		}
	}

	return errors.Join(c.failures...)
}

// clear leaves a folder that holds anything else than logs. It returns false after a stop.
func (c *clearing) clear(run Run) bool {
	c.reached(run.path, c.logs)

	opened, err := storage.OpenFolder(c.logs, filepath.Base(run.path))
	if err != nil {
		c.note(run.path, err)

		return true
	}

	defer func() { _ = opened.Close() }()

	for _, entry := range c.list(opened, run.path) {
		// The note that the result of a check was reused has the name of the missing log.
		log := entry.Name()
		if without, found := strings.CutSuffix(log, reusedSuffix); found {
			log = without + suffix
		}

		if command, known := parseFileName(log); !known || log != entry.Name() && command.kind != check {
			continue
		}

		if c.ctx.Err() != nil {
			return false
		}

		c.remove(opened, filepath.Join(run.path, entry.Name()))
	}

	c.reached(run.path, c.logs)

	// Of a folder that is not empty, what is left was noted already, or is not womm's.
	if err := c.logs.Remove(filepath.Base(run.path)); !errors.Is(err, fs.ErrExist) {
		c.note(run.path, err)
	}

	return true
}

// list returns what it has read after an error too.
func (c *clearing) list(in *os.Root, path string) []fs.DirEntry {
	c.reached(path, in)

	entries, err := fs.ReadDir(in.FS(), ".")
	c.note(path, err)

	return entries
}

// remove returns false after an error. Something else than a file stays, and is none.
func (c *clearing) remove(in *os.Root, path string) bool {
	c.reached(path, in)

	_, err := storage.RemoveFile(in, filepath.Base(path))
	c.note(path, err)

	return err == nil
}

func (c *clearing) note(path string, err error) {
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.failures = append(c.failures, fmt.Errorf("the log or folder of logs %q could not be removed: %w. They may hold secrets. Make sure that nothing is mounted there and that you may change the folder it is in, then try again, or remove it by hand", path, err))
	}
}
