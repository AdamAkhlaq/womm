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

// Repo is a repository in a temporary folder. New, NewIn, Open, Clone and
// AddWorktree make one.
type Repo struct {
	tb      testing.TB
	dir     string
	environ []string
}

// Dir returns the repository's folder, with symbolic links resolved. That is the
// top of the working tree, unless the repository is bare.
func (r *Repo) Dir() string {
	return r.dir
}

// Environ returns the environment that this package runs git with. Give it to
// every program a test runs in the repository, womm included.
func (r *Repo) Environ() []string {
	return r.environ
}

// Environ returns the environment of the test without anything that could change
// what git does: git's own variables, the ways to ask for a password, and the
// home folder with its configuration. Commits get a fixed identity and date, so
// their hashes are the same everywhere.
//
// A womm with this environment has a made-up token, so it starts no gh, and no address
// for GitHub that it can read, so it stops before it asks anything. A test that needs
// more appends WOMM_TEST_API_URL with the address of its stand-in. If it also empties
// WOMM_GITHUB_TOKEN, it needs a PATH that has no gh but a stand-in.
func Environ(tb testing.TB) []string {
	tb.Helper()

	home := tb.TempDir()
	config := filepath.Join(home, ".gitconfig")

	// The first lets Clone take --filter, which a server reads from its own
	// configuration. The second stops git from leaving maintenance running in the
	// background after a commit, which would change the repository under a test.
	// The third saves time: nothing here has to outlive a power loss.
	settings := "[uploadpack]\n\tallowFilter = true\n[maintenance]\n\tauto = false\n[core]\n\tfsync = none\n"
	if err := os.WriteFile(config, []byte(settings), 0o600); err != nil {
		tb.Fatal(err)
	}

	environ := slices.DeleteFunc(os.Environ(), func(variable string) bool {
		return strings.HasPrefix(variable, "GIT_") || strings.HasPrefix(variable, "SSH_ASKPASS") ||
			strings.HasPrefix(variable, "XDG_") || strings.HasPrefix(variable, "LC_")
	})

	environ = append(environ,
		"HOME="+home,
		"LC_ALL=C",
		"TZ=UTC",
		"GIT_CONFIG_GLOBAL="+config,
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
		"WOMM_GITHUB_TOKEN=made-up-token",
		"GH_TOKEN=",
		"GITHUB_TOKEN=",
		"WOMM_TEST_API_URL=no stand-in for GitHub",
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

	repo := Open(tb, dir)
	repo.Git(append([]string{"init", "--quiet", "--initial-branch=" + Branch}, initArgs...)...)

	return repo
}

// Open returns the repository in a folder that already exists.
func Open(tb testing.TB, dir string) *Repo {
	tb.Helper()

	return &Repo{tb: tb, dir: resolve(tb, dir), environ: Environ(tb)}
}

// TempDir returns a temporary folder with symbolic links resolved, as git
// reports paths. On macOS the usual temporary folder is behind one.
func TempDir(tb testing.TB) string {
	tb.Helper()

	return resolve(tb, tb.TempDir())
}

func resolve(tb testing.TB, dir string) string {
	tb.Helper()

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		tb.Fatal(err)
	}

	return resolved
}

// Git runs git in the repository and returns its output without the last line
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
	cmd.Dir = r.dir
	cmd.Env = r.environ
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

	full := filepath.Join(r.dir, path)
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

	// This begins with the branch and the hash in brackets. Asking for the hash
	// would start git once more for every commit of every test.
	printed := r.Git("-c", "core.abbrev=no", "commit", "--allow-empty", "--message="+message)
	made, _, _ := strings.Cut(printed, "] ")

	return made[strings.LastIndex(made, " ")+1:]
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

	return &Repo{tb: r.tb, dir: dir, environ: r.environ}
}

// Clone clones the repository as from a server and not by copying its files, so
// that arguments such as --depth=1 and --filter=blob:none work. The clone's
// origin is this repository.
func (r *Repo) Clone(cloneArgs ...string) *Repo {
	r.tb.Helper()

	dir := filepath.Join(TempDir(r.tb), "clone")
	args := append([]string{"clone", "--quiet"}, cloneArgs...)
	r.Git(append(args, "file://"+r.dir, dir)...)

	return &Repo{tb: r.tb, dir: dir, environ: r.environ}
}

// MakeIndexStale changes the timestamp of a tracked file and not its content.
// Git then finds the index out of date, and many commands rewrite it.
func (r *Repo) MakeIndexStale(path string) {
	r.tb.Helper()

	old := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(r.dir, path), old, old); err != nil {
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
