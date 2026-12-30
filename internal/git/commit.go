package git

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"regexp"
	"strconv"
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
	hash, err := r.findFile(ctx, commit, name)
	if err != nil {
		return nil, err
	}

	return r.run(ctx, "cat-file", "blob", hash)
}

// ReadFileUpTo is ReadFile for a file that should be small. It returns
// ErrFileTooLarge, and reads nothing, when the file has more bytes than the limit.
func (r *Repository) ReadFileUpTo(ctx context.Context, commit, name string, limit int) ([]byte, error) {
	hash, err := r.findFile(ctx, commit, name)
	if err != nil {
		return nil, err
	}

	answer, err := r.run(ctx, "cat-file", "-s", hash)
	if err != nil {
		return nil, err
	}

	size, err := strconv.ParseUint(withoutLineEnd(answer), 10, 64)
	if err != nil {
		return nil, unexpectedOutput("cat-file -s", answer)
	}

	tooLarge := fmt.Errorf("%q in commit %s has more than %d bytes: %w", name, commit, limit, ErrFileTooLarge)
	if size > uint64(max(limit, 0)) {
		return nil, tooLarge
	}

	// The content belongs to the hash and cannot change, but the size can be wrong
	// in a damaged repository. So womm holds no more than this either way.
	content, err := r.runAt(ctx, r.GitDir, &Command{Args: []string{"cat-file", "blob", hash}, keep: limit + 1})
	if err == nil && len(content) > limit {
		return nil, tooLarge
	}

	return content, err
}

// findFile returns the hash of a regular file.
func (r *Repository) findFile(ctx context.Context, commit, name string) (hash string, err error) {
	if !isClean(name) {
		return "", fmt.Errorf("%q: %w", name, ErrUncleanPath)
	}

	entries, err := r.listTree(ctx, commit, name)
	if err != nil {
		return "", err
	}

	if len(entries) == 0 {
		return "", fmt.Errorf("%q in commit %s: %w", name, commit, ErrFileNotInCommit)
	}

	// Entries with a longer name are what a folder of this name holds.
	entry := entries[0]
	if entry.Path != name || (entry.Mode != modeRegular && entry.Mode != modeExecutable) {
		return "", fmt.Errorf("%q in commit %s: %w", name, commit, ErrNotRegularFile)
	}

	return entry.Hash, nil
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
