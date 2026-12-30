// Package unsupported notices what a commit holds that womm cannot test:
// submodules and Git LFS files. A checkout of the commit would lack their
// content, so a check could pass on files that nobody else has.
package unsupported

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	modeSymlink = "120000"

	// maxPointerSize is well above what Git LFS writes, which is about 130 bytes
	// and a line for each extension.
	maxPointerSize = 4096
	// blobsPerRead bounds the memory for file contents to about 10 MiB.
	blobsPerRead = 2500
)

// pointerPattern matches the start of a pointer: the address of its format,
// under the name Git LFS has now and the two it had before. The version number
// is left out, so that a later one is noticed too. Git LFS writes the lines of
// its extensions after this one, but also reads them before it.
var pointerPattern = regexp.MustCompile(
	`^(?:ext-[0-9]-[^\n]*\n\s*)*version (?:https://git-lfs\.github\.com/spec/|https://hawser\.github\.com/spec/|http://git-media\.io/v/)`)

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

	entries, pointers, err := read(ctx, repository, commit)
	if err != nil {
		return readError(commit, err)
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

// read returns everything in a commit, and the hashes of the files whose content
// is a pointer.
func read(ctx context.Context, repository *git.Repository, commit string) ([]git.TreeEntry, map[string]bool, error) {
	// This stops at the first object that the repository lacks. The commands
	// below may instead try to fetch each one, and be refused each time.
	_, err := repository.Run(ctx, &git.Command{Args: []string{"rev-list", "--objects", "--quiet", "--no-walk", commit, "--"}})
	if err != nil {
		return nil, nil, err
	}

	entries, err := repository.Tree(ctx, commit)
	if err != nil {
		return nil, nil, err
	}

	pointers, err := findPointers(ctx, repository, entries)

	return entries, pointers, err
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
	return StartsPointer(content) ||
		StartsPointer(inUTF16(content, binary.LittleEndian)) ||
		StartsPointer(inUTF16(content, binary.BigEndian))
}

// StartsPointer says whether content begins as a Git LFS pointer does. It needs no
// more than the first 1024 bytes, which is what Git LFS reads.
func StartsPointer(content []byte) bool {
	// Git LFS ignores white space around a pointer.
	return pointerPattern.Match(bytes.TrimSpace(content))
}

// inUTF16 undoes what git does to a pointer when working-tree-encoding is set to
// UTF-16: it takes the pointer that Git LFS made for UTF-16 and stores it
// converted to UTF-8. Every two bytes have become one character, and never an
// ASCII one. The result is empty when the first byte cannot begin a pointer,
// because converting every text would take longer than reading it.
func inUTF16(content []byte, order binary.AppendByteOrder) []byte {
	if len(content) == 0 || content[0] < utf8.RuneSelf {
		return nil
	}

	first, _ := utf8.DecodeRune(content)
	if start := order.AppendUint16(nil, utf16.AppendRune(nil, first)[0]); !bytes.ContainsAny(start[:1], "ve \t\n\v\f\r") {
		return nil
	}

	var converted []byte

	for _, unit := range utf16.Encode([]rune(string(content))) {
		converted = order.AppendUint16(converted, unit)
	}

	return converted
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
