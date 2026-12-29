package snapshot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// WorkInProgress is the working files as they were, whether committed or not. A
// result can never mark a commit through a snapshot of this kind.
const WorkInProgress Kind = "work in progress"

// lfsMark ends the name of the file that says that Git LFS was asked for.
const lfsMark = ".lfs"

// takingSettings go on every command that reads the working files. The decision
// note on the work in progress snapshot explains each one.
var takingSettings = append([]string{
	"core.splitIndex=false",
	"core.untrackedCache=false",
	"sparse.expectFilesOutsideOfPatterns=true",
	"core.trustctime=true",
	"core.checkStat=default",
	// Git LFS would write into the project's .git. This takes its place, and gives
	// a wrong answer, after which git names the file and stops.
	`filter.lfs.process=: >"$GIT_INDEX_FILE` + lfsMark + `"; printf 0000; exec cat >/dev/null`,
	"filter.lfs.required=true",
}, withoutHooks...)

// withoutTokens hides the GitHub tokens from clean filters. They are programs of
// the project, which never get a token from womm.
var withoutTokens = []string{"GH_TOKEN=", "GITHUB_TOKEN=", "WOMM_GITHUB_TOKEN="}

// WorkInProgress returns the snapshot of the working files as they are on the
// disk: every tracked file, staged or not, and every untracked one that git does
// not ignore. The commit is the one at HEAD, named by its full hash.
//
//   - When the files are exactly those of HEAD, it is HEAD itself, with the kind
//     WorkInProgress.
//   - Otherwise it is a commit on top of HEAD, which only the store has. The same
//     files on the same HEAD always give the same one.
//
// Each file is as git read it at some moment during the call. The developer's
// clean filters run on what git has to read. Nothing in the project changes but
// the modification times of its object files.
//
// It returns ErrNotTakenIn, ErrLFSFile, ErrNestedRepository, or the errors of
// Exact for HEAD and for the result.
func (s *Store) WorkInProgress(ctx context.Context, head string) (Snapshot, error) {
	current, err := s.Exact(ctx, head)
	if err != nil {
		return Snapshot{}, err
	}

	tree, err := s.workingTree(ctx)
	if err != nil {
		return Snapshot{}, err
	}

	if tree != current.Tree {
		date, dateErr := s.laterDate(ctx, head)
		if dateErr != nil {
			return Snapshot{}, dateErr
		}

		current, err = s.record(ctx, tree, date, fmt.Sprintf("Work in progress on %s\n\nThese are the working files as they were. womm made this commit to test them, and only womm's own storage has it.\n", head), head)
		if err != nil {
			return Snapshot{}, fmt.Errorf("the working files on top of commit %s: %w", head, err)
		}

		current.OwnFiles = false
	}

	current.Kind = WorkInProgress

	return current, nil
}

// workingTree returns the full hash of the working files' top folder.
func (s *Store) workingTree(ctx context.Context) (string, error) {
	folder, err := os.MkdirTemp(filepath.Dir(s.repository.GitDir), "git.new-*")
	if err != nil {
		return "", fmt.Errorf("%w. Make sure that you may write there and that the disk is not full, then try again", err)
	}

	defer func() { _ = os.RemoveAll(folder) }()

	index := filepath.Join(folder, "index")
	if copyErr := s.copyIndex(ctx, folder, index); copyErr != nil {
		return "", fmt.Errorf("womm could not copy the project's index, in which git lists the tracked files: %w. If another program was changing it, try again. If not, make sure that you may read it, that `git status` works and that the disk is not full", copyErr)
	}

	submodules, err := s.prepareIndex(ctx, index)
	if err != nil {
		return "", err
	}

	if _, _, addErr := s.take(ctx, index, nil, "add", "--all", "--sparse", "--no-warn-embedded-repo"); addErr != nil {
		return "", addErr
	}

	// What is missing is looked for later, and gives a better error then.
	output, err := s.Run(ctx, &git.Command{Args: []string{"write-tree", "--missing-ok"}, Env: []string{"GIT_INDEX_FILE=" + index}})
	if err != nil {
		return "", err
	}

	tree := strings.TrimSpace(string(output))

	entries, err := s.Tree(ctx, tree)
	if err != nil {
		return "", err
	}

	for _, entry := range entries {
		if entry.Type == git.TypeCommit && !slices.Contains(submodules, entry.Path) {
			return "", fmt.Errorf("%.*q: %w", maxPathLength, entry.Path, ErrNestedRepository)
		}
	}

	return tree, nil
}

// copyIndex copies the project's index, which saves git from reading every file
// again and says which ones are tracked. Git replaces an index as a whole and
// never writes into it, so an open one stays as it was.
func (s *Store) copyIndex(ctx context.Context, folder, index string) error {
	changed, err := copyFile(filepath.Join(s.project.GitDir, "index"), index)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	entries, err := os.ReadDir(s.project.GitDir)
	if err != nil {
		return err
	}

	entries = slices.DeleteFunc(entries, func(entry os.DirEntry) bool { return !strings.HasPrefix(entry.Name(), "sharedindex.") })
	if len(entries) > 0 {
		if err := s.joinIndex(ctx, folder, entries); err != nil {
			return err
		}
	}

	// Git reads a file again if it is not older than the index. With a later time
	// on the copy, git would miss a change made just after the index was written.
	return os.Chtimes(index, time.Time{}, changed)
}

// joinIndex makes one index of a copy of a split one. Whenever git reads a split
// index, it renews the time of the other part, which it looks for in the git
// directory. So this happens in a repository that has copies of both.
func (s *Store) joinIndex(ctx context.Context, folder string, shared []os.DirEntry) error {
	repository, err := initialise(ctx, s.git, folder, s.format)

	for _, entry := range shared {
		if err == nil {
			_, err = copyFile(filepath.Join(s.project.GitDir, entry.Name()), filepath.Join(folder, entry.Name()))
		}
	}

	if err == nil {
		_, err = repository.Run(ctx, &git.Command{Args: []string{"update-index", "--no-split-index"}})
	}

	return err
}

// copyFile copies a file of the project's git directory to a new one, and returns
// when the first was changed. It never waits on a named pipe.
func copyFile(from, to string) (time.Time, error) {
	source, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // The file is git's own.
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = source.Close() }()

	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}, errors.Join(err, fmt.Errorf("%q is not a regular file", from))
	}

	target, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // The folder is new and womm's own.
	if err != nil {
		return time.Time{}, err
	}

	_, err = io.Copy(target, source)

	return info.ModTime(), errors.Join(err, target.Close())
}

// prepareIndex changes the copy of the index so that git looks at every tracked
// file on the disk, and at no submodule. It returns the paths of the submodules.
func (s *Store) prepareIndex(ctx context.Context, index string) ([]string, error) {
	output, usual, err := s.take(ctx, index, nil, "ls-files", "-v", "--stage", "-z")
	if err != nil {
		return nil, err
	}

	var submodules, skipped, passedOver, unchanged []string

	for line := range strings.SplitSeq(strings.TrimSuffix(string(output), "\x00"), "\x00") {
		facts, path, _ := strings.Cut(line, "\t")
		tag, rest, _ := strings.Cut(facts, " ")

		// Git writes the letter small for a file that it was told to take for
		// unchanged.
		if tag != strings.ToUpper(tag) {
			unchanged = append(unchanged, path)
		}

		submodule := strings.HasPrefix(rest, "160000 ")
		if submodule {
			submodules = append(submodules, path)
		}

		if !submodule && !strings.EqualFold(tag, "S") {
			continue
		}

		info, err := os.Lstat(filepath.Join(s.project.Root, path))

		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR):
			return nil, fmt.Errorf("%w\n%w", ErrNotTakenIn, err)
		case err != nil:
			// This is outside a sparse checkout, or a submodule that was deleted.
		case submodule && info.IsDir() && tag == "M":
			// Git cannot pass over one that a merge has left open.
		case submodule && info.IsDir():
			skipped = append(skipped, path)
		default:
			passedOver = append(passedOver, path)
		}
	}

	for _, change := range []struct {
		option string
		paths  []string
	}{
		{"--no-assume-unchanged", unchanged},
		{"--no-skip-worktree", passedOver},
		{"--skip-worktree", skipped},
	} {
		if len(change.paths) == 0 {
			continue
		}

		if _, _, err := s.take(ctx, index, []byte(strings.Join(change.paths, "\x00")+"\x00"), "update-index", change.option, "-z", "--stdin"); err != nil {
			return nil, err
		}
	}

	return submodules, s.checkReadable(ctx, index, usual)
}

// checkReadable returns ErrNotTakenIn when git cannot look at a folder or a file.
// Git add only prints a warning then, among those of filters and about line
// endings, and goes on without it. This looks at the same places and runs no
// filter. The usual words are what git prints anyway, such as about a setting.
func (s *Store) checkReadable(ctx context.Context, index, usual string) error {
	_, printed, err := s.take(ctx, index, nil, "ls-files", "--others", "--deleted", "--exclude-standard", "-z")
	if err == nil && printed != "" && printed != usual {
		err = fmt.Errorf("%w\nGit printed: %s", ErrNotTakenIn, printable(printed))
	}

	return err
}

// take runs a git command in the project that uses womm's copy of the index and
// writes objects only to the store. It also returns what git printed for people.
func (s *Store) take(ctx context.Context, index string, stdin []byte, args ...string) (output []byte, printed string, err error) {
	var options []string
	for _, setting := range takingSettings {
		options = append(options, "-c", setting)
	}

	output, err = s.project.Run(ctx, &git.Command{
		Args: append(options, args...), Env: slices.Concat(s.objects(), withoutTokens, []string{"GIT_INDEX_FILE=" + index}),
		Stdin: stdin, Stderr: &printed,
	})

	failure, answered := errors.AsType[*git.CommandError](err)
	if !answered {
		return output, printed, err
	}

	if failure.ExitCode < 0 {
		return nil, "", killed(err)
	}

	reason := ErrNotTakenIn
	if _, err := os.Lstat(index + lfsMark); err == nil {
		reason = ErrLFSFile
	}

	return nil, "", fmt.Errorf("%w\nGit printed: %s", reason, printable(failure.Stderr))
}
