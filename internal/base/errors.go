package base

import (
	"errors"
	"fmt"
)

// ErrNoBase means that a base is needed and nothing names one.
var ErrNoBase = errors.New(`womm could not tell which branch this one will be merged into: the last commit has no womm.yml that sets "base", and the project has no default branch recorded for origin. Set "base" in womm.yml, such as "base: main", and commit it, or give the branch with --base. To test the commit exactly as it is, use --base none. If the project has an origin, you can also run: git remote set-head origin --auto. It asks origin for its default branch and records it in the project's git directory`)

// NameError means that a base is not a branch name womm can use.
type NameError struct {
	// Name is the base as it was given.
	Name   string
	Source Source

	problem string
	advice  string
}

func (e *NameError) Error() string {
	advice := e.advice

	switch e.Source {
	case SourceFlag:
	case SourceFile:
		advice = "Correct it in womm.yml and commit the file, or give the base with --base. " + advice
	case SourceRecorded:
		advice = `Set "base" in womm.yml and commit the file, or give the base with --base`
	}

	return fmt.Sprintf("%q, from %s, cannot be the base: %s. %s", e.Name, e.Source, e.problem, advice)
}

// FileError means that womm.yml is in the commit at HEAD, and womm cannot tell
// which base it sets.
type FileError struct {
	// Commit is the full hash of the commit the file was read from.
	Commit string
	// Err is a *config.ParseError or git.ErrNotRegularFile.
	Err error
}

func (e *FileError) Error() string {
	return fmt.Sprintf("womm could not read \"base\" from womm.yml in commit %s:\n%v\nwomm reads it from the commit and not from your working files, so commit any correction, or give the base with --base", e.Commit, e.Err)
}

func (e *FileError) Unwrap() error {
	return e.Err
}
