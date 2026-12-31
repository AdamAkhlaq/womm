package doctor

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
	unmarked   = "With --no-mark, --wip or --only nothing is marked, so they can do without this, but not without what else a run needs"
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
	if !errors.Is(err, git.ErrFileNotInCommit) {
		return e.parse(content, err, "commit "+e.commit(), "valid at HEAD", fromCommit)
	}

	name, commit, err := e.addedOnBase(ctx)
	if err != nil {
		return "", err
	}

	if commit != "" {
		content, err := e.project.ReadFileUpTo(ctx, commit, configFile, longestRead)
		where := fmt.Sprintf("the base %q, as last fetched", name)

		text, err := e.parse(content, err, where, "valid", "HEAD has none, so a run uses that of the base. Correct it there, run `git fetch origin` and try again")
		if note, ok := errors.AsType[*noteError](err); ok {
			text, err = note.text, nil
		}

		if err != nil {
			return "", err
		}

		return "", &noteError{fmt.Sprintf("not at HEAD, but %s, has one: %s. A run tests the merge result, and so uses that one", where, text)}
	}

	text := fmt.Sprintf("commit %s has no womm.yml. Write one at the top of the repository and commit it", e.commit())
	if e.inWorkingFiles(configFile) {
		text = fmt.Sprintf("commit %s has no womm.yml, but your working files do. Commit it: womm reads it from the commit", e.commit())
	}

	if name != "" {
		text += fmt.Sprintf(". womm found none to merge from the base %q either, as far as this project has fetched it. If the base has one by now, run `git fetch origin` and try again, or update the branch from the base", name)
	}

	return "", &problemError{errors.New(text)}
}

// parse takes the content of womm.yml, or the error from reading it. The advice is for a
// file that womm cannot use.
func (e *examination) parse(content []byte, err error, where, valid, advice string) (string, error) {
	switch {
	case errors.Is(err, git.ErrFileTooLarge):
		return "", &problemError{errHuge}
	case err != nil:
		return "", problemIf(err, git.ErrNotRegularFile)
	}

	settings, err := config.Parse(content, e.Version)
	if err != nil {
		text := "\n" + advice
		if problem, ok := errors.AsType[*config.ParseError](err); ok && problem.RequiresUnchecked {
			text += ".\n" + unchecked
		}

		return "", &problemError{fmt.Errorf("womm cannot use it as it is in %s:\n%w%s", where, err, text)}
	}

	e.config = settings
	text := valid + ", with " + count(len(settings.Checks), "check")

	if settings.RequiresUnchecked {
		return "", &noteError{text + ". " + unchecked}
	}

	return text, nil
}

// addedOnBase returns the base that a run would merge, if any, and its commit as last
// fetched if that adds the womm.yml that HEAD lacks. If the branch itself removed the file, a merge does not
// bring it back.
func (e *examination) addedOnBase(ctx context.Context) (name, commit string, err error) {
	decision, err := e.resolve(ctx)
	if _, ok := errors.AsType[*problemError](err); ok || (err == nil && decision.Exact()) {
		return "", "", nil
	}

	if err != nil {
		return "", "", err
	}

	commit, err = e.fetched(ctx, decision.Base)
	if err != nil || commit == "" {
		return decision.Base, "", err
	}

	common, err := e.ask(ctx, "merge-base", e.head.Commit, commit)
	if err != nil || common == "" {
		return decision.Base, "", err
	}

	for _, each := range []struct {
		commit string
		has    bool
	}{{commit, true}, {common, false}} {
		_, err := e.project.ReadFileUpTo(ctx, each.commit, configFile, longestRead)
		missing := errors.Is(err, git.ErrFileNotInCommit)

		if err != nil && !missing && !errors.Is(err, git.ErrFileTooLarge) && !errors.Is(err, git.ErrNotRegularFile) {
			return "", "", err
		}

		if missing == each.has {
			return decision.Base, "", nil
		}
	}

	return decision.Base, commit, nil
}

// fetched returns the commit of a branch of origin as the project last fetched it, or
// nothing if it has none.
func (e *examination) fetched(ctx context.Context, branch string) (string, error) {
	return e.ask(ctx, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch+"^{commit}")
}

// ask returns the commit that git prints, or nothing if git answers that there is none.
func (e *examination) ask(ctx context.Context, args ...string) (string, error) {
	output, err := e.project.Run(ctx, &git.Command{Args: args})
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == 1 {
		return "", nil
	}

	return strings.TrimSpace(string(output)), err
}

func (e *examination) resolve(ctx context.Context) (*base.Decision, error) {
	decision, err := base.Resolve(ctx, e.project, nil, e.Version)

	_, badName := errors.AsType[*base.NameError](err)
	_, badRecord := errors.AsType[*base.RecordError](err)

	if badName || badRecord {
		return nil, &problemError{err}
	}

	return decision, problemIf(err, base.ErrNoBase)
}

// findBase asks nobody whether the base is still there, because that needs the network.
func (e *examination) findBase(ctx context.Context) (string, error) {
	decision, err := e.resolve(ctx)
	if err != nil {
		return "", err
	}

	e.exact = decision.Exact()

	switch decision.Reason {
	case base.ReasonDetached:
		return "none is needed, because HEAD is detached", nil
	case base.ReasonNoBase:
		return fmt.Sprintf("none, from %s, so the commit is tested exactly as it is", decision.Source), nil
	case base.ReasonOnBase:
		return fmt.Sprintf("%q, from %s, which is the current branch", decision.Base, decision.Source), nil
	}

	return e.canGetBase(ctx, decision)
}

// canGetBase says whether a run could get the base from anywhere.
func (e *examination) canGetBase(ctx context.Context, decision *base.Decision) (string, error) {
	const (
		noOrigin = "the project has no remote called origin with an address"
		noMerge  = "womm did not try to merge it either"
	)

	named := fmt.Sprintf("%q, from %s", decision.Base, decision.Source)

	// The address is not kept, because it can hold a password.
	_, hasOrigin, err := e.project.OriginURL(ctx)
	if err != nil {
		return "", err
	}

	if hasOrigin {
		return named + ". womm did not ask origin whether it is still there, and did not try to merge it", nil
	}

	commit, err := e.fetched(ctx, decision.Base)
	if err != nil {
		return "", err
	}

	if commit == "" {
		return "", &problemError{fmt.Errorf("%s, cannot be fetched, because %s, and there is no copy of it from an earlier fetch. A run needs it, also with --no-mark. Add the remote with `git remote add origin` and the address, or give the one you have that name with `git remote rename`. Or use --base none to test the commit exactly as it is", named, noOrigin)}
	}

	return "", &noteError{fmt.Sprintf("%s. Since %s, a run uses the base as it was last fetched. %s", named, noOrigin, noMerge)}
}

func (e *examination) lookAtFiles(ctx context.Context) (string, error) {
	const (
		fine   = "no submodules and no Git LFS files at HEAD"
		merged = "If a run merges the base, the merge result decides, and womm did not try the merge"
	)

	err := unsupported.Check(ctx, e.project, e.head.Commit)

	switch _, found := errors.AsType[*unsupported.ContentError](err); {
	case found && !e.exact:
		return "", &problemError{fmt.Errorf("%w.\nThis is about HEAD. %s. So a run can still pass if the base has removed what is listed", err, merged)}
	case found:
		return "", &problemError{err}
	case !e.exact:
		return fine + ". " + merged, err
	}

	return fine, err
}

func (e *examination) findRepository(ctx context.Context) (string, error) {
	found, err := github.FindRepository(ctx, e.config.Repo, e.Environ, e.project)
	if _, ok := errors.AsType[*github.RepositoryError](err); ok {
		return "", &problemError{fmt.Errorf("%w.\nwomm needs it to mark a commit. %s", err, unmarked)}
	}

	if err != nil {
		return "", err
	}

	e.repository = found

	return fmt.Sprintf("%s, from %s", found, found.Source), nil
}
