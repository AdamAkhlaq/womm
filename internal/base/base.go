// Package base works out what a run tests: the commit at HEAD exactly as it is,
// or the result of merging it into a base branch. It only reads the project, and
// never contacts a remote.
package base

import (
	"context"
	"errors"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	configFile = "womm.yml"
	// none is the value that stands for no base branch.
	none = "none"
	// longestRead is in bytes, and far above what config.Parse accepts. It only
	// keeps womm from holding a huge file in memory.
	longestRead = 1 << 20
)

// Source says where the base came from, in words that can be printed.
type Source string

// The places a base can come from, the first that has one winning.
const (
	SourceFlag     Source = "--base"
	SourceFile     Source = "womm.yml"
	SourceRecorded Source = "the default branch recorded for origin"
)

// Reason says why a run tests the commit exactly as it is, in words that can be
// printed.
type Reason string

// The reasons for testing the commit exactly as it is. When several hold, the
// decision gives the first in this order.
const (
	ReasonDetached Reason = "HEAD is detached"
	ReasonNoBase   Reason = "the base is none"
	ReasonOnBase   Reason = "the current branch is the base branch"
)

// Decision is what a run tests.
type Decision struct {
	// Head is what git.Repository.Head gave, which was asked once. Use its commit
	// and not the name HEAD, which may have moved since.
	Head git.Head
	// Base is the name of the base branch. It is empty when the base is none, and
	// when Source is empty. Quote it when printing it, because git accepts invisible
	// characters and bytes that are not UTF-8.
	Base string
	// Source is where the base, or the choice of none, came from. It is empty when
	// HEAD is detached and there was no flag, because womm then looks for no base.
	Source Source
	// Reason is why the run tests the commit exactly as it is. It is empty when
	// the run tests the merge result.
	Reason Reason
}

// Exact reports whether the run tests the commit exactly as it is, and not the
// result of merging it into the base.
func (d *Decision) Exact() bool {
	return d.Reason != ""
}

// Resolve decides what a run on the repository tests. The flag is the value of
// --base, or nil when it was not given. The running version is that of womm
// itself, as config.Parse takes it. A run with --wip tests no commit, so it has
// no use for this.
//
// It returns a NameError for a base that is not a possible branch name, a
// FileError when womm.yml is needed and cannot be used, a RecordError when the
// default branch recorded for origin is needed and cannot be read, ErrNoBase when
// a base is needed and there is none, git.ErrNoCommits when there is nothing to
// test, and otherwise the error from internal/git, such as when the context ends.
func Resolve(ctx context.Context, repository *git.Repository, flag *string, running string) (*Decision, error) {
	decision := &Decision{}

	if flag != nil {
		if err := decision.choose(ctx, repository, *flag, SourceFlag); err != nil {
			return nil, err
		}
	}

	var err error

	decision.Head, err = repository.Head(ctx)
	if err != nil {
		return nil, err
	}

	if decision.Head.Branch == "" {
		decision.Reason = ReasonDetached

		return decision, nil
	}

	if flag == nil {
		if err := decision.find(ctx, repository, running); err != nil {
			return nil, err
		}
	}

	switch decision.Base {
	case "":
		decision.Reason = ReasonNoBase
	case decision.Head.Branch:
		decision.Reason = ReasonOnBase
	}

	return decision, nil
}

// find looks for the base in the places other than the flag.
func (d *Decision) find(ctx context.Context, repository *git.Repository, running string) error {
	setting, err := readSetting(ctx, repository, d.Head.Commit, running)
	if err != nil {
		return err
	}

	if setting != "" {
		return d.choose(ctx, repository, setting, SourceFile)
	}

	branch, recorded, err := repository.DefaultBranch(ctx)
	if failure, ok := errors.AsType[*git.CommandError](err); ok {
		return &RecordError{Err: failure}
	}

	if err != nil {
		return err
	}

	if !recorded {
		return ErrNoBase
	}

	if err := checkName(ctx, repository, branch, SourceRecorded); err != nil {
		return err
	}

	d.Base, d.Source = branch, SourceRecorded

	return nil
}

// choose takes a base that a person wrote, which may be none.
func (d *Decision) choose(ctx context.Context, repository *git.Repository, value string, source Source) error {
	d.Source = source

	if value == none {
		return nil
	}

	d.Base = value

	return checkWritten(ctx, repository, value, source)
}

// readSetting returns base as womm.yml sets it in a commit, or nothing when the
// file or the setting is not there.
func readSetting(ctx context.Context, repository *git.Repository, commit, running string) (string, error) {
	content, err := repository.ReadFileUpTo(ctx, commit, configFile, longestRead)

	switch {
	case errors.Is(err, git.ErrFileNotInCommit):
		return "", nil
	case errors.Is(err, git.ErrNotRegularFile):
		return "", &FileError{Commit: commit, Err: git.ErrNotRegularFile}
	case errors.Is(err, git.ErrFileTooLarge):
		return "", &FileError{Commit: commit, Err: errHuge}
	case err != nil:
		return "", err
	}

	settings, err := config.Parse(content, running)
	if err != nil {
		return "", &FileError{Commit: commit, Err: err}
	}

	return settings.Base, nil
}
