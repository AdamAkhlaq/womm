package copyfiles

import "errors"

var (
	// ErrPath means that an entry is not a clean path of a file inside the
	// repository. Reading womm.yml refuses these already.
	ErrPath = errors.New("a `copy` entry must be the path of a file from the repository root, with no `..`, needless `.` or `/`, and not in the .git folder. Correct it in womm.yml and try again")
	// ErrDuplicate means that an entry is listed twice.
	ErrDuplicate = errors.New("`copy` lists this file twice. Remove one of the two from womm.yml and try again")
	// ErrMissing means that the working folder has no such file.
	ErrMissing = errors.New("this `copy` file does not exist. womm reads it from the working folder it was started in, and a linked worktree has files of its own. Create the file there, or remove it from `copy` in womm.yml, and try again")
	// ErrDanglingLink means that the file is a link to something that does not
	// exist.
	ErrDanglingLink = errors.New("this `copy` file is a symbolic link to something that does not exist. Correct the link, or put the file itself there, and try again")
	// ErrNotRegularFile means that an entry is, or links to, something other than
	// a regular file.
	ErrNotRegularFile = errors.New("a `copy` entry must be a regular file, not a folder, a named pipe or a device. Name each file that is needed, or put a regular file there, and try again")
	// ErrBehindLink means that a folder in an entry's path is a symbolic link, in
	// the working folder or in the clean copy.
	ErrBehindLink = errors.New("a folder in the path of this `copy` file is a symbolic link. womm does not follow one, because a link in the repository could lead to files outside it. Name a path without links in womm.yml, or make the file itself the link, and try again")
	// ErrNotFolder means that a file is where an entry's path needs a folder.
	ErrNotFolder = errors.New("part of the path of this `copy` file is not a folder. Correct the path in womm.yml, or move away what is there, and try again")
	// ErrOtherName means that the file system took a link with another spelling
	// for the entry.
	ErrOtherName = errors.New("the working folder holds a symbolic link whose name differs from this `copy` entry, for example in capitals. Write the name in womm.yml as it is in the folder, and try again")
	// ErrTracked means that git tracks the file.
	ErrTracked = errors.New("git tracks this `copy` file, so the clean copy has it as it was committed. Remove it from `copy` in womm.yml. If it was committed by mistake, run `git rm --cached` on it, add it to .gitignore and commit. Then try again")
	// ErrNotIgnored means that git neither tracks nor ignores the file.
	ErrNotIgnored = errors.New("git does not ignore this `copy` file. Commit it and remove it from `copy` in womm.yml, or add it to .gitignore if it must stay out of the repository, and try again")
	// ErrTooLarge means that the file is over the limit.
	ErrTooLarge = errors.New("this `copy` file is larger than 10 MiB, and womm holds these files in memory. Remove it from `copy` in womm.yml, and let `setup` or a check fetch or make it instead")
	// ErrExists means that the clean copy already has something at the path.
	ErrExists = errors.New("the clean copy already has something at the path of this `copy` file: a committed file, or another `copy` file. On macOS a name that differs only in capitals is the same one. Remove the entry from `copy` in womm.yml, or stop tracking the committed file, and try again")
)
