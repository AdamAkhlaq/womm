package cleancopy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// Identity says what is at the path of a clean copy.
type Identity string

const (
	// Same is the folder that womm made, whatever it holds by now.
	Same Identity = "same"
	// Gone means that nothing is there.
	Gone Identity = "gone"
	// Other is anything else: another folder, a file, or a link, wherever it leads.
	Other Identity = "other"
)

var (
	errNotMade = errors.New("it is not the folder that womm made")
	errNoCopy  = errors.New("womm does not know which folder it made for its clean copy, or what that should hold. This is a mistake in womm. Please report it")
)

// Identity looks once at what is at the path of a copy that Create returned. It
// changes nothing, and can be called at any time: while Remove runs, after it failed,
// and after it succeeded, when a folder that is there is always another one.
//
// An error means that womm could not find out.
func (c *Copy) Identity() (Identity, error) {
	if c.made == nil {
		return "", errNoCopy
	}

	switch err := c.confirmFolder(); {
	case err == nil:
		return Same, nil
	case errors.Is(err, errNotMade):
		return Other, nil
	case isGone(err):
		return Gone, nil
	default:
		return "", fmt.Errorf("womm could not find out whether its clean copy is still at %q: %w. Make sure that you may open the folders above it, then look there yourself", shorten(c.path), reason(err))
	}
}

// confirmFolder returns errNotMade if something else is at the path than the folder
// that womm made, and otherwise what the system says.
func (c *Copy) confirmFolder() error {
	for {
		removed := c.removed.Load()

		info, err := os.Lstat(c.path)

		c.reached("path looked at")

		if err != nil {
			return err
		}

		// Once the top folder is closed, another folder can have its number.
		if removed || !os.SameFile(info, c.made) {
			return errNotMade
		}

		// If Remove ended meanwhile, this was either folder, so look once more.
		if !c.removed.Load() {
			return nil
		}
	}
}

// isGone says whether a path leads to nothing. A file can have taken the place of a
// folder above it.
func isGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
