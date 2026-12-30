package cleancopy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func assertGitChanges(t *testing.T, made *Copy, want ...Change) {
	t.Helper()

	got, err := made.GitChanges(t.Context())
	must(t, err)

	if !slices.Equal(got, want) {
		t.Errorf("GitChanges = %#v, want %#v", got, want)
	}
}

// withSubmodule is a copy of a repository that hides changes of its submodule.
func withSubmodule(t *testing.T) *Copy {
	t.Helper()

	repo := sample(t)
	repo.Write(".gitmodules", "[submodule \"module\"]\n\tpath = module\n\turl = ./module\n\tignore = all\n")
	repo.Write("empty", "")
	repo.Git("add", "--all")
	repo.Git("update-index", "--add", "--cacheinfo", "160000,"+repo.Git("rev-parse", "HEAD")+",module")
	repo.Git("commit", "--quiet", "--message", "submodule")

	return created(t, sourceOf(t, repo), repo.Git("rev-parse", "HEAD"))
}

func TestGitChanges(t *testing.T) {
	t.Parallel()

	made := withSubmodule(t)
	repo := inCopy(t, made)
	head, blob := repo.Git("rev-parse", "HEAD"), repo.Git("rev-parse", "HEAD:a")
	in := func(name string) string { return filepath.Join(made.Path(), name) }
	inGit := func(name string) string { return filepath.Join(made.Path(), ".git", name) }

	commands := func(commands ...string) func() {
		return func() {
			for _, command := range commands {
				repo.Git(strings.Fields(command)...)
			}
		}
	}
	writes := func(name, content string) func() {
		return func() { write(t, inGit(name), content) }
	}
	listed := func(folder string, kind ChangeKind, names ...string) []Change {
		var changes []Change
		for _, name := range names {
			changes = append(changes, Change{Path: folder + name, Kind: kind})
		}

		return changes
	}
	added := func(names ...string) []Change { return listed(".git/", Added, names...) }
	index := func(names ...string) []Change { return listed("", OtherIndexEntry, names...) }
	now := func(name, kind string) []Change {
		return []Change{{Path: ".git/" + name, Kind: OtherKind, Detail: kind}}
	}

	for name, test := range map[string]struct {
		act  func()
		want []Change
	}{
		// A reviewer found these two.
		"changed file staged and put back": {func() {
			write(t, in("a"), "good\n")
			repo.Git("add", "a")
			write(t, in("a"), "one\n")
		}, index("a")},
		"tag": {commands("tag v1"), added("refs/tags/v1")},

		"mode in the index":      {commands("update-index --chmod=+x a"), index("a")},
		"removed from the index": {commands("rm --quiet --cached a"), index("a")},
		"new in the index":       {commands("update-index --add --cacheinfo 100644," + blob + ",new"), index("new")},
		"only the intent to add": {commands("rm --quiet --cached empty", "add --intent-to-add empty"), index("empty")},
		"submodule in the index": {commands("update-index --cacheinfo 160000," + strings.Repeat("1", len(head)) + ",module"), index("module")},
		"no index":               {func() { must(t, os.Remove(inGit("index"))) }, index(".gitmodules", "a", "empty", "link", "module", "run.sh", "src/deep/b")},
		"assumed unchanged":      {commands("update-index --assume-unchanged a"), listed("", IndexMark, "a")},
		"skipped":                {commands("update-index --skip-worktree run.sh"), listed("", IndexMark, "run.sh")},
		"conflict": {func() {
			repo.GitInput([]byte("0 "+strings.Repeat("0", len(blob))+"\ta\n100644 "+blob+" 1\ta\n100644 "+blob+" 2\ta\n"), "update-index", "--index-info")
		}, index("a")},

		"HEAD on a branch":  {commands("symbolic-ref HEAD refs/heads/main"), listed(".git/", OtherCommit, "HEAD")},
		"branch":            {commands("branch side"), added("refs/heads/side")},
		"branch in folders": {commands("branch b/c/d"), added("refs/heads/b/c/d")},
		"stash": {func() {
			write(t, in("a"), "good\n")
			repo.Git("stash", "--quiet")
		}, added("ORIG_HEAD", "refs/stash")},
		"replaced object":             {commands("replace HEAD:a HEAD:run.sh"), added("refs/replace/" + blob)},
		"note":                        {commands("notes add -m note"), added("refs/notes/commits")},
		"packed":                      {commands("tag -a -m tag v1", "tag v2", "pack-refs --all --prune"), added("refs/tags/v1", "refs/tags/v2")},
		"packed and not":              {commands("tag v1", "pack-refs --all --no-prune", "tag v2"), added("refs/tags/v1", "refs/tags/v2")},
		"packed references by hand":   {writes("packed-refs", "nonsense\n"), added("packed-refs")},
		"symbolic reference":          {commands("symbolic-ref refs/remotes/origin/HEAD refs/remotes/origin/main"), added("refs/remotes/origin/HEAD")},
		"reference beside the others": {commands("update-ref ORIG_HEAD HEAD"), added("ORIG_HEAD")},
		"reference by hand":           {writes("mine", head+"\n"), added("mine")},
		"moved and back":              {commands("checkout --quiet --detach HEAD~1", "checkout --quiet --detach "+head), listed(".git/", OtherContent, "logs/HEAD")},

		"only the way to the commit": {writes("logs/HEAD", head+" "+strings.Repeat("0", len(head))+" A <a@example.invalid> 1 +0000\n"), listed(".git/", OtherContent, "logs/HEAD")},

		"setting":                 {commands("config core.abbrev 40"), listed(".git/", OtherContent, "config")},
		"setting of the worktree": {writes("config.worktree", "[core]\n\tabbrev = 40\n"), added("config.worktree")},
		"no settings":             {func() { must(t, os.Remove(inGit("config"))) }, listed(".git/", Missing, "config")},
		"attributes":              {writes("info/attributes", "a -diff\n"), added("info/attributes")},
		"excluded":                {writes("info/exclude", "new\n"), added("info/exclude")},
		"grafts":                  {writes("info/grafts", head+"\n"), added("info/grafts")},
		"sparse":                  {writes("info/sparse-checkout", "a\n"), added("info/sparse-checkout")},
		"hook":                    {writes("hooks/post-checkout", "exit\n"), added("hooks")},
		"shallow":                 {writes("shallow", head+"\n"), added("shallow")},
		"other objects":           {writes("objects/info/alternates", "/elsewhere\n"), listed(".git/", OtherContent, "objects/info/alternates")},
		"other common folder":     {writes("commondir", "../elsewhere\n"), added("commondir")},
		"worktree":                {commands("worktree add --quiet --detach " + filepath.Join(gittest.TempDir(t), "worktree")), added("worktrees")},
		"submodule's repository":  {writes("modules/module/HEAD", head+"\n"), added("modules")},
		"rebase":                  {func() { must(t, os.Mkdir(inGit("rebase-merge"), 0o700)) }, added("rebase-merge")},
		"lock":                    {writes("index.lock", ""), added("index.lock")},

		"pipe for the index": {func() {
			must(t, os.Remove(inGit("index")), syscall.Mkfifo(inGit("index"), 0o600))
		}, now("index", "a named pipe")},
		"link for the objects": {func() {
			must(t, os.RemoveAll(inGit("objects/pack")), os.Symlink("../../src", inGit("objects/pack")))
		}, now("objects/pack", "a link")},
		"link for the references": {func() {
			must(t, os.RemoveAll(inGit("refs")), os.Symlink("../src", inGit("refs")))
		}, now("refs", "a link")},
		"no repository": {func() { must(t, os.RemoveAll(inGit(""))) }, listed("", Missing, ".git")},
	} {
		aside := filepath.Join(gittest.TempDir(t), "aside")
		must(t, os.CopyFS(aside, os.DirFS(inGit(""))))

		test.act()
		gittest.AssertUnchanged(t, made.Path(), func() { assertGitChanges(t, made, test.want...) })

		// Making a copy for each case would take long.
		must(t, os.RemoveAll(inGit("")), os.Rename(aside, inGit("")))
		assertGitChanges(t, made)
		assertVerifies(t, made)

		if t.Failed() {
			t.Fatalf("the case was %q", name)
		}
	}
}

// These come one after the other, so each also has what those before it left.
func TestGitChangesAfterHarmlessCommands(t *testing.T) {
	t.Parallel()

	made := withSubmodule(t)
	repo := inCopy(t, made)

	// The log of HEAD has the date of the tests, and git takes out what is old.
	repo.Git("config", "--global", "gc.reflogExpire", "never")
	repo.Git("config", "--global", "gc.reflogExpireUnreachable", "never")

	for _, command := range []string{
		"status", "update-index -q --refresh", "update-index -q --really-refresh", "diff", "diff HEAD~1", "diff --cached", "diff --stat HEAD",
		"log --oneline", "log -g", "show HEAD:a", "show --stat", "describe --always --dirty", "rev-parse --short HEAD", "rev-list --count HEAD",
		"ls-files --stage", "ls-files --others --exclude-standard", "ls-tree -r HEAD", "cat-file -p HEAD", "grep one", "blame a", "shortlog -s HEAD",
		"branch --list", "tag --list", "for-each-ref", "stash list", "notes list", "worktree list", "worktree prune", "remote -v", "reflog", "submodule status",
		"config --list", "config --get core.bare", "var GIT_AUTHOR_IDENT", "version", "check-attr --all a",
		"archive --output=" + os.DevNull + " HEAD", "fsck", "count-objects -v", "name-rev HEAD", "merge-base HEAD HEAD~1", "write-tree", "stash create",
		"hash-object -w run.sh", "checkout -- a", "checkout HEAD -- a", "add --all", "add --renormalize a", "read-tree HEAD", "clean --force -d",
		"update-index --split-index", "update-index --index-version 4", "update-index --force-untracked-cache", "status --short", "update-index --no-split-index",
		"gc", "gc --prune=now", "gc --auto", "pack-refs --all", "repack -a -d", "prune", "prune-packed", "update-server-info", "rerere gc", "commit-graph write --reachable",
		"multi-pack-index write", "maintenance run", "tag v1", "tag --delete v1", "branch side", "branch --delete --force side", "gc", "status",
	} {
		if strings.HasSuffix(command, "refresh") {
			repo.MakeIndexStale("a")
		}

		repo.Git(strings.Fields(command)...)

		if command == "tag v1" || command == "branch side" {
			continue // The next command undoes it.
		}

		if command == "maintenance run" {
			repo.Git("-c", "gc.reflogExpire=now", "gc")
		}

		assertGitChanges(t, made)

		if t.Failed() {
			t.Fatalf("the command was git %s", command)
		}
	}

	// A gc that fails or runs in the background leaves the first two, and Git LFS the last.
	for _, name := range []string{"gc.log", "gc.pid", "lfs/tmp/file"} {
		write(t, filepath.Join(made.Path(), ".git", name), "text\n")
	}

	assertGitChanges(t, made)
}

// With this setting git marks each file itself that it writes.
func TestGitChangesUnderIgnoreStat(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Git("config", "--global", "core.ignoreStat", "true")

	made := created(t, sourceOf(t, repo), plain.commit)
	assertGit(t, inCopy(t, made), "h a", "ls-files", "-v", "a")
	assertGitChanges(t, made)

	inCopy(t, made).Git("update-index", "--skip-worktree", "a")
	assertGitChanges(t, made, Change{Path: "a", Kind: IndexMark})
}

// womm lists the copy files there itself.
func TestKeepExclude(t *testing.T) {
	t.Parallel()

	made := created(t, sourceOf(t, sample(t)), plain.commit)
	exclude := filepath.Join(made.Path(), excludeFile)

	must(t, made.KeepExclude(t.Context()))
	assertGitChanges(t, made)

	write(t, exclude, "/secret\n")
	assertGitChanges(t, made, Change{Path: excludeFile, Kind: Added})

	must(t, made.KeepExclude(t.Context()))
	assertGitChanges(t, made)

	write(t, exclude, "/other\n")
	assertGitChanges(t, made, Change{Path: excludeFile, Kind: OtherContent})

	must(t, os.Remove(exclude))
	assertGitChanges(t, made, Change{Path: excludeFile, Kind: Missing})

	must(t, made.KeepExclude(t.Context()))
	assertGitChanges(t, made)

	must(t, os.Mkdir(exclude, 0o700))

	if err := made.KeepExclude(t.Context()); !errors.Is(err, errNotRegular) {
		t.Errorf("KeepExclude = %v for a folder", err)
	}
}

func TestGitChangesOfACopyThatIsGone(t *testing.T) {
	t.Parallel()

	claimed := prepared(t)
	if _, err := claimed.GitChanges(t.Context()); !errors.Is(err, errNoCopy) {
		t.Errorf("GitChanges = %v for a copy that Create did not make", err)
	}

	if err := claimed.KeepExclude(t.Context()); !errors.Is(err, errNoCopy) {
		t.Errorf("KeepExclude = %v for a copy that Create did not make", err)
	}

	made := created(t, sourceOf(t, sample(t)), plain.commit)
	must(t, os.Rename(made.Path(), made.Path()+"-moved"))
	assertGitChanges(t, made, Change{Kind: RemovedOrReplaced})
}

// An index that git cannot read is no answer, and neither is a folder that changes.
func TestGitChangesCannotFindOut(t *testing.T) {
	t.Parallel()

	made := created(t, sourceOf(t, sample(t)), plain.commit)

	made.at("git's files compared", func() { must(t, os.RemoveAll(filepath.Join(made.Path(), ".git"))) })

	_, err := made.GitChanges(t.Context())
	assertSays(t, err, "changed at that moment")

	made = created(t, sourceOf(t, sample(t)), plain.commit)
	write(t, filepath.Join(made.Path(), ".git", "index"), "nonsense")

	changes, err := made.GitChanges(t.Context())
	assertSays(t, err, "could not compare git's index")

	if changes != nil {
		t.Errorf("GitChanges = %#v besides its error", changes)
	}
}

func TestGitChangesStops(t *testing.T) {
	t.Parallel()

	cause := errors.New("the reason")
	made := created(t, sourceOf(t, sample(t)), plain.commit)

	// It is stopped before, while it reads, and when only git is still to come.
	for _, point := range []string{"copy looked at", "files read", "git's files compared", "git's files listed"} {
		ctx, stop := context.WithCancelCause(t.Context())
		made.at(point, func() { stop(cause) })

		changes, err := made.GitChanges(ctx)
		if changes != nil || !errors.Is(err, cause) {
			t.Errorf("GitChanges = %#v, %v after a stop at %q", changes, err, point)
		}

		assertSays(t, err, "was stopped while")
	}

	assertGitChanges(t, made)
}

func TestWordsOfGitChanges(t *testing.T) {
	t.Parallel()

	got := Lines([]Change{{Path: ".git/refs/tags/v1", Kind: "added"}, {Path: "a", Kind: "other_index_entry"}, {Path: "b", Kind: "index_mark"}})
	want := []string{
		`".git/refs/tags/v1" was added, and git can give other answers because of it`,
		`"a" is not in git's index as it is in the commit`,
		`"b" is marked in git's index, so that git does not look at the file`,
	}

	if !slices.Equal(got, want) {
		t.Errorf("Lines = %q, want %q", got, want)
	}
}
