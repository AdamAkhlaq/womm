package cleancopy

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/git"
)

var (
	// ErrLinkedFolder means that the folder in which womm keeps all its clean
	// copies is a link, or no folder at all.
	ErrLinkedFolder = errors.New("womm keeps its clean copies here, and removes what it finds there, so it has to be a real folder and not a link. Move away what is there and try again, and womm will make the folder")
	// ErrMounted means that something is mounted in the copy.
	ErrMounted = errors.New("something is mounted here, in womm's clean copy, and removing the copy would delete what it holds. Unmount it and try again")
	// ErrUnknownMounts means that womm could not find out whether something is
	// mounted in the copy.
	ErrUnknownMounts = errors.New("womm could not read the system's list of what is mounted, so it left its clean copy alone: removing it could delete what is mounted there. Make /proc available as usual and try again. Before you remove the copy by hand, make sure that nothing is mounted in it")
	// ErrTooDeep means that the copy holds more folders inside each other than
	// womm removes.
	ErrTooDeep = errors.New("womm's clean copy holds too many folders inside each other for womm to remove them. Make sure that nothing is mounted in the copy, remove it with `rm -rf` and try again. Then correct the check that makes them")

	// ErrCheckout means that git could not write the files of the snapshot.
	ErrCheckout = errors.New("womm could not check out the files to test. Make sure that the disk is not full. If git names a filter, make sure that its program is installed, and that its command holds no path relative to the project, because the filter runs in womm's clean copy. A filter that needs a GitHub token has to get it in another way, such as from `gh auth token`, because womm does not pass on GH_TOKEN, GITHUB_TOKEN or WOMM_GITHUB_TOKEN")
	// ErrCrashed means that a signal ended git, which womm did not send.
	ErrCrashed = errors.New("git itself crashed or was killed, so womm could not make its clean copy. Try again, and make sure that the machine has enough memory. If it happens each time, womm cannot test this commit with this version of git, and a newer one may work")
	// ErrSnapshot means that the parts of a snapshot do not belong together.
	ErrSnapshot = errors.New("this snapshot does not agree with itself, so womm does not test it. This is a mistake in womm. Please report it")
	// ErrSetting means that womm cannot give the copy a setting of the project's.
	ErrSetting = errors.New("womm's clean copy has to be checked out with the same git settings as the project, and with this one it cannot be. Correct the setting in the project's or your own git configuration and try again. To name a file that only the project's folder holds, write its absolute path")
	// ErrAttribute means that womm cannot tell how git converts a file.
	ErrAttribute = errors.New("git shows this attribute like one without a value and treats it in another way, so womm cannot tell which bytes a checkout writes. Correct the rule in `.gitattributes`, in the project's `info/attributes` or in your own attributes file, and try again")
	// ErrFilter means that a file needs a filter that has no command.
	ErrFilter = errors.New("this filter is required and has no command, so git left the file as it is stored. Set the filter up as the tool that it belongs to describes, or turn its `required` setting off, and try again")
	// ErrMalformedCommit means that git read other files from the commit than the
	// commit lists.
	ErrMalformedCommit = errors.New("git checked out something else than what this commit lists. Most likely one of the commit's folders holds its entries in the wrong order or one of them twice, which git itself never writes. `git fsck` in the project names the folder. Make the commit again with git and try again")
	// ErrAltered means that something in the copy has another kind or content than
	// in the commit, that the copy's .git holds a link or a special file, or that a file
	// of womm's there has changed.
	ErrAltered = errors.New("this is not as the checkout should have left it, although git reported no problem. Most likely a filter in your git configuration changed womm's clean copy while git wrote it. Correct or remove that filter and try again. If there is none, look for a path in the commit that differs from this one only in capitals or accents")
	// ErrIncomplete means that the checkout left out a file, whatever git said.
	ErrIncomplete = errors.New("this path of the commit is not in womm's clean copy, although git reported no problem. Try again. If it happens again, check the project with `git fsck`, and look for a path in the commit that differs from this one only in capitals or accents")
	// ErrClash means that the file system takes two paths of the snapshot for
	// one.
	ErrClash = errors.New("the disk that holds womm's clean copy cannot keep these two files apart, most likely because their names differ only in capitals or accents. Checks would run with one of them missing. Rename one, commit that and try again")

	// ErrDamaged means that git's storage holds something else under the name of a
	// part of the commit.
	ErrDamaged = errors.New("git stores something else than this name stands for, so it was damaged or changed after git wrote it. `git fsck` in the project may show more. Get it again, for example from a fresh clone, and try again")

	errReplaced = errors.New("another program replaced it at that moment")
)

const maxShown = 100

// shorten keeps both ends of a long path.
func shorten(path string) string {
	if len(path) <= 2*maxShown {
		return path
	}

	return strings.ToValidUTF8(path[:maxShown], "") + "..." + strings.ToValidUTF8(path[len(path)-maxShown:], "")
}

// reason drops the path that errors of the os package carry, which can be very
// long, because each message here names the path itself.
func reason(err error) error {
	if failure, ok := errors.AsType[*fs.PathError](err); ok {
		return failure.Err
	}

	return err
}

func (c *Copy) cannotRemove(path string, err error) error {
	if errors.Is(err, syscall.EMFILE) {
		return fmt.Errorf("womm could not remove %q, which belongs to its clean copy: %w. It needs one open file for each folder above that one. Raise the hard limit on open files, which `ulimit -Hn` shows, to 2048 or more and try again. If you cannot, make sure that nothing is mounted in %q, and remove that folder by hand with `rm -rf`", shorten(path), reason(err), c.path)
	}

	return fmt.Errorf("womm could not remove %q, which belongs to its clean copy: %w. Make sure that no program is still using the copy, and try again. If that does not help, make sure that nothing is mounted in %q, and remove that folder by hand, with sudo if a container or another user made files in it", shorten(path), reason(err), c.path)
}

// isStop says whether git was stopped, or could not be. That has nothing to do
// with the project or the disk, and callers look for it.
func isStop(err error) bool {
	return errors.Is(err, git.ErrStopped) || errors.Is(err, git.ErrStillRunning)
}

func (c *Copy) cannotMake(err error) error {
	if isStop(err) {
		return err
	}

	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("another program made %q while womm was making its clean copy there. It is most likely left from an earlier run. Stop it and try again", c.path)
	}

	return fmt.Errorf("womm could not make its clean copy at %q: %w. Make sure that you may write there and that the disk is not full, then try again", c.path, err)
}
