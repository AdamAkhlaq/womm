package cleancopy

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // Git names what it stores with it.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/unsupported"
)

const (
	// maxListed is how many paths an error names.
	maxListed = 10
	// maxReaders is where more of them no longer made it faster.
	maxReaders = 4
	// readAtOnce is also how much womm still reads after the context has ended.
	readAtOnce = 128 << 10
	// pointerStart is how much of a file Git LFS reads to find a pointer.
	pointerStart = 1024
)

// state is what a file or link is on the disk.
type state struct {
	// mode has the type, and for a file the bit that makes it a program. A
	// submodule is a folder, and nothing else is known of it.
	mode fs.FileMode
	// hash names the bytes of the file, or the target of the link, as git does.
	hash string
	size int64
	// pointer is true for a file that starts as a Git LFS pointer.
	pointer bool
}

// kind is the word for it in the setup fingerprint. A submodule has none.
func (s state) kind() string {
	switch {
	case s.mode.IsDir():
		return ""
	case s.mode.Type() == fs.ModeSymlink:
		return "link"
	case s.mode&0o100 != 0:
		return "executable"
	default:
		return "file"
	}
}

// confirmContent compares the bytes of every file and link with the commit. It
// returns what is on the disk, by path. Only a file that git converts in a way that
// womm cannot undo may differ. What git stores has to be right for all of them.
func (o *observation) confirmContent(ctx context.Context, commit string, repository *git.Repository, top *os.Root, entries []git.TreeEntry, carried *conversion, given map[string]attributes) (map[string]state, error) {
	// Unlike the content, the size comes from the header of the object.
	stored, err := repository.Run(ctx, &git.Command{Args: []string{"ls-tree", "-r", "-t", "-l", "-z", commit}})
	if err != nil {
		return nil, err
	}

	sizes := make(map[string]string, len(entries))

	for line := range strings.SplitSeq(string(stored), "\x00") {
		facts, path, _ := strings.Cut(line, "\t")
		sizes[path] = facts[strings.LastIndex(facts, " ")+1:]
	}

	undoings := make([]*undoing, len(entries))

	states, err := readFiles(ctx, top, entries, func(i int) hash.Hash {
		rules := given[entries[i].Path]
		if !isFile(entries[i]) || !carried.isUndone(&rules) {
			return hashFor(commit)
		}

		undoings[i] = carried.undoing(commit, entries[i].Hash, sizes[entries[i].Path], &rules)

		return undoings[i]
	}, func(i int, err error) error { return cannotRead(entries[i].Path, err) })
	if err != nil {
		return nil, err
	}

	var (
		altered, pointers []string
		different         []git.TreeEntry
	)

	written := make(map[string]state, len(entries))

	for i, entry := range entries {
		if entry.Type == git.TypeCommit {
			written[entry.Path] = state{mode: fs.ModeDir}

			continue
		}

		written[entry.Path] = states[i]

		right := states[i].hash == entry.Hash
		if undoings[i] != nil {
			right = undoings[i].right
		}

		if !o.disk.match(entry.Mode, states[i].mode) {
			altered = append(altered, entry.Path)
		} else if !right {
			different = append(different, entry)
		}

		if states[i].pointer {
			pointers = append(pointers, entry.Path)
		}
	}

	// A wrong object explains a wrong file, so it comes first.
	if damageErr := confirmObjects(ctx, commit, repository, string(stored), entries); damageErr != nil {
		return nil, damageErr
	}

	uncertain, err := carried.uncertain(ctx, repository, different, given)
	if err != nil {
		return nil, err
	}

	for _, entry := range different {
		if !uncertain[entry.Path] {
			altered = append(altered, entry.Path)
		}
	}

	if len(altered) > 0 {
		return nil, fmt.Errorf("%s: %w", listed(altered), ErrAltered)
	}

	if len(pointers) > 0 {
		found := unsupported.Paths{Listed: pointers[:min(len(pointers), maxListed)], Total: len(pointers)}

		return nil, &unsupported.ContentError{Commit: commit, LFSFiles: found}
	}

	return written, nil
}

// readFiles looks at these files and links, several at a time. Their states have
// the places of their entries. newHash gets each place, and so does failed when a
// file cannot be read. What failed returns ends the others.
func readFiles(ctx context.Context, top *os.Root, entries []git.TreeEntry, newHash func(i int) hash.Hash, failed func(i int, err error) error) ([]state, error) {
	var (
		next    atomic.Int64
		readers sync.WaitGroup
	)

	// The first failure ends the others.
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)

	states := make([]state, len(entries))

	for range min(maxReaders, len(entries)) {
		readers.Go(func() {
			buffer := make([]byte, readAtOnce)

			for i := next.Add(1) - 1; i < int64(len(entries)) && ctx.Err() == nil; i = next.Add(1) - 1 {
				if entries[i].Type == git.TypeCommit {
					continue
				}

				var err error
				if states[i], err = readFile(ctx, top, entries[i].Path, newHash(int(i)), buffer); err != nil {
					if err = failed(int(i), err); err != nil {
						fail(err)
					}
				}
			}
		})
	}

	readers.Wait()

	return states, context.Cause(ctx)
}

// readFile finds out what is at a path, and reads it if it is a file or link. With
// errNotRegular it still says what else it is.
func readFile(ctx context.Context, top *os.Root, name string, content hash.Hash, buffer []byte) (state, error) {
	info, err := top.Lstat(name)
	if err != nil {
		return state{}, err
	}

	if info.Mode().Type() == fs.ModeSymlink {
		target, linkErr := top.Readlink(name)
		_, _ = fmt.Fprintf(content, "blob %d\x00%s", len(target), target)

		return state{mode: fs.ModeSymlink, hash: hex.EncodeToString(content.Sum(nil)), size: int64(len(target))}, linkErr
	}

	if !info.Mode().IsRegular() {
		return state{mode: info.Mode().Type()}, errNotRegular
	}

	return readContent(ctx, top.OpenFile, name, info, content, buffer)
}

// readContent reads the file that was seen at a path.
func readContent(ctx context.Context, open opener, name string, seen fs.FileInfo, content hash.Hash, buffer []byte) (state, error) {
	file, info, err := openNow(open, name, seen)
	if err != nil {
		return state{}, err
	}
	defer func() { _ = file.Close() }()

	// The disk can give the number of a deleted file to a named pipe.
	if !info.Mode().IsRegular() {
		return state{mode: info.Mode().Type()}, errNotRegular
	}

	_, _ = fmt.Fprintf(content, "blob %d\x00", info.Size())

	now := state{mode: info.Mode() & 0o100, size: info.Size()}

	// A file that grows all the time has no end.
	left := info.Size()
	for err == nil && left >= 0 {
		if ctx.Err() != nil {
			return state{}, context.Cause(ctx)
		}

		var count int

		count, err = file.Read(buffer)
		_, _ = content.Write(buffer[:count])

		if left == info.Size() {
			// Git writes one of these marks before UTF-16, also before a pointer. Which
			// one can depend on the system.
			start := bytes.TrimPrefix(buffer[:min(count, pointerStart)], []byte("\xff\xfe"))
			now.pointer = unsupported.StartsPointer(bytes.TrimPrefix(start, []byte("\xfe\xff")))
		}

		left -= int64(count)
	}

	if errors.Is(err, io.EOF) {
		err = nil
	}

	if err == nil && left != 0 {
		err = errReplaced
	}

	now.hash = hex.EncodeToString(content.Sum(nil))

	return now, err
}

// hashFor returns the hash that a repository with a commit of this name uses.
func hashFor(commit string) hash.Hash {
	if len(commit) == sha256Length {
		return sha256.New()
	}

	return sha1.New() //nolint:gosec // Git names what it stores with it.
}

// confirmObjects makes sure that git stores the commit and all its folders, files
// and links under the right names. The bytes on the disk do not show it: git can
// write the right ones from a wrong object. Git itself compares the two in few of
// its commands, and a checkout is none of them. The entries come from womm's store,
// which may read other objects than the copy, so they have to be the same as in
// what git ls-tree -l says here.
func confirmObjects(ctx context.Context, commit string, repository *git.Repository, stored string, entries []git.TreeEntry) error {
	missing := make(map[git.TreeEntry]bool, len(entries))
	for _, entry := range entries {
		missing[entry] = true
	}

	var disputed []string

	objects := []object{{commit, theCommit}, {commit + "^{tree}", "the top folder"}}

	for line := range strings.SplitSeq(stored, "\x00") {
		facts, path, _ := strings.Cut(line, "\t")

		f := strings.Fields(facts)
		if len(f) != 4 {
			continue
		}

		entry := git.TreeEntry{Mode: f[0], Type: f[1], Hash: f[2], Path: path}

		// The commit of a submodule is stored in another repository.
		if entry.Type != git.TypeCommit {
			objects = append(objects, object{entry.Hash, strconv.Quote(shorten(path))})
		}

		if entry.Type != "tree" && !missing[entry] {
			disputed = append(disputed, path)
		}

		delete(missing, entry)
	}

	for entry := range missing {
		disputed = append(disputed, entry.Path)
	}

	err := findDamaged(objects, func(objects []object) error {
		var names strings.Builder
		for _, object := range objects {
			names.WriteString(object.hash + "\n")
		}

		// Git compares only the objects that are named here. Without the two options
		// it would also fail for a missing one that none of them names.
		_, verifyErr := repository.Run(ctx, &git.Command{
			Args:  []string{"rev-list", "--objects", "--verify-objects", "--quiet", "--no-walk", "--filter=blob:none", "--stdin"},
			Stdin: []byte(names.String()),
		})

		return verifyErr
	})

	switch {
	case err != nil:
		return err
	case len(disputed) > 0:
		return fmt.Errorf("%s: womm's own storage and the project disagree about commit %s. If `git fsck` finds nothing in the project, remove womm's cache folder, which womm makes again: %w", listed(disputed), commit, ErrDamaged)
	default:
		return nil
	}
}

// object has the name of an object for git, and one for people.
type object struct{ hash, name string }

const theCommit = "the commit itself"

// findDamaged looks by halves for an object that git refuses, since only git's
// words name it.
func findDamaged(objects []object, verify func([]object) error) error {
	refused := func(err error) (*git.CommandError, bool) {
		failure, ok := errors.AsType[*git.CommandError](err)

		return failure, ok && failure.ExitCode >= 0 && !isStop(err)
	}

	failed := verify(objects)
	if _, ok := refused(failed); !ok {
		return failed
	}

	for {
		half := objects[:(len(objects)+1)/2]
		err := verify(half)
		failure, ok := refused(err)

		switch {
		case err != nil && !ok:
			return err
		case ok && len(half) == 1:
			var advice string
			if half[0].name == theCommit {
				advice = ". But git read this commit a moment before, so git itself may be what fails. If `git fsck` finds nothing, try another version of git"
			}

			return fmt.Errorf("%s, object %s: %w%s\ngit says: %s", half[0].name, half[0].hash, ErrDamaged, advice, failure.Stderr)
		case ok:
			objects = half
		case len(objects) == 1:
			// Git had another reason to fail.
			return failed
		default:
			objects = objects[len(half):]
		}
	}
}

// listed names the first of these paths.
func listed(paths []string) string {
	slices.Sort(paths)

	var names []string
	for _, path := range slices.Compact(paths) {
		names = append(names, strconv.Quote(shorten(path)))
	}

	return strings.Join(bounded(names), ", ")
}

// bounded keeps the first entries of a list, and says how many more it had.
func bounded(list []string) []string {
	more := len(list) - maxListed
	if more <= 0 {
		return list
	}

	return append(list[:maxListed:maxListed], fmt.Sprintf("and %d more", more))
}

// cannotRead tells a failure that has to do with what the copy holds from one of
// the system's, which says nothing about the copy.
func cannotRead(name string, err error) error {
	if failure := systemFailure(name, err); failure != nil {
		return failure
	}

	return fmt.Errorf("%q, %w: %w", shorten(name), reason(err), ErrAltered)
}

// systemFailure returns an error if this one is the system's, and otherwise nil.
func systemFailure(name string, err error) error {
	for _, own := range []error{syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM, syscall.EIO} {
		if errors.Is(err, own) {
			return fmt.Errorf("womm could not read %q in its clean copy: %w. Try again. If too many files are open, first raise the limit that `ulimit -n` shows", shorten(name), own)
		}
	}

	return nil
}
