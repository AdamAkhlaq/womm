package snapshot

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	// fetchLimit is how long a fetch may take altogether. The decision note on
	// fetching the base gives the reason.
	fetchLimit = time.Minute

	branchPrefix = "refs/heads/"
	// baseRefs holds the last commit that any run fetched of each base.
	baseRefs = "refs/womm/base/"
	// tipRef is where a fetch puts its answer, in a repository of its own.
	tipRef = "refs/womm/tip"
)

// Base is the tip of a base branch.
type Base struct {
	// Commit is the full hash of the commit.
	Commit string
	// Stale is why the branch could not be fetched, in words that can be printed.
	// The commit is then the tip as the project itself last fetched it, and a
	// project that is a partial clone may lack some of its files. It is nil when
	// the commit has just come from origin and the store has all of its files.
	Stale error
}

// FetchBase returns the tip of a branch of the project's origin. It fetches the
// branch into the store, and falls back on what the project last fetched when it
// cannot. It never asks for a password and gives up after a minute.
//
// It returns ErrNotBranchName, ErrNoSuchBranch when origin answers and does not
// have the branch, ErrNoBase when the fetch failed and the project has not
// fetched the branch either, and the context's cause when the context ends.
func (s *Store) FetchBase(ctx context.Context, name string) (Base, error) {
	if err := s.checkBranchName(ctx, name); err != nil {
		return Base{}, err
	}

	limited, cancel := context.WithTimeoutCause(ctx, s.fetchLimit, fmt.Errorf(
		"origin did not send everything within %s. Run `git fetch origin` in the project, which has no such limit, and try again", s.fetchLimit))
	defer cancel()

	last := commitAt(ctx, s.project, "refs/remotes/origin/"+name)

	commit, err := s.fetch(limited, name, last)

	switch {
	case err == nil:
		return Base{Commit: commit}, nil
	case ctx.Err() != nil:
		return Base{}, fmt.Errorf("fetching the base %q was stopped before it finished: %w", name, context.Cause(ctx))
	case errors.Is(err, ErrNoSuchBranch):
		return Base{}, err
	case limited.Err() != nil:
		err = context.Cause(limited)
	}

	if last == "" {
		return Base{}, fmt.Errorf("%q: %w\nThe fetch failed: %w", name, ErrNoBase, err)
	}

	return Base{Commit: last, Stale: err}, nil
}

func (s *Store) checkBranchName(ctx context.Context, name string) error {
	refused := fmt.Errorf("%q: %w", name, ErrNotBranchName)

	// Git lets a reference end in these, but a branch is not called so, and most
	// of them mean something else.
	if name == "HEAD" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "refs/") || s.isFullHash(name) ||
		strings.ContainsRune(name, 0) {
		return refused
	}

	_, err := s.Run(ctx, &git.Command{Args: []string{"check-ref-format", branchPrefix + name}})
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == 1 {
		return refused
	}

	return err
}

// commitAt returns the commit that a name leads to, or nothing when there is no
// such name or git cannot read it.
func commitAt(ctx context.Context, repository *git.Repository, name string) string {
	output, err := repository.Run(ctx, &git.Command{Args: []string{"rev-parse", "--verify", "--quiet", name + "^{commit}"}})
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(output))
}

// fetch brings the tip of a branch into the store and returns its commit. The
// last one is what the project has of the branch, if anything.
func (s *Store) fetch(ctx context.Context, name, last string) (string, error) {
	if _, found, err := s.project.OriginURL(ctx); err != nil {
		return "", explain(err, nil)
	} else if !found {
		return "", errNoOrigin
	}

	way, err := s.wayToOrigin(ctx)
	if err != nil {
		return "", explain(err, nil)
	}

	kept := fmt.Sprintf("%s%x", baseRefs, sha256.Sum256([]byte(name)))
	stored := commitAt(ctx, s.repository, kept)

	tip, err := s.fetchTip(ctx, way, name, stored, last)
	if err != nil {
		if reason := s.askOrigin(ctx, way, name, err); reason != nil {
			return "", reason
		}

		// The project can have pruned files that the stored commit needs. Git then
		// tells origin that it has them. If that commit is not named, git asks for them.
		tip, err = s.fetchTip(ctx, way, name, last)
	}

	switch {
	case errors.Is(err, errIncompleteTip):
		return "", err
	case err != nil:
		return "", fmt.Errorf("%w\nThis happened twice, and origin answers and has the branch. Run `git fetch origin` in the project. If that works and this stays, womm's own storage is damaged: when no womm is running, remove %q, and womm will make a new one", err, s.repository.GitDir)
	}

	s.keep(ctx, kept, tip)

	return tip, nil
}

// fetchTip fetches a branch once. The known commits are offered to origin, with
// HEAD, so that it does not send what they contain.
//
// The fetch runs in an empty repository of its own that writes its objects into
// the store. Git lists every reference of the repository it fetches in and then
// opens each, and fails if another run has changed one meanwhile, or if one
// leads to a commit that the project has pruned.
func (s *Store) fetchTip(ctx context.Context, way *wayToOrigin, name string, known ...string) (string, error) {
	folder, err := os.MkdirTemp(filepath.Dir(s.repository.GitDir), "git.new-*")
	if err != nil {
		return "", fmt.Errorf("%w. Make sure that you may write there and that the disk is not full, then try again", err)
	}

	defer func() { _ = os.RemoveAll(folder) }()

	repository, err := initialise(ctx, s.git, folder, s.format)
	if err != nil {
		return "", explain(err, nil)
	}

	args := []string{
		"-c", "core.alternateRefsCommand=" + naming(append(known, commitAt(ctx, s.project, "HEAD"))),
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules",
		"origin", branchPrefix + name + ":" + tipRef,
	}

	// When there is no such branch, git also looks for the whole name in these
	// places, and would take a tag that is called refs/heads/main.
	for _, place := range []string{"refs/", "tags/", "heads/refs/", "remotes/"} {
		args = append(args, "^refs/"+place+"*")
	}

	_, err = s.atOrigin(ctx, repository, way, args...)
	if err != nil {
		return "", err
	}

	reference, err := repository.Run(ctx, &git.Command{Args: []string{"for-each-ref", "--format=%(objectname)", tipRef}})
	if err != nil {
		return "", explain(err, nil)
	}

	tip := strings.TrimSpace(string(reference))
	if tip == "" {
		return "", errNothingFetched
	}

	if err := s.checkComplete(ctx, tip); errors.Is(err, ErrIncompleteCommit) {
		return "", errIncompleteTip
	} else if err != nil {
		return "", err
	}

	return tip, nil
}

// askOrigin returns the reason not to try a failed fetch again, or nothing when
// origin answers and has the branch. Git ends a fetch of a branch that is not
// there with the same exit code as any other failure.
func (s *Store) askOrigin(ctx context.Context, way *wayToOrigin, name string, err error) error {
	output, askErr := s.atOrigin(ctx, s.repository, way, "ls-remote", "origin", branchPrefix+name)

	switch {
	case askErr != nil:
		return err
	case !strings.Contains(string(output), "\t"+branchPrefix+name+"\n"):
		return fmt.Errorf("%q: %w", name, ErrNoSuchBranch)
	case errors.Is(err, errNothingFetched):
		return err
	}

	return nil
}

// keep makes a reference in the store lead to a commit. It may fail, as when
// another run holds the lock. The commit is in the store all the same, and only
// the next fetch gets larger.
func (s *Store) keep(ctx context.Context, name, commit string) {
	if _, err := s.Run(ctx, &git.Command{Args: []string{"update-ref", name, commit}}); err == nil {
		return
	}

	// A power loss can leave an empty file, which git refuses to replace.
	path := filepath.Join(s.repository.GitDir, name)
	if content, err := readRegular(path); err == nil && !s.isFullHash(strings.TrimSpace(content)) {
		_ = os.Remove(path)
	}
}

// naming returns the command that tells git which of the project's commits it
// has, so that it does not download them again. Left to itself, git would run
// in the project to list every reference there.
func naming(commits []string) string {
	known := strings.Join(slices.DeleteFunc(commits, func(commit string) bool { return commit == "" }), " ")
	if known == "" {
		return "true"
	}

	// Git adds the path of the project, which the comment sign takes away.
	return `printf '%s\n' ` + known + " #"
}
