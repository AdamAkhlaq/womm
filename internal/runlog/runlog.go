// Package runlog keeps the logs of a working folder's recent runs: one folder for
// each run, with one file for the output of each command.
//
// Logs hold whatever the commands wrote, secrets included.
package runlog

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	folderMode = 0o700
	fileMode   = 0o600
	// lastNumber is the highest with 18 digits, all of which fit in an int64.
	lastNumber = 999_999_999_999_999_999
)

// runFolder matches the name of a run's folder: its number, with zeros in front
// up to 12 digits, and its id as internal/runenv makes it.
var runFolder = regexp.MustCompile(`^(\d{12}|[1-9]\d{12,17})-(r[a-z2-7]{12})$`)

// Run is a run that keeps, or kept, its logs. Start and Runs make one.
type Run struct {
	// ID is the run's id.
	ID string

	// number is higher than that of every run before it in the same folder.
	number int64
	path   string
}

// Start makes the folder for the logs of a new run, which becomes the most recent
// one. It takes the logs folder, which must exist, and the new run's id. The folder
// is given as a clean absolute path, must be private to the user, and is trusted
// as it is.
//
// The caller holds the lock of the working folder. Without it, two runs that
// start at once still get a folder each, but they may get the same number, and
// their ids then decide which counts as the more recent.
func Start(folder, id string) (Run, error) {
	if err := checkFolder(folder); err != nil {
		return Run{}, err
	}

	runs, err := list(folder)
	if err != nil {
		return Run{}, err
	}

	number := int64(1)

	if len(runs) > 0 {
		if runs[0].number == lastNumber {
			return Run{}, fmt.Errorf("the folder %q has the highest number that a run can have, so no run can follow it. Move it away, with any other folder there that has a number nearly as high, and try again", runs[0].path)
		}

		number = runs[0].number + 1
	}

	name := fmt.Sprintf("%012d-%s", number, id)
	if !runFolder.MatchString(name) {
		return Run{}, fault("%q is not a run id", id)
	}

	path := filepath.Join(folder, name)
	if err := os.Mkdir(path, folderMode); err != nil {
		return Run{}, fmt.Errorf("the folder for this run's logs could not be made: %w. Make sure that %q is a folder, that you may write there and that the disk is not full, then try again", err, folder)
	}

	return Run{ID: id, number: number, path: path}, nil
}

// Runs returns the runs whose logs are still kept, the most recent first. That
// one may still be running, and may have no logs yet. The error is a *NoRunError
// if there are none. It takes the same path as Start, and needs no lock.
func Runs(folder string) ([]Run, error) {
	if err := checkFolder(folder); err != nil {
		return nil, err
	}

	runs, err := list(folder)
	if err == nil && len(runs) == 0 {
		err = &NoRunError{Folder: folder}
	}

	return runs, err
}

// checkFolder refuses a path that is not clean, because joining a name to it
// would drop a ".." together with a link before it, and lead somewhere else.
func checkFolder(folder string) error {
	if !filepath.IsAbs(folder) || folder != filepath.Clean(folder) {
		return fault("the logs folder %q is not an absolute path in its shortest form", folder)
	}

	return nil
}

func list(folder string) ([]Run, error) {
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, cannotRead(folder, err)
	}

	return runsAmong(entries, folder)
}

// runsAmong returns the runs whose folders are among the entries, the most recent first.
func runsAmong(entries []fs.DirEntry, folder string) ([]Run, error) {
	var runs []Run

	for _, entry := range entries {
		// A symbolic link is not a folder here, whatever it leads to.
		match := runFolder.FindStringSubmatch(entry.Name())
		if match == nil || !entry.IsDir() {
			continue
		}

		number, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return nil, cannotRead(folder, err)
		}

		runs = append(runs, Run{ID: match[2], number: number, path: filepath.Join(folder, entry.Name())})
	}

	slices.SortFunc(runs, func(a, b Run) int {
		return cmp.Or(cmp.Compare(b.number, a.number), cmp.Compare(b.ID, a.ID))
	})

	return runs, nil
}

// LogPath returns the absolute path of the file for a command's output. It does
// not make the file: a command that never starts has no log.
func (r Run) LogPath(command Command) (string, error) {
	if !command.valid() {
		return "", fault("there can be no log of %s", command)
	}

	return filepath.Join(r.path, command.fileName()), nil
}

// NoteReused writes down that a check has no log because the result of an earlier run was
// reused, so that a reader can say so.
func (r Run) NoteReused(command Command) error {
	if command.kind != check || !command.valid() {
		return fault("the result of %s cannot be reused", command)
	}

	path := filepath.Join(r.path, strings.TrimSuffix(command.fileName(), suffix)+reusedSuffix)
	if err := os.WriteFile(path, nil, fileMode); err != nil {
		return fmt.Errorf("womm could not write down that the result of %s was reused: %w. Make sure that the disk is not full. Until the next run, `womm logs` cannot say why the check has no log", command, err)
	}

	return nil
}

// Prune removes the logs of all but the most recent runs. The number to keep
// includes this run, which must be the one in progress. Only older runs are ever
// removed, whatever the number. The caller holds the lock of the working folder.
//
// An error means that some old logs are still there. It says nothing about the
// run.
func (r Run) Prune(keep int) error {
	return r.prune(keep, os.RemoveAll)
}

func (r Run) prune(keep int, remove func(string) error) error {
	runs, err := list(filepath.Dir(r.path))
	if err != nil {
		return err
	}

	var failures []error

	for i, run := range runs {
		if i < keep || run.number >= r.number {
			continue
		}

		if err := remove(run.path); err != nil {
			failures = append(failures, fmt.Errorf("the old logs in %q could not be removed: %w. They may hold secrets, so remove that folder by hand", run.path, err))
		}
	}

	return errors.Join(failures...)
}
