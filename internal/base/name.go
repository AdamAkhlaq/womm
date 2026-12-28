package base

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const onlyTheName = `Write only the branch's name, such as "main"`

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

	for _, prefix := range []string{"refs/heads/", "refs/remotes/origin/", "refs/", "origin/"} {
		branch, found := strings.CutPrefix(name, prefix)
		if !found {
			continue
		}

		advice := onlyTheName
		if prefix != "refs/" && checkWritten(ctx, repository, branch, source) == nil {
			advice = fmt.Sprintf("Did you mean %q?", branch)
		}

		return &NameError{Name: name, Source: source, problem: fmt.Sprintf("a base is named without %q", prefix), advice: advice}
	}

	return nil
}

// checkName refuses a name that no branch can have. Git is asked about the full
// reference, so the name can neither be read as an option nor as shorthand for
// another branch, such as "@{-1}". That form accepts three names which git does
// not let a branch have, or reads as HEAD.
func checkName(ctx context.Context, repository *git.Repository, name string, source Source) error {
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
