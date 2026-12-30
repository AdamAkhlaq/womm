package setupcache

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

var (
	errChanged     = errors.New("another program changed it at that moment")
	errTooDeep     = errors.New("there are too many folders inside each other")
	errMounted     = errors.New("something is mounted there")
	errInTheWay    = errors.New("something is there already that setup did not make")
	errNotSelected = errors.New(`no entry in "cache" selects it`)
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

// cannotSave explains an error of a save. The paths in a failure are relative.
func (c *Cache) cannotSave(ctx context.Context, err error) error {
	const start = "womm saved no setup cache, so setup runs again next time"

	if ctx.Err() != nil {
		return fmt.Errorf(start+". It was stopped first: %w", context.Cause(ctx))
	}

	err = reason(err)

	if failed, ok := errors.AsType[*failure](err); ok && !failed.writing {
		return fmt.Errorf(start+". In its clean copy, %w. Make sure that setup leaves nothing running that writes there, and that womm may read what \"cache\" names, or exclude that path with a \"!\" entry", err)
	}

	if errors.Is(err, syscall.ENOSYS) {
		return fmt.Errorf(start+": %w. This system or container lacks a call that womm needs to write a cache safely. Allow it, or remove \"cache\" from the setup in the config", err)
	}

	return fmt.Errorf(start+". In its folder %q: %w. Make sure that the disk is not full, that no other womm runs in this working folder, and that this is a real folder in which you may write. Unmount what is mounted in it. If that does not help, remove the folder, and womm makes it again", c.Folder, err)
}

func (c *Cache) cannotPrune(done string, err error) error {
	return fmt.Errorf("%s, but could not remove what is too old. In its folder %q: %w. The next save tries again. Make sure that nothing is mounted there and that you may write there", done, c.Folder, reason(err))
}

// reason drops the paths that errors of the os package carry, from each part of a joined
// error.
func reason(err error) error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var parts []error
		for _, part := range joined.Unwrap() {
			parts = append(parts, reason(part))
		}

		return errors.Join(parts...)
	}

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
