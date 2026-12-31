package survivors

import (
	"bytes"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// holders returns the processes that keep a lock on one of the files, as far as proc
// shows them. That is Linux's /proc, which hides the open files of other users'
// processes. macOS has none, and then the result is empty.
func holders(proc string, files []string) []Process {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return nil
	}

	var found []Process

	for _, entry := range entries {
		id, err := strconv.Atoi(entry.Name())
		if err != nil || !holds(filepath.Join(proc, entry.Name()), files) {
			continue
		}

		// Without a name the number still helps.
		name, _ := os.ReadFile(filepath.Join(proc, entry.Name(), "comm")) //nolint:gosec // It is a file of the kernel's.
		found = append(found, Process{ID: id, Name: strings.TrimSuffix(string(name), "\n")})
	}

	slices.SortFunc(found, func(a, b Process) int { return cmp.Compare(a.ID, b.ID) })

	return found
}

// holds says whether a process has the lock itself. One that only has the file open, as
// a backup can, was not started by the earlier run.
func holds(process string, files []string) bool {
	descriptors, err := os.ReadDir(filepath.Join(process, "fd"))
	if err != nil {
		return false
	}

	for _, descriptor := range descriptors {
		target, err := os.Readlink(filepath.Join(process, "fd", descriptor.Name()))
		if err != nil || !slices.Contains(files, target) {
			continue
		}

		info, err := os.ReadFile(filepath.Join(process, "fdinfo", descriptor.Name())) //nolint:gosec // It is a file of the kernel's.
		if err == nil && bytes.Contains(info, []byte("FLOCK")) {
			return true
		}
	}

	return false
}
