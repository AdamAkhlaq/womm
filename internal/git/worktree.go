package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const repairAdvice = "Run `git worktree repair` in this worktree and in every other one that was moved, then try again"

// worktreeEntry is what git lists about one worktree, by label.
type worktreeEntry map[string]string

// ownEntry finds this working tree in the output of `git worktree list
// --porcelain -z`. The main one is always first. A linked one is listed by the
// path recorded in its git directory. That is out of date when the folder was
// moved, so the record is what this looks for, and not Root.
func (r *Repository) ownEntry(ctx context.Context, list string) (worktreeEntry, error) {
	entries := parseWorktrees(list)
	if len(entries) == 0 {
		return nil, unexpectedOutput("worktree list", []byte(list))
	}

	if r.GitDir == r.CommonDir {
		return entries[0], nil
	}

	recorded, err := r.recordedPath()
	if err != nil {
		return nil, err
	}

	// Git before 2.48 lists a relative path as it is written. No argument can hold
	// a zero byte, and no path that git lists has one.
	found := entriesAt(entries[1:], recorded)
	if len(found) == 0 && !filepath.IsAbs(recorded) && !strings.Contains(recorded, "\x00") {
		recorded, err = r.resolveRecorded(ctx, recorded)
		if err != nil {
			return nil, err
		}

		found = entriesAt(entries[1:], recorded)
	}

	if len(found) != 1 {
		return nil, fmt.Errorf("git lists %d worktrees at %q, where the one in %q should be the only one. %s", len(found), recorded, r.Root, repairAdvice)
	}

	if err := r.checkOwnFolder(ctx, recorded); err != nil {
		return nil, err
	}

	return found[0], nil
}

// parseWorktrees reads lines that each end with a zero byte, in entries that
// each end with one more.
func parseWorktrees(list string) []worktreeEntry {
	entries := make([]worktreeEntry, 0)

	for text := range strings.SplitSeq(list, "\x00\x00") {
		if text == "" {
			continue
		}

		entry := worktreeEntry{}

		for line := range strings.SplitSeq(text, "\x00") {
			label, value, _ := strings.Cut(line, " ")
			entry[label] = value
		}

		entries = append(entries, entry)
	}

	return entries
}

func entriesAt(entries []worktreeEntry, path string) []worktreeEntry {
	found := make([]worktreeEntry, 0, 1)

	for _, entry := range entries {
		if listed, ok := entry["worktree"]; ok && listed == path {
			found = append(found, entry)
		}
	}

	return found
}

// recordedPath returns the path of a linked worktree as its git directory
// records it, less what git takes off before it uses it.
func (r *Repository) recordedPath() (string, error) {
	content, err := os.ReadFile(filepath.Join(r.GitDir, "gitdir"))
	if err != nil {
		return "", fmt.Errorf("could not read where git recorded this worktree: %w. %s", err, repairAdvice)
	}

	return strings.TrimSuffix(strings.TrimRight(string(content), " \t\r\n"), "/.git"), nil
}

// resolveRecorded turns a relative path into the one that git 2.48 and newer
// list. Git resolves both with one function, which allows for folders that are
// missing. The "./" keeps it from first redirecting a path that starts with one
// of its own names, such as "refs" or "hooks".
func (r *Repository) resolveRecorded(ctx context.Context, recorded string) (string, error) {
	output, err := r.run(ctx, "-c", "core.precomposeunicode=false", "rev-parse", "--path-format=absolute", "--git-path", "./"+recorded)

	return withoutLineEnd(output), err
}

// checkOwnFolder refuses an entry whose folder belongs to another git directory,
// so that a mistake in finding the entry cannot give another worktree's HEAD. A
// folder that is missing, or is no working tree, was left behind by a move.
func (r *Repository) checkOwnFolder(ctx context.Context, folder string) error {
	// Not filepath.Join, which would remove ".." before links are followed.
	link := folder + "/.git"
	if !filepath.IsAbs(folder) {
		link = r.GitDir + "/" + link
	}

	// Git goes first, because the context can stop it if the disk does not answer.
	// Only an exit code is an answer.
	output, err := r.run(ctx, "-c", "core.precomposeunicode=false", "rev-parse", "--resolve-git-dir", link)
	if err == nil && sameFolder(withoutLineEnd(output), r.GitDir) {
		return nil
	}

	if failure, ok := errors.AsType[*CommandError](err); err != nil && (!ok || failure.ExitCode < 0) {
		return err
	}

	if _, err := os.Stat(link); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}

	return fmt.Errorf("git has %q recorded as the folder of the worktree in %q, but what is there now is not this worktree. %s", folder, r.Root, repairAdvice)
}

func sameFolder(a, b string) bool {
	first, firstErr := os.Stat(a)
	second, secondErr := os.Stat(b)

	return firstErr == nil && secondErr == nil && os.SameFile(first, second)
}
