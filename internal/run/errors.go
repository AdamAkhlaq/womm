package run

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

// The exit codes of a run.
const (
	ExitPassed      = 0
	ExitFailed      = 1
	ExitUsage       = 2
	ExitCouldNotRun = 4
	ExitInterrupted = 130
)

var errHuge = errors.New("the file is far too large to be a womm.yml. Check that it is the right file, correct it and try again")

// ConfigError means that the snapshot has no womm.yml that womm can use.
type ConfigError struct {
	// Head is the full hash of the commit at HEAD.
	Head string
	// Snapshot is where womm looked for the file.
	Snapshot snapshot.Snapshot
	// Err is a *config.ParseError or holds a *pattern.SelectError, or says why there
	// was nothing to parse.
	Err error
}

func (e *ConfigError) Error() string {
	if e.Snapshot.Kind == snapshot.Merged {
		return fmt.Sprintf("womm cannot use womm.yml as it is after merging commit %s into its base %s:\n%v\nThe base may have changed the file. Correct it on your branch and commit it, or, if the base has a correction, merge the base into your branch. With --base none womm tests your commit exactly as it is", e.Head, e.Snapshot.Base, e.Err)
	}

	if e.Snapshot.Kind == snapshot.WorkInProgress {
		reason := e.Err.Error()

		// The words of these are for a commit.
		switch {
		case errors.Is(e.Err, git.ErrFileNotInCommit):
			reason = "there is no such file, or git ignores it. Add it, or take it out of .gitignore, and try again"
		case errors.Is(e.Err, git.ErrNotRegularFile):
			reason = "it is not a regular file. Put a regular file in its place and try again"
		}

		return fmt.Sprintf("womm cannot use womm.yml as it is in your working files:\n%s\nWith `--wip` nothing has to be committed", reason)
	}

	return fmt.Sprintf("womm cannot use womm.yml in commit %s:\n%v\nwomm reads it from the commit and not from your working files, so commit any correction", e.Snapshot.Commit, e.Err)
}

func (e *ConfigError) Unwrap() error {
	return e.Err
}

// UnknownCheckError means that Options.Only names a check that womm.yml does not have.
type UnknownCheckError struct {
	Name string
	// Checks has the names that there are, in the order of womm.yml.
	Checks []string
	// Kind is that of the snapshot that has the womm.yml.
	Kind snapshot.Kind
}

func (e *UnknownCheckError) Error() string {
	text := fmt.Sprintf("womm.yml has no check named %q. Its checks are: %s. Give `--only` one of these names", e.Name, strings.Join(e.Checks, ", "))
	if e.Kind != snapshot.WorkInProgress {
		text += ". womm reads womm.yml from the commit and not from your working files, so commit a check that you have just added"
	}

	return text
}

// uncheckedError is an error that came after womm.yml was found to be good, but
// for a version of womm that could not be checked.
type uncheckedError struct {
	err error
}

func (e *uncheckedError) Error() string {
	return e.err.Error()
}

func (e *uncheckedError) Unwrap() error {
	return e.err
}

// RequiresUnchecked reports whether an error comes with a womm.yml that asks for
// a version of womm, while the running one is a development build. The file may be
// right for the womm that it asks for, so whoever prints the error must say so.
func RequiresUnchecked(err error) bool {
	if _, ok := errors.AsType[*uncheckedError](err); ok {
		return true
	}

	problem, ok := errors.AsType[*config.ParseError](err)

	return ok && problem.RequiresUnchecked
}

// ExitCode returns the exit code for an error that ended a run before it came to
// a result. The error's own text is the message.
//
// It never gives a code that says anything about a check. An error that it does
// not know, and even no error, means that womm could not run.
func ExitCode(err error) int {
	// An interruption comes first, whatever else went wrong meanwhile.
	if errors.Is(err, git.ErrStopped) || errors.Is(err, context.Canceled) {
		return ExitInterrupted
	}

	for _, wrong := range []error{base.ErrNoBase, snapshot.ErrNoSuchBranch, snapshot.ErrBranchNotCommit, snapshot.ErrNotBranchName} {
		if errors.Is(err, wrong) {
			return ExitUsage
		}
	}

	_, badConfig := errors.AsType[*ConfigError](err)
	_, badFile := errors.AsType[*base.FileError](err)
	_, badName := errors.AsType[*base.NameError](err)
	_, badRecord := errors.AsType[*base.RecordError](err)

	_, badCheck := errors.AsType[*UnknownCheckError](err)
	_, badRepository := errors.AsType[*github.RepositoryError](err)

	if badConfig || badFile || badName || badRecord || badCheck || badRepository {
		return ExitUsage
	}

	return ExitCouldNotRun
}

// interrupted returns the error of a step, or git.ErrStopped if womm was told to
// stop by now. Such an error still holds the one of the step.
func interrupted(ctx context.Context, stopNow <-chan struct{}, err error) error {
	select {
	case <-stopNow:
	case <-ctx.Done():
	default:
		return err
	}

	stopped, noticed := git.ErrStopped, errors.Is(err, git.ErrStopped)
	if noticed {
		stopped = err
	}

	// The step does not know the cause if the channel was closed first.
	if cause := context.Cause(ctx); cause != nil && !errors.Is(stopped, cause) {
		stopped = fmt.Errorf("%w (%w)", stopped, cause)
	}

	if err == nil || noticed {
		return stopped
	}

	return fmt.Errorf("%w\nBefore that: %w", stopped, err)
}
