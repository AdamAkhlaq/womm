package cleancopy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// sourceOf returns what a run in the project works with, in a cache folder of
// its own.
func sourceOf(t *testing.T, repo *gittest.Repo) *Source {
	t.Helper()

	return sourceIn(t, repo, t.TempDir())
}

func sourceIn(t *testing.T, repo *gittest.Repo, cacheDir string) *Source {
	t.Helper()

	found, err := git.Find(t.Context(), repo.Environ())
	must(t, err)

	project, err := found.Discover(t.Context(), repo.Dir())
	must(t, err)

	place, err := storage.Open(cacheDir, project)
	must(t, err)

	store, err := snapshot.Open(t.Context(), found, place, project)
	must(t, err)

	return &Source{Git: found, Project: project, Storage: place, Store: store}
}

func exact(commit string) snapshot.Snapshot {
	return snapshot.Snapshot{Kind: snapshot.Exact, Commit: commit}
}

func created(t *testing.T, source *Source, commit string) *Copy {
	t.Helper()

	made, err := Create(t.Context(), source, exact(commit))
	must(t, err)

	return made
}

func sample(t *testing.T, initArgs ...string) *gittest.Repo {
	t.Helper()

	return filled(t, gittest.New(t, initArgs...))
}

// filled commits two versions of a few files.
func filled(t *testing.T, repo *gittest.Repo) *gittest.Repo {
	t.Helper()

	repo.Write("a", "old\n")
	repo.Commit("first")
	repo.Write("a", "one\n")
	repo.Write("src/deep/b", "two\n")
	repo.Write("run.sh", "exit\n")
	must(t, chmod(filepath.Join(repo.Dir(), "run.sh"), 0o700), os.Symlink("src/deep", filepath.Join(repo.Dir(), "link")))
	repo.Commit("second")

	return repo
}

// inCopy returns the copy as a check sees it: with plain git and the developer's
// own configuration.
func inCopy(t *testing.T, made *Copy) *gittest.Repo {
	t.Helper()

	return gittest.Open(t, made.Path())
}

func assertGit(t *testing.T, repo *gittest.Repo, want string, args ...string) {
	t.Helper()

	if got := repo.Git(args...); got != want {
		t.Errorf("git %s printed %q, want %q", strings.Join(args, " "), got, want)
	}
}

// assertNothingLeft checks that no copy is left, whole or not.
func assertNothingLeft(t *testing.T, source *Source) {
	t.Helper()

	path, err := source.Storage.CopyPath()
	must(t, err)
	assertHolds(t, filepath.Dir(path))
}

func TestCreate(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			repo := sample(t, "--object-format="+format)
			head := repo.Git("rev-parse", "HEAD")
			made := created(t, sourceOf(t, repo), head)
			check := inCopy(t, made)

			assertGit(t, check, head, "rev-parse", "HEAD")
			assertGit(t, check, "HEAD", "rev-parse", "--abbrev-ref", "HEAD")
			assertGit(t, check, made.Path(), "rev-parse", "--show-toplevel")
			assertGit(t, check, repo.Git("ls-files", "--stage"), "ls-files", "--stage")
			assertGit(t, check, "", "status", "--porcelain", "--ignored")
			assertGit(t, check, "", "for-each-ref")
			assertGit(t, check, "", "remote")

			assertHolds(t, made.Path(), ".git", "a", "link", "run.sh", "src")

			for name, want := range map[string]string{"a": "one\n", "run.sh": "exit\n", "src/deep/b": "two\n"} {
				got, err := fs.ReadFile(os.DirFS(made.Path()), name)
				must(t, err)

				if string(got) != want {
					t.Errorf("%s holds %q, want %q", name, got, want)
				}
			}

			target, linkErr := os.Readlink(filepath.Join(made.Path(), "link"))
			plain, plainErr := os.Stat(filepath.Join(made.Path(), "a"))
			program, programErr := os.Stat(filepath.Join(made.Path(), "run.sh"))
			must(t, linkErr, plainErr, programErr)

			if target != "src/deep" || plain.Mode()&0o100 != 0 || program.Mode()&0o100 == 0 {
				t.Errorf("the link leads to %q, and the modes are %v and %v", target, plain.Mode(), program.Mode())
			}
		})
	}
}

// WOMM_ROOT is the path of the copy, so git in the copy must name the same one,
// also when the user keeps the cache folder behind a link.
func TestPathIsWhatGitReports(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	cache := gittest.TempDir(t)
	linked := filepath.Join(t.TempDir(), "cache")
	must(t, os.Symlink(cache, linked))

	made := created(t, sourceIn(t, repo, linked), repo.Git("rev-parse", "HEAD"))

	below, err := filepath.Rel(cache, made.Path())
	must(t, err)
	assertGit(t, repo, made.Path(), "-C", filepath.Join(linked, below), "rev-parse", "--show-toplevel")
}

func TestCreateNeedsRealFolder(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	outside := gittest.TempDir(t)

	path, err := source.Storage.CopyPath()
	must(t, err, os.Remove(filepath.Dir(path)), os.Symlink(outside, filepath.Dir(path)))

	if _, err := Create(t.Context(), source, exact(repo.Git("rev-parse", "HEAD"))); !errors.Is(err, ErrLinkedFolder) {
		t.Errorf("error = %v, want ErrLinkedFolder", err)
	}

	assertHolds(t, outside)
}

func TestCannotInitialise(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)

	path, err := source.Storage.CopyPath()
	must(t, err)

	// Git does not look at this in the project here, and womm cannot read it.
	shallow := filepath.Join(source.Project.CommonDir, "shallow")
	must(t, os.Mkdir(shallow, 0o700))

	_, err = Create(t.Context(), source, exact(repo.Git("rev-parse", "HEAD")))
	if !errors.Is(err, syscall.EISDIR) {
		t.Errorf("error = %v, want one caused by the folder", err)
	}

	assertSays(t, err, "could not make its clean copy", path, shallow, "try again")
	assertNothingLeft(t, source)
}

func TestCreateReplacesLeftover(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)

	write(t, filepath.Join(created(t, source, repo.Git("rev-parse", "HEAD")).Path(), "left behind"), "")

	made := created(t, source, repo.Git("rev-parse", "HEAD~1"))
	assertHolds(t, made.Path(), ".git", "a")
	must(t, made.Remove(t.Context()))
	assertNothingLeft(t, source)
}

func TestCreateNeedsFullHash(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	made := created(t, source, repo.Git("rev-parse", "HEAD"))

	gittest.AssertUnchanged(t, made.Path(), func() {
		if _, err := Create(t.Context(), source, snapshot.Snapshot{}); !errors.Is(err, snapshot.ErrNotFullHash) {
			t.Errorf("error = %v, want ErrNotFullHash", err)
		}
	})
}

// A merge result or work in progress exists only in the store.
func onlyInStore(t *testing.T, source *Source, parent string) string {
	t.Helper()

	commit, err := source.Store.Run(t.Context(), &git.Command{
		Args: []string{"commit-tree", "-m", "only in the store", "-p", parent, parent + "^{tree}"},
		Env:  slices.DeleteFunc(gittest.Environ(t), func(variable string) bool { return !strings.HasPrefix(variable, "GIT_") }),
	})
	must(t, err)

	return strings.TrimSpace(string(commit))
}

// The project reaches its objects in five steps, the most with which the store
// can still read them. Git follows no more than six.
func TestCreateFromBorrowingProject(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	head := repo.Git("rev-parse", "HEAD")

	for range 5 {
		dir := filepath.Join(gittest.TempDir(t), "clone")
		repo.Git("clone", "--quiet", "--shared", repo.Dir(), dir)
		repo = gittest.Open(t, dir)
	}

	// The objects of a linked worktree are not in its own git directory.
	repo = repo.AddWorktree("other")
	source := sourceOf(t, repo)
	commit := onlyInStore(t, source, head)

	assertGit(t, inCopy(t, created(t, source, commit)), commit+"\n"+head+"\n"+repo.Git("rev-parse", "HEAD~1"), "log", "--format=%H")
}

func TestCreateWithOddPaths(t *testing.T) {
	t.Parallel()

	const odd = "/a \"b\"\nc\\d"

	repo := filled(t, gittest.NewIn(t, gittest.TempDir(t)+odd))
	source := sourceIn(t, repo, gittest.TempDir(t)+odd)
	commit := onlyInStore(t, source, repo.Git("rev-parse", "HEAD"))

	assertGit(t, inCopy(t, created(t, source, commit)), commit, "rev-parse", "HEAD")
}

// The project may be deepened between two runs, and the copy follows.
func TestCreateFromShallowClone(t *testing.T) {
	t.Parallel()

	repo := sample(t).Clone("--depth=1").AddWorktree("other")
	source := sourceOf(t, repo)
	head := repo.Git("rev-parse", "HEAD")

	gittest.AssertUnchanged(t, repo.Dir(), func() {
		assertGit(t, inCopy(t, created(t, source, head)), "1", "rev-list", "--count", "HEAD")
	})

	repo.Git("fetch", "--quiet", "--unshallow")
	assertGit(t, inCopy(t, created(t, source, head)), "2", "rev-list", "--count", "HEAD")
}

var fileTime = regexp.MustCompile(`^(-\S+) \d+`)

// withoutObjectTimes drops the times of the files in the project's objects,
// which git may renew. Every other fact stays, and so do the times of folders.
func withoutObjectTimes(found map[string]string) map[string]string {
	for path, facts := range found {
		if strings.HasPrefix(path, ".git/objects/") {
			found[path] = fileTime.ReplaceAllString(facts, "$1")
		}
	}

	return found
}

func TestNothingOutsideChanges(t *testing.T) {
	t.Parallel()

	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprintf("packed %t", packed), func(t *testing.T) {
			t.Parallel()

			repo := sample(t)
			repo.Checkout("side")

			if packed {
				repo.Git("repack", "-a", "-d", "--quiet")
			}

			repo.MakeIndexStale("a")

			source := sourceOf(t, repo)
			commit := onlyInStore(t, source, repo.Git("rev-parse", "HEAD"))

			storePath, err := source.Storage.SnapshotsPath()
			must(t, err)

			var made *Copy

			unchanged := func(action func()) {
				gittest.AssertUnchanged(t, storePath, func() { gittest.AssertUnchanged(t, repo.Dir(), action) })
			}

			unchanged(func() { made = created(t, source, commit) })

			before := withoutObjectTimes(gittest.Fingerprint(t, repo.Dir()))

			gittest.AssertUnchanged(t, storePath, func() { runLikeCheck(t, made) })

			for _, path := range gittest.Changes(before, withoutObjectTimes(gittest.Fingerprint(t, repo.Dir()))) {
				t.Errorf("a check in the copy changed %q in the project", path)
			}

			unchanged(func() { must(t, made.Remove(t.Context())) })
			assertNothingLeft(t, source)
		})
	}
}

// runLikeCheck runs the git commands of a check that takes the copy for its own.
func runLikeCheck(t *testing.T, made *Copy) {
	t.Helper()

	check := inCopy(t, made)
	for _, command := range []string{
		"log --oneline", "diff HEAD~1", "status", "stash", "stash pop", "commit --quiet --all --message=check",
		"commit --quiet --allow-empty --message=empty", "branch new", "fetch --all", "prune --expire=now",
		"repack -a -d -l", "repack -a -d", "reflog expire --expire=now --all", "gc --quiet --prune=now", "pack-refs --all",
		"commit-graph write --reachable", "multi-pack-index write", "fsck", "clean -fdx", "checkout --quiet HEAD~2",
	} {
		if command == "stash" {
			check.Write("a", "changed by a check\n")
		}

		check.Git(strings.Fields(command)...)
	}
}

// hostile puts settings into the developer's global file that would run a
// program, or leave out files, in every repository.
func hostile(t *testing.T, repo *gittest.Repo, marker string) {
	t.Helper()

	template := gittest.TempDir(t)
	for _, hook := range []string{"post-checkout", "post-index-change", "reference-transaction"} {
		write(t, filepath.Join(template, "hooks", hook), "#!/bin/sh\necho ran >'"+marker+"'\n")
		must(t, chmod(filepath.Join(template, "hooks", hook), 0o700))
	}

	write(t, filepath.Join(template, "info", "sparse-checkout"), "/a\n")

	for _, setting := range [][2]string{
		{"init.templateDir", template},
		{"core.hooksPath", filepath.Join(template, "hooks")},
		{"core.sparseCheckout", "true"},
		{"init.defaultRefFormat", "reftable"},
		{"core.fsmonitor", "true"},
		{"maintenance.auto", "true"},
	} {
		repo.Git("config", "--global", setting[0], setting[1])
	}
}

func TestDeveloperSettings(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	head := repo.Git("rev-parse", "HEAD")
	marker := filepath.Join(t.TempDir(), "marker")

	hostile(t, repo, marker)

	made := created(t, sourceOf(t, repo), head)

	if _, err := os.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a hook of the developer's ran (%v)", err)
	}

	assertHolds(t, made.Path(), ".git", "a", "link", "run.sh", "src")

	// In the other reference format this file does not hold the commit.
	if content, err := os.ReadFile(filepath.Join(made.Path(), ".git", "HEAD")); err != nil || string(content) != head+"\n" {
		t.Errorf("the file HEAD holds %q, %v, want %s", content, err, head)
	}

	if _, err := os.Lstat(filepath.Join(made.Path(), ".git", "hooks")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the template brought hooks (%v)", err)
	}

	// A check meets these settings with the developer's file still in force.
	for name, want := range map[string]string{"core.fsmonitor": "false", "maintenance.auto": "false"} {
		assertGit(t, repo, want, "-C", made.Path(), "config", name)
	}

	repo.Git("-C", made.Path(), "update-ref", "refs/heads/test", head)

	if _, err := os.Lstat(marker); err != nil {
		t.Errorf("no hook runs in the copy without womm's settings, so this test proves nothing: %v", err)
	}
}

func TestNoHookFromSettingsRuns(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	marker := filepath.Join(t.TempDir(), "marker")
	source := sourceOf(t, repo)

	if strings.HasPrefix(source.Git.Version(), "2.54.") {
		t.Skip("git 2.54 cannot turn these off by event, as the decision note on the snapshot store says")
	}

	repo.Git("config", "--global", "hook.womm-test.command", "echo ran >'"+marker+"'")

	for _, event := range []string{"reference-transaction", "post-index-change", "post-checkout"} {
		repo.Git("config", "--global", "--add", "hook.womm-test.event", event)
	}

	// Discovering the project and opening the store run no hook.
	_ = created(t, source, repo.Git("rev-parse", "HEAD"))

	if _, err := os.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a hook from the developer's settings ran (%v)", err)
	}
}

// Git itself reports success for some of these when `git checkout` is used.
func TestObjectLostAfterSnapshot(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		object  string
		emptied bool
		want    error
	}{
		"no commit":    {"HEAD", false, snapshot.ErrUnknownCommit},
		"no top":       {"HEAD^{tree}", false, snapshot.ErrIncompleteCommit},
		"no folder":    {"HEAD:src/deep", false, snapshot.ErrIncompleteCommit},
		"no file":      {"HEAD:src/deep/b", false, snapshot.ErrIncompleteCommit},
		"empty folder": {"HEAD:src/deep", true, snapshot.ErrUnreadable},
		"empty file":   {"HEAD:src/deep/b", true, ErrCheckout},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := sample(t)
			source := sourceOf(t, repo)
			head := repo.Git("rev-parse", "HEAD")

			_, err := source.Store.Exact(t.Context(), head)
			must(t, err)

			hash := repo.Git("rev-parse", test.object)
			object := filepath.Join(repo.Dir(), ".git", "objects", hash[:2], hash[2:])
			must(t, os.Remove(object))

			if test.emptied {
				write(t, object, "")
			}

			if _, err := Create(t.Context(), source, exact(head)); !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}

			assertNothingLeft(t, source)
		})
	}
}

func TestRequiredFilterThatFails(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitattributes", "a filter=broken\n")
	head := repo.Commit("filter")

	repo.Git("config", "--global", "filter.broken.smudge", "echo the reason >&2; exit 1")
	repo.Git("config", "--global", "filter.broken.required", "true")

	source := sourceOf(t, repo)

	if _, err := Create(t.Context(), source, exact(head)); !errors.Is(err, ErrCheckout) || !strings.Contains(err.Error(), "the reason") {
		t.Errorf("error = %v, want ErrCheckout with what the filter printed", err)
	}

	assertNothingLeft(t, source)
}

// Git reports success here, as it may in ways that womm does not know of.
func TestCheckoutThatLeavesFileOut(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitattributes", "run.sh filter=removing\n")
	head := repo.Commit("filter")

	repo.Git("config", "--global", "filter.removing.smudge", "rm a; cat")

	source := sourceOf(t, repo)

	if _, err := Create(t.Context(), source, exact(head)); !errors.Is(err, ErrIncomplete) || !strings.Contains(err.Error(), `"a"`) {
		t.Errorf("error = %v, want ErrIncomplete with the file", err)
	}

	assertNothingLeft(t, source)
}

func TestCancelledDuringCheckout(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitattributes", "a filter=waiting\n")
	head := repo.Commit("filter")

	folder := t.TempDir()
	started, never := filepath.Join(folder, "started"), filepath.Join(folder, "never")
	must(t, syscall.Mkfifo(started, 0o600), syscall.Mkfifo(never, 0o600))

	// Both ends of a pipe are held here, so the filter's end cannot outlive the
	// test, and opening them does not wait.
	hold, err := os.OpenFile(never, os.O_RDWR, 0) //nolint:gosec // The test made it.
	must(t, err)

	defer func() { _ = hold.Close() }()

	signal, err := os.OpenFile(started, os.O_RDWR, 0) //nolint:gosec // The test made it.
	must(t, err)

	defer func() { _ = signal.Close() }()

	repo.Git("config", "--global", "filter.waiting.smudge", fmt.Sprintf("echo >'%s'; cat '%s'", started, never))

	source := sourceOf(t, repo)
	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())

	go func() {
		_, _ = signal.Read(make([]byte, 1))

		cancel(cause)
	}()

	if _, err := Create(ctx, source, exact(head)); !errors.Is(err, cause) {
		t.Errorf("error = %v, want the cause", err)
	}

	assertNothingLeft(t, source)
}

func TestUnfinishedCopyThatCannotBeRemoved(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitattributes", "a filter=broken\n")
	head := repo.Commit("filter")
	source := sourceOf(t, repo)

	path, err := source.Storage.CopyPath()
	must(t, err)

	copies := filepath.Dir(path)
	repo.Git("config", "--global", "filter.broken.smudge", fmt.Sprintf("mv '%s' '%[1]s.moved' && ln -s nowhere '%[1]s'; exit 1", copies))
	repo.Git("config", "--global", "filter.broken.required", "true")

	if _, err := Create(t.Context(), source, exact(head)); !errors.Is(err, ErrCheckout) || !errors.Is(err, ErrLinkedFolder) {
		t.Errorf("error = %v, want both ErrCheckout and ErrLinkedFolder", err)
	}
}

func TestKilledDuringCheckout(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	head := repo.Git("rev-parse", "HEAD")

	entries, err := source.Store.Tree(t.Context(), head)
	must(t, err)

	var steps []string

	for nth := 1; ; nth++ {
		folder, err := Claim(t.Context(), source.Storage)
		must(t, err)

		step := killed(t, folder, nth, func(ctx context.Context) error { return source.fill(ctx, head, entries, folder) })
		if step == "" {
			break
		}

		steps = append(steps, step)

		assertHolds(t, created(t, source, head).Path(), ".git", "a", "link", "run.sh", "src")
	}

	if want := []string{"repository made", "checked out"}; !slices.Equal(steps, want) {
		t.Errorf("killed after %q, want %q", steps, want)
	}
}

func TestConfirm(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		disturb func(root string) error
		want    error
	}{
		"nothing":        {func(string) error { return nil }, nil},
		"missing file":   {func(root string) error { return os.Remove(root + "/folder/b") }, ErrIncomplete},
		"missing folder": {func(root string) error { return os.RemoveAll(root + "/folder") }, ErrIncomplete},
		"folder in place of a file": {func(root string) error {
			return errors.Join(os.Remove(root+"/a"), os.Mkdir(root+"/a", 0o700))
		}, ErrIncomplete},
		// This is how two names look on a disk that takes them for one.
		"one file for two paths": {func(root string) error {
			return errors.Join(os.Remove(root+"/folder/b"), os.Link(root+"/a", root+"/folder/b"))
		}, ErrClash},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := gittest.TempDir(t)
			write(t, filepath.Join(root, "a"), "")
			write(t, filepath.Join(root, "folder", "b"), "")
			must(t, os.Symlink("nowhere", filepath.Join(root, "link")), test.disturb(root))

			err := confirm(root, []git.TreeEntry{
				{Type: git.TypeBlob, Path: "a"}, {Type: git.TypeBlob, Path: "folder/b"}, {Type: git.TypeBlob, Path: "link"},
			})
			if !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}
		})
	}
}

// What the disk does decides what is right here. On macOS it usually takes both
// pairs of names for one, and on Linux for two.
func TestNamesThatClash(t *testing.T) {
	t.Parallel()

	for name, names := range map[string][2]string{
		"capitals": {"File", "file"},
		"accents":  {"caf\u00e9", "cafe\u0301"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			listing := ""

			for _, file := range names {
				listing += "100644 blob " + repo.GitInput([]byte(file), "hash-object", "-w", "--stdin") + "\t" + file + "\n"
			}

			commit := repo.Git("commit-tree", "-m", "both", repo.GitInput([]byte(listing), "mktree"))
			source := sourceOf(t, repo)

			probe := gittest.TempDir(t)
			write(t, filepath.Join(probe, names[0]), "")

			_, missing := os.Lstat(filepath.Join(probe, names[1]))
			clash := missing == nil

			t.Logf("the disk takes %q and %q for one name: %t", names[0], names[1], clash)

			made, err := Create(t.Context(), source, exact(commit))

			switch {
			case clash && !errors.Is(err, ErrClash):
				t.Errorf("error = %v, want ErrClash", err)
			case clash:
				assertNothingLeft(t, source)
			case err != nil:
				t.Error(err)
			default:
				entries, err := os.ReadDir(made.Path())
				must(t, err)

				if len(entries) != len(names)+1 {
					t.Errorf("the copy holds %v, want both files and .git", entries)
				}
			}
		})
	}
}
