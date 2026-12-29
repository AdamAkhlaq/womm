package cleancopy

import (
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
)

const (
	// maxListed is how many paths an error names.
	maxListed = 10
	// maxReaders is where more of them no longer made it faster.
	maxReaders = 4
	// readAtOnce is also how much womm still reads after the context has ended.
	readAtOnce = 128 << 10
)

// state is what a file or link is on the disk.
type state struct {
	// mode has the type, and for a file the bit that makes it a program.
	mode fs.FileMode
	// hash names the bytes of the file, or the target of the link, as git does.
	hash string
	size int64
}

// confirmContent compares the bytes of every file and link with the commit. It
// returns what is on the disk, by path. Only a file that git converts on checkout
// may differ, and then what git stores for it has to be right.
func (o *observation) confirmContent(ctx context.Context, commit string, repository *git.Repository, top *os.Root, entries []git.TreeEntry, carried *conversion) (map[string]state, error) {
	states, err := readFiles(ctx, top, entries, hashFor(commit))
	if err != nil {
		return nil, err
	}

	var (
		altered   []string
		different []git.TreeEntry
	)

	written := make(map[string]state, len(entries))

	for i, entry := range entries {
		if entry.Type == git.TypeCommit {
			continue
		}

		written[entry.Path] = states[i]

		if !o.disk.match(entry.Mode, states[i].mode) {
			altered = append(altered, entry.Path)
		} else if states[i].hash != entry.Hash {
			different = append(different, entry)
		}
	}

	// A wrong object explains a wrong file, so it comes first.
	if damageErr := confirmObjects(ctx, commit, repository, entries, different, written); damageErr != nil {
		return nil, damageErr
	}

	given, err := attributesOf(ctx, repository, different)
	if err != nil {
		return nil, err
	}

	known := make(map[string]bool)

	for _, entry := range different {
		attributes := given[entry.Path]
		if isFile(entry) && carried.converts(&attributes) {
			continue
		}

		// Git leaves a file as it is stored if it does not know the encoding.
		encoding := attributes.encoding
		if isFile(entry) && isValue(encoding) && !known[encoding] {
			content, filterErr := repository.Run(ctx, &git.Command{Args: []string{"cat-file", "--filters", "--path=" + entry.Path, entry.Hash}})
			if filterErr != nil {
				return nil, filterErr
			}

			known[encoding] = nameOf(string(content), hashFor(commit)()) != entry.Hash
		}

		if !known[encoding] {
			altered = append(altered, entry.Path)
		}
	}

	if len(altered) > 0 {
		return nil, fmt.Errorf("%s: %w", listed(altered), ErrAltered)
	}

	return written, nil
}

// readFiles looks at every file and link of the commit, several at a time. Their
// states have the places of their entries.
func readFiles(ctx context.Context, top *os.Root, entries []git.TreeEntry, newHash func() hash.Hash) ([]state, error) {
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
				if states[i], err = readFile(ctx, top, entries[i].Path, newHash(), buffer); err != nil {
					fail(cannotRead(entries[i].Path, err))
				}
			}
		})
	}

	readers.Wait()

	return states, context.Cause(ctx)
}

// readFile finds out what is at a path, and reads it if it is a file or link.
func readFile(ctx context.Context, top *os.Root, name string, content hash.Hash, buffer []byte) (state, error) {
	info, err := top.Lstat(name)
	if err != nil {
		return state{}, err
	}

	if info.Mode().Type() == fs.ModeSymlink {
		target, linkErr := top.Readlink(name)

		return state{fs.ModeSymlink, nameOf(target, content), int64(len(target))}, linkErr
	}

	if !info.Mode().IsRegular() {
		return state{}, errNotRegular
	}

	file, _, err := openNow(top.OpenFile, name, info)
	if err != nil {
		return state{}, err
	}
	defer func() { _ = file.Close() }()

	_, _ = fmt.Fprintf(content, "blob %d\x00", info.Size())

	// A file that grows all the time has no end.
	left := info.Size()
	for err == nil && left >= 0 {
		if ctx.Err() != nil {
			return state{}, context.Cause(ctx)
		}

		var count int

		count, err = file.Read(buffer)
		_, _ = content.Write(buffer[:count])
		left -= int64(count)
	}

	if errors.Is(err, io.EOF) {
		err = nil
	}

	if err == nil && left != 0 {
		err = errReplaced
	}

	return state{info.Mode() & 0o100, hex.EncodeToString(content.Sum(nil)), info.Size()}, err
}

// nameOf is the name under which git stores this content.
func nameOf(content string, empty hash.Hash) string {
	_, _ = fmt.Fprintf(empty, "blob %d\x00%s", len(content), content)

	return hex.EncodeToString(empty.Sum(nil))
}

// hashFor returns the hash that a repository with a commit of this name uses.
func hashFor(commit string) func() hash.Hash {
	if len(commit) == sha256Length {
		return sha256.New
	}

	return sha1.New
}

// confirmObjects makes sure that git stores the commit, its folders and the files
// that differ under the right names. Git itself compares the two in few of its
// commands, and a checkout is none of them. The entries come from womm's store,
// which may read other objects than the copy, so they have to be the same here.
func confirmObjects(ctx context.Context, commit string, repository *git.Repository, entries, different []git.TreeEntry, written map[string]state) error {
	// Unlike the content, the size comes from the header of the object.
	output, err := repository.Run(ctx, &git.Command{Args: []string{"ls-tree", "-r", "-t", "-l", "-z", commit}})
	if err != nil {
		return err
	}

	missing := make(map[git.TreeEntry]bool, len(entries))
	for _, entry := range entries {
		missing[entry] = true
	}

	var disputed, wrongSize []string

	objects := []object{{commit, "the commit itself"}, {commit + "^{tree}", "the top folder"}}

	for line := range strings.SplitSeq(string(output), "\x00") {
		facts, path, _ := strings.Cut(line, "\t")

		f := strings.Fields(facts)
		if len(f) != 4 {
			continue
		}

		entry := git.TreeEntry{Mode: f[0], Type: f[1], Hash: f[2], Path: path}
		onDisk := written[path]

		switch {
		case entry.Type == "tree":
			objects = append(objects, object{entry.Hash, strconv.Quote(shorten(path))})
		case !missing[entry]:
			disputed = append(disputed, path)
		case onDisk.hash == entry.Hash && f[3] != strconv.FormatInt(onDisk.size, 10):
			wrongSize = append(wrongSize, path)
		}

		delete(missing, entry)
	}

	for entry := range missing {
		disputed = append(disputed, entry.Path)
	}

	for _, file := range different {
		objects = append(objects, object{file.Hash, strconv.Quote(shorten(file.Path))})
	}

	err = findDamaged(objects, func(objects []object) error {
		var names strings.Builder
		for _, object := range objects {
			names.WriteString(object.hash + "\n")
		}

		// Git compares only the objects that are named here. The filter keeps it
		// from looking for all the other files, and a commit in the commit graph
		// would not be read.
		_, verifyErr := repository.Run(ctx, &git.Command{
			Args:  []string{"-c", "core.commitGraph=false", "rev-list", "--objects", "--verify-objects", "--quiet", "--no-walk", "--filter=blob:none", "--stdin"},
			Stdin: []byte(names.String()),
		})

		return verifyErr
	})

	switch {
	case err != nil:
		return err
	case len(disputed) > 0:
		return fmt.Errorf("%s: womm's own storage and the project disagree about commit %s. If `git fsck` finds nothing in the project, remove womm's cache folder, which womm makes again: %w", listed(disputed), commit, ErrDamaged)
	case len(wrongSize) > 0:
		return fmt.Errorf("%s, stored with a wrong size: %w", listed(wrongSize), ErrDamaged)
	default:
		return nil
	}
}

// object has the name of an object for git, and one for people.
type object struct{ hash, name string }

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
			return fmt.Errorf("%s, object %s: %w\ngit says: %s", half[0].name, half[0].hash, ErrDamaged, failure.Stderr)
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
	paths = slices.Compact(paths)

	var names []string
	for _, path := range paths[:min(len(paths), maxListed)] {
		names = append(names, strconv.Quote(shorten(path)))
	}

	if more := len(paths) - maxListed; more > 0 {
		names = append(names, fmt.Sprintf("and %d more", more))
	}

	return strings.Join(names, ", ")
}

// cannotRead tells a failure that has to do with what the copy holds from one of
// the system's, which says nothing about the copy.
func cannotRead(name string, err error) error {
	for _, own := range []error{syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM, syscall.EIO} {
		if errors.Is(err, own) {
			return fmt.Errorf("womm could not read %q in its clean copy: %w. Try again. If too many files are open, first raise the limit that `ulimit -n` shows", shorten(name), own)
		}
	}

	return fmt.Errorf("%q, %w: %w", shorten(name), reason(err), ErrAltered)
}
