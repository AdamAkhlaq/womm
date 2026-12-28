package git

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	branchPrefix       = "refs/heads/"
	originBranchPrefix = "refs/remotes/origin/"
)

// Repository is a repository seen from one of its working trees, or a bare one
// of womm's own. The paths that Discover fills in are absolute, with symbolic
// links resolved.
type Repository struct {
	git *Git

	// Root is the top folder of the working tree. It is empty in a bare
	// repository.
	Root string
	// GitDir is the git directory of this working tree.
	GitDir string
	// CommonDir is the git directory shared by every worktree. It differs from
	// GitDir in a linked worktree.
	CommonDir string
	// Shallow is true when part of the history is missing.
	Shallow bool
}

// Bare returns the bare repository at an absolute path, without looking at what
// is there. It is for womm's own storage. Each setting is NAME=value. Every
// command gets them all, and they win over every configuration file and over
// configuration in the environment.
func (g *Git) Bare(dir string, settings ...string) *Repository {
	configured := *g
	configured.config = slices.Clone(g.config)

	for _, setting := range settings {
		configured.config = append(configured.config, "-c", setting)
	}

	return &Repository{git: &configured, GitDir: dir, CommonDir: dir}
}

// Discover finds the repository that a folder is in. It returns
// ErrNotRepository, ErrBareRepository, ErrInsideGitDir or ErrOutsideWorkTree
// when the folder is not in a working tree, and a CommandError when git refuses
// the repository, for example because another user owns it.
func (g *Git) Discover(ctx context.Context, folder string) (*Repository, error) {
	folder, err := filepath.Abs(folder)
	if err != nil {
		return nil, fmt.Errorf("could not find the current folder: %w. Change to a folder that exists and try again", err)
	}

	facts, err := g.Run(ctx, &Command{Dir: folder, Args: []string{
		"rev-parse", "--is-bare-repository", "--is-inside-git-dir", "--is-inside-work-tree", "--is-shallow-repository",
	}})
	if exitedWith(err, 128) {
		err = explainNoRepository(folder, err)
	}

	if err != nil {
		return nil, fmt.Errorf("%q: %w", folder, err)
	}

	var bare, inGitDir, inWorkTree, shallow bool
	if _, err := fmt.Sscanf(string(facts), "%t\n%t\n%t\n%t\n", &bare, &inGitDir, &inWorkTree, &shallow); err != nil {
		return nil, unexpectedOutput("rev-parse", facts)
	}

	switch {
	case bare:
		return nil, fmt.Errorf("%q: %w", folder, ErrBareRepository)
	case inGitDir:
		return nil, fmt.Errorf("%q: %w", folder, ErrInsideGitDir)
	case !inWorkTree:
		return nil, fmt.Errorf("%q: %w", folder, ErrOutsideWorkTree)
	}

	repository := &Repository{git: g, Shallow: shallow}

	// One path to a command, because a path can hold a line break.
	for flag, path := range map[string]*string{
		"--show-toplevel":  &repository.Root,
		"--git-dir":        &repository.GitDir,
		"--git-common-dir": &repository.CommonDir,
	} {
		output, err := g.Run(ctx, &Command{Dir: folder, Args: []string{"rev-parse", "--path-format=absolute", flag}})
		if err != nil {
			return nil, err
		}

		*path = withoutLineEnd(output)
		if !filepath.IsAbs(*path) {
			return nil, unexpectedOutput("rev-parse "+flag, output)
		}
	}

	return repository, nil
}

// explainNoRepository says why git found no repository. Git gives every reason
// the same exit code and only words tell them apart, so this looks for itself.
// When there is a repository after all, git's own error is the one to show.
func explainNoRepository(folder string, gitError error) error {
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		folder = resolved
	}

	for {
		if exists(filepath.Join(folder, ".git")) {
			return gitError
		}

		if filepath.Base(folder) != ".git" && exists(filepath.Join(folder, "HEAD")) &&
			exists(filepath.Join(folder, "objects")) && exists(filepath.Join(folder, "refs")) {
			return ErrBareRepository
		}

		parent := filepath.Dir(folder)
		if parent == folder {
			return ErrNotRepository
		}

		folder = parent
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)

	return err == nil
}

// Head is what HEAD pointed at when it was read.
type Head struct {
	// Commit is the full hash of the commit.
	Commit string
	// Branch is the current branch, without refs/heads/. It is empty when HEAD is
	// detached.
	Branch string
}

// Head reads HEAD. It returns ErrNoCommits when the current branch has none.
func (r *Repository) Head(ctx context.Context) (Head, error) {
	reference, err := r.symbolicRef(ctx, "HEAD")
	if err != nil {
		return Head{}, err
	}

	// Resolving the branch that was just read, and not HEAD again, keeps the two
	// answers together when another branch is checked out in between.
	target := reference
	if target == "" {
		target = "HEAD"
	}

	output, err := r.run(ctx, "rev-parse", "--verify", target+"^{commit}")
	if err != nil {
		if _, missing := r.run(ctx, "rev-parse", "--verify", "--quiet", target); exitedWith(missing, 1) {
			return Head{}, ErrNoCommits
		}

		return Head{}, err
	}

	commit := withoutLineEnd(output)
	if !isFullHash(commit) {
		return Head{}, unexpectedOutput("rev-parse", output)
	}

	branch, onBranch := strings.CutPrefix(reference, branchPrefix)
	if !onBranch {
		branch = ""
	}

	return Head{Commit: commit, Branch: branch}, nil
}

// DefaultBranch returns the default branch the project has recorded for origin,
// without refs/remotes/origin/. The project may no longer have that branch,
// since git does not update the record when it is renamed or deleted. The second
// result is false when none is recorded.
func (r *Repository) DefaultBranch(ctx context.Context) (branch string, recorded bool, err error) {
	reference, err := r.symbolicRef(ctx, originBranchPrefix+"HEAD")
	if err != nil {
		return "", false, err
	}

	branch, recorded = strings.CutPrefix(reference, originBranchPrefix)
	if !recorded {
		return "", false, nil
	}

	return branch, true, nil
}

// OriginURL returns the address git fetches origin from, after any insteadOf
// rewriting. The second result is false when there is no such remote or it has
// no address. An address can hold a password, so take care where it is printed.
func (r *Repository) OriginURL(ctx context.Context) (url string, found bool, err error) {
	// For a remote with settings but no address, get-url answers with the
	// remote's name.
	addresses, err := r.run(ctx, "config", "--null", "--get-all", "remote.origin.url")
	if exitedWith(err, 1) {
		return "", false, nil
	}

	if err != nil {
		return "", false, err
	}

	// An empty address clears the ones before it.
	if last := strings.TrimSuffix(string(addresses), "\x00"); last == "" || strings.HasSuffix(last, "\x00") {
		return "", false, nil
	}

	output, err := r.run(ctx, "remote", "get-url", "origin")
	if err != nil {
		return "", false, err
	}

	// Before 2.46 an empty address counts as the one to use.
	url = withoutLineEnd(output)

	return url, url != "", nil
}

// symbolicRef returns the reference that a symbolic reference points at, or
// nothing when it does not exist or is not symbolic.
func (r *Repository) symbolicRef(ctx context.Context, name string) (string, error) {
	output, err := r.run(ctx, "symbolic-ref", "--quiet", name)
	if exitedWith(err, 1) {
		return "", nil
	}

	return withoutLineEnd(output), err
}

// Run is Git.Run bound to this repository and working tree. Git does not look
// for the repository again, which could find another one: with core.worktree set,
// the top of the working tree need not lead back to the git directory. Dir is
// Root unless the command sets it, or the git directory of a bare repository.
func (r *Repository) Run(ctx context.Context, command *Command) ([]byte, error) {
	bound := *command
	bound.Dir = cmp.Or(command.Dir, r.Root, r.GitDir)
	bound.Env = []string{"GIT_DIR=" + r.GitDir}

	if r.Root != "" {
		bound.Env = append(bound.Env, "GIT_WORK_TREE="+r.Root)
	}

	bound.Env = append(bound.Env, command.Env...)

	return r.git.Run(ctx, &bound)
}

func (r *Repository) run(ctx context.Context, args ...string) ([]byte, error) {
	return r.Run(ctx, &Command{Args: args})
}

// withoutLineEnd removes the one line break that git adds, and no more: a path
// can end with one of its own.
func withoutLineEnd(output []byte) string {
	return strings.TrimSuffix(string(output), "\n")
}

func unexpectedOutput(command string, output []byte) error {
	return fmt.Errorf("git %s printed something womm does not understand: %.200q. Check that the git on PATH is an ordinary git, then try again", command, output)
}
