package cleancopy

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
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

func sourceIn(t *testing.T, repo *gittest.Repo, cacheDir string, environ ...string) *Source {
	t.Helper()

	found, err := git.Find(t.Context(), append(repo.Environ(), environ...))
	must(t, err)

	project, err := found.Discover(t.Context(), repo.Dir())
	must(t, err)

	place, err := storage.Open(cacheDir, project)
	must(t, err)

	store, err := snapshot.Open(t.Context(), found, place, project)
	must(t, err)

	return &Source{Git: found, Project: project, Storage: place, Store: store}
}

func exact(t *testing.T, source *Source, commit string) snapshot.Snapshot {
	t.Helper()

	taken, err := source.Store.Exact(t.Context(), commit)
	must(t, err)

	return taken
}

func created(t *testing.T, source *Source, commit string) *Copy {
	t.Helper()

	made, err := Create(t.Context(), source, exact(t, source, commit))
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

// refused returns the error of a Create that must fail and leave nothing.
func refused(t *testing.T, source *Source, tested snapshot.Snapshot, want error) error {
	t.Helper()

	made, err := Create(t.Context(), source, tested)
	if made != nil || !errors.Is(err, want) {
		t.Errorf("Create = %v, %v, want no copy and the error %v", made, err, want)
	}

	assertNothingLeft(t, source)

	return err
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

	_ = refused(t, source, exact(t, source, repo.Git("rev-parse", "HEAD")), ErrLinkedFolder)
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

	err = refused(t, source, exact(t, source, repo.Git("rev-parse", "HEAD")), syscall.EISDIR)
	assertSays(t, err, "could not make its clean copy", path, shallow, "try again")
}

func TestCreateLeavesNothingOpen(t *testing.T) { //nolint:paralleltest // Other tests open files too.
	// Go closes files that nothing refers to when it collects garbage.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	repo := sample(t)
	source := sourceOf(t, repo)
	head := repo.Git("rev-parse", "HEAD")

	// Go opens files of its own the first time that it needs them.
	_ = created(t, source, head)
	before := openFiles(t)
	_ = created(t, source, head)

	if after := openFiles(t); after != before {
		t.Errorf("%d files are open after a second copy, and %d were before", after, before)
	}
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

			taken := exact(t, source, head)
			hash := repo.Git("rev-parse", test.object)
			object := filepath.Join(repo.Dir(), ".git", "objects", hash[:2], hash[2:])
			must(t, os.Remove(object))

			if test.emptied {
				write(t, object, "")
			}

			_ = refused(t, source, taken, test.want)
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

	err := refused(t, source, exact(t, source, head), ErrCheckout)
	assertSays(t, err, "the reason")

	if _, ok := errors.AsType[*git.CommandError](err); !ok {
		t.Errorf("error = %v, want git's own error in it", err)
	}
}

// Git reports success for all of these. The filter belongs to the last file, so
// the others are written by then.
func TestCheckoutThatIsNotLikeTheCommit(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		filter string
		want   error
		names  string
	}{
		"file gone":               {"rm a", ErrIncomplete, `"a"`},
		"folder gone":             {"rm -r src", ErrIncomplete, `"src"`},
		"file is a link":          {"rm run.sh; ln -s a run.sh", ErrAltered, `"run.sh"`},
		"link is a file":          {"rm link; echo >link", ErrAltered, `"link"`},
		"program is a file":       {"chmod a-x run.sh", ErrAltered, `"run.sh"`},
		"file is a program":       {"chmod u+x a", ErrAltered, `"a"`},
		"folder is a link":        {"mv src moved; ln -s moved src", ErrAltered, `"src"`},
		"deep folder is a link":   {"mv src/deep moved; ln -s ../moved src/deep", ErrAltered, `"src/deep"`},
		"folder leads outside":    {`rm -r src; ln -s "$OUTSIDE" src`, ErrAltered, `"src"`},
		"git folder is a link":    {"mv .git moved; ln -s moved .git", ErrAltered, `".git"`},
		"HEAD moved":              {"git update-ref --no-deref HEAD HEAD~1", ErrAltered, "HEAD"},
		"HEAD is on a branch":     {"git update-ref refs/heads/new HEAD; git symbolic-ref HEAD refs/heads/new", ErrAltered, "HEAD"},
		"mode ability is off":     {"git config core.fileMode false", ErrAltered, `".git/config"`},
		"link ability is off":     {"git config core.symlinks false", ErrAltered, `".git/config"`},
		"files lie elsewhere":     {`git config core.worktree "$OUTSIDE"`, ErrAltered, `".git/config"`},
		"objects are a link":      {"mv .git/objects moved; ln -s ../moved .git/objects", ErrAltered, `".git/objects"`},
		"packs are a link":        {"mv .git/objects/pack moved; ln -s ../../moved .git/objects/pack", ErrAltered, `".git/objects/pack"`},
		"object lists a link":     {"mv .git/objects/info moved; ln -s ../../moved .git/objects/info", ErrAltered, `".git/objects/info"`},
		"branches are a link":     {"mv .git/refs/heads moved; ln -s ../../moved .git/refs/heads", ErrAltered, `".git/refs/heads"`},
		"tags are a link":         {"mv .git/refs/tags moved; ln -s ../../moved .git/refs/tags", ErrAltered, `".git/refs/tags"`},
		"history is cut":          {"git rev-parse HEAD >.git/shallow", ErrAltered, `".git/shallow"`},
		"other borrowed objects":  {`echo "$OUTSIDE" >>.git/objects/info/alternates`, ErrAltered, `".git/objects/info/alternates"`},
		"attributes appear":       {"mkdir .git/info; : >.git/info/attributes", ErrAltered, `".git/info/attributes"`},
		"common folder appears":   {"echo . >.git/commondir", ErrAltered, `".git/commondir"`},
		"pipe for a file":         {`ln -f "$PIPE" .git/objects/info/alternates`, ErrAltered, `".git/objects/info/alternates"`},
		"configuration is a link": {"cp .git/config moved; ln -sf ../moved .git/config", ErrAltered, `".git/config"`},
		"configuration is wrong":  {"echo '[' >>.git/config", ErrAltered, `".git/config"`},
		"object lost since then":  {`rm a "$OBJECT"`, snapshot.ErrIncompleteCommit, "object"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := sample(t)
			repo.Write(".gitattributes", "z filter=changing\n")
			repo.Write("z", "last\n")
			head := repo.Commit("filter")

			outside := gittest.TempDir(t)
			write(t, filepath.Join(outside, "deep", "b"), "two\n")

			fifo := filepath.Join(t.TempDir(), "pipe")
			opened := pipe(t, fifo)

			hash := repo.Git("rev-parse", "HEAD:a")
			object := filepath.Join(repo.Dir(), ".git", "objects", hash[:2], hash[2:])
			filter := strings.NewReplacer("$OUTSIDE", outside, "$PIPE", fifo, "$OBJECT", object).Replace(test.filter)
			repo.Git("config", "--global", "filter.changing.smudge", "{ "+filter+"; } >&2; cat")

			source := sourceOf(t, repo)

			gittest.AssertUnchanged(t, outside, func() {
				assertSays(t, refused(t, source, exact(t, source, head), test.want), test.names)
			})

			if opened.Load() {
				t.Error("something read the pipe, and would wait for ever without this test")
			}
		})
	}
}

// Git checks such a commit out without a word.
func TestCommitWithMalformedFolder(t *testing.T) {
	t.Parallel()

	for name, entries := range map[string][]string{
		"wrong order":  {"100644 b", "100644 a"},
		"file twice":   {"100644 a", "100644 a"},
		"folder twice": {"40000 folder", "40000 folder"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			file := repo.GitInput([]byte("content"), "hash-object", "-w", "--stdin")
			folder := repo.GitInput([]byte("100644 blob "+file+"\tfile\n"), "mktree")
			content := ""

			for _, entry := range entries {
				hash := file
				if strings.HasPrefix(entry, "40000") {
					hash = folder
				}

				raw, err := hex.DecodeString(hash)
				must(t, err)

				content += entry + "\x00" + string(raw)
			}

			top := repo.GitInput([]byte(content), "hash-object", "-w", "--literally", "-t", "tree", "--stdin")
			source := sourceOf(t, repo)

			_ = refused(t, source, exact(t, source, repo.Git("commit-tree", "-m", "malformed", top)), ErrMalformedCommit)
		})
	}
}

// Only one exit code means that the index and the commit differ.
func TestIndexCannotBeCompared(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	copied := sourceOf(t, repo).Git.Bare(filepath.Join(repo.Dir(), ".git"))

	err := confirmIndex(t.Context(), strings.Repeat("1", 40), copied)
	if failure, ok := errors.AsType[*git.CommandError](err); !ok || failure.ExitCode == 1 || errors.Is(err, ErrMalformedCommit) {
		t.Errorf("error = %v, want git's own", err)
	}
}

func TestSnapshotThatDisagrees(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	right := exact(t, source, repo.Git("rev-parse", "HEAD"))
	made := created(t, source, right.Commit)

	noKind, otherTree, noTree := right, right, right
	noKind.Kind, noTree.Tree = "", ""
	otherTree.Tree = repo.Git("rev-parse", "HEAD~1^{tree}")

	gittest.AssertUnchanged(t, made.Path(), func() {
		for _, wrong := range []snapshot.Snapshot{noKind, otherTree, noTree} {
			if got, err := Create(t.Context(), source, wrong); got != nil || !errors.Is(err, ErrSnapshot) {
				t.Errorf("Create(%v) = %v, %v, want no copy and ErrSnapshot", wrong, got, err)
			}
		}
	})
}

// Git then writes a file in place of each link, in the project too.
func TestDeveloperTurnedLinksOff(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Git("config", "--global", "core.symlinks", "false")

	made := created(t, sourceOf(t, repo), repo.Git("rev-parse", "HEAD"))

	info, err := os.Lstat(filepath.Join(made.Path(), "link"))
	must(t, err)

	if !info.Mode().IsRegular() {
		t.Errorf("the link is %v, so this test proves nothing", info.Mode())
	}
}

// Git reads more words for on than one.
func TestDeveloperTurnedLinksOn(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Git("config", "--global", "core.symlinks", "yes")
	_ = created(t, sourceOf(t, repo), repo.Git("rev-parse", "HEAD"))
}

// The setting says that modes do not count, but git writes them all the same.
func TestEnvironmentCannotTurnModesOff(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitattributes", "src/deep/b filter=changing\n")
	head := repo.Commit("filter")
	repo.Git("config", "--global", "filter.changing.smudge", "chmod a-x run.sh; cat")

	source := sourceIn(t, repo, t.TempDir(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.fileMode", "GIT_CONFIG_VALUE_0=false")

	assertSays(t, refused(t, source, exact(t, source, head), ErrAltered), `"run.sh"`)
}

// The system limits a whole path to 4,096 bytes on Linux and 1,024 on macOS, and
// git goes by paths from the top of the copy.
func TestLongPath(t *testing.T) {
	t.Parallel()

	limit := 4096
	if runtime.GOOS == "darwin" {
		limit = 1024
	}

	repo := gittest.New(t)
	hash := repo.GitInput([]byte("content"), "hash-object", "-w", "--stdin")
	name := strings.Repeat("d", 50)
	folder := repo.GitInput([]byte("100644 blob "+hash+"\tfile\n"), "mktree")

	for range (limit - 20) / (len(name) + 1) {
		folder = repo.GitInput([]byte("040000 tree "+folder+"\t"+name+"\n"), "mktree")
	}

	source := sourceOf(t, repo)
	made := created(t, source, repo.Git("commit-tree", "-m", "deep", folder))
	must(t, made.Remove(t.Context()))
}

func TestCancelledBeforeCheckout(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	tested := exact(t, source, repo.Git("rev-parse", "HEAD"))
	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())

	cancel(cause)

	made, err := Create(ctx, source, tested)
	if made != nil || !errors.Is(err, cause) {
		t.Errorf("Create = %v, %v, want no copy and the cause", made, err)
	}

	assertStopped(t, err)
	assertNothingLeft(t, source)
}

func assertStopped(t *testing.T, err error) {
	t.Helper()
	assertSays(t, err, "womm was stopped", "The next run")

	if strings.Contains(err.Error(), "git") || strings.Contains(err.Error(), "disk") {
		t.Errorf("error = %v, want nothing about git or the disk", err)
	}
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

	made, err := Create(ctx, source, exact(t, source, head))
	if made != nil || !errors.Is(err, cause) {
		t.Errorf("Create = %v, %v, want no copy and the cause", made, err)
	}

	assertStopped(t, err)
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

	if _, err := Create(t.Context(), source, exact(t, source, head)); !errors.Is(err, ErrCheckout) || !errors.Is(err, ErrLinkedFolder) {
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

		step := killed(t, folder, nth, func(ctx context.Context) error { return source.fill(ctx, head, entries, &conversion{}, folder) })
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

func TestConfirmFiles(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		disturb func(root string) error
		disk    abilities
		want    error
		names   []string
	}{
		"nothing": {func(string) error { return nil }, abilities{true, true}, nil, nil},
		"submodule is a file": {func(root string) error {
			return errors.Join(os.Remove(root+"/module"), os.WriteFile(root+"/module", nil, 0o600))
		}, abilities{true, true}, ErrAltered, []string{`"module"`}},
		"submodule is gone": {func(root string) error { return os.Remove(root + "/module") }, abilities{true, true}, ErrIncomplete, []string{`"module"`}},
		"folder in place of a file": {func(root string) error {
			return errors.Join(os.Remove(root+"/a"), os.Mkdir(root+"/a", 0o700))
		}, abilities{true, true}, ErrAltered, []string{`"a"`}},
		// This is how two names look on a disk that takes them for one.
		"one file for two paths": {func(root string) error {
			return errors.Join(os.Remove(root+"/folder/b"), os.Link(root+"/a", root+"/folder/b"))
		}, abilities{true, true}, ErrClash, []string{`"a"`, `"folder/b"`}},
		"program on a disk without modes": {func(root string) error { return chmod(root+"/a", 0o700) }, abilities{false, true}, nil, nil},
		"file for a link on a disk without links": {func(root string) error {
			return errors.Join(os.Remove(root+"/link"), os.WriteFile(root+"/link", nil, 0o600))
		}, abilities{true, false}, nil, nil},
		"pipe for a link": {func(root string) error {
			return errors.Join(os.Remove(root+"/link"), syscall.Mkfifo(root+"/link", 0o600))
		}, abilities{true, true}, ErrAltered, []string{`"link"`}},
		"folder for a link on a disk without links": {func(root string) error {
			return errors.Join(os.Remove(root+"/link"), os.Mkdir(root+"/link", 0o700))
		}, abilities{true, false}, ErrAltered, []string{`"link"`}},
		"link on a disk without links": {func(string) error { return nil }, abilities{true, false}, ErrAltered, []string{`"link"`}},
		"name that is too long":        {func(string) error { return nil }, abilities{true, true}, syscall.ENAMETOOLONG, []string{"could not look at", "Try again"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := gittest.TempDir(t)
			write(t, filepath.Join(root, "a"), "")
			write(t, filepath.Join(root, "folder", "b"), "")
			must(t, os.Mkdir(root+"/.git", 0o700), os.Mkdir(root+"/module", 0o700), os.Symlink("nowhere", root+"/link"), test.disturb(root))

			top, err := os.OpenRoot(root)
			must(t, err)

			defer func() { _ = top.Close() }()

			entries := []git.TreeEntry{
				{Mode: "100644", Path: "a"},
				{Mode: "100644", Path: "folder/b"},
				{Mode: "120000", Path: "link"},
				{Mode: "160000", Path: "module"},
			}
			if errors.Is(test.want, syscall.ENAMETOOLONG) {
				entries[0].Path = strings.Repeat("a", 300)
			}

			err = confirmFiles(top, entries, test.disk)
			if !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}

			if test.want != nil {
				assertSays(t, err, test.names...)
			}
		})
	}
}

// takesForOne says whether the disk takes two names for one.
func takesForOne(t *testing.T, names [2]string) bool {
	t.Helper()

	probe := gittest.TempDir(t)
	write(t, filepath.Join(probe, names[0]), "")

	_, err := os.Lstat(filepath.Join(probe, names[1]))

	return err == nil
}

// What the disk does decides what is right here. On macOS it usually takes both
// pairs of names for one, and on Linux for two.
func TestNamesThatClash(t *testing.T) {
	t.Parallel()

	pairs := map[string][2]string{
		"capitals": {"File", "file"},
		"accents":  {"caf\u00e9", "cafe\u0301"},
	}

	// A disk for macOS that keeps capitals apart still takes the accents for one.
	if runtime.GOOS == "darwin" && !takesForOne(t, pairs["capitals"]) && !takesForOne(t, pairs["accents"]) {
		t.Error("the disk keeps all these names apart, so nothing shows here that womm notices a clash")
	}

	for name, names := range pairs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			listing := ""

			for _, file := range names {
				listing += "100644 blob " + repo.GitInput([]byte(file), "hash-object", "-w", "--stdin") + "\t" + file + "\n"
			}

			source := sourceOf(t, repo)
			tested := exact(t, source, repo.Git("commit-tree", "-m", "both", repo.GitInput([]byte(listing), "mktree")))

			if takesForOne(t, names) {
				err := refused(t, source, tested, ErrClash)
				assertSays(t, err, strconv.Quote(names[0]), strconv.Quote(names[1]))

				return
			}

			assertHolds(t, created(t, source, tested.Commit).Path(), slices.Sorted(slices.Values([]string{".git", names[0], names[1]}))...)
		})
	}
}
