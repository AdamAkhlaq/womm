package cleancopy

import (
	"cmp"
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
	"sync"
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

	return sourceWith(t, repo, cacheDir, append(repo.Environ(), environ...))
}

func sourceWith(t *testing.T, repo *gittest.Repo, cacheDir string, environ []string, options ...git.Option) *Source {
	t.Helper()

	found, err := git.Find(t.Context(), environ, options...)
	must(t, err)

	project, err := found.Discover(t.Context(), repo.Dir())
	must(t, err)

	place, err := storage.Open(cacheDir, project)
	must(t, err)

	store, err := snapshot.Open(t.Context(), found, place, project)
	must(t, err)

	return &Source{Git: found, Project: project, Storage: place, Store: store}
}

// snapshots holds the answers of Exact, by commit. They are the same in every
// project that has the commit, and starting git is slow on some systems.
var snapshots sync.Map

func exact(t *testing.T, source *Source, commit string) snapshot.Snapshot {
	t.Helper()

	if known, ok := snapshots.Load(commit); ok {
		return known.(snapshot.Snapshot) //nolint:forcetypeassert,errcheck // Nothing else is in there.
	}

	taken, err := source.Store.Exact(t.Context(), commit)
	must(t, err)
	snapshots.Store(commit, taken)

	return taken
}

func created(t *testing.T, source *Source, commit string) *Copy {
	t.Helper()

	made, err := Create(t.Context(), source, exact(t, source, commit))
	must(t, err)
	assertVerifies(t, made)

	return made
}

// models holds one repository of each kind that many tests start from. TestMain
// makes and removes it.
var models string

// model is made once and copied for each test, since starting git is slow on some
// systems. Such a repository holds no path of its own, so a copy is as good.
type model struct {
	once   sync.Once
	name   string
	format string
	commit string
}

func (m *model) copied(t *testing.T, fill func(repo *gittest.Repo) string) *gittest.Repo {
	t.Helper()

	made := filepath.Join(models, m.name)

	m.once.Do(func() {
		repo := gittest.NewIn(t, made, "--object-format="+cmp.Or(m.format, "sha1"))
		m.commit = fill(repo)
	})

	dir := filepath.Join(gittest.TempDir(t), "project")
	must(t, os.CopyFS(dir, os.DirFS(made)))

	return gittest.Open(t, dir)
}

var (
	plain    = model{name: "plain"}
	filtered = model{name: "filtered"}
)

func sample(t *testing.T) *gittest.Repo {
	t.Helper()

	return plain.copied(t, func(repo *gittest.Repo) string { return filled(t, repo).Git("rev-parse", "HEAD") })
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

			repo := filled(t, gittest.New(t, "--object-format="+format))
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

	// The copy must not get this setting, by which git would name the project.
	repo.Git("config", "core.worktree", repo.Dir())

	made := created(t, sourceIn(t, repo, linked), plain.commit)
	assertHolds(t, made.Path(), ".git", "a", "link", "run.sh", "src")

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

	_ = refused(t, source, exact(t, source, plain.commit), ErrLinkedFolder)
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

	tested := exact(t, source, plain.commit)
	assertSays(t, refused(t, source, tested, errNotRegular), "could not make its clean copy", path, shallow, "try again")

	must(t, os.Remove(shallow))
	pipe(t, shallow)
	_ = refused(t, source, tested, errNotRegular)

	// This leads to itself.
	must(t, os.Remove(shallow), os.Symlink("shallow", shallow))
	_ = refused(t, source, tested, syscall.ELOOP)

	must(t, os.Remove(shallow))
	write(t, shallow, "")
	must(t, os.Truncate(shallow, maxFile))

	_, err = Create(t.Context(), source, tested)
	if err == nil {
		t.Fatal("no error")
	}

	assertSays(t, err, shallow, "100 MiB", "--unshallow")
	assertNothingLeft(t, source)
}

// topOf opens a folder as womm opens a copy.
func topOf(t *testing.T, path string) *os.Root {
	t.Helper()

	top, err := openTop(path)
	must(t, err)
	t.Cleanup(func() { _ = top.Close() })

	return top
}

// Git would run with a configuration that a filter wrote.
func TestOwnFilesComeBeforeGit(t *testing.T) {
	t.Parallel()

	top := gittest.TempDir(t)
	write(t, filepath.Join(top, ".git", "config"), "changed")

	before := &observation{files: map[string][]byte{".git/config": []byte("content")}}

	// This has no git to run.
	err := before.confirm(t.Context(), strings.Repeat("1", 40), &git.Repository{Root: top}, topOf(t, top), nil)
	if !errors.Is(err, ErrAltered) {
		t.Errorf("error = %v, want %v", err, ErrAltered)
	}
}

func TestCreateLeavesNothingOpen(t *testing.T) { //nolint:paralleltest // Other tests open files too.
	// Go closes files that nothing refers to when it collects garbage.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	repo := sample(t)
	source := sourceOf(t, repo)
	head := plain.commit

	// Go opens files of its own the first time that it needs them.
	must(t, created(t, source, head).Remove(t.Context()))

	before := openFiles(t)
	must(t, created(t, source, head).Remove(t.Context()))

	if after := openFiles(t); after != before {
		t.Errorf("%d files are open after a second copy, and %d were before", after, before)
	}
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
	head := plain.commit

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
		made := created(t, source, head)
		assertGit(t, inCopy(t, made), "1", "rev-list", "--count", "HEAD")
		assertShallow(t, made, head+"\n", true)
	})

	repo.Git("fetch", "--quiet", "--unshallow")

	made := created(t, source, head)
	assertGit(t, inCopy(t, made), "2", "rev-list", "--count", "HEAD")
	assertShallow(t, made, "", false)
}

func assertShallow(t *testing.T, made *Copy, want string, there bool) {
	t.Helper()

	if got, found := made.Shallow(); string(got) != want || found != there {
		t.Errorf("Shallow = %q, %t, want %q, %t", got, found, want, there)
	}
}

// Shallow tells what git in the copy goes by, wherever the project has got to since.
func TestProjectIsDeepenedDuringCreate(t *testing.T) {
	t.Parallel()

	repo := sample(t).Clone("--depth=1")
	source := sourceOf(t, repo)
	head := repo.Git("rev-parse", "HEAD")
	shallow := filepath.Join(repo.Dir(), ".git", "shallow")

	// This is what is left of it once all of the history is there.
	repo.Write(".git/info/attributes", "a filter=deepen\n")
	repo.Git("config", "filter.deepen.smudge", "rm -f '"+shallow+"' && cat")

	made := created(t, source, head)
	if _, err := os.Lstat(shallow); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the project is still shallow, so this test proves nothing: %v", err)
	}

	assertGit(t, inCopy(t, made), "1", "rev-list", "--count", "HEAD")
	assertShallow(t, made, head+"\n", true)
}

// Git calls a repository shallow also if the list is empty.
func TestCreateWithAnEmptyShallowFile(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".git/shallow", "")

	made := created(t, sourceOf(t, repo), repo.Git("rev-parse", "HEAD"))
	assertGit(t, inCopy(t, made), "true", "rev-parse", "--is-shallow-repository")
	assertShallow(t, made, "", true)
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
			commit := onlyInStore(t, source, plain.commit)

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
		// Git reads more words for on than one, and the links have to be there.
		{"core.symlinks", "yes"},
	} {
		repo.Git("config", "--global", setting[0], setting[1])
	}
}

func TestDeveloperSettings(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	head := plain.commit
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
	_ = created(t, source, plain.commit)

	if _, err := os.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a hook from the developer's settings ran (%v)", err)
	}
}

// Git itself reports success for some of these when `git checkout` is used.
func TestObjectLostAfterSnapshot(t *testing.T) { //nolint:tparallel // The cases share a project.
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	taken := exact(t, source, plain.commit)

	for name, test := range map[string]struct { //nolint:paralleltest // The cases share a project.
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
			object := objectFile(repo, test.object)
			defer setAside(t, object)()

			if test.emptied {
				write(t, object, "")
			}

			_ = refused(t, source, taken, test.want)
		})
	}
}

func TestFilterGetsNoToken(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t, map[string]string{".gitattributes": "a filter=token\n", "a": "text\n"})
	source := sourceIn(t, repo, t.TempDir(), "GH_TOKEN=made-up", "GITHUB_TOKEN=made-up", "WOMM_GITHUB_TOKEN=made-up", "OTHER=other")

	configure(t, repo, "[filter \"token\"]\n\tsmudge = echo $OTHER${GH_TOKEN+1}${GITHUB_TOKEN+2}${WOMM_GITHUB_TOKEN+3}\n")

	content, err := os.ReadFile(filepath.Join(created(t, source, commit).Path(), "a"))
	if err != nil || string(content) != "other\n" {
		t.Errorf("the filter wrote %q, %v, want that it has no token", content, err)
	}

	configure(t, repo, "[filter \"token\"]\n\tsmudge = cat && test -n \\\"$GH_TOKEN\\\"\n\trequired = true\n")
	assertSays(t, refused(t, source, exact(t, source, commit), ErrCheckout), "filter token failed", "`gh auth token`")
}

// Git reports success for all of these. The filter belongs to the last file, so
// the others are written by then. TestLookAtGitFolder and TestConfirmFiles have
// more cases, without git.
func TestCheckoutThatIsNotLikeTheCommit(t *testing.T) { //nolint:tparallel // The cases share a project.
	t.Parallel()

	repo := filtered.copied(t, func(repo *gittest.Repo) string {
		filled(t, repo)

		for i := range 12 {
			repo.Write(fmt.Sprintf("%02d", i), "text\n")
		}

		repo.Write(".gitattributes", "z filter=changing\n")
		repo.Write("z", "last\n")

		return repo.Commit("filter")
	})
	source := sourceOf(t, repo)
	tested := exact(t, source, filtered.commit)
	object, kept := objectFile(repo, "HEAD:a"), filepath.Join(gittest.TempDir(t), "kept")
	must(t, os.Link(object, kept))

	for name, test := range map[string]struct { //nolint:paralleltest // The cases share a project.
		filter string
		want   error
		names  string
	}{
		"file gone":              {"rm a", ErrIncomplete, `"a"`},
		"folder leads outside":   {`rm -r src; ln -s "$OUTSIDE" src`, ErrAltered, `"src"`},
		"git folder is a link":   {"mv .git moved; ln -s moved .git", ErrAltered, `".git"`},
		"HEAD is on a branch":    {"git update-ref refs/heads/new HEAD; git symbolic-ref HEAD refs/heads/new", ErrAltered, "HEAD"},
		"files lie elsewhere":    {`git config core.worktree "$OUTSIDE"`, ErrAltered, `".git/config"`},
		"pipe for packed refs":   {`ln "$PIPE" .git/packed-refs`, ErrAltered, `".git/packed-refs"`},
		"pipe for a file":        {`ln -f "$PIPE" .git/objects/info/alternates`, ErrAltered, `".git/objects/info/alternates"`},
		"logs lead outside":      {`rm -rf .git/logs; ln -s "$OUTSIDE" .git/logs`, ErrAltered, `".git/logs"`},
		"object lost since then": {`rm a "$OBJECT"`, snapshot.ErrIncompleteCommit, "object"},
		"other files change":     {"echo onf >a; echo longer >>src/deep/b; rm link; ln -s src/other link", ErrAltered, `"a", "link", "src/deep/b": this is not`},
		"many files change":      {"for i in ??; do echo x >$i; done", ErrAltered, `"09", and 2 more: this is not`},
		"extra paths": {
			`echo x >extra; mkdir -p src/deep/empty/folder; ln -s a src/extra; ln "$PIPE" src/.gitattributes; ln a src/second; for i in 1 2 3 4 5 6; do mkdir x$i; done`, ErrAltered,
			`"extra", "src/.gitattributes", "src/deep/empty", "src/extra", "src/second", "x1", "x2", "x3", "x4", "x5", and 1 more, which the commit does not have`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			outside := gittest.TempDir(t)
			write(t, filepath.Join(outside, "deep", "b"), "two\n")

			fifo := filepath.Join(t.TempDir(), "pipe")
			opened := pipe(t, fifo)

			filter := strings.NewReplacer("$OUTSIDE", outside, "$PIPE", fifo, "$OBJECT", object).Replace(test.filter)
			repo.Git("config", "--global", "filter.changing.smudge", "{ "+filter+"; } >&2; cat")

			// The last case removes this.
			defer func() { must(t, os.RemoveAll(object), os.Link(kept, object)) }()

			gittest.AssertUnchanged(t, outside, func() {
				assertSays(t, refused(t, source, tested, test.want), test.names)
			})

			if opened.Load() {
				t.Error("something read the pipe, and would wait for ever without this test")
			}
		})
	}
}

// This filter acts when git closes its input, after the index is in place.
func TestFilterThatActsLast(t *testing.T) {
	t.Parallel()

	repo, commit := convertible(t)
	fifo := filepath.Join(t.TempDir(), "pipe")
	opened := pipe(t, fifo)

	repo.Git("config", "filter.process.process", processFilter(t)+"; ln -f '"+fifo+"' .git/index")

	source := sourceOf(t, repo)
	assertSays(t, refused(t, source, exact(t, source, commit), ErrAltered), `".git/index"`)

	if opened.Load() {
		t.Error("git read the pipe, and would wait for ever without this test")
	}
}

// Every case but the first three is refused. Git would wait for a pipe, or write
// through a link.
func TestLookAtGitFolder(t *testing.T) {
	t.Parallel()

	const hash = "1111111111111111111111111111111111111111"

	type look struct {
		disturb func(root string) error
		names   string
	}

	put := func(name, content string) func(string) error {
		return func(root string) error {
			path := filepath.Join(root, ".git", name)

			return errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600))
		}
	}

	cases := map[string]look{
		"nothing":                {func(string) error { return nil }, ""},
		"file of a tool":         {put("lfs/objects/ab/file", "content"), ""},
		"hook of a tool":         {put("hooks/post-commit", "exit"), ""},
		"HEAD moved":             {put("HEAD", strings.Repeat("2", 40)+"\n"), `".git/HEAD"`},
		"configuration changed":  {put("config", "[core]\n\tfilemode = fals\n"), `".git/config"`},
		"configuration grew":     {put("config", "[core]\n\tfilemode = true\n["), `".git/config"`},
		"second configuration":   {put("config.worktree", ""), `".git/config.worktree"`},
		"history is cut":         {put("shallow", hash+"\n"), `".git/shallow"`},
		"other borrowed objects": {put("objects/info/alternates", "/objects\n/more\n"), `".git/objects/info/alternates"`},
		"attributes appear":      {put("info/attributes", ""), `".git/info/attributes"`},
		"common folder appears":  {put("commondir", "."), `".git/commondir"`},
		"file for a folder": {func(root string) error {
			return errors.Join(os.Remove(root+"/.git/config"), os.Mkdir(root+"/.git/config", 0o700))
		}, `".git/config"`},
		"too many entries": {func(root string) error {
			return errors.Join(put("1/a", "")(root), put("1/b", "")(root), put("1/c", "")(root), put("1/d", "")(root), put("1/e", "")(root))
		}, "more than 14 entries"},
		"too many folders inside": {put("1/2/3/4/5", ""), "more than 4 folders"},
	}

	for _, name := range []string{"config", "HEAD", "objects/info/alternates"} {
		cases["no "+name] = look{func(root string) error { return os.Remove(filepath.Join(root, ".git", name)) }, `".git/` + name + `"`}
	}

	// replace puts something else in the place of a file or folder.
	replace := func(name string, with func(path string) error) look {
		return look{func(root string) error {
			path := filepath.Join(root, ".git", name)

			return errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.RemoveAll(path), with(path))
		}, `".git/` + name + `"`}
	}

	for _, name := range []string{
		"packed-refs", "info/exclude", "objects/info/commit-graph", "objects/info/commit-graphs/commit-graph-chain", "index",
		"objects/pack/multi-pack-index", "objects/pack/pack-1.idx", hash, "refs/" + hash, "objects/info/alternates", "config",
	} {
		cases["pipe at "+name] = replace(name, func(path string) error { return syscall.Mkfifo(path, 0o600) })
	}

	for _, name := range []string{
		"objects", "objects/pack", "objects/info", "refs/heads", "refs/tags", "logs", "objects/00", "objects/ff", "hooks",
		"refs/heads/feature", "packed-refs", "index", "info", "config",
	} {
		cases["link at "+name] = replace(name, func(path string) error { return os.Symlink(filepath.Join(path, "..", "..", "elsewhere"), path) })
	}

	// An ordinary user cannot make a socket this way on macOS.
	if err := syscall.Mknod(filepath.Join(t.TempDir(), "socket"), syscall.S_IFSOCK|0o600, 0); err == nil {
		cases["socket at info/socket"] = replace("info/socket", func(path string) error { return syscall.Mknod(path, syscall.S_IFSOCK|0o600, 0) })
	} else if !errors.Is(err, syscall.EPERM) {
		t.Error(err)
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := gittest.TempDir(t)
			own := map[string][]byte{
				".git/HEAD": []byte(hash + "\n"), ".git/config": []byte("[core]\n\tfilemode = true\n"), ".git/objects/info/alternates": []byte("/objects\n"),
			}

			for path, content := range own {
				write(t, filepath.Join(root, path), string(content))
			}

			for _, folder := range []string{"objects/pack", "refs/heads", "refs/tags"} {
				must(t, os.MkdirAll(filepath.Join(root, ".git", folder), 0o700))
			}

			must(t, test.disturb(root))

			top, err := os.OpenRoot(root)
			must(t, err)

			defer func() { _ = top.Close() }()

			err = confirmPlain(t.Context(), top, 14, 4)
			if err == nil {
				err = (&observation{files: own}).confirmOwn(top)
			}

			if test.names == "" {
				must(t, err)

				return
			}

			if !errors.Is(err, ErrAltered) {
				t.Fatalf("error = %v, want %v", err, ErrAltered)
			}

			assertSays(t, err, test.names)
		})
	}
}

func TestGitFolderCannotBeRead(t *testing.T) {
	t.Parallel()

	root := gittest.TempDir(t)
	closed := filepath.Join(root, ".git", "closed")
	write(t, filepath.Join(closed, "file"), "")
	must(t, chmod(closed, 0))
	t.Cleanup(func() { must(t, chmod(closed, 0o700)) })

	if ignoresPermissions(t) {
		t.Skip("this user can open every folder")
	}

	top, err := os.OpenRoot(root)
	must(t, err)

	defer func() { _ = top.Close() }()

	// In the second case womm can list the folder and look at nothing in it.
	for name, mode := range map[string]fs.FileMode{`".git/closed"`: 0, `".git/closed/file"`: 0o400} {
		must(t, chmod(closed, mode))

		err = confirmPlain(t.Context(), top, maxEntries, maxDepth)
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("error = %v, want %v", err, fs.ErrPermission)
		}

		assertSays(t, err, name, "Try again")
	}
}

func TestLookThroughGitFolderEnds(t *testing.T) {
	t.Parallel()

	root := gittest.TempDir(t)
	for _, name := range []string{"a", "b", "c"} {
		write(t, filepath.Join(root, ".git", name), "")
	}

	must(t, os.Mkdir(root+"/.git/folder", 0o700))
	pipe(t, filepath.Join(root, "pipe"))

	top, err := os.OpenRoot(root)
	must(t, err)

	defer func() { _ = top.Close() }()

	if lookErr := confirmPlain(t.Context(), top, 3, 4); !errors.Is(lookErr, ErrAltered) {
		t.Errorf("error = %v, want %v for one file too many", lookErr, ErrAltered)
	}

	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)

	if lookErr := confirmPlain(ctx, top, 4, 4); !errors.Is(lookErr, cause) {
		t.Errorf("error = %v, want the cause", lookErr)
	}

	// Another program can put something else where a folder was a moment ago.
	must(t, os.Symlink("../other", root+"/link"), os.Mkdir(root+"/other", 0o700))

	for _, now := range []string{"pipe", "link"} {
		looks := 0
		swapping := &watchedContext{t.Context(), func() {
			looks++
			if looks == 2 {
				must(t, os.Remove(root+"/.git/folder"), os.Rename(filepath.Join(root, now), root+"/.git/folder"))
			}
		}}

		if lookErr := confirmPlain(swapping, top, 4, 4); !errors.Is(lookErr, ErrAltered) || looks != 2 {
			t.Errorf("%s instead of a folder: error = %v after %d looks, want %v", now, lookErr, looks, ErrAltered)
		}

		must(t, os.Remove(root+"/.git/folder"), os.Mkdir(root+"/.git/folder", 0o700))
	}

	must(t, os.RemoveAll(filepath.Join(root, ".git")))
	write(t, filepath.Join(root, ".git"), "")

	if lookErr := confirmPlain(t.Context(), top, 4, 4); !errors.Is(lookErr, ErrAltered) {
		t.Errorf("error = %v, want %v for a file", lookErr, ErrAltered)
	}
}

// watchedContext does something each time that somebody asks whether it has ended.
type watchedContext struct {
	context.Context //nolint:containedctx // It is a context.
	asked           func()
}

func (c *watchedContext) Err() error {
	c.asked()

	return c.Context.Err()
}

// Git checks such a commit out without a word.
func TestCommitWithMalformedFolder(t *testing.T) { //nolint:tparallel // The cases share a project.
	t.Parallel()

	repo := gittest.New(t)
	source := sourceOf(t, repo)
	file := repo.GitInput([]byte("content"), "hash-object", "-w", "--stdin")
	folder := repo.GitInput([]byte("100644 blob "+file+"\tfile\n"), "mktree")

	for name, entries := range map[string][]string{ //nolint:paralleltest // The cases share a project.
		"wrong order":  {"100644 b", "100644 a"},
		"file twice":   {"100644 a", "100644 a"},
		"folder twice": {"40000 folder", "40000 folder"},
	} {
		t.Run(name, func(t *testing.T) {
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

// A copy that is there already stays if the snapshot is wrong, and else makes room.
func TestSnapshotThatDisagrees(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	right := exact(t, source, plain.commit)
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

		if _, err := Create(t.Context(), source, snapshot.Snapshot{}); !errors.Is(err, snapshot.ErrNotFullHash) {
			t.Errorf("error = %v, want ErrNotFullHash", err)
		}
	})

	write(t, filepath.Join(made.Path(), "left behind"), "")

	made = created(t, source, repo.Git("rev-parse", "HEAD~1"))
	assertHolds(t, made.Path(), ".git", "a")
	must(t, made.Remove(t.Context()))
	assertNothingLeft(t, source)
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
	name := strings.Repeat("d", 50) + "/"
	path := strings.Repeat(name, (limit-20)/len(name)) + "file"
	repo.GitInput([]byte("commit refs/heads/deep\ncommitter A <a@example.invalid> 1 +0000\ndata 0\nM 100644 inline "+path+"\ndata 7\ncontent\n"), "fast-import", "--quiet")

	source := sourceOf(t, repo)
	made := created(t, source, repo.Git("rev-parse", "deep"))
	must(t, made.Remove(t.Context()))
}

func TestCancelledBeforeCheckout(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	tested := exact(t, source, plain.commit)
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

// The context has not ended here, as with a second signal that comes at once.
func TestGitStoppedDuringCheckout(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	stop := make(chan struct{})
	source := sourceWith(t, repo, t.TempDir(), repo.Environ(), git.StopNow(stop))
	tested := exact(t, source, plain.commit)

	folder, err := Claim(t.Context(), source.Storage)
	must(t, err)
	folder.at("repository made", func() { close(stop) })

	err = source.fill(t.Context(), tested.Commit, nil, &conversion{}, folder)
	if !errors.Is(err, git.ErrStopped) || errors.Is(err, ErrCheckout) {
		t.Errorf("error = %v, want %v alone", err, git.ErrStopped)
	}

	must(t, folder.Remove(t.Context()))
	_ = refused(t, source, tested, git.ErrStopped)
}

// Callers look for these two errors, whatever else is wrong.
func TestStopIsNotReplaced(t *testing.T) {
	t.Parallel()

	cause := errors.New("interrupted by the test")
	ended, cancel := context.WithCancelCause(t.Context())
	cancel(cause)

	repo := sample(t)
	source := sourceOf(t, repo)
	folder := newCopy(t.TempDir())

	if err := stopped(ended, errors.Join(git.ErrStopped, git.ErrStillRunning)); !errors.Is(err, git.ErrStillRunning) || !errors.Is(err, git.ErrStopped) {
		t.Errorf("stopped = %v, want both", err)
	}

	unfinished := claimed(t)
	if err := unfinished.discard(ended, git.ErrStillRunning); !errors.Is(err, git.ErrStillRunning) {
		t.Errorf("discard = %v, want %v", err, git.ErrStillRunning)
	}

	if _, err := os.Lstat(unfinished.Path()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the unfinished copy is still there: %v", err)
	}

	for _, want := range []error{git.ErrStopped, git.ErrStillRunning} {
		given := fmt.Errorf("git: %w", want)

		// The project has no such commit, which would be the error otherwise.
		if err := source.explain(t.Context(), strings.Repeat("1", len(plain.commit)), given); !errors.Is(err, want) {
			t.Errorf("explain = %v, want %v", err, want)
		}

		if err := folder.cannotMake(given); !errors.Is(err, want) || strings.Contains(err.Error(), "disk") {
			t.Errorf("cannotMake = %v, want %v and nothing about the disk", err, want)
		}

		if err := stopped(ended, given); !errors.Is(err, want) || !errors.Is(err, cause) {
			t.Errorf("stopped = %v, want %v and the cause", err, want)
		}
	}

	assertSays(t, stopped(ended, git.ErrStillRunning), git.ErrStillRunning.Error())
}

func assertStopped(t *testing.T, err error) {
	t.Helper()

	if !errors.Is(err, git.ErrStopped) {
		t.Errorf("error = %v, want %v too", err, git.ErrStopped)
	}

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
	repo.Git("config", "--global", "filter.broken.smudge", fmt.Sprintf("mv '%s' '%[1]s.moved' && ln -s nowhere '%[1]s'; echo the reason >&2; exit 1", copies))
	repo.Git("config", "--global", "filter.broken.required", "true")

	_, err = Create(t.Context(), source, exact(t, source, head))
	if !errors.Is(err, ErrCheckout) || !errors.Is(err, ErrLinkedFolder) {
		t.Errorf("error = %v, want both ErrCheckout and ErrLinkedFolder", err)
	}

	assertSays(t, err, "the reason")

	if _, ok := errors.AsType[*git.CommandError](err); !ok {
		t.Errorf("error = %v, want git's own error in it", err)
	}
}

func TestKilledDuringCheckout(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	head := plain.commit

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

	if want := []string{"repository made", "checked out", "content compared"}; !slices.Equal(steps, want) {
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
		"nothing":           {func(string) error { return nil }, abilities{true, true}, nil, nil},
		"folder gone":       {func(root string) error { return os.RemoveAll(root + "/folder") }, abilities{true, true}, ErrIncomplete, []string{`"folder"`}},
		"program is a file": {func(root string) error { return chmod(root+"/run.sh", 0o600) }, abilities{true, true}, ErrAltered, []string{`"run.sh"`}},
		"file is a program": {func(root string) error { return chmod(root+"/a", 0o700) }, abilities{true, true}, ErrAltered, []string{`"a"`}},
		"file is a link": {func(root string) error {
			return errors.Join(os.Remove(root+"/run.sh"), os.Symlink("a", root+"/run.sh"))
		}, abilities{true, true}, ErrAltered, []string{`"run.sh"`}},
		"link is a file": {func(root string) error {
			return errors.Join(os.Remove(root+"/link"), os.WriteFile(root+"/link", nil, 0o600))
		}, abilities{true, true}, ErrAltered, []string{`"link"`}},
		"folder is a link": {func(root string) error {
			return errors.Join(os.Rename(root+"/folder", root+"/moved"), os.Symlink("moved", root+"/folder"))
		}, abilities{true, true}, ErrAltered, []string{`"folder"`}},
		"deep folder is a link": {func(root string) error {
			return errors.Join(os.Rename(root+"/folder/deep", root+"/moved"), os.Symlink("../moved", root+"/folder/deep"))
		}, abilities{true, true}, ErrAltered, []string{`"folder/deep"`}},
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
			write(t, filepath.Join(root, "folder", "deep", "c"), "")
			write(t, filepath.Join(root, "run.sh"), "")
			must(t, chmod(root+"/run.sh", 0o700), os.Mkdir(root+"/.git", 0o700), os.Mkdir(root+"/module", 0o700), os.Symlink("nowhere", root+"/link"), test.disturb(root))

			top, err := os.OpenRoot(root)
			must(t, err)

			defer func() { _ = top.Close() }()

			entries := []git.TreeEntry{
				{Mode: "100644", Path: "a"},
				{Mode: "100644", Path: "folder/b"},
				{Mode: "120000", Path: "link"},
				{Mode: "160000", Path: "module"},
				{Mode: "100644", Path: "folder/deep/c"},
				{Mode: "100755", Path: "run.sh"},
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
