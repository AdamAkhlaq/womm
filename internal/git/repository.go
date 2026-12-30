package git

import (
	"cmp"
	"context"
	"errors"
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

	// reached is GitDir as git holds it when the developer starts it in the folder
	// that Discover was given, which can have links in it. It is empty in a bare
	// repository.
	reached string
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
// the repository, for example because another user owns it. It returns ErrMoved
// when the path leads to another folder at the end than at the start, since the
// answers could then be from two repositories.
//
// Give it the folder as the developer reached it, as os.Getwd does, and not with
// symbolic links resolved: settings can depend on that. See Repository.Run.
func (g *Git) Discover(ctx context.Context, folder string) (*Repository, error) {
	folder, err := absolute(folder)
	if err != nil {
		return nil, fmt.Errorf("could not find the current folder: %w. Change to a folder that exists and try again", err)
	}

	// Without an error this is some folder, and git reports the error better.
	before, _ := os.Stat(folder)

	repository, err := g.locate(ctx, folder)
	if err != nil {
		return nil, err
	}

	reached, configErr := repository.reachedFrom(ctx, folder)
	if configErr != nil {
		return nil, configErr
	}

	repository.reached = reached

	if after, _ := os.Stat(folder); !os.SameFile(before, after) {
		return nil, fmt.Errorf("%q: %w", folder, ErrMoved)
	}

	return repository, nil
}

// Questions that `git rev-parse` answers in the order it is asked, each with one
// line.
var (
	folderFacts = []string{"--is-bare-repository", "--is-inside-git-dir", "--is-inside-work-tree", "--is-shallow-repository"}
	folderPaths = []string{"--show-toplevel", "--git-dir", "--git-common-dir"}
)

// locate asks git about the repository that a folder is in, with one start if
// that gives a clear answer.
func (g *Git) locate(ctx context.Context, folder string) (*Repository, error) {
	repository, err := g.locateAtOnce(ctx, folder)
	if repository != nil || err != nil {
		return repository, err
	}

	return g.locateInSteps(ctx, folder)
}

// locateAtOnce asks every question with one start. It returns nothing when the
// answer is not clear or git has failed, and the questions then have to be asked
// in steps. An error is one that no further question could change.
func (g *Git) locateAtOnce(ctx context.Context, folder string) (*Repository, error) {
	args := slices.Concat([]string{"rev-parse"}, folderFacts, []string{"--path-format=absolute"}, folderPaths)

	output, err := g.Run(ctx, &Command{Dir: folder, Args: args})
	if errors.Is(err, ErrStopped) || errors.Is(err, ErrStillRunning) {
		return nil, fmt.Errorf("%q: %w", folder, err)
	}

	// Git has answered every question if it succeeded. A path can hold a line
	// break, but not when there are only as many as there are answers.
	lines := strings.SplitAfter(string(output), "\n")
	if err != nil || len(lines) != len(folderFacts)+len(folderPaths)+1 || lines[len(lines)-1] != "" {
		return nil, nil //nolint:nilnil,nilerr // The steps find the answer or the error.
	}

	paths := make([]string, 0, len(folderPaths))

	for _, line := range lines[len(folderFacts) : len(lines)-1] {
		path := strings.TrimSuffix(line, "\n")
		if !filepath.IsAbs(path) {
			return nil, nil //nolint:nilnil // The same.
		}

		paths = append(paths, path)
	}

	shallow, err := checkFacts(folder, strings.Join(lines[:len(folderFacts)], ""))
	if err != nil {
		return nil, err
	}

	return &Repository{git: g, Shallow: shallow, Root: paths[0], GitDir: paths[1], CommonDir: paths[2]}, nil
}

// locateInSteps asks for the facts first and then for each path on its own.
func (g *Git) locateInSteps(ctx context.Context, folder string) (*Repository, error) {
	facts, err := g.Run(ctx, &Command{Dir: folder, Args: slices.Concat([]string{"rev-parse"}, folderFacts)})
	if exitedWith(err, 128) {
		err = explainNoRepository(folder, err)
	}

	if _, named := errors.AsType[*runError](err); named {
		return nil, err
	}

	if err != nil {
		return nil, fmt.Errorf("%q: %w", folder, err)
	}

	shallow, err := checkFacts(folder, string(facts))
	if err != nil {
		return nil, err
	}

	paths := make([]string, 0, len(folderPaths))

	for _, question := range folderPaths {
		output, err := g.Run(ctx, &Command{Dir: folder, Args: []string{"rev-parse", "--path-format=absolute", question}})
		if err != nil {
			return nil, err
		}

		path := withoutLineEnd(output)
		if !filepath.IsAbs(path) {
			return nil, unexpectedOutput("rev-parse "+question, output)
		}

		paths = append(paths, path)
	}

	return &Repository{git: g, Shallow: shallow, Root: paths[0], GitDir: paths[1], CommonDir: paths[2]}, nil
}

// checkFacts returns an error when a folder is not in a working tree. The facts
// are the answers to folderFacts.
func checkFacts(folder, facts string) (shallow bool, err error) {
	var bare, inGitDir, inWorkTree bool
	if _, err := fmt.Sscanf(facts, "%t\n%t\n%t\n%t\n", &bare, &inGitDir, &inWorkTree, &shallow); err != nil {
		return false, unexpectedOutput("rev-parse", []byte(facts))
	}

	switch {
	case bare:
		return false, fmt.Errorf("%q: %w", folder, ErrBareRepository)
	case inGitDir:
		return false, fmt.Errorf("%q: %w", folder, ErrInsideGitDir)
	case !inWorkTree:
		return false, fmt.Errorf("%q: %w", folder, ErrOutsideWorkTree)
	}

	return shallow, nil
}

// reachedFrom returns the path by which git holds the git directory when it is
// started in a folder. Git goes to the top folder and holds ".git" there, which
// it takes to be below PWD if PWD leads to the top folder. It holds the path
// without links when ".git" is a file, and below the top folder when
// core.worktree is set. The decision note has the measurements.
func (r *Repository) reachedFrom(ctx context.Context, folder string) (string, error) {
	const name = ".git"

	if !sameFolder(below(r.Root, name), r.GitDir) {
		return r.GitDir, nil
	}

	if sameFolder(folder, r.Root) {
		return below(folder, name), nil
	}

	output, err := r.git.Run(ctx, &Command{Dir: folder, Args: []string{
		"config", "--null", "--no-includes", "--show-scope", "--get-all", "core.worktree",
	}})
	if err != nil && !exitedWith(err, 1) {
		return "", err
	}

	// When it looks for the working tree, git reads only the repository's own files,
	// and no file that they include.
	for entry := range slices.Chunk(strings.Split(string(output), "\x00"), 2) {
		if scope := entry[0]; scope == "local" || scope == "worktree" {
			return r.GitDir, nil
		}
	}

	// PWD can be left over from the program that started womm, such as make -C.
	if pwd := r.Variable("PWD"); filepath.IsAbs(pwd) && sameFolder(pwd, r.Root) {
		return below(pwd, name), nil
	}

	return below(r.Root, name), nil
}

// absolute is filepath.Abs without cleaning the result, which would remove ".."
// before links are followed and could lead to another folder.
func absolute(folder string) (string, error) {
	if filepath.IsAbs(folder) {
		return folder, nil
	}

	current, err := os.Getwd()
	if err != nil || filepath.Clean(folder) == "." {
		return current, err
	}

	return below(current, folder), nil
}

// below joins two paths as git does, without changing either.
func below(folder, path string) string {
	return strings.TrimSuffix(folder, "/") + "/" + path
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

// Head reads HEAD once, whatever is checked out while this runs. When HEAD is
// detached, the commit comes from that one reading. On a branch, the commit is
// the branch's own, read just after. It returns ErrNoCommits when the branch has
// none. It is not for a repository from Bare, for which git lists no HEAD.
//
// Git looks at the project's other worktrees too, and one on a disk that does not
// answer holds this up until the context ends. Give it one that can be cancelled.
func (r *Repository) Head(ctx context.Context) (Head, error) {
	// For each working tree it lists, git takes both facts from one reading of
	// HEAD. `git rev-parse` and `git symbolic-ref` read it once for each fact, and
	// a checkout in between gives a pair that never was.
	list, err := r.run(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return Head{}, err
	}

	entry, err := r.ownEntry(ctx, string(list))
	if err != nil {
		return Head{}, err
	}

	object, reference := entry["HEAD"], entry["branch"]
	_, detached := entry["detached"]

	switch {
	case !isFullHash(object):
		return Head{}, unexpectedOutput("worktree list", list)
	case reference == "" && !detached:
		return Head{}, errUnreadableHead
	case reference != "" && strings.Trim(object, "0") == "":
		return Head{}, ErrNoCommits
	}

	// HEAD can lead to a tag. This also fails when the commit is missing.
	output, err := r.run(ctx, "rev-parse", "--verify", object+"^{commit}")
	if err != nil {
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
	addresses, err := r.Run(ctx, &Command{Args: []string{"config", "--null", "--get-all", "remote.origin.url"}})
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

	output, err := r.Run(ctx, &Command{Args: []string{"remote", "get-url", "origin"}})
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
//
// Git is told the git directory by the path that the developer took, so that a
// condition such as `includeIf "gitdir:~/work/"` holds here when it holds in
// their shell, also when ~/work is a link. With a Dir below Root git uses the path
// without links.
//
// It returns ErrMoved when that path does not lead to GitDir, before git runs or
// once it has. ErrStopped and ErrStillRunning come before that. In each case
// there is no output, which could be another repository's.
func (r *Repository) Run(ctx context.Context, command *Command) ([]byte, error) {
	if r.reached == "" {
		return r.runAt(ctx, r.GitDir, command)
	}

	var (
		output []byte
		err    error
	)

	moved := r.confirmReached()
	if moved == nil {
		output, err = r.runAt(ctx, r.reached, command)
		moved = r.confirmReached()
	} else {
		_, err = r.git.interruption(ctx, false)
	}

	if moved == nil {
		return output, err
	}

	if command.Stderr != nil {
		*command.Stderr = ""
	}

	// Any other error is left out, because an exit code can be an answer too.
	if errors.Is(err, ErrStopped) || errors.Is(err, ErrStillRunning) {
		return nil, err
	}

	return nil, moved
}

func (r *Repository) confirmReached() error {
	if sameFolder(r.reached, r.GitDir) {
		return nil
	}

	return fmt.Errorf("%q led to %q: %w", r.reached, r.GitDir, ErrMoved)
}

func (r *Repository) runAt(ctx context.Context, gitDir string, command *Command) ([]byte, error) {
	bound := *command
	bound.Dir = cmp.Or(command.Dir, r.Root, r.GitDir)
	bound.Env = []string{"GIT_DIR=" + gitDir}

	if r.Root != "" {
		bound.Env = append(bound.Env, "GIT_WORK_TREE="+r.Root)
	}

	bound.Env = append(bound.Env, command.Env...)

	return r.git.Run(ctx, &bound)
}

// run is for womm's own reads, which do not go by the developer's settings. It
// uses the path without links, so git names worktrees without links too.
func (r *Repository) run(ctx context.Context, args ...string) ([]byte, error) {
	return r.runAt(ctx, r.GitDir, &Command{Args: args})
}

// withoutLineEnd removes the one line break that git adds, and no more: a path
// can end with one of its own.
func withoutLineEnd(output []byte) string {
	return strings.TrimSuffix(string(output), "\n")
}

func unexpectedOutput(command string, output []byte) error {
	return fmt.Errorf("git %s printed something womm does not understand: %.200q. Check that the git on PATH is an ordinary git, then try again", command, output)
}
