package copyfiles

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
)

var (
	// ErrPath means that an entry is not a clean path of a file inside the
	// repository. Reading womm.yml refuses these already.
	ErrPath = errors.New("a `copy` entry must be the path of a file from the repository root, with no `..`, needless `.` or `/`, or character U+0000, and not in the .git folder. Correct it in womm.yml and try again")
	// ErrDuplicate means that an entry is listed twice.
	ErrDuplicate = errors.New("`copy` lists this file twice. Remove one of the two from womm.yml and try again")
	// ErrMissing means that the working folder has no such file.
	ErrMissing = errors.New("this `copy` file does not exist. womm reads it from the working folder it was started in, and a linked worktree has files of its own. Create the file there, or remove it from `copy` in womm.yml, and try again")
	// ErrDanglingLink means that the file is a link to something that does not
	// exist.
	ErrDanglingLink = errors.New("this `copy` file is a symbolic link to something that does not exist. Correct the link, or put the file itself there, and try again")
	// ErrLinkLoop means that links lead to each other.
	ErrLinkLoop = errors.New("the symbolic links at this `copy` file never reach a file. Correct them, or put the file itself there, and try again")
	// ErrLeavesProject means that a link that is not the entry itself leads out of
	// the working folder.
	ErrLeavesProject = errors.New("this `copy` file leads out of the working folder through a link that is not the file itself. womm does not follow such a link, because the repository could have brought it. Make the `copy` file a link to where the file really is, or put the file itself there, and try again")
	// ErrNotRegularFile means that an entry is, or links to, something other than
	// a regular file.
	ErrNotRegularFile = errors.New("a `copy` entry must be a regular file, not a folder, a named pipe or a device. Name each file that is needed, or put a regular file there, and try again")
	// ErrBehindLink means that a folder in an entry's path is a symbolic link in
	// the working folder.
	ErrBehindLink = errors.New("a folder in the path of this `copy` file is a symbolic link. womm does not follow one, because the repository could have brought it. Name a path without links in womm.yml, or make the file itself the link, and try again")
	// ErrBehindCommittedLink means that a folder in an entry's path is a symbolic
	// link in the clean copy.
	ErrBehindCommittedLink = errors.New("what is being tested has a symbolic link where the path of this `copy` file needs a folder, so the file would land somewhere else. Replace the link in the repository with a folder, or name another path in womm.yml, and commit that. Then try again")
	// ErrNotFolder means that a file is where an entry's path needs a folder.
	ErrNotFolder = errors.New("part of the path of this `copy` file is not a folder. Correct the path in womm.yml, or replace what is there with a folder, and try again")
	// ErrNameTooLong means that the file system does not take names this long.
	ErrNameTooLong = errors.New("the path of this `copy` file, or of what it links to, is longer than the file system allows. Use a shorter one and try again")
	// ErrOtherRepository means that the file belongs to a submodule or to another
	// repository inside the working folder.
	ErrOtherRepository = errors.New("this `copy` file is inside a submodule or another git repository, which has tracked files and ignore rules of its own. Keep the file outside that folder, name it there in womm.yml, and try again")
	// ErrTracked means that git tracks the file.
	ErrTracked = errors.New("git tracks this `copy` file, or one whose name the file system takes for the same, so the clean copy has it as it was committed. Remove it from `copy` in womm.yml. If it was committed by mistake, run `git rm --cached` on it, add it to .gitignore and commit, unless you use --wip. Then try again")
	// ErrNotIgnored means that git neither tracks nor ignores the file.
	ErrNotIgnored = errors.New("git does not ignore this `copy` file. Remove it from `copy` in womm.yml and commit both, unless you use --wip. Or add it to .gitignore if it must stay out of the repository, and try again")
	// ErrChanged means that the working folder or git's index changed while a link
	// was judged.
	ErrChanged = errors.New("this `copy` file is a symbolic link, and it or git's index changed while womm looked at it. Wait until nothing else works in the folder and try again")
	// ErrIndexLocked means that git has its index locked.
	ErrIndexLocked = errors.New("this file is there while git changes the working folder, and womm cannot tell meanwhile whether a `copy` file that is a symbolic link belongs to the repository. Wait until git is done and try again. If no git command is running, one that crashed left the file: remove it")
	// ErrTooLarge means that the file is over the limit for one file.
	ErrTooLarge = fmt.Errorf("this `copy` file is larger than %d MiB, and womm holds these files in memory. Remove it from `copy` in womm.yml, and let `setup` or a check fetch or make it instead", maxSize>>20)
	// ErrTotalTooLarge means that the files so far are over the limit together.
	ErrTotalTooLarge = fmt.Errorf("the `copy` files up to this one are larger than %d MiB together, and womm holds them in memory. Remove some from `copy` in womm.yml, and let `setup` or a check fetch or make them instead", maxTotal>>20)
	// ErrExists means that the clean copy already has something at the path.
	ErrExists = errors.New("the clean copy already has something at the path of this `copy` file: a committed file, or another `copy` file. On macOS a name that differs only in capitals is the same one. Remove the entry from `copy` in womm.yml, or stop tracking the committed file, and try again")
)

// cannotRead explains why a file could not be looked at or read. The caller has
// dealt with one that does not exist.
func cannotRead(err error) error {
	switch {
	case errors.Is(err, syscall.ELOOP):
		return ErrLinkLoop
	case errors.Is(err, syscall.ENAMETOOLONG):
		return ErrNameTooLong
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("womm may not read this `copy` file: %w. Give yourself permission to read it and to open the folders above it, then try again", err)
	default:
		return fmt.Errorf("womm could not read this `copy` file: %w. Correct the problem and try again", err)
	}
}

func cannotReadIndex(err error) error {
	return fmt.Errorf("womm could not read git's index: %w. Correct the problem and try again", err)
}

func cannotWrite(err error) error {
	return fmt.Errorf("womm could not write this `copy` file: %w. Make sure that the disk is not full, then try again", err)
}
