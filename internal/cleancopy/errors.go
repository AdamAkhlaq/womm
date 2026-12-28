package cleancopy

import "errors"

var (
	// ErrOccupied means that something other than womm's own copy is where the
	// copy goes. womm has not changed it.
	ErrOccupied = errors.New("this is where womm makes its clean copy, but womm does not recognise what is there and has left it alone. Look at what it holds. If nothing in it is yours, remove it and try again")
	// ErrMounted means that another file system, or another folder, is mounted
	// inside the copy.
	ErrMounted = errors.New("something is mounted here, inside womm's clean copy, and removing the copy would delete what it holds. Unmount it and try again")
)
