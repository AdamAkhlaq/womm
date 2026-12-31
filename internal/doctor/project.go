package doctor

import (
	"context"
	"errors"
	"fmt"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/survivors"
	"github.com/AdamAkhlaq/womm/internal/unsupported"
)

const (
	configFile = "womm.yml"

	// longestRead is in bytes, and the same as for a run.
	longestRead = 1 << 20

	fromCommit = "womm reads it from the commit and not from your working files, so commit any correction"
	unchecked  = "This development build of womm cannot check the version that `requires` asks for. Use a released womm if something in the file is not understood"
)

var errHuge = errors.New("the file is far too large to be a womm.yml. Check that it is the right file, correct it and try again")

// lookForLeftovers holds the lock of the working folder, without which a run that goes on
// would look like one that was killed.
func (e *examination) lookForLeftovers(context.Context) (string, error) {
	path, err := e.storage.LockPath()
	if err != nil {
		return "", err
	}

	held, err := lock.Acquire(path)
	if _, ok := errors.AsType[*lock.HeldError](err); ok {
		return "", &noteError{"another womm is using this folder, most likely a run that is going on, so womm did not look for what a killed run left"}
	}

	if err != nil {
		return "", err
	}

	runs, err := e.storage.RunsPath()
	if err == nil {
		err = survivors.Look(runs)
	}

	releaseErr := held.Release()

	if _, ok := errors.AsType[*survivors.StillRunningError](err); ok {
		return "", &problemError{errors.Join(err, releaseErr)}
	}

	return "nothing was found that a killed run left", errors.Join(err, releaseErr)
}

func (e *examination) readConfig(ctx context.Context) (string, error) {
	content, err := e.project.ReadFileUpTo(ctx, e.head.Commit, configFile, longestRead)

	switch {
	case errors.Is(err, git.ErrFileNotInCommit) && e.inWorkingFiles(configFile):
		return "", &problemError{fmt.Errorf("commit %s has no womm.yml, but your working files do. Commit it: womm reads it from the commit", e.commit())}
	case errors.Is(err, git.ErrFileNotInCommit):
		return "", &problemError{fmt.Errorf("commit %s has no womm.yml. Write one at the top of the repository and commit it", e.commit())}
	case errors.Is(err, git.ErrFileTooLarge):
		return "", &problemError{errHuge}
	case err != nil:
		return "", problemIf(err, git.ErrNotRegularFile)
	}

	settings, err := config.Parse(content, e.Version)
	if err != nil {
		text := "\n" + fromCommit
		if problem, ok := errors.AsType[*config.ParseError](err); ok && problem.RequiresUnchecked {
			text += ".\n" + unchecked
		}

		return "", &problemError{fmt.Errorf("womm cannot use it as it is in commit %s:\n%w%s", e.commit(), err, text)}
	}

	e.config = settings
	text := "valid at HEAD, with " + count(len(settings.Checks), "check")

	if settings.RequiresUnchecked {
		return "", &noteError{text + ". " + unchecked}
	}

	return text, nil
}

// findBase asks nobody whether the base is still there, because that needs the network.
func (e *examination) findBase(ctx context.Context) (string, error) {
	decision, err := base.Resolve(ctx, e.project, nil, e.Version)

	_, badName := errors.AsType[*base.NameError](err)
	_, badRecord := errors.AsType[*base.RecordError](err)

	if badName || badRecord {
		return "", &problemError{err}
	}

	if err != nil {
		return "", problemIf(err, base.ErrNoBase)
	}

	switch decision.Reason {
	case base.ReasonDetached:
		return "none is needed, because HEAD is detached", nil
	case base.ReasonNoBase:
		return fmt.Sprintf("none, from %s, so the commit is tested exactly as it is", decision.Source), nil
	case base.ReasonOnBase:
		return fmt.Sprintf("%q, from %s, which is the current branch", decision.Base, decision.Source), nil
	}

	return fmt.Sprintf("%q, from %s. womm did not ask origin whether it is still there", decision.Base, decision.Source), nil
}

func (e *examination) lookAtFiles(ctx context.Context) (string, error) {
	err := unsupported.Check(ctx, e.project, e.head.Commit)
	if _, ok := errors.AsType[*unsupported.ContentError](err); ok {
		return "", &problemError{err}
	}

	return "no submodules and no Git LFS files", err
}

func (e *examination) findRepository(ctx context.Context) (string, error) {
	found, err := github.FindRepository(ctx, e.config.Repo, e.Environ, e.project)
	if _, ok := errors.AsType[*github.RepositoryError](err); ok {
		return "", &problemError{fmt.Errorf("%w.\nwomm needs it to mark a commit. Nothing is marked with --no-mark, --wip or --only, so those need none", err)}
	}

	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%s, from %s. womm did not ask GitHub about it", found, found.Source), nil
}
