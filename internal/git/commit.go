package git

import (
	"bytes"
	"context"
	"fmt"
	"path"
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
// checkout filter. The name is the file's path from the top of the repository.
// It returns ErrFileNotInCommit when the commit has nothing there,
// ErrNotRegularFile when what is there is a folder, a symbolic link or a
// submodule, and ErrUncleanPath for a path that git could not have stored, such
// as "./a" or "a//b".
func (r *Repository) ReadFile(ctx context.Context, commit, name string) ([]byte, error) {
	if !isClean(name) {
		return nil, fmt.Errorf("%q: %w", name, ErrUncleanPath)
	}

	entries, err := r.listTree(ctx, commit, name)
	if err != nil {
		return nil, err
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("%q in commit %s: %w", name, commit, ErrFileNotInCommit)
	}

	// Entries with a longer name are what a folder of this name holds.
	entry := entries[0]
	if entry.Path != name || (entry.Mode != modeRegular && entry.Mode != modeExecutable) {
		return nil, fmt.Errorf("%q in commit %s: %w", name, commit, ErrNotRegularFile)
	}

	return r.run(ctx, "cat-file", "blob", entry.Hash)
}

func (r *Repository) listTree(ctx context.Context, commit string, paths ...string) ([]TreeEntry, error) {
	// A name such as HEAD could mean another commit by the next command.
	if !isFullHash(commit) {
		return nil, fmt.Errorf("%q is not a full commit hash. Resolve it to one first", commit)
	}

	// On macOS git changes accented letters in its arguments to their composed
	// form unless told not to, and then misses a path stored in the other form.
	args := append([]string{
		"-c", "core.precomposeunicode=false", "--literal-pathspecs", "ls-tree", "-r", "-z", commit, "--",
	}, paths...)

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
		facts, name, hasName := strings.Cut(record, "\t")
		fields := strings.Split(facts, " ")

		if !ended || !hasName || name == "" || len(fields) != 3 || !isFullHash(fields[2]) {
			return nil, unexpectedOutput("ls-tree", []byte(record))
		}

		entries = append(entries, TreeEntry{Mode: fields[0], Type: fields[1], Hash: fields[2], Path: name})
		rest = after
	}

	return entries, nil
}

func isClean(name string) bool {
	return name == path.Clean(name) && !path.IsAbs(name) && name != "." && name != ".." && !strings.HasPrefix(name, "../")
}

func isFullHash(text string) bool {
	return fullHashPattern.MatchString(text)
}
