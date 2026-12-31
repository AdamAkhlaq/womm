package runlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	attemptName = "last-attempt"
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
// and the caller holds the lock of the working folder.
func (a *Attempt) Write(folder string) error {
	if err := checkFolder(folder); err != nil {
		return err
	}

	path := filepath.Join(folder, attemptName)

	text, err := json.Marshal(a)
	if err == nil {
		// Only the holder of the lock writes here, so one name is enough. What a crash
		// leaves there is overwritten the next time.
		err = os.WriteFile(path+".new", text, fileMode)
	}

	if err == nil {
		err = os.Rename(path+".new", path)
	}

	if err != nil {
		return fmt.Errorf("womm could not write down for `womm logs` how far this run came: %w. Make sure that %q is a folder, that you may write there and that the disk is not full, then try again", err, folder)
	}

	return nil
}

// LastAttempt returns the last attempt. It takes the same path as Start, and needs no
// lock. The error is fs.ErrNotExist if none was written down.
func LastAttempt(folder string) (*Attempt, error) {
	if err := checkFolder(folder); err != nil {
		return nil, err
	}

	path := filepath.Join(folder, attemptName)

	file, _, err := openRegular(path)
	if err != nil {
		return nil, cannotRead(path, err)
	}
	defer file.Close() //nolint:errcheck // nothing was written to it

	text, err := io.ReadAll(io.LimitReader(file, longestAttempt))

	var last Attempt
	if err == nil {
		err = json.Unmarshal(text, &last)
	}

	if err == nil && last.Began.IsZero() {
		err = errors.New("it does not say when the run began")
	}

	if err != nil {
		return nil, cannotRead(path, err)
	}

	return &last, nil
}
