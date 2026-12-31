package git

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrNotInstalled means that there is no git on PATH.
	ErrNotInstalled = errors.New("git was not found on PATH. Install git " + oldestSupported + " or newer and try again")
	// ErrNotRepository means that neither the folder nor any folder above it is
	// a repository.
	ErrNotRepository = errors.New("this folder is not in a git repository. Run womm from inside a repository")
	// ErrBareRepository means that the repository has no working tree.
	ErrBareRepository = errors.New("this is a bare repository, which has no working files. Run womm from a clone or a worktree of it")
	// ErrInsideGitDir means that the folder is in a repository's git directory
	// and not in its working tree.
	ErrInsideGitDir = errors.New("this folder is inside a repository's git directory. Run womm from the project's own files")
	// ErrOutsideWorkTree means that the repository's core.worktree setting puts
	// its working files in a folder that does not hold this one.
	ErrOutsideWorkTree = errors.New("the repository here keeps its files in another folder, which its core.worktree setting names. Run womm from that repository's files, or correct the setting")
	// ErrNoCommits means that the current branch has no commit yet.
	ErrNoCommits = errors.New("the current branch has no commits yet. Commit your work and try again")
	// errUnreadableHead means that git found HEAD, or the branch it names, and
	// could not make sense of it.
	errUnreadableHead = errors.New("git could not read what HEAD points at. Run `git fsck` to find what is damaged, correct it and try again")
	// errNotHandedOn means that git was not started, because it could not have the
	// file that Alive gives.
	errNotHandedOn = errors.New("git could not be given its files")
	// ErrFileNotInCommit means that a commit holds nothing at the path.
	ErrFileNotInCommit = errors.New("the file is not in the commit. Add it, commit it and try again")
	// ErrUncleanPath means that a path is not written the way git stores paths.
	ErrUncleanPath = errors.New("the path must be relative to the top of the repository, with no needless `.`, `..` or `/`. Correct it and try again")
	// ErrNotRegularFile means that a commit holds something other than a regular
	// file at the path: a folder, a symbolic link or a submodule.
	ErrNotRegularFile = errors.New("the path is not a regular file in the commit. Replace it with a regular file, commit it and try again")
	// ErrFileTooLarge means that a file of a commit is larger than the caller
	// wanted to read.
	ErrFileTooLarge = errors.New("the file is too large for womm to read. Check that it is the right file, make it smaller, commit it and try again")
	// ErrMoved means that the path to a repository no longer leads there, or that
	// the repository is gone.
	ErrMoved = errors.New("the path no longer leads to the repository that womm found there. Go to the project's folder again and run womm there")
	// ErrStopped means that womm stopped git, or did not start it, because the
	// context had ended or the StopNow channel was closed.
	ErrStopped = errors.New("git was stopped before it finished, because womm was told to stop. Run womm again to start over")
	// ErrStillRunning means that womm could not stop everything in git's process
	// group, so something may still be writing where git was at work.
	ErrStillRunning = errors.New("something that git started may still be running and changing files")
)

// TooOldError means that the installed git is older than womm supports.
type TooOldError struct {
	// Found is the installed version, as git prints it.
	Found string
}

func (e *TooOldError) Error() string {
	return fmt.Sprintf("git %s is too old, and womm needs git %s or newer. Update git and try again", e.Found, oldestSupported)
}

// CommandError means that git ran and did not succeed.
type CommandError struct {
	// Args are the arguments the caller gave, without the program name and with
	// the user name and password removed from any address.
	Args []string
	// ExitCode is -1 when a signal ended git.
	ExitCode int
	// Stderr is the end of what git printed, cleaned like Args. It is for people
	// to read: the wording changes between versions of git, so no code may depend
	// on it.
	Stderr string
}

func (e *CommandError) Error() string {
	outcome := fmt.Sprintf("failed with exit code %d", e.ExitCode)
	if e.ExitCode < 0 {
		outcome = "was ended by a signal"
	}

	detail := "It printed no reason"
	if e.Stderr != "" {
		detail = "It printed:\n" + e.Stderr
	}

	return fmt.Sprintf("git %s %s. %s\nCorrect the problem and try again", strings.Join(e.Args, " "), outcome, detail)
}

// runError means that git could not be started, or that womm could not talk to it.
// The system says that a file is missing, also when it means the folder, so the
// text names the folder unless that is empty.
type runError struct {
	command, folder string
	err             error
}

func (e *runError) Error() string {
	place := ""
	if e.folder != "" {
		place = fmt.Sprintf(" in %q", e.folder)
	}

	return fmt.Sprintf("could not run %s%s: %v. Check that the folder exists and that git works there, then try again", e.command, place, e.err)
}

func (e *runError) Unwrap() error {
	return e.err
}

func exitedWith(err error, code int) bool {
	failure, ok := errors.AsType[*CommandError](err)

	return ok && failure.ExitCode == code
}
