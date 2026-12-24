// Package gittest gives tests real git repositories that do not depend on the
// machine they run on.
package gittest

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Branch is the branch a new repository starts on.
const Branch = "main"

const (
	identityName  = "womm test"
	identityEmail = "test@example.com"
	fixedDate     = "2026-01-02T03:04:05Z"
)

// Repo is a working tree in a temporary folder.
type Repo struct {
	tb testing.TB

	// Dir is the top of the working tree, with symbolic links resolved.
	Dir string
	// Environ is what Environ returned for this repository. Give it to every
	// program a test runs in the repository, womm included.
	Environ []string
}

// Environ returns the environment of the test without anything that could change
// what git does: git's own variables, the ways to ask for a password, and the
// home folder with its configuration. Commits get a fixed identity and date, so
// their hashes are the same everywhere.
func Environ(tb testing.TB) []string {
	tb.Helper()

	home := tb.TempDir()

	environ := slices.DeleteFunc(os.Environ(), func(variable string) bool {
		return strings.HasPrefix(variable, "GIT_") || strings.HasPrefix(variable, "SSH_ASKPASS") ||
			strings.HasPrefix(variable, "XDG_") || strings.HasPrefix(variable, "LC_")
	})

	environ = append(environ,
		"HOME="+home,
		"LC_ALL=C",
		"TZ=UTC",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ATTR_NOSYSTEM=1",
		// Empty means no templates, so no sample hooks either.
		"GIT_TEMPLATE_DIR=",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME="+identityName,
		"GIT_AUTHOR_EMAIL="+identityEmail,
		"GIT_AUTHOR_DATE="+fixedDate,
		"GIT_COMMITTER_NAME="+identityName,
		"GIT_COMMITTER_EMAIL="+identityEmail,
		"GIT_COMMITTER_DATE="+fixedDate,
	)

	// Without spare room, two callers that append to it cannot share memory.
	return slices.Clip(environ)
}

// New makes an empty repository on Branch. Further arguments go to `git init`.
func New(tb testing.TB, initArgs ...string) *Repo {
	tb.Helper()

	return NewIn(tb, filepath.Join(TempDir(tb), "project"), initArgs...)
}

// NewIn is New in a folder of the caller's choice, which is made if needed.
func NewIn(tb testing.TB, dir string, initArgs ...string) *Repo {
	tb.Helper()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		tb.Fatal(err)
	}

	repo := &Repo{tb: tb, Dir: dir, Environ: Environ(tb)}
	repo.Git(append([]string{"init", "--quiet", "--initial-branch=" + Branch}, initArgs...)...)

	return repo
}

// TempDir returns a temporary folder with symbolic links resolved, as git
// reports paths. On macOS the usual temporary folder is behind one.
func TempDir(tb testing.TB) string {
	tb.Helper()

	dir, err := filepath.EvalSymlinks(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}

	return dir
}

// Git runs git in the working tree and returns its output without the last line
// break. The test fails at once if git does.
func (r *Repo) Git(args ...string) string {
	r.tb.Helper()

	return r.GitInput(nil, args...)
}

// GitInput is Git with something to read on standard input.
func (r *Repo) GitInput(input []byte, args ...string) string {
	r.tb.Helper()

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(r.tb.Context(), "git", args...) //nolint:gosec // Tests choose the arguments, and no shell reads them.
	cmd.Dir = r.Dir
	cmd.Env = r.Environ
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		r.tb.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}

	return strings.TrimSuffix(stdout.String(), "\n")
}

// Write writes a file, making its folders as needed.
func (r *Repo) Write(path, content string) {
	r.tb.Helper()

	full := filepath.Join(r.Dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		r.tb.Fatal(err)
	}

	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		r.tb.Fatal(err)
	}
}

// Commit commits every change in the working tree, or nothing new if there is
// none, and returns the commit's hash.
func (r *Repo) Commit(message string) string {
	r.tb.Helper()

	r.Git("add", "--all")
	r.Git("commit", "--quiet", "--allow-empty", "--message="+message)

	return r.Git("rev-parse", "HEAD")
}

// Checkout switches to a new branch that starts at HEAD.
func (r *Repo) Checkout(newBranch string) {
	r.tb.Helper()

	r.Git("checkout", "--quiet", "-b", newBranch)
}

// AddWorktree adds a linked worktree on a new branch that starts at HEAD.
func (r *Repo) AddWorktree(newBranch string) *Repo {
	r.tb.Helper()

	dir := filepath.Join(TempDir(r.tb), "worktree")
	r.Git("worktree", "add", "--quiet", "-b", newBranch, dir)

	return &Repo{tb: r.tb, Dir: dir, Environ: r.Environ}
}

// MakeIndexStale changes the timestamp of a tracked file and not its content.
// Git then finds the index out of date, and many commands rewrite it.
func (r *Repo) MakeIndexStale(path string) {
	r.tb.Helper()

	old := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(r.Dir, path), old, old); err != nil {
		r.tb.Fatal(err)
	}
}

// Fingerprint describes everything in a folder, .git included: for each path its
// mode, its modification time, and its content or the target of a link. The time
// of a folder changes when a file in it is made or removed, so this also shows a
// lock file that came and went.
func Fingerprint(tb testing.TB, dir string) map[string]string {
	tb.Helper()

	found := map[string]string{}

	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		info, err := entry.Info()
		if err != nil {
			return err
		}

		content, err := describeContent(path, info.Mode())
		if err != nil {
			return err
		}

		relative, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}

		found[relative] = fmt.Sprintf("%s %d %s", info.Mode(), info.ModTime().UnixNano(), content)

		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}

	return found
}

func describeContent(path string, mode fs.FileMode) (string, error) {
	switch {
	case mode.IsRegular():
		content, err := os.ReadFile(path) //nolint:gosec // The path comes from walking the test's own folder.

		return fmt.Sprintf("%x", sha256.Sum256(content)), err
	case mode&fs.ModeSymlink != 0:
		return os.Readlink(path)
	default:
		return "", nil
	}
}

// Changes returns, in order, the paths that differ between two fingerprints.
func Changes(before, after map[string]string) []string {
	all := maps.Clone(before)
	maps.Copy(all, after)

	changed := make([]string, 0)

	for path := range all {
		old, was := before[path]
		current, is := after[path]

		if was != is || old != current {
			changed = append(changed, path)
		}
	}

	slices.Sort(changed)

	return changed
}

// AssertUnchanged runs an action and reports every path in the folder that it
// changed, added or removed.
func AssertUnchanged(tb testing.TB, dir string, action func()) {
	tb.Helper()

	before := Fingerprint(tb, dir)

	action()

	for _, path := range Changes(before, Fingerprint(tb, dir)) {
		tb.Errorf("%q in %s was changed, added or removed", path, dir)
	}
}
