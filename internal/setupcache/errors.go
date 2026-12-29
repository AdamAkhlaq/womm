package setupcache

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

var (
	errChanged = errors.New("another program changed it at that moment")
	errTooDeep = errors.New("there are too many folders inside each other")
)

// failure is an error at one path of a tree, on the side that was read or the side
// that was written. The two are different places on the disk, so the advice differs.
type failure struct {
	// path is shortened, because a deep tree can have very long ones.
	path    string
	writing bool
	cause   error
}

func (f *failure) Error() string {
	doing := "reading"
	if f.writing {
		doing = "writing"
	}

	return fmt.Sprintf("%s %q: %v", doing, f.path, f.cause)
}

func (f *failure) Unwrap() error {
	return f.cause
}

func (t *transfer) reading(err error) error {
	return &failure{path: shorten(t.at), cause: reason(err)}
}

// writing returns nil for nil.
func (t *transfer) writing(err error) error {
	if err == nil {
		return nil
	}

	return &failure{path: shorten(t.at), writing: true, cause: reason(err)}
}

// copying sorts an error of copyContent, which works on both sides.
func (t *transfer) copying(err error) error {
	if failed, ok := errors.AsType[*fs.PathError](err); ok && failed.Op == "read" {
		return t.reading(err)
	}

	return t.writing(err)
}

// reason drops the paths that errors of the os package carry.
func reason(err error) error {
	if failed, ok := errors.AsType[*fs.PathError](err); ok {
		return failed.Err
	}

	if failed, ok := errors.AsType[*os.LinkError](err); ok {
		return failed.Err
	}

	return err
}

// shorten keeps both ends of a long path.
func shorten(path string) string {
	const shown = 100

	if len(path) <= 2*shown {
		return path
	}

	return strings.ToValidUTF8(path[:shown], "") + "..." + strings.ToValidUTF8(path[len(path)-shown:], "")
}
