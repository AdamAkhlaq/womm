package cleancopy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	fileMode     = 0o600
	sha256Length = 64
	// maxEntries bounds the look through the copy's .git. A tool that keeps files
	// there, such as git-lfs, stays far below it.
	maxEntries = 500_000
)

// settings go on womm's own commands in the copy and win over the developer's.
// They are not written into the copy, where a check may have hooks of its own.
var settings = []string{
	"core.hooksPath=/dev/null",
	"hook.reference-transaction.enabled=false",
	"hook.post-index-change.enabled=false",
}

// lasting settings are written into the copy. They keep git commands that a
// check runs from leaving a process behind that still writes to the copy.
var lasting = [][2]string{
	{"core.fsmonitor", "false"},
	{"maintenance.auto", "false"},
}

// Source is where the clean copy comes from. Storage and Store are those of
// Project.
type Source struct {
	Git     *git.Git
	Project *git.Repository
	Storage *storage.Storage
	Store   *snapshot.Store
}

// Create makes the clean copy of a snapshot: a repository of its own with the
// snapshot's commit checked out and no branch. It first removes a copy that an
// earlier run left behind. The caller holds the lock of the working folder until
// the copy is removed.
//
// Besides the errors of Claim it returns ErrSnapshot when the snapshot does not
// agree with itself, ErrSetting, ErrAttribute or ErrFilter when the project's
// settings do not work in the copy, ErrCheckout, ErrMalformedCommit,
// ErrIncomplete, ErrAltered, ErrClash or ErrDamaged when the files are not all
// there as in the commit, ErrCrashed when git did, and those of
// snapshot.Store.Exact when the project has lost some of the commit. It then
// removes what it had made, also when the context has ended or something that git
// started is still running, which git.ErrStillRunning says. If womm is killed
// instead, a later Create does that, but not while a git command of the killed
// womm is still running.
//
// Nothing but the commit's own files is in the copy then, besides .git.
func Create(ctx context.Context, source *Source, tested snapshot.Snapshot) (*Copy, error) {
	entries, err := source.read(ctx, tested)
	if err != nil {
		return nil, stopped(ctx, source.explain(ctx, tested.Commit, err))
	}

	carried, err := source.conversion(ctx, entries)
	if err != nil {
		return nil, stopped(ctx, err)
	}

	folder, err := Claim(ctx, source.Storage)
	if err != nil {
		return nil, err
	}

	if err := source.fill(ctx, tested.Commit, entries, carried, folder); err != nil {
		return nil, folder.discard(ctx, stopped(ctx, err))
	}

	return folder, nil
}

// discard removes an unfinished copy, whatever stopped it, and returns that
// error. Something may still be writing there, which is no reason to keep it.
func (c *Copy) discard(ctx context.Context, err error) error {
	// The context may be what stopped the checkout.
	if removeErr := c.Remove(context.WithoutCancel(ctx)); removeErr != nil {
		err = fmt.Errorf("%w\nwomm then could not remove the unfinished copy: %w", err, removeErr)
	}

	return err
}

// stopped replaces an error that came after the context had ended. It would name
// a git command, and give advice that has nothing to do with the reason.
func stopped(ctx context.Context, err error) error {
	if ctx.Err() == nil {
		return crashed(err)
	}

	return ended(fmt.Errorf("womm was stopped before its clean copy was ready: %w. The next run makes a new one", context.Cause(ctx)), err)
}

// ended adds to the reason for a stop what git says about its own end.
func ended(reason, err error) error {
	switch {
	case errors.Is(err, git.ErrStillRunning):
		return fmt.Errorf("%w\n%w", reason, err)
	case errors.Is(err, git.ErrStopped):
		return &causedError{reason, git.ErrStopped}
	default:
		return reason
	}
}

// crashed replaces what womm says about a failure of git if a signal ended git. The
// advice would be about the disk or a filter.
func crashed(err error) error {
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode < 0 {
		said := ""
		if failure.Stderr != "" {
			said = "\nBefore that it printed:\n" + failure.Stderr
		}

		return &causedError{fmt.Errorf("git %s: %w%s", strings.Join(failure.Args, " "), ErrCrashed, said), failure}
	}

	return err
}

// causedError has a cause too, without its words, which say the same or give other
// advice.
type causedError struct{ error, cause error }

func (e *causedError) Error() string   { return e.error.Error() }
func (e *causedError) Unwrap() []error { return []error{e.error, e.cause} }

// read lists the files of a snapshot. It refuses one without a full hash, and one
// with a path that is too deep.
func (s *Source) read(ctx context.Context, tested snapshot.Snapshot) ([]git.TreeEntry, error) {
	entries, err := s.Store.Tree(ctx, tested.Commit)
	if err != nil {
		return nil, err
	}

	for _, entry := range entries {
		depth := strings.Count(entry.Path, "/")
		if entry.Type == git.TypeCommit {
			depth++
		}

		// womm could not remove such a copy again.
		if depth >= maxDepth {
			return nil, fmt.Errorf("%q is inside %d folders or more, and womm's clean copy can hold no path that deep. Move it to a folder further up, commit that unless you use --wip, and try again", shorten(entry.Path), maxDepth)
		}
	}

	top, err := s.Store.Run(ctx, &git.Command{Args: []string{"rev-parse", "--verify", tested.Commit + "^{tree}"}})
	if err != nil {
		return nil, err
	}

	if tested.Kind == "" || tested.Tree != strings.TrimSpace(string(top)) {
		return nil, fmt.Errorf("commit %s, folder %q, kind %q: %w", tested.Commit, tested.Tree, tested.Kind, ErrSnapshot)
	}

	return entries, nil
}

// fill makes the repository in an empty folder and checks the commit out.
func (s *Source) fill(ctx context.Context, commit string, entries []git.TreeEntry, carried *conversion, folder *Copy) error {
	repository := s.Git.Bare(filepath.Join(folder.path, ".git"), settings...)
	repository.Root = folder.path

	top, err := openTop(folder.path)
	if err != nil {
		return folder.cannotMake(err)
	}

	folder.top = top

	if folder.made, err = top.Stat("."); err != nil {
		return folder.cannotMake(err)
	}

	if initErr := s.initialise(ctx, commit, repository, top); initErr != nil {
		return folder.cannotMake(initErr)
	}

	folder.reached("repository made")

	// A setting can depend on the branch, and the copy will have none.
	_, err = repository.Run(ctx, &git.Command{Args: []string{"update-ref", "--no-deref", "HEAD", commit}})
	if err != nil {
		return s.explain(ctx, commit, err)
	}

	if applyErr := carried.apply(ctx, repository, top); errors.Is(applyErr, ErrSetting) {
		return applyErr
	} else if applyErr != nil {
		return folder.cannotMake(applyErr)
	}

	before, err := observe(ctx, repository, top)
	if err != nil {
		return folder.cannotMake(err)
	}

	// Not `git checkout`, which can leave out a file whose object is missing and
	// still succeed.
	//
	// The filter of Git LFS is off: it would replace a pointer, which hides it, and
	// could download the content. If it runs under another name, the variable keeps
	// it from both. No other git command here runs a filter.
	_, err = repository.Run(ctx, &git.Command{
		Args:   []string{"-c", "filter.lfs.smudge=", "-c", "filter.lfs.process=", "-c", "filter.lfs.required=false", "read-tree", "-m", "-u", commit},
		Env:    []string{"GIT_LFS_SKIP_SMUDGE=1"},
		Stderr: &folder.said,
	})
	if err != nil {
		return s.explain(ctx, commit, err)
	}

	folder.reached("checked out")

	if confirmErr := before.confirm(ctx, commit, repository, top, entries); confirmErr != nil {
		return s.explain(ctx, commit, confirmErr)
	}

	// The copy's own file, and not the project's, which may be another one by now.
	folder.shallow, folder.isShallow = before.files[shallowFile]

	given, err := attributesOf(ctx, repository, entries)
	if err != nil {
		return s.explain(ctx, commit, err)
	}

	if wordErr := carried.refuseWords(ctx, repository, given); wordErr != nil {
		return s.explain(ctx, commit, wordErr)
	}

	if filterErr := carried.checkFilters(ctx, repository, entries, given); filterErr != nil {
		return filterErr
	}

	folder.written, err = before.confirmContent(ctx, commit, repository, top, entries, carried, given)
	if err != nil {
		return s.explain(ctx, commit, err)
	}

	folder.written[headFile] = headOf(commit)

	if err := folder.confirmNothingElse(ctx, top, maxEntries, maxDepth); err != nil {
		return err
	}

	folder.reached("content compared")

	folder.commit, folder.entries, folder.repository = commit, entries, repository

	if err := folder.keepGit(ctx, top); err != nil {
		return folder.cannotMake(err)
	}

	return nil
}

// confirmIndex makes sure that git read from the commit what it lists.
func confirmIndex(ctx context.Context, commit string, repository *git.Repository) error {
	_, err := repository.Run(ctx, &git.Command{Args: []string{"diff-index", "--cached", "--quiet", commit, "--"}})
	if isNo(err) {
		return fmt.Errorf("commit %s: %w", commit, ErrMalformedCommit)
	}

	return err
}

func (s *Source) initialise(ctx context.Context, commit string, repository *git.Repository, top *os.Root) error {
	format := "sha1"
	if len(commit) == sha256Length {
		format = "sha256"
	}

	// The developer's configuration can change these defaults of git. A template
	// can bring hooks and sparse checkout patterns, and one machine may have a git
	// that cannot read another reference format.
	commands := [][]string{{"-c", "init.defaultRefFormat=files", "init", "--quiet", "--template=", "--object-format=" + format}}
	for _, setting := range lasting {
		commands = append(commands, []string{"config", setting[0], setting[1]})
	}

	for _, args := range commands {
		if _, err := repository.Run(ctx, &git.Command{Args: args}); err != nil {
			return err
		}
	}

	store, err := s.Storage.SnapshotsPath()
	if err != nil {
		return err
	}

	// The project comes first. The store borrows from it too, and the other order
	// would reach the project's own alternates one step later, where git may
	// already have stopped following them.
	borrowed := alternatesLine(filepath.Join(s.Project.CommonDir, "objects")) + alternatesLine(filepath.Join(store, "objects"))

	err = errors.Join(top.MkdirAll(".git/objects/info", folderMode), writeNew(top.OpenFile, ".git/objects/info/alternates", []byte(borrowed)))
	if err != nil {
		return err
	}

	// Without this git cannot walk the history of a shallow clone.
	path := filepath.Join(s.Project.CommonDir, "shallow")

	shallow, err := readRegular(os.OpenFile, path, nil, maxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if errors.Is(err, errTooLarge) {
		return fmt.Errorf("%q has 100 MiB or more, and womm reads less. `git fetch --unshallow` in the project does away with it", path)
	}

	if err != nil {
		return err
	}

	return writeNew(top.OpenFile, shallowFile, shallow)
}

// alternatesLine writes an absolute path as git reads it from an alternates
// file. It is the twin of the function of that name in internal/snapshot, and
// the two must stay the same.
func alternatesLine(path string) string {
	if strings.Contains(path, "\n") {
		path = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(path) + `"`
	}

	return path + "\n"
}

// shallowFile is missing in the copy of a project that is not a shallow clone.
const shallowFile = ".git/shallow"

// ownFiles are in the copy before the checkout, or must not be there after it. A
// filter that changed one could turn off a check below, or send what the next git
// command writes to another place. Git reads config.worktree as soon as a command
// such as `git sparse-checkout` turns it on.
var ownFiles = []string{".git/HEAD", ".git/config", ".git/config.worktree", ".git/commondir", shallowFile, ".git/info/attributes", ".git/objects/info/alternates"}

// observation is what womm knows of the copy before the checkout runs the
// developer's filters.
type observation struct {
	disk  abilities
	files map[string][]byte
}

func observe(ctx context.Context, repository *git.Repository, top *os.Root) (*observation, error) {
	// Git writes modes whatever the developer has set, so only what it found out
	// about the disk counts, which is in the copy's own file. For links it goes by
	// the developer too.
	modes, err := isOn(ctx, repository, "--local", "core.fileMode")
	if err != nil {
		return nil, err
	}

	links, err := isOn(ctx, repository, "core.symlinks")
	if err != nil {
		return nil, err
	}

	o := &observation{disk: abilities{modes: modes, links: links}, files: make(map[string][]byte)}

	for _, name := range ownFiles {
		content, readErr := readRegular(top.OpenFile, name, nil, maxFile)
		if readErr == nil {
			o.files[name] = content
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			return nil, readErr
		}
	}

	return o, nil
}

// confirm makes sure that the copy is what the checkout should have left, since
// git reports success for more than that.
func (o *observation) confirm(ctx context.Context, commit string, repository *git.Repository, top *os.Root, entries []git.TreeEntry) error {
	// These come before git runs again.
	if err := confirmPlain(ctx, top, maxEntries, maxDepth); err != nil {
		return err
	}

	if err := o.confirmOwn(top); err != nil {
		return err
	}

	if err := confirmIndex(ctx, commit, repository); err != nil {
		return err
	}

	return confirmFiles(top, entries, o.disk)
}

// confirmPlain refuses everything in the copy's .git but files and real folders.
// Git would wait for ever on a named pipe, and could write through a link.
func confirmPlain(ctx context.Context, top *os.Root, most, deepest int) error {
	info, err := look(top, ".git")
	if err != nil {
		return err
	}

	if !info.IsDir() {
		return fmt.Errorf("%q: %w", ".git", ErrAltered)
	}

	return walk(ctx, top, ".git", info, most, deepest, func(path string, info fs.FileInfo) (enter bool, err error) {
		if !info.IsDir() && !info.Mode().IsRegular() {
			err = fmt.Errorf("%q: %w", shorten(path), ErrAltered)
		}

		return info.IsDir(), err
	})
}

// walk visits everything below a folder, and goes into the folders for which visit
// says so. It follows no link. It gives up with ErrAltered when there are too many
// entries, or folders inside each other.
func walk(ctx context.Context, top *os.Root, start string, info fs.FileInfo, most, deepest int, visit func(path string, info fs.FileInfo) (enter bool, err error)) error {
	type found struct {
		path string
		info fs.FileInfo
	}

	seen := 0

	for folders := []found{{start, info}}; len(folders) > 0; {
		folder, info := folders[len(folders)-1].path, folders[len(folders)-1].info
		folders = folders[:len(folders)-1]

		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		if strings.Count(folder, "/") >= deepest {
			return fmt.Errorf("%q is in more than %d folders: %w", shorten(folder), deepest, ErrAltered)
		}

		names, err := namesIn(top, folder, info, most-seen+1)
		if errors.Is(err, errReplaced) {
			return fmt.Errorf("%q: %w", shorten(folder), ErrAltered)
		}

		if err != nil {
			return fmt.Errorf("womm could not look into %q in its clean copy: %w. Try again", shorten(folder), reason(err))
		}

		if seen += len(names); seen > most {
			return fmt.Errorf("%q in womm's clean copy, which has more than %d entries: %w", start, most, ErrAltered)
		}

		for _, name := range names {
			path := filepath.Join(folder, name)

			info, err := look(top, path)
			if err != nil {
				return err
			}

			enter, err := visit(path, info)
			if err != nil {
				return err
			}

			if enter {
				folders = append(folders, found{path, info})
			}
		}
	}

	return nil
}

// namesIn lists the folder that seen describes, but not more than the given
// number of names.
func namesIn(top *os.Root, folder string, seen fs.FileInfo, most int) ([]string, error) {
	opened, _, err := openNow(top.OpenFile, folder, seen)
	if err != nil {
		return nil, err
	}
	defer func() { _ = opened.Close() }()

	names, err := opened.Readdirnames(most)
	if errors.Is(err, io.EOF) {
		err = nil
	}

	return names, err
}

// confirmOwn compares the files that womm and git wrote into .git before the
// checkout.
func (o *observation) confirmOwn(top *os.Root) error {
	for _, name := range ownFiles {
		want, made := o.files[name]

		info, err := top.Lstat(name)
		if !made && errors.Is(err, fs.ErrNotExist) {
			continue
		}

		same := err == nil && made
		if same {
			content, readErr := readRegular(top.OpenFile, name, info, int64(len(want))+1)
			same = readErr == nil && bytes.Equal(content, want)
		}

		if !same {
			return fmt.Errorf("%q: %w", name, ErrAltered)
		}
	}

	return nil
}

// abilities say what git keeps apart in the copy: it finds out what the disk can
// do, and the developer can turn links off.
type abilities struct {
	modes bool
	links bool
}

// confirmFiles looks for every path of the commit on the disk, and for two paths
// that have become one file there. It accepts no link in place of a folder: a
// check could write through it.
func confirmFiles(top *os.Root, entries []git.TreeEntry, disk abilities) error {
	folders := make(map[string]bool)
	files := make(map[uint64]string, len(entries))

	for _, entry := range entries {
		if err := confirmFolders(top, entry.Path, folders); err != nil {
			return err
		}

		info, err := look(top, entry.Path)
		if err != nil {
			return err
		}

		number := system(info).Ino
		if other, found := files[number]; found && other == entry.Path {
			return fmt.Errorf("%q is in the commit twice: %w", other, ErrMalformedCommit)
		} else if found {
			return fmt.Errorf("%q and %q: %w", other, entry.Path, ErrClash)
		}

		if !disk.match(entry.Mode, info.Mode()) {
			return fmt.Errorf("%q: %w", entry.Path, ErrAltered)
		}

		files[number] = entry.Path
	}

	return nil
}

// confirmFolders looks at each folder above a path from the top down, once.
func confirmFolders(top *os.Root, path string, confirmed map[string]bool) error {
	for i := range len(path) {
		folder := path[:i]
		if path[i] != '/' || confirmed[folder] {
			continue
		}

		info, err := look(top, folder)
		if err != nil {
			return err
		}

		if !info.IsDir() {
			return fmt.Errorf("%q: %w", folder, ErrAltered)
		}

		confirmed[folder] = true
	}

	return nil
}

func look(top *os.Root, name string) (fs.FileInfo, error) {
	info, err := top.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%q: %w", name, ErrIncomplete)
	}

	if err != nil {
		return nil, fmt.Errorf("womm could not look at %q in its clean copy: %w. Try again", name, reason(err))
	}

	return info, nil
}

// match says whether something on the disk is of the kind that git's mode names.
func (d abilities) match(mode string, found fs.FileMode) bool {
	switch {
	case mode == "160000":
		return found.IsDir()
	case mode == "120000" && d.links:
		return found.Type() == fs.ModeSymlink
	case mode == "120000" || !d.modes:
		return found.IsRegular()
	default:
		return found.IsRegular() && (found&0o100 != 0) == (mode == "100755")
	}
}

// explain says why a checkout failed, as far as womm can find out for itself.
// Git gives every reason the same exit code and only words tell them apart.
func (s *Source) explain(ctx context.Context, commit string, err error) error {
	failure, failed := errors.AsType[*git.CommandError](err)
	if isStop(err) || failed && failure.ExitCode < 0 {
		return err
	}

	// An object can vanish after the snapshot was taken.
	if _, lost := s.Store.Exact(ctx, commit); lost != nil {
		return lost
	}

	if failed {
		return fmt.Errorf("%w: %w", ErrCheckout, failure)
	}

	return err
}
