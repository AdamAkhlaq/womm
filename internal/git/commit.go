package git

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
)

// Kinds of object in a tree.
const (
	TypeBlob = "blob"
	// TypeCommit is a submodule.
	TypeCommit = "commit"
)

const (
	modeRegular    = "100644"
	modeExecutable = "100755"
)

var fullHashPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// TreeEntry is one path in a commit.
type TreeEntry struct {
	// Mode is six octal digits, such as "100644".
	Mode string
	// Type is TypeBlob or TypeCommit.
	Type string
	Hash string
	// Path is relative to the top of the repository and holds the bytes git
	// stores, which need not be UTF-8.
	Path string
}

// Tree lists everything in a commit, in git's order. Folders are not listed on
// their own. The commit is a full hash, as Head returns it.
func (r *Repository) Tree(ctx context.Context, commit string) ([]TreeEntry, error) {
	return r.listTree(ctx, commit)
}

// ReadFile returns the bytes git stores for one file of a commit, before any
// checkout filter. The path is relative to the top of the repository. It returns
// ErrFileNotInCommit when the commit has nothing there, and ErrNotRegularFile
// when what is there is a folder, a symbolic link or a submodule.
func (r *Repository) ReadFile(ctx context.Context, commit, path string) ([]byte, error) {
	entries, err := r.listTree(ctx, commit, path)
	if err != nil {
		return nil, err
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("%q in commit %s: %w", path, commit, ErrFileNotInCommit)
	}

	// Entries with a longer path are what a folder of this name holds.
	entry := entries[0]
	if entry.Path != path || (entry.Mode != modeRegular && entry.Mode != modeExecutable) {
		return nil, fmt.Errorf("%q in commit %s: %w", path, commit, ErrNotRegularFile)
	}

	return r.run(ctx, "cat-file", "blob", entry.Hash)
}

func (r *Repository) listTree(ctx context.Context, commit string, paths ...string) ([]TreeEntry, error) {
	// A name such as HEAD could mean another commit by the next command.
	if !isFullHash(commit) {
		return nil, fmt.Errorf("%q is not a full commit hash. Resolve it to one first", commit)
	}

	args := append([]string{"--literal-pathspecs", "ls-tree", "-r", "-z", "--full-tree", commit, "--"}, paths...)

	output, err := r.run(ctx, args...)
	if err != nil {
		return nil, err
	}

	return parseTree(output)
}

func parseTree(output []byte) ([]TreeEntry, error) {
	entries := make([]TreeEntry, 0, bytes.Count(output, []byte{0}))

	for rest := string(output); rest != ""; {
		record, after, ended := strings.Cut(rest, "\x00")
		facts, path, hasPath := strings.Cut(record, "\t")
		fields := strings.Split(facts, " ")

		if !ended || !hasPath || path == "" || len(fields) != 3 || !isFullHash(fields[2]) {
			return nil, unexpectedOutput("ls-tree", []byte(record))
		}

		entries = append(entries, TreeEntry{Mode: fields[0], Type: fields[1], Hash: fields[2], Path: path})
		rest = after
	}

	return entries, nil
}

func isFullHash(text string) bool {
	return fullHashPattern.MatchString(text)
}
