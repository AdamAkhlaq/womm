package runlog

import (
	"fmt"
	"strings"
)

// NoRunError means that no run has kept logs in the folder yet.
type NoRunError struct {
	// Folder is the logs folder that was looked in.
	Folder string
}

func (e *NoRunError) Error() string {
	return "there are no logs yet, because no run of this working folder has kept any. Run womm here first, then try again"
}

// RemovedError means that the logs of a run are gone. Another run may have pruned
// them since the caller learned of the run.
type RemovedError struct {
	// ID is the id of the run.
	ID string
}

func (e *RemovedError) Error() string {
	return fmt.Sprintf("the logs of the run %s have been removed, because only those of the most recent runs are kept. Ask for a more recent run, or run womm again", e.ID)
}

// NoLogError means that a run has no log of a command.
type NoLogError struct {
	Command Command
	// Found lists the commands that the run does have logs of, in the order in
	// which to show them.
	Found []Command
}

func (e *NoLogError) Error() string {
	message := fmt.Sprintf("the run has no log of %s. It did not start, its result was reused, there is no such command, or the logs of the run are being removed", e.Command)
	if len(e.Found) == 0 {
		return message + ". The run has no other logs either. If it is still going, wait and try again. Otherwise run womm again"
	}

	names := make([]string, len(e.Found))
	for i, command := range e.Found {
		names[i] = command.String()
	}

	return message + ". Ask for one that has a log: " + strings.Join(names, ", ")
}

func cannotRead(path string, err error) error {
	return fmt.Errorf("the logs in %q could not be read: %w. Make sure that nothing else is in its place, that you may read it and that its disk works, then try again", path, err)
}

func fault(format string, args ...any) error {
	return fmt.Errorf(format+". This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", args...)
}
