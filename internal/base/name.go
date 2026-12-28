package base

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	onlyTheName = `Write only the branch's name, such as "main"`

	// maxName is the length in bytes above which no name is given to git. No git
	// tried can make a branch with a longer name.
	maxName = 4096
)

// mistakenPrefixes start names that git accepts, but that almost certainly mean
// the branch after them. The first that fits counts, so a longer one goes before
// its own start.
var mistakenPrefixes = []string{
	"refs/heads/", "refs/remotes/origin/", "refs/", "heads/", "remotes/origin/", "origin/",
}

// checkWritten refuses what checkName refuses, and names that git accepts but
// that a person almost certainly wrote by mistake.
func checkWritten(ctx context.Context, repository *git.Repository, name string, source Source) error {
	if err := checkName(ctx, repository, name, source); err != nil {
		return err
	}

	if strings.EqualFold(name, none) {
		return &NameError{
			Name: name, Source: source,
			problem: `"none" is written in lowercase`,
			advice:  `Write "none" to test the commit exactly as it is, or the name of a branch`,
		}
	}

	prefix := mistakenPrefix(name)
	if prefix == "" {
		return nil
	}

	refused := &NameError{Name: name, Source: source, problem: fmt.Sprintf("a base is named without %q", prefix), advice: onlyTheName}

	branch := strings.TrimPrefix(name, prefix)
	if prefix == "refs/" || strings.EqualFold(branch, none) || mistakenPrefix(branch) != "" {
		return refused
	}

	err := checkName(ctx, repository, branch, source)
	if _, ok := errors.AsType[*NameError](err); ok {
		return refused
	}

	// Anything else says nothing about the name, such as being stopped.
	if err != nil {
		return err
	}

	refused.advice = fmt.Sprintf("Did you mean %s?", quote(branch))

	return refused
}

func mistakenPrefix(name string) string {
	for _, prefix := range mistakenPrefixes {
		if strings.HasPrefix(name, prefix) {
			return prefix
		}
	}

	return ""
}

// checkName refuses a name that no branch can have. Git is asked about the full
// reference, so the name can neither be read as an option nor as shorthand for
// another branch, such as "@{-1}". That form accepts three names which git does
// not let a branch have, or reads as HEAD.
func checkName(ctx context.Context, repository *git.Repository, name string, source Source) error {
	if len(name) > maxName {
		return &NameError{Name: name, Source: source, problem: "it is too long for the name of a branch", advice: onlyTheName}
	}

	refused := &NameError{Name: name, Source: source, problem: "git does not accept it as the name of a branch", advice: onlyTheName}

	// No argument of a program can hold the character U+0000.
	if strings.HasPrefix(name, "-") || name == "HEAD" || name == "@" || strings.ContainsRune(name, 0) {
		return refused
	}

	_, err := repository.Run(ctx, &git.Command{Args: []string{"check-ref-format", "refs/heads/" + name}})
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == 1 {
		return refused
	}

	return err
}
