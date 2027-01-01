package runlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	attemptName = "last-attempt"
	// newSuffix is for the attempt that is being written.
	newSuffix = ".new"
	// longestAttempt is in bytes, and far more than one needs.
	longestAttempt = 1000
)

// Attempt is the last time that womm was to run the checks of a working folder. It is
// kept beside the logs of the runs, because it can end before it has any.
type Attempt struct {
	// RunID is written just before the folder for the logs is made, and is empty until then.
	RunID string    `json:"run_id"`
	Began time.Time `json:"began"`
	// Ended is zero if womm is still at it, or never came to the end because it was
	// killed. Only then does ExitCode say nothing.
	Ended    time.Time `json:"ended"`
	ExitCode int       `json:"exit_code"`
}

// Write puts the attempt in the place of the last one. It takes the same path as Start,
// and the caller holds the lock of the working folder. After an error the last one is gone
// too, or LastAttempt does not believe it, because it would pass for this one.
func (a *Attempt) Write(folder string) error {
	if err := checkFolder(folder); err != nil {
		return err
	}

	path := filepath.Join(folder, attemptName)

	err := a.write(path+newSuffix, path)
	if err != nil {
		forget(path)

		return fmt.Errorf("womm could not write down for `womm logs` how far this run came: %w. Make sure that %q is a folder, that you may write there and that the disk is not full, then try again", err, folder)
	}

	return nil
}

// write needs only one name for the new file, because only the holder of the lock writes.
func (a *Attempt) write(temporary, path string) error {
	text, err := json.Marshal(a)
	if err != nil {
		return err
	}

	// A crash can have left it. If something else stays there, the next line refuses it.
	_ = os.Remove(temporary)

	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode) //nolint:gosec // The path is in the logs folder.
	if err != nil {
		return err
	}

	_, err = file.Write(text)
	if err = errors.Join(err, file.Close()); err == nil {
		err = os.Rename(temporary, path)
	}

	if err != nil {
		// On a full disk this makes room for the end of the run.
		_ = os.Remove(temporary)
	}

	return err
}

// forget removes an old attempt, or empties it in a folder where nothing can be removed.
func forget(path string) {
	if os.Remove(path) == nil {
		return
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // The path is in the logs folder.
	if err == nil {
		_ = file.Close()
	}
}

// LastAttempt returns the last attempt. It takes the same path as Start, and needs no
// lock. The error is fs.ErrNotExist if none was written down.
func LastAttempt(folder string) (*Attempt, error) {
	if err := checkFolder(folder); err != nil {
		return nil, err
	}

	path := filepath.Join(folder, attemptName)

	// Nothing is written to it. But if womm may not, a later run could neither replace nor
	// empty it, and it may be older than that run.
	file, _, err := openFor(os.O_RDWR, path)
	if err != nil {
		return nil, cannotRead(path, err)
	}
	defer file.Close() //nolint:errcheck // nothing was written to it

	text, err := io.ReadAll(io.LimitReader(file, longestAttempt))

	// A field that is missing must not count as its zero value.
	var last struct {
		RunID    *string    `json:"run_id"`
		Began    *time.Time `json:"began"`
		Ended    *time.Time `json:"ended"`
		ExitCode *int       `json:"exit_code"`
	}

	if err == nil {
		err = json.Unmarshal(text, &last)
	}

	if err == nil && (last.RunID == nil || last.Began == nil || last.Began.IsZero() || last.Ended == nil || last.ExitCode == nil) {
		err = errors.New("something is missing in it")
	}

	if err != nil {
		return nil, cannotRead(path, err)
	}

	return &Attempt{RunID: *last.RunID, Began: *last.Began, Ended: *last.Ended, ExitCode: *last.ExitCode}, nil
}
