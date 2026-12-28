// Package unsupported notices what a commit holds that womm cannot test:
// submodules and Git LFS files. A checkout of the commit would lack their
// content, so a check could pass on files that nobody else has.
package unsupported

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	modeSymlink = "120000"

	// maxPointerSize is how much of a file Git LFS looks at to decide whether it
	// is a pointer.
	maxPointerSize = 1024
	// blobsPerRead bounds the memory for file contents to about 10 MiB.
	blobsPerRead = 10_000
)

// pointerStarts are what a pointer begins with: the address of its format, under
// the name Git LFS has now and the two it had before. The version number is left
// out, so that a later one is noticed too.
var pointerStarts = [][]byte{
	[]byte("version https://git-lfs.github.com/spec/"),
	[]byte("version https://hawser.github.com/spec/"),
	[]byte("version http://git-media.io/v/"),
}

// Check returns nil when womm can test the commit, and a ContentError when the
// commit holds submodules or Git LFS files. Any other error means that womm
// could not find out. The commit is a full hash, as git.Repository.Head returns
// it.
//
// Check only reads objects that the repository has. It runs no filter and
// contacts no remote.
func Check(ctx context.Context, repository *git.Repository, commit string) error {
	if err := requireCommit(ctx, repository, commit); err != nil {
		return err
	}

	entries, err := repository.Tree(ctx, commit)
	if err != nil {
		return err
	}

	pointers, err := findPointers(ctx, repository, entries)
	if err != nil {
		return searchError(commit, err)
	}

	found := ContentError{Commit: commit}

	for _, entry := range entries {
		switch {
		case entry.Type == git.TypeCommit:
			found.Submodules.add(entry.Path)
		case isFile(entry) && pointers[entry.Hash]:
			found.LFSFiles.add(entry.Path)
		}
	}

	if found.Submodules.Total == 0 && found.LFSFiles.Total == 0 {
		return nil
	}

	return &found
}

// requireCommit refuses a tree or a tag, which git would list like a commit.
func requireCommit(ctx context.Context, repository *git.Repository, commit string) error {
	output, err := catFile(ctx, repository, "--batch-check=%(objectname) %(objecttype)", []string{commit})
	if err != nil {
		return err
	}

	switch string(output) {
	case commit + " commit\n":
		return nil
	case commit + " missing\n":
		return fmt.Errorf("the repository has no commit %q. Fetch it, or name another commit, and try again", commit)
	default:
		return fmt.Errorf("%q is not the full hash of a commit. Resolve it to one first", commit)
	}
}

// isFile is false for a symbolic link, which Git LFS leaves alone.
func isFile(entry git.TreeEntry) bool {
	return entry.Type == git.TypeBlob && entry.Mode != modeSymlink
}

// findPointers returns the hashes of the files whose content is a pointer.
func findPointers(ctx context.Context, repository *git.Repository, entries []git.TreeEntry) (map[string]bool, error) {
	small, err := smallBlobs(ctx, repository, entries)
	if err != nil {
		return nil, err
	}

	pointers := map[string]bool{}

	for part := range slices.Chunk(small, blobsPerRead) {
		hashes := make([]string, len(part))
		for i, blob := range part {
			hashes[i] = blob.hash
		}

		rest, err := catFile(ctx, repository, "--batch", hashes)
		if err != nil {
			return nil, err
		}

		for _, blob := range part {
			content, isNext := bytes.CutPrefix(rest, fmt.Appendf(nil, "%s blob %d\n", blob.hash, blob.size))
			if !isNext || len(content) <= blob.size {
				return nil, unexpectedOutput(rest)
			}

			if isPointer(content[:blob.size]) {
				pointers[blob.hash] = true
			}

			// Git adds a line break after each file.
			rest = content[blob.size+1:]
		}
	}

	return pointers, nil
}

func isPointer(content []byte) bool {
	// Git LFS ignores white space around a pointer.
	content = bytes.TrimSpace(content)

	return slices.ContainsFunc(pointerStarts, func(start []byte) bool { return bytes.HasPrefix(content, start) })
}

type blob struct {
	hash string
	size int
}

// smallBlobs returns each different content that is small enough for a pointer.
// It asks git for sizes alone, so no large file is ever read.
func smallBlobs(ctx context.Context, repository *git.Repository, entries []git.TreeEntry) ([]blob, error) {
	seen := map[string]bool{}

	var hashes []string

	for _, entry := range entries {
		if isFile(entry) && !seen[entry.Hash] {
			seen[entry.Hash] = true

			hashes = append(hashes, entry.Hash)
		}
	}

	if len(hashes) == 0 {
		return nil, nil
	}

	output, err := catFile(ctx, repository, "--batch-check=%(objectname) %(objectsize)", hashes)
	if err != nil {
		return nil, err
	}

	var small []blob

	rest := string(output)

	for _, hash := range hashes {
		line, after, ended := strings.Cut(rest, "\n")

		answer, isNext := strings.CutPrefix(line, hash+" ")
		if !ended || !isNext {
			return nil, unexpectedOutput([]byte(line))
		}

		if answer == "missing" {
			return nil, errMissing
		}

		size, err := strconv.Atoi(answer)
		if err != nil {
			return nil, unexpectedOutput([]byte(line))
		}

		if size <= maxPointerSize {
			small = append(small, blob{hash: hash, size: size})
		}

		rest = after
	}

	return small, nil
}

func catFile(ctx context.Context, repository *git.Repository, mode string, names []string) ([]byte, error) {
	return repository.Run(ctx, &git.Command{
		Args:  []string{"cat-file", "--buffer", mode},
		Stdin: []byte(strings.Join(names, "\n") + "\n"),
	})
}
