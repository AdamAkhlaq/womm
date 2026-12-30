package cleancopy

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	gitFolder      = ".git"
	excludeFile    = ".git/info/exclude"
	packedRefsFile = ".git/packed-refs"
	headLogFile    = ".git/logs/HEAD"
)

// GitChanges compares what git keeps for itself in the copy with what Create left
// there. Changes looks at the files of the commit, and the two together say whether a
// later command that asks git gets the same answers. No entry means that the index
// has the files of the commit and no others, without a mark on any, that HEAD names
// the commit, that there is no branch, tag, stash or other reference, whatever its
// name, and that nothing else in .git by which git answers was added, changed or
// removed.
//
// It takes no notice of what git may write without another answer: the index and its
// times when the entries are the same, objects, packed references when there are none,
// and the files of Git LFS. The decision note has the whole list and its limits.
//
// An entry has a path in .git, or for OtherIndexEntry and IndexMark that of the
// commit. A reference is at the path that it has as a file of its own, also if git
// has packed it. An added folder has one entry. The index is compared only if nothing
// else is different, since git reads it and goes by the rest. Entries are in the order
// of the bytes of the paths, and all of them are there.
//
// What womm itself writes into .git after Create is a change too, except for what
// KeepExclude knows of.
//
// It takes no lock, writes nothing, and runs no hook or filter. Only git renews the
// time of a shared index if core.splitIndex is on. An error means that
// womm could not find out. If the context has ended, it wraps the cause, and
// git.ErrStopped or git.ErrStillRunning if git returned that.
func (c *Copy) GitChanges(ctx context.Context) ([]Change, error) {
	changes, err := c.compareGit(ctx)
	if ctx.Err() != nil {
		return nil, ended(fmt.Errorf("womm was stopped while it looked at what git keeps in its clean copy: %w", context.Cause(ctx)), err)
	}

	return changes, crashed(err)
}

// KeepExclude makes .git/info/exclude, as it is now, the one that GitChanges compares
// with. It is for womm, which lists the copy files there after Create, and has to be
// called before a command of the project runs in the copy.
func (c *Copy) KeepExclude(ctx context.Context) error {
	if c.ownGit == nil {
		return errNoCopy
	}

	states, err := c.readOwn(ctx, c.top, []string{excludeFile})
	if errors.Is(err, fs.ErrNotExist) {
		delete(c.ownGit, excludeFile)

		return nil
	}

	if err != nil {
		return fmt.Errorf("womm could not read %q in its clean copy: %w. Try again", excludeFile, reason(err))
	}

	c.ownGit[excludeFile] = states[0]

	return nil
}

// keepGit remembers what is in .git, for GitChanges.
func (c *Copy) keepGit(ctx context.Context, top *os.Root) error {
	found, err := lookInGit(ctx, top)
	if err != nil {
		return err
	}

	own := map[string]state{gitFolder: {mode: fs.ModeDir}}

	var files []string

	for name, mode := range found {
		if mode.IsDir() {
			own[name] = state{mode: fs.ModeDir}
		} else {
			files = append(files, name)
		}
	}

	states, err := c.readOwn(ctx, top, files)
	if err != nil {
		return err
	}

	for i, name := range files {
		own[name] = states[i]
	}

	c.ownGit = own

	return nil
}

func (c *Copy) readOwn(ctx context.Context, top *os.Root, names []string) ([]state, error) {
	entries := make([]git.TreeEntry, 0, len(names))
	for _, name := range names {
		entries = append(entries, git.TreeEntry{Path: name})
	}

	return readFiles(ctx, top, entries, func(int) hash.Hash { return hashFor(c.commit) }, func(_ int, err error) error { return err })
}

func (c *Copy) compareGit(ctx context.Context) ([]Change, error) {
	top, lost, err := c.reopen()
	if err != nil {
		return nil, err
	}

	if lost != nil {
		return []Change{*lost}, nil
	}
	defer func() { _ = top.Close() }()

	differences, err := c.differences(ctx, top, c.ownGit)
	if err != nil {
		return nil, err
	}

	if differences[headLogFile].Kind == OtherContent {
		if content, readErr := readRegular(top.OpenFile, headLogFile, nil, maxFile); readErr == nil && sameLog(content, c.commit) {
			delete(differences, headLogFile)
		}
	}

	c.reached("git's files compared")

	if _, lost := differences[gitFolder]; !lost {
		if err := c.addedToGit(ctx, top, differences); err != nil {
			return nil, err
		}
	}

	c.reached("git's files listed")

	// A changed setting or a pipe could mislead git, or keep it waiting.
	if len(differences) == 0 {
		if err := c.differencesInIndex(ctx, differences); err != nil {
			return nil, err
		}
	}

	return inOrder(differences), nil
}

// addedToGit finds what is in .git now and was not.
func (c *Copy) addedToGit(ctx context.Context, top *os.Root, differences map[string]Change) error {
	found, err := lookInGit(ctx, top)
	if errors.Is(err, ErrAltered) || errors.Is(err, ErrIncomplete) {
		return &causedError{fmt.Errorf("womm could not look through %q in its clean copy. Something there changed at that moment, or there are more than %d entries. Make sure that no command leaves a program running that works there, then try again", gitFolder, maxEntries), err}
	}

	if err != nil {
		return err
	}

	for name, mode := range found {
		if _, known := c.ownGit[name]; known {
			continue
		}

		_, inAdded := found[path.Dir(name)]
		if _, known := c.ownGit[path.Dir(name)]; inAdded && !known {
			continue
		}

		switch {
		case name == packedRefsFile && mode.IsRegular():
			content, err := readRegular(top.OpenFile, name, nil, maxFile)
			if err != nil {
				return fmt.Errorf("womm could not read %q in its clean copy: %w. Try again", name, reason(err))
			}

			for _, reference := range packedRefs(content) {
				differences[reference] = Change{Kind: Added}
			}
		case mayDiffer(name, mode) && !mode.IsRegular():
			differences[name] = Change{Kind: OtherKind, Detail: kindOf(mode)}
		default:
			differences[name] = Change{Kind: Added}
		}
	}

	// The log of a reference that is listed says no more.
	for name := range differences {
		delete(differences, strings.Replace(name, gitFolder, gitFolder+"/logs", 1))
	}

	return nil
}

// sameLog says whether the log of HEAD still tells only that womm set it to the
// commit. `git gc` writes that line in another way, or takes it out if it is old.
func sameLog(content []byte, commit string) bool {
	start := strings.Repeat("0", len(commit)) + " " + commit + " "

	return len(content) == 0 || bytes.HasPrefix(content, []byte(start)) && bytes.Count(content, []byte("\n")) == 1
}

// lookInGit lists what is in .git, but for the files and folders that may differ. Such
// a file is listed too if it is a reference.
func lookInGit(ctx context.Context, top *os.Root) (map[string]fs.FileMode, error) {
	info, err := look(top, gitFolder)
	if err != nil {
		return nil, err
	}

	found := make(map[string]fs.FileMode)

	err = walk(ctx, top, gitFolder, info, maxEntries, maxDepth, func(name string, info fs.FileInfo) (enter bool, err error) {
		mode := info.Mode().Type()
		counts := !mayDiffer(name, mode) || !mode.IsDir() && !mode.IsRegular()

		if !counts && mode.IsRegular() {
			// A folder can have very many of them.
			if ctx.Err() != nil {
				return false, context.Cause(ctx)
			}

			if counts, err = isReference(top, name, info); err != nil {
				return false, err
			}
		}

		if counts {
			found[name] = mode
		}

		return mode.IsDir(), nil
	})

	return found, err
}

// isReference says whether git can take a file for a reference, wherever in .git it is:
// `git update-ref lfs/x HEAD` makes one. Git reads one that begins with "ref:" or with
// the name of an object and then ends or has a space. This accepts more.
func isReference(top *os.Root, name string, seen fs.FileInfo) (bool, error) {
	const shortest = 40

	file, _, err := openNow(top.OpenFile, name, seen)
	if err == nil {
		defer func() { _ = file.Close() }()

		start := make([]byte, shortest)

		var read int
		if read, err = io.ReadFull(file, start); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			err = nil
		}

		if err == nil {
			_, notHex := hex.DecodeString(string(start))

			return bytes.HasPrefix(start[:read], []byte("ref:")) || notHex == nil && !isChain(top, name), nil
		}
	}

	// Whoever may not read a file gets no answer from it, and neither does git.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return false, nil
	}

	if errors.Is(err, errReplaced) {
		return false, fmt.Errorf("%q: %w", shorten(name), ErrAltered)
	}

	return false, fmt.Errorf("womm could not read %q in its clean copy: %w. Try again", shorten(name), reason(err))
}

// isChain says whether this is one of the two files in which git lists others of its
// own by their hashes, and the last of them is there.
func isChain(top *os.Root, name string) bool {
	var before, after string

	switch folder, _ := path.Split(name); name {
	case ".git/objects/info/commit-graphs/commit-graph-chain":
		before, after = folder+"graph-", ".graph"
	case ".git/objects/pack/multi-pack-index.d/multi-pack-index-chain":
		before, after = folder+"multi-pack-index-", ".midx"
	default:
		return false
	}

	content, err := readRegular(top.OpenFile, name, nil, maxFile)
	if err != nil {
		return false
	}

	lines := strings.Fields(string(content))
	if len(lines) == 0 {
		return false
	}

	info, err := top.Lstat(before + lines[len(lines)-1] + after)

	return err == nil && info.Mode().IsRegular()
}

// mayDiffer says whether git gives the same answers whatever is in this file, unless
// it is a reference, or whether this folder is there. The index is one of them because
// git itself is asked about it. Everything that womm does not know is not.
func mayDiffer(name string, mode fs.FileMode) bool {
	name = strings.TrimPrefix(name, gitFolder+"/")

	switch folder, rest, _ := strings.Cut(name, "/"); {
	case rest != "" && (folder == "refs" || folder == "logs"):
		return mode.IsDir()
	case rest != "" && folder == "objects":
		return rest != "info/alternates"
	case folder == "lfs":
		return true
	case name == "info":
		return mode.IsDir()
	default:
		return !mode.IsDir() && (slices.Contains([]string{"index", "info/refs", "gc.log", "gc.pid"}, name) || strings.HasPrefix(name, "sharedindex."))
	}
}

// packedRefs lists the references in a file of packed ones, by the paths that they
// would have as files. Git writes a file without any.
func packedRefs(content []byte) []string {
	var names []string

	for line := range bytes.Lines(content) {
		// The other lines say how the file is sorted, and what a tag leads to.
		if line[0] == '#' || line[0] == '^' {
			continue
		}

		if _, name, found := strings.Cut(strings.TrimSuffix(string(line), "\n"), " "); found {
			names = append(names, gitFolder+"/"+name)
		} else {
			names = append(names, packedRefsFile)
		}
	}

	return names
}

// differencesInIndex makes sure of three things: the index has the paths of the commit
// and no others, each has the mode and the object of the commit and is in no conflict,
// and no entry has a mark.
func (c *Copy) differencesInIndex(ctx context.Context, differences map[string]Change) error {
	entries, err := c.repository.Run(ctx, &git.Command{Args: []string{"ls-files", "--stage", "-v", "-z"}})
	if err != nil {
		return cannotReadIndex(err)
	}

	left := make(map[string]string, len(c.entries))
	for _, entry := range c.entries {
		left[entry.Path] = entry.Mode + " " + entry.Hash + " 0"
	}

	var marked, assumed []string

	for entry := range strings.SplitSeq(strings.TrimSuffix(string(entries), "\x00"), "\x00") {
		if entry == "" {
			continue // The index is empty.
		}

		facts, name, _ := strings.Cut(entry, "\t")
		mark, facts, _ := strings.Cut(facts, " ")

		switch {
		case left[name] != facts:
			differences[name] = Change{Kind: OtherIndexEntry}
		case mark == "h":
			assumed = append(assumed, name)
		case mark != "H":
			marked = append(marked, name)
		}

		delete(left, name)
	}

	for name := range left {
		differences[name] = Change{Kind: OtherIndexEntry}
	}

	// That does not show the mark of `git add --intent-to-add`, with which git leaves
	// the path out of a commit. This takes such a path for a missing one. It is for that
	// alone, because the project's .gitmodules can hide a submodule from it.
	missing, err := c.repository.Run(ctx, &git.Command{Args: []string{"diff-index", "--cached", "--ita-invisible-in-index", "--name-only", "-z", c.commit, "--"}})
	if err != nil {
		return cannotReadIndex(err)
	}

	for name := range strings.SplitSeq(string(missing), "\x00") {
		if name != "" {
			differences[name] = Change{Kind: OtherIndexEntry}
		}
	}

	if len(assumed) > 0 {
		// With this setting git itself assumes every file that it writes to be unchanged.
		usual, err := isOn(ctx, c.repository, "--default=false", "core.ignoreStat")
		if err != nil {
			return cannotReadIndex(err)
		}

		if !usual {
			marked = append(marked, assumed...)
		}
	}

	for _, name := range marked {
		if _, known := differences[name]; !known {
			differences[name] = Change{Kind: IndexMark}
		}
	}

	return nil
}

func cannotReadIndex(err error) error {
	return fmt.Errorf("womm could not compare git's index in its clean copy with the commit: %w. If one of the commands changes that index, correct it, then try again", err)
}
