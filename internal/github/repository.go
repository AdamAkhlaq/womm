// Package github finds the GitHub repository that a run belongs to and the token
// to post to it with. It contacts nobody itself. See
// docs/decisions/2026-12-31-github-repository-and-token.md.
package github

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	host = "github.com"

	repositoryVariable = "WOMM_REPO"
	tokenVariable      = "WOMM_GITHUB_TOKEN" //nolint:gosec // The name of a variable, not a token.
)

// Source is the place that named the repository, worded for a person.
type Source string

// The places in the order in which they count.
const (
	FromConfig      Source = `"repo" in womm.yml`
	FromEnvironment Source = repositoryVariable
	FromOrigin      Source = "origin"
)

// Repository is a repository on github.com. The letter case is as it was written,
// and GitHub ignores it, so two of them are not to be compared with ==.
type Repository struct {
	Owner, Name string
	Source      Source
}

// String returns the owner and name, such as "octo/app".
func (r Repository) String() string {
	return r.Owner + "/" + r.Name
}

// RepositoryError means that the place that counts names no repository on
// github.com, and that the developer has to change a setting.
type RepositoryError struct {
	Source  Source
	problem string
}

func (e *RepositoryError) Error() string {
	return e.problem
}

// FindRepository returns the repository that `repo` in the config names, else
// WOMM_REPO in environ, else the address that git pushes origin to. An empty text
// counts as not set, and a later place is not looked at. Any error that is not a
// *RepositoryError comes from git.
func FindRepository(ctx context.Context, configured string, environ []string, project *git.Repository) (Repository, error) {
	if configured != "" {
		return fromSetting(FromConfig, configured)
	}

	if value := lookUp(environ, repositoryVariable); value != "" {
		return fromSetting(FromEnvironment, value)
	}

	return fromOrigin(ctx, project)
}

func fromSetting(source Source, value string) (Repository, error) {
	if config.IsRepo(value) {
		return split(source, value), nil
	}

	advice := `the owner and name, such as "octo/app"`
	if repository, _ := parseAddress(value); repository != "" {
		advice = fmt.Sprintf("%q", repository)
	}

	return Repository{}, &RepositoryError{source, fmt.Sprintf("%s is not the owner and name of a GitHub repository: %s. Set it to %s", source, shown(value), advice)}
}

func fromOrigin(ctx context.Context, project *git.Repository) (Repository, error) {
	// A push goes to every one of these.
	output, err := project.Run(ctx, &git.Command{Args: []string{"remote", "get-url", "--push", "--all", "origin"}})

	const noSuchRemote = 2
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == noSuchRemote {
		return Repository{}, refuseOrigin("this repository has no remote called origin, so womm cannot tell which GitHub repository it belongs to")
	}

	if err != nil {
		return Repository{}, fmt.Errorf("could not ask git where it pushes origin to: %w", err)
	}

	addresses := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")

	// This is how git answers for a remote without an address, before 2.46 for one
	// with an empty address too.
	if len(addresses) == 1 && (addresses[0] == "origin" || addresses[0] == "") {
		return Repository{}, refuseOrigin("the remote origin has no address, so womm cannot tell which GitHub repository this is")
	}

	var found string

	for _, address := range addresses {
		repository, hasPassword := parseAddress(address)

		switch {
		case address == "":
			return Repository{}, refuseOrigin("an address that git pushes origin to is empty or ends in a line break")
		case hasPassword:
			return Repository{}, refuseOrigin("the address that git pushes origin to holds a password or token: %s. Take that out of the address", shown(address))
		case repository == "":
			return Repository{}, refuseOrigin("the address that git pushes origin to is not one that womm knows as a repository on github.com: %s. It knows addresses such as https://github.com/octo/app and git@github.com:octo/app", shown(address))
		case found != "" && !strings.EqualFold(found, repository):
			return Repository{}, refuseOrigin("git pushes origin to more than one GitHub repository, %q and %q", found, repository)
		case found == "":
			found = repository
		}
	}

	return split(FromOrigin, found), nil
}

func refuseOrigin(format string, args ...any) error {
	return &RepositoryError{FromOrigin, fmt.Sprintf(format, args...) + `. Set "repo" in womm.yml or ` + repositoryVariable + ` to the owner and name of the GitHub repository, such as "octo/app"`}
}

func split(source Source, repository string) Repository {
	owner, name, _ := strings.Cut(repository, "/")

	return Repository{Owner: owner, Name: name, Source: source}
}

// parseAddress returns the owner and name in the address of a repository on
// github.com, or nothing for any other address. If only a password is wrong with
// the address, it says so.
func parseAddress(address string) (repository string, hasPassword bool) {
	// For git these end the host, so what follows is not the user or the host that
	// it looks like. No address of a repository needs them.
	if strings.ContainsAny(address, "?#") {
		return "", false
	}

	scheme, rest, isURL := strings.Cut(address, "://")

	separator := "/"
	if !isURL {
		// The short form for ssh, as in git@github.com:octo/app.
		scheme, rest, separator = "ssh", address, ":"
	}

	authority, path, _ := strings.Cut(rest, separator)
	user, server, hasUser := strings.Cut(authority, "@")

	if !hasUser {
		user, server = "", authority
	}

	if scheme == "ssh" {
		server = strings.TrimSuffix(server, ":22")
	}

	path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	if !strings.EqualFold(server, host) || !config.IsRepo(path) {
		return "", false
	}

	name, _, hasPassword := strings.Cut(user, ":")

	// Over https a name only chooses the account to log in with. Over ssh GitHub
	// knows no other user than git.
	known := scheme == "https" && userPattern.MatchString(name) || scheme == "ssh" && name == "git" || scheme == "git" && !hasUser

	switch {
	case !known:
		return "", false
	case hasPassword:
		return "", true
	default:
		return path, false
	}
}

var (
	schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	// userPattern keeps to characters that every program reads in the same way.
	userPattern = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)
)

// shown quotes an address for a message, without anything that can be a password
// or a token.
func shown(address string) string {
	const longest = 200

	start, rest, isURL := strings.Cut(address, "://")
	if !isURL {
		start, rest = "", address
	}

	// A query can hold a token, and a remote helper can be given a whole command.
	if isURL && !schemePattern.MatchString(start) || strings.ContainsAny(address, "?#") || strings.Contains(address, "::") {
		return "a text that womm does not show, because it can hold a password"
	}

	// The last @, because a password can hold one too.
	if at := strings.LastIndex(rest, "@"); at >= 0 && rest[:at] != "git" {
		rest = "***" + rest[at:]
	}

	if isURL {
		start += "://"
	}

	return fmt.Sprintf("%.*q", longest, start+rest)
}

// lookUp returns the value of a variable, or nothing if it is not set. The last
// entry for a name counts.
func lookUp(environ []string, name string) string {
	for _, variable := range slices.Backward(environ) {
		if value, found := strings.CutPrefix(variable, name+"="); found {
			return value
		}
	}

	return ""
}
