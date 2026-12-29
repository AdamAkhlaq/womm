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
			altered = append(altered, strconv.Quote(shorten(entry.Path)))
		} else if states[i].hash != entry.Hash {
			different = append(different, entry)
		}
	}

	// A wrong object explains a wrong file, so it comes first.
	if damageErr := confirmObjects(ctx, commit, repository, different); damageErr != nil {
		return nil, damageErr
	}

	given, err := attributesOf(ctx, repository, different)
	if err != nil {
		return nil, err
	}

	for _, entry := range different {
		if attributes := given[entry.Path]; !isFile(entry) || !carried.converts(&attributes) {
			altered = append(altered, strconv.Quote(shorten(entry.Path)))
		}
	}

	if len(altered) == 0 {
		return written, nil
	}

	if more := len(altered) - maxListed; more > 0 {
		altered = append(altered[:maxListed], fmt.Sprintf("and %d more", more))
	}

	return nil, fmt.Errorf("%s: %w", strings.Join(altered, ", "), ErrAltered)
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
		_, _ = fmt.Fprintf(content, "blob %d\x00%s", len(target), target)

		return state{fs.ModeSymlink, hex.EncodeToString(content.Sum(nil))}, linkErr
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

	return state{info.Mode() & 0o100, hex.EncodeToString(content.Sum(nil))}, err
}

// hashFor returns the hash that a repository with a commit of this name uses.
func hashFor(commit string) func() hash.Hash {
	if len(commit) == sha256Length {
		return sha256.New
	}

	return sha1.New
}

// confirmObjects makes sure that git stores the commit, its folders and these
// files under the right names. Git itself compares the two in few of its commands,
// and a checkout is none of them.
func confirmObjects(ctx context.Context, commit string, repository *git.Repository, files []git.TreeEntry) error {
	output, err := repository.Run(ctx, &git.Command{Args: []string{"ls-tree", "-r", "-d", "-z", commit}})
	if err != nil {
		return err
	}

	type object struct{ hash, name string }

	objects := []object{{commit, "the commit itself"}, {commit + "^{tree}", "the top folder"}}

	for line := range strings.SplitSeq(string(output), "\x00") {
		facts, folder, _ := strings.Cut(line, "\t")
		if fields := strings.Fields(facts); len(fields) == 3 && fields[1] == "tree" {
			objects = append(objects, object{fields[2], strconv.Quote(shorten(folder))})
		}
	}

	for _, file := range files {
		objects = append(objects, object{file.Hash, strconv.Quote(shorten(file.Path))})
	}

	verify := func(objects []object) error {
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
	}

	failed := verify(objects)
	if failed == nil {
		return nil
	}

	// Only git's words name the object, so look for it by halves.
	for {
		half := objects[:(len(objects)+1)/2]
		err := verify(half)

		failure, refused := errors.AsType[*git.CommandError](err)

		switch {
		case err != nil && (!refused || failure.ExitCode < 0):
			return err
		case err != nil && len(half) == 1:
			return fmt.Errorf("%s, object %s in commit %s: %w\ngit says: %s", half[0].name, half[0].hash, commit, ErrDamaged, failure.Stderr)
		case err != nil:
			objects = half
		case len(objects) == 1:
			// Git had another reason to fail.
			return failed
		default:
			objects = objects[len(half):]
		}
	}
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
