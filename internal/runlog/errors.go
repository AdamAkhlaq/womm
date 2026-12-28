package runlog

import "fmt"

// NoRunError means that no run has kept logs in the folder yet.
type NoRunError struct {
	// Folder is the logs folder that was looked in.
	Folder string
}

func (e *NoRunError) Error() string {
	return "there are no logs yet, because no run of this working folder has kept any. Run womm here first, then try again"
}

func cannotRead(path string, err error) error {
	return fmt.Errorf("the logs in %q could not be read: %w. Make sure that this is a folder, that you may read it and that its disk works, then try again", path, err)
}

func fault(format string, args ...any) error {
	return fmt.Errorf(format+". This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", args...)
}
