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
	"core.ignoreStat=false",
	// Git LFS would write into the project's .git. This takes its place, and gives
	// a wrong answer, after which git names the file and stops.
	`filter.lfs.process=: >"$GIT_INDEX_FILE` + lfsMark + `"; printf 0000; exec cat >/dev/null`,
}, withoutHooks...)

// sharedIndexPath asks for the other part of a split index. With true or false for
// this setting, git would split or join the index first, and then name a part that
// was never there or none. It takes any other word as if nothing were set.
var sharedIndexPath = []string{"-c", "core.splitIndex=keep", "rev-parse", "--shared-index-path"}

// withoutTokens hides the GitHub tokens from clean filters. They are programs of
// the project, which never get a token from womm.
var withoutTokens = []string{"GH_TOKEN=", "GITHUB_TOKEN=", "WOMM_GITHUB_TOKEN="}

// requiredVariable holds the value of the settings from requiredFilters.
const requiredVariable = "WOMM_FILTER_REQUIRED"

// firstLook is what prepareIndex found before git took in the files.
type firstLook struct {
	submodules []string
	// marked are the files with the mark of --skip-worktree, which git add and
	// git ls-files pass over.
	marked []markedFile
	// usual is what git prints for people whatever it does, such as about a
	// setting.
	usual string
}

type markedFile struct {
	path   string
	onDisk bool
}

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
// It returns ErrNotTakenIn, ErrLFSFile, ErrNestedRepository, ErrFilesChanged,
// ErrLostIndex, or the errors of Exact for HEAD and for the result.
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
	if copyErr := s.copyIndex(ctx, folder, index); errors.Is(copyErr, ErrLostIndex) {
		return "", copyErr
	} else if copyErr != nil {
		return "", fmt.Errorf("womm could not copy the project's index, in which git lists the tracked files: %w. If another program was changing it, try again. If not, make sure that you may read it, that `git status` works and that the disk is not full", copyErr)
	}

	found, err := s.prepareIndex(ctx, index)
	if err != nil {
		return "", err
	}

	required, err := s.requiredFilters(ctx, index)
	if err != nil {
		return "", err
	}

	if readErr := s.checkReadable(ctx, index, found.usual); readErr != nil {
		return "", readErr
	}

	if _, _, addErr := s.take(ctx, index, nil, append(required, "add", "--all", "--sparse", "--no-warn-embedded-repo")...); addErr != nil {
		return "", addErr
	}

	if changedErr := s.checkUnchanged(ctx, index, found); changedErr != nil {
		return "", changedErr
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
		if entry.Type == git.TypeCommit && !slices.Contains(found.submodules, entry.Path) {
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

	var other []byte
	if err == nil {
		other, err = repository.Run(ctx, &git.Command{Args: sharedIndexPath})
	}

	if err == nil {
		err = s.checkShared(other)
	}

	if err == nil {
		_, err = repository.Run(ctx, &git.Command{Args: []string{"update-index", "--no-split-index"}})
	}

	return err
}

// checkShared returns ErrLostIndex when an index is split and does not say what
// its other part is. Git gives that one a name of zeros then, and reads the index
// without it and without an error.
func (s *Store) checkShared(path []byte) error {
	if strings.HasSuffix(strings.TrimSpace(string(path)), "."+strings.Repeat("0", s.hashLength)) {
		return ErrLostIndex
	}

	return nil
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
// file on the disk, and at no submodule.
func (s *Store) prepareIndex(ctx context.Context, index string) (firstLook, error) {
	// The project may no longer have any file that could be the other part.
	other, _, err := s.take(ctx, index, nil, sharedIndexPath...)
	if err == nil {
		err = s.checkShared(other)
	}

	if err != nil {
		return firstLook{}, err
	}

	output, usual, err := s.take(ctx, index, nil, "ls-files", "-v", "--stage", "-z")
	if err != nil {
		return firstLook{}, err
	}

	found := firstLook{usual: usual}

	var skipped, passedOver, unchanged []string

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
			found.submodules = append(found.submodules, path)
		}

		if !submodule && !strings.EqualFold(tag, "S") {
			continue
		}

		info, err := s.onDisk(path)
		if err != nil {
			return firstLook{}, err
		}

		if !submodule {
			found.marked = append(found.marked, markedFile{path: path, onDisk: info != nil})
		}

		switch {
		case info == nil:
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
			return firstLook{}, err
		}
	}

	return found, nil
}

// onDisk returns what is on the disk at a path of the project, or nil when nothing
// is there.
func (s *Store) onDisk(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(filepath.Join(s.project.Root, path))

	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return nil, nil //nolint:nilnil // That nothing is there is an answer.
	case err != nil:
		return nil, fmt.Errorf("%w\n%w", ErrNotTakenIn, err)
	}

	return info, nil
}

// tellsCapitalsApart reports whether .git and .GIT are certainly two names to the
// disk of the working files. It only looks, and writes nothing there.
func (s *Store) tellsCapitalsApart() bool {
	small, err := os.Lstat(filepath.Join(s.project.Root, ".git"))
	if err != nil {
		return false
	}

	large, err := os.Lstat(filepath.Join(s.project.Root, ".GIT"))

	return errors.Is(err, fs.ErrNotExist) || (err == nil && !os.SameFile(small, large))
}

// requiredFilters returns the options that make git stop when a clean filter
// fails, and not store the file as it is. They win over every setting of the
// developer. A filter without a clean command leaves files alone, and git would
// take that for a failure.
func (s *Store) requiredFilters(ctx context.Context, index string) ([]string, error) {
	output, _, err := s.take(ctx, index, nil, listSettings...)
	if err != nil {
		return nil, err
	}

	// Git goes by the last value of a setting.
	commands := map[string]string{}
	for _, entry := range settingsIn(output) {
		commands[entry.name] = entry.value
	}

	var options []string

	for name, command := range commands {
		filter, isClean := strings.CutSuffix(name, ".clean")
		if !isClean {
			filter, _ = strings.CutSuffix(name, ".process")
		} else if _, both := commands[filter+".process"]; both {
			continue // Git uses only the other one.
		}

		if strings.HasPrefix(name, "filter.") && filter != name && command != "" {
			// With -c the name could not have an equals sign in it.
			options = append(options, "--config-env="+filter+".required="+requiredVariable)
		}
	}

	return options, nil
}

// checkReadable returns ErrNotTakenIn when git cannot look at a folder or a file.
// Git add only prints a warning then, among those of filters and about line
// endings, and goes on without it. This looks at the same places and runs no
// filter.
func (s *Store) checkReadable(ctx context.Context, index, usual string) error {
	_, printed, err := s.take(ctx, index, nil, "ls-files", "--others", "--deleted", "--exclude-standard", "-z")
	if err == nil && printed != "" && printed != usual {
		err = fmt.Errorf("%w\nGit printed: %s", ErrNotTakenIn, printable(printed))
	}

	return err
}

// checkUnchanged returns ErrFilesChanged when the files on the disk are no longer
// those in the index, or an error of checkReadable. Git runs a clean filter here
// for a file whose times say too little, and the words of that one do not count. To
// git, a file that is gone is a modified one too. It says nothing of the marked
// files, of which only those that were on the disk have lost the mark.
func (s *Store) checkUnchanged(ctx context.Context, index string, found firstLook) error {
	changed, printed, err := s.take(ctx, index, nil, "ls-files", "--others", "--modified", "--exclude-standard", "-z")
	if err == nil && printed != found.usual {
		err = s.checkReadable(ctx, index, found.usual)
	}

	if err != nil {
		return err
	}

	if first, _, isChanged := strings.Cut(string(changed), "\x00"); isChanged {
		return fmt.Errorf("%.*q: %w", maxPathLength, first, ErrFilesChanged)
	}

	for _, file := range found.marked {
		if info, err := s.onDisk(file.path); err != nil {
			return err
		} else if (info != nil) != file.onDisk {
			return fmt.Errorf("%.*q: %w", maxPathLength, file.path, ErrFilesChanged)
		}
	}

	return nil
}

// take runs a git command in the project that uses womm's copy of the index and
// writes objects only to the store. It also returns what git printed for people.
func (s *Store) take(ctx context.Context, index string, stdin []byte, args ...string) (output []byte, printed string, err error) {
	var options []string
	for _, setting := range takingSettings {
		options = append(options, "-c", setting)
	}

	// With a setting that came from another disk, git takes a new file for a
	// tracked one whose name has other capitals, and leaves it out.
	if s.tellsCapitalsApart() {
		options = append(options, "-c", "core.ignoreCase=false")
	}

	// Without the advice, git ls-files prints only what it could not do.
	output, err = s.project.Run(ctx, &git.Command{
		Args: append(options, args...), Env: slices.Concat(s.objects(), withoutTokens, []string{"GIT_INDEX_FILE=" + index, requiredVariable + "=true", "GIT_ADVICE=0"}),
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
