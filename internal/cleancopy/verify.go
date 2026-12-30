package cleancopy

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// headFile says at which commit the copy is.
const headFile = ".git/HEAD"

// headOf is what the file has to be. It names no branch.
func headOf(commit string) state {
	content := hashFor(commit)
	_, _ = fmt.Fprintf(content, "blob %d\x00%s\n", len(commit)+1, commit)

	return state{hash: hex.EncodeToString(content.Sum(nil))}
}

// Verify returns what Changes finds as text: a line for each of the first ten, and
// then how many more there are.
func (c *Copy) Verify(ctx context.Context) (changed []string, err error) {
	changes, err := c.Changes(ctx)

	return Lines(changes), err
}

// Changes compares the copy with what Create found there. It returns an entry for
// each path of the commit that is different now, in the order of the bytes of the
// paths, and all of them, however many there are. No entry means that every file and
// link is as it was, that a folder is there for each submodule, and that HEAD still
// names the commit. A folder that is gone or no longer one has an entry, and what it
// held has none. So has the copy itself, whose path is empty.
//
// It takes no notice of a path that the commit does not have, such as a file that
// a check adds, of the rest of .git, which GitChanges is for, or of the permissions
// of a file beyond whether its owner may run it.
//
// It reads every file each time, takes no lock and never waits for another
// program. A file that a check is writing at that moment counts as changed.
//
// An error means that womm could not find out. If the context has ended, it wraps
// the cause.
func (c *Copy) Changes(ctx context.Context) ([]Change, error) {
	changes, err := c.compare(ctx)
	if ctx.Err() != nil {
		return nil, fmt.Errorf("womm was stopped while it compared its clean copy with the commit: %w", context.Cause(ctx))
	}

	return changes, err
}

func (c *Copy) compare(ctx context.Context) ([]Change, error) {
	top, lost, err := c.reopen()
	if err != nil {
		return nil, err
	}

	if lost != nil {
		return []Change{*lost}, nil
	}
	defer func() { _ = top.Close() }()

	differences, err := c.differences(ctx, top, c.written)
	if err != nil {
		return nil, err
	}

	return inOrder(differences), nil
}

func inOrder(differences map[string]Change) []Change {
	var changes []Change

	for _, name := range slices.Sorted(maps.Keys(differences)) {
		change := differences[name]
		change.Path = name
		changes = append(changes, change)
	}

	return changes
}

// reopen opens the top folder once more by its path, or says how it was lost.
func (c *Copy) reopen() (top *os.Root, lost *Change, err error) {
	if c.made == nil {
		return nil, nil, errNoCopy
	}

	err = c.confirmFolder()

	c.reached("copy looked at")

	if err == nil {
		top, err = openTop(c.path)
	}

	if err == nil {
		var info fs.FileInfo
		if info, err = top.Stat("."); err == nil && !os.SameFile(info, c.made) {
			err = errNotMade
		}

		if err != nil {
			_ = top.Close()
		}
	}

	switch failure := systemFailure(c.path, err); {
	case err == nil:
		return top, nil, nil
	case failure != nil:
		return nil, nil, failure
	case errors.Is(err, errNotMade) || isGone(err):
		return nil, &Change{Kind: RemovedOrReplaced}, nil
	default:
		return nil, &Change{Kind: Unreadable, Detail: reason(err).Error()}, nil
	}
}

// divided lists the folders among what womm remembers, with submodules and those above
// each path, and the files and links.
func divided(written map[string]state) (folders map[string]bool, files []git.TreeEntry) {
	folders = make(map[string]bool)

	for name, want := range written {
		if want.mode.IsDir() {
			folders[name] = true
		} else {
			files = append(files, git.TreeEntry{Path: name})
		}

		for folder := path.Dir(name); folder != "." && !folders[folder]; folder = path.Dir(folder) {
			folders[folder] = true
		}
	}

	return folders, files
}

// confirmNothingElse refuses paths that are not in the commit. Git leaves none, not
// even an empty folder, so a filter or another program made them. It gives up when
// there are more than most of them in the folders of the commit.
func (c *Copy) confirmNothingElse(ctx context.Context, top *os.Root, most, deepest int) error {
	info, err := look(top, ".")
	if err != nil {
		return err
	}

	names, files := divided(c.written)
	for _, file := range files {
		names[file.Path] = true
	}

	var (
		extra   []string
		numbers map[uint64]bool
	)

	err = walk(ctx, top, ".", info, len(names)+most, deepest, func(name string, info fs.FileInfo) (enter bool, err error) {
		if name == ".git" {
			return false, nil
		}

		if !names[name] && numbers == nil {
			if numbers, err = numbersOf(top, names); err != nil {
				return false, err
			}
		}

		// The disk can write a name in another way than the commit. A second name
		// for one of its files is something else.
		found := system(info)
		if !names[name] && (!numbers[found.Ino] || !info.IsDir() && found.Nlink > 1) {
			extra = append(extra, name)

			return false, nil
		}

		return info.IsDir(), nil
	})
	if err != nil {
		return err
	}

	if len(extra) > 0 {
		return fmt.Errorf("%s, which the commit does not have: %w", listed(extra), ErrAltered)
	}

	return nil
}

func numbersOf(top *os.Root, names map[string]bool) (map[uint64]bool, error) {
	numbers := make(map[uint64]bool, len(names))

	for name := range names {
		info, err := look(top, name)
		if err != nil {
			return nil, err
		}

		numbers[system(info).Ino] = true
	}

	return numbers, nil
}

// differences says how each path differs that does. The changes do not have it.
func (c *Copy) differences(ctx context.Context, top *os.Root, written map[string]state) (map[string]Change, error) {
	folders, files := divided(written)
	problems := make([]error, len(files))

	// Any hash is as long as those of the repository.
	states, err := readFiles(ctx, top, files, func(int) hash.Hash { return hashFor(written[headFile].hash) }, func(i int, err error) error {
		problems[i] = err

		return systemFailure(files[i].Path, err)
	})
	if err != nil {
		return nil, err
	}

	c.reached("files read")

	differences := make(map[string]Change)
	lost := make(map[string]bool)

	// The folders come last, so that one shows which was a link by the time womm
	// read a file through it.
	for _, folder := range slices.Sorted(maps.Keys(folders)) {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}

		if lost[path.Dir(folder)] {
			lost[folder] = true

			continue
		}

		var now state

		info, err := top.Lstat(folder)
		if err == nil {
			now.mode = info.Mode().Type()
		} else if failure := systemFailure(folder, err); failure != nil {
			return nil, failure
		}

		if difference := (state{mode: fs.ModeDir}).difference(now, err); difference.Kind != "" {
			differences[folder], lost[folder] = difference, true
		}
	}

	for i, file := range files {
		difference := written[file.Path].difference(states[i], problems[i])

		switch {
		case difference.Kind == "" || lost[path.Dir(file.Path)]:
		case file.Path == headFile && difference.Kind == OtherContent:
			differences[headFile] = Change{Kind: OtherCommit}
		default:
			differences[file.Path] = difference
		}
	}

	return differences, nil
}

// difference says how a path is not what it was. It has no kind if it is.
func (s state) difference(now state, problem error) Change {
	switch {
	case errors.Is(problem, fs.ErrNotExist):
		return Change{Kind: Missing}
	case errors.Is(problem, errReplaced):
		return Change{Kind: Changing}
	case problem != nil && !errors.Is(problem, errNotRegular):
		return Change{Kind: Unreadable, Detail: reason(problem).Error()}
	case now.mode.Type() != s.mode.Type():
		return Change{Kind: OtherKind, Detail: kindOf(now.mode)}
	case now.mode != s.mode && s.mode == 0:
		return Change{Kind: NowExecutable}
	case now.mode != s.mode:
		return Change{Kind: NotExecutable}
	case now.hash != s.hash && s.mode == fs.ModeSymlink:
		return Change{Kind: OtherTarget}
	case now.hash != s.hash:
		return Change{Kind: OtherContent}
	default:
		return Change{}
	}
}

func kindOf(mode fs.FileMode) string {
	switch mode.Type() {
	case 0:
		return "a file"
	case fs.ModeDir:
		return "a folder"
	case fs.ModeSymlink:
		return "a link"
	case fs.ModeNamedPipe:
		return "a named pipe"
	case fs.ModeSocket:
		return "a socket"
	default:
		return "a device"
	}
}
