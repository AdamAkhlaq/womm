package cleancopy

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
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

func copied(t *testing.T) *Copy {
	t.Helper()

	repo := sample(t) // This sets the commit.

	return created(t, sourceOf(t, repo), plain.commit)
}

// withSubmodule is a copy of a repository that hides changes of its submodule.
func withSubmodule(t *testing.T) *Copy {
	t.Helper()

	repo := sample(t)
	repo.Write(".gitmodules", "[submodule \"module\"]\n\tpath = module\n\turl = ./module\n\tignore = all\n")
	repo.Write("empty", "")
	repo.Git("add", "--all")
	// Its commit is stored in another repository.
	repo.Git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", len(plain.commit))+",module")
	repo.Git("commit", "--quiet", "--message", "submodule")

	made := created(t, sourceOf(t, repo), repo.Git("rev-parse", "HEAD"))
	assertHolds(t, made.Path()+"/module")

	if got := made.written["module"]; got != (state{mode: fs.ModeDir}) {
		t.Errorf("the submodule is recorded as %v, want a folder", got)
	}

	return made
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
		"new by hand": {func() {
			repo.GitInput([]byte("100644 "+blob+"\tb\n120000 "+blob+"\tsrc/deep/c\n"), "update-index", "--index-info")
		}, index("b", "src/deep/c")},
		"intent to add a new path": {func() {
			write(t, in("new"), "good\n")
			repo.Git("add", "--intent-to-add", "new")
			must(t, os.Remove(in("new")))
		}, index("new")},
		"intent to add a new and empty path": {func() {
			write(t, in("new"), "")
			repo.Git("add", "--intent-to-add", "new")
			must(t, os.Remove(in("new")))
		}, index("new")},
		"intent to add a removed path": {commands("rm --quiet --cached a src/deep/b", "add --intent-to-add a src/deep/b"), index("a", "src/deep/b")},
		"marked and new":               {commands("update-index --add --cacheinfo 100644,"+blob+",new", "update-index --skip-worktree new"), index("new")},
		"only the intent to add":       {commands("rm --quiet --cached empty", "add --intent-to-add empty"), index("empty")},
		"submodule in the index":       {commands("update-index --cacheinfo 160000," + strings.Repeat("2", len(head)) + ",module"), index("module")},
		"no submodule in the index":    {commands("rm --quiet --cached module"), index("module")},
		"intent to add, and marked":    {commands("rm --quiet --cached empty", "add --intent-to-add empty", "update-index --assume-unchanged empty"), index("empty")},
		"no index":                     {func() { must(t, os.Remove(inGit("index"))) }, index(".gitmodules", "a", "empty", "link", "module", "run.sh", "src/deep/b")},
		"assumed unchanged":            {commands("update-index --assume-unchanged a"), listed("", IndexMark, "a")},
		"skipped":                      {commands("update-index --skip-worktree run.sh"), listed("", IndexMark, "run.sh")},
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
		"reference of Git LFS":        {commands("update-ref lfs/x HEAD~1"), added("lfs/x")},
		"reference as its folder":     {commands("update-ref lfs HEAD~1"), added("lfs")},
		"reference with the objects":  {commands("update-ref objects/x HEAD", "update-ref objects/pack/pack-x.pack HEAD"), added("objects/pack/pack-x.pack", "objects/x")},
		"reference as the list":       {commands("update-ref info/refs HEAD~1"), added("info/refs")},
		"references of gc":            {commands("update-ref gc.log HEAD~1", "update-ref gc.pid HEAD~1"), added("gc.log", "gc.pid")},
		"reference as the index":      {writes("sharedindex.1", head+"\n"), added("sharedindex.1")},
		"reference as packed ones":    {commands("update-ref packed-refs HEAD~1"), added("packed-refs")},
		"reference as a log":          {commands("update-ref logs/x HEAD~1"), added("logs/x")},
		"reference as a list of git's": {
			commands("update-ref objects/info/commit-graphs/commit-graph-chain HEAD~1", "update-ref objects/pack/multi-pack-index.d/multi-pack-index-chain HEAD~1"),
			added("objects/info/commit-graphs/commit-graph-chain", "objects/pack/multi-pack-index.d/multi-pack-index-chain"),
		},
		"symbolic reference to none": {writes("lfs/HEAD", "ref: refs/heads/x\n"), added("lfs/HEAD")},
		"link to a reference": {func() {
			must(t, os.Mkdir(inGit("lfs"), 0o700), os.Symlink("../HEAD", inGit("lfs/x")))
		}, now("lfs/x", "a link")},

		"moved and back": {commands("checkout --quiet --detach HEAD~1", "checkout --quiet --detach "+head), listed(".git/", OtherContent, "logs/HEAD")},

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

		// Making a copy for each case would take long. What this left behind would show
		// in the next case.
		must(t, os.RemoveAll(inGit("")), os.Rename(aside, inGit("")))
		assertVerifies(t, made)

		if t.Failed() {
			t.Fatalf("the case was %q", name)
		}
	}

	assertGitChanges(t, made)
}

// These come one after the other, so each also has what those before it left.
func TestGitChangesAfterHarmlessCommands(t *testing.T) {
	t.Parallel()

	made := withSubmodule(t)
	repo := inCopy(t, made)

	// The log of HEAD has the date of the tests, and git takes out what is old.
	repo.Git("config", "--global", "gc.reflogExpire", "never")
	repo.Git("config", "--global", "gc.reflogExpireUnreachable", "never")

	// These do not write, so what one of them left would still show after the last.
	for _, command := range []string{
		"diff --cached", "log --oneline", "log -g", "show HEAD:a", "show --stat", "rev-parse --short HEAD", "rev-list --count HEAD",
		"ls-files --stage", "ls-files --others --exclude-standard", "ls-tree -r HEAD", "cat-file -p HEAD", "grep one", "blame a", "shortlog -s HEAD",
		"branch --list", "tag --list", "for-each-ref", "stash list", "notes list", "worktree list", "remote -v", "reflog", "submodule status",
		"config --list", "config --get core.bare", "var GIT_AUTHOR_IDENT", "version", "check-attr --all a",
		"archive --output=" + os.DevNull + " HEAD", "fsck", "count-objects -v", "name-rev HEAD", "merge-base HEAD HEAD~1",
	} {
		repo.Git(strings.Fields(command)...)
	}

	assertGitChanges(t, made)

	if t.Failed() {
		t.Fatal("this was after the commands that do not write")
	}

	for _, command := range []string{
		"status", "update-index -q --refresh", "update-index -q --really-refresh", "diff", "diff HEAD~1", "diff --stat HEAD",
		"describe --always --dirty", "worktree prune", "write-tree", "stash create",
		"hash-object -w run.sh", "checkout -- a", "checkout HEAD -- a", "add --all", "add --renormalize a", "read-tree HEAD", "clean --force -d",
		"update-index --split-index", "update-index --index-version 4", "update-index --force-untracked-cache", "status --short", "update-index --no-split-index",
		"gc", "gc --prune=now", "gc --auto", "pack-refs --all", "repack -a -d", "prune", "prune-packed", "update-server-info", "rerere gc", "commit-graph write --reachable",
		"multi-pack-index write", "maintenance run", "maintenance run --task=commit-graph --task=loose-objects", "repack -a -d --write-midx", "repack -d --geometric=2",
		"tag v1", "tag --delete v1", "branch side", "branch --delete --force side", "gc", "status",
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

	// Git has two lists of its own files that begin with a hash. It writes the second
	// since 2.47 only.
	repo.GitInput([]byte(repo.Git("rev-parse", "HEAD")+"\n"), "commit-graph", "write", "--stdin-commits", "--split")

	if _, err := os.Lstat(filepath.Join(made.Path(), ".git", "objects", "info", "commit-graphs", "commit-graph-chain")); err != nil {
		t.Error(err)
	}

	folder := filepath.Join(made.Path(), ".git", "objects", "pack", "multi-pack-index.d")
	first, last := strings.Repeat("1", 40), strings.Repeat("2", 40)
	write(t, filepath.Join(folder, "multi-pack-index-chain"), first+"\n"+last+"\n")
	write(t, filepath.Join(folder, "multi-pack-index-"+last+".midx"), "MIDX")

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

// Making a copy for each of these would take long, so they share one. Each leaves
// it as it was, but for the last two.
func TestGitChangesOfOneCopy(t *testing.T) { //nolint:tparallel // They share a copy.
	t.Parallel()

	made := copied(t)

	for _, test := range []struct { //nolint:paralleltest // They share a copy.
		name string
		run  func(t *testing.T, made *Copy)
	}{
		{"stops", gitChangesStops},
		{"references as git reads them", referencesAsGitReadsThem},
		{"unreadable file", gitChangesWithAnUnreadableFile},
		{"exclude file", keepExclude},
		{"cannot find out", gitChangesCannotFindOut},
		{"copy is gone", gitChangesOfACopyThatIsGone},
	} {
		t.Run(test.name, func(t *testing.T) { test.run(t, made) })
	}
}

// womm lists the copy files there itself.
func keepExclude(t *testing.T, made *Copy) {
	t.Helper()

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

	must(t, os.Remove(exclude), made.KeepExclude(t.Context()))
}

func gitChangesOfACopyThatIsGone(t *testing.T, made *Copy) {
	t.Helper()

	claimed := prepared(t)
	if _, err := claimed.GitChanges(t.Context()); !errors.Is(err, errNoCopy) {
		t.Errorf("GitChanges = %v for a copy that Create did not make", err)
	}

	if err := claimed.KeepExclude(t.Context()); !errors.Is(err, errNoCopy) {
		t.Errorf("KeepExclude = %v for a copy that Create did not make", err)
	}

	must(t, os.Rename(made.Path(), made.Path()+"-moved"))
	assertGitChanges(t, made, Change{Kind: RemovedOrReplaced})
}

// An index that git cannot read is no answer, and neither is a folder that changes.
func gitChangesCannotFindOut(t *testing.T, made *Copy) {
	t.Helper()

	index := filepath.Join(made.Path(), ".git", "index")
	restore := setAside(t, index)
	write(t, index, "nonsense")

	changes, err := made.GitChanges(t.Context())
	assertSays(t, err, "could not compare git's index")

	if changes != nil {
		t.Errorf("GitChanges = %#v besides its error", changes)
	}

	restore()
	made.at("git's files compared", func() { must(t, os.RemoveAll(filepath.Join(made.Path(), ".git"))) })

	_, err = made.GitChanges(t.Context())
	assertSays(t, err, "changed at that moment")
}

func gitChangesStops(t *testing.T, made *Copy) {
	t.Helper()

	cause := errors.New("the reason")

	// It is stopped before, while it reads, and when only git is still to come.
	for _, point := range []string{"copy looked at", "files read", "git's files compared", "git's files listed"} {
		ctx, stop := context.WithCancelCause(t.Context())
		made.at(point, func() { stop(cause) })

		changes, err := made.GitChanges(ctx)
		if changes != nil || !errors.Is(err, cause) {
			t.Errorf("GitChanges = %#v, %v after a stop at %q", changes, err, point)
		}

		assertSays(t, err, "was stopped while")

		if point == "git's files listed" && !errors.Is(err, git.ErrStopped) {
			t.Errorf("GitChanges = %v, want %v too", err, git.ErrStopped)
		}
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

// womm has to see a reference wherever git does.
func referencesAsGitReadsThem(t *testing.T, made *Copy) {
	t.Helper()

	repo := inCopy(t, made)
	other := repo.Git("rev-parse", "HEAD~1")

	for content, reported := range map[string]bool{
		other: true, other + "\n": true, other + "\r\n": true, other + "\tmore\n": true, other + " more": true, other + "\x00more": true,
		strings.ToUpper(other): true, "ref: HEAD\n": true, "ref:HEAD": true, "ref:\t\nHEAD \n\n": true, "ref: refs/heads/none\n": true, "ref:": true,
		// Git reads the first in a repository with SHA-256, and the second nowhere.
		strings.Repeat("1", 64): true, other + "1": true,

		"": false, "\n": false, "ref": false, " ref: HEAD\n": false, "\n" + other: false, other[:39]: false, other[:39] + "\n": false, other[:39] + "g": false,
		"error: " + other: false, "12345 host\n": false, "version https://git-lfs.github.com/spec/v1\n": false,
	} {
		write(t, filepath.Join(made.Path(), ".git", "lfs", "x"), content)

		var want []Change
		if reported {
			want = []Change{{Path: ".git/lfs/x", Kind: Added}}
		}

		assertGitChanges(t, made, want...)

		cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "--verify", "--quiet", "lfs/x")
		cmd.Dir, cmd.Env = repo.Dir(), repo.Environ()

		if answer, err := cmd.Output(); err == nil && !reported {
			t.Errorf("git answers %q for %q", answer, content)
		}

		if t.Failed() {
			t.Fatalf("the content was %q", content)
		}
	}

	must(t, os.RemoveAll(filepath.Join(made.Path(), ".git", "lfs")))
}

// Another program can put a file in the place of the one that womm saw, or remove it.
func TestReferenceThatIsReplaced(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	write(t, folder+"/x", "ref: HEAD\n")
	write(t, folder+"/y", "ref: HEAD\n")

	top := topOf(t, folder)
	seen, err := top.Lstat("y")
	must(t, err)

	if found, err := isReference(top, "x", seen); found || !errors.Is(err, ErrAltered) {
		t.Errorf("isReference = %t, %v for another file, want %v", found, err, ErrAltered)
	}

	if found, err := isReference(top, "z", seen); found || err != nil {
		t.Errorf("isReference = %t, %v for a file that is gone", found, err)
	}
}

// A file that womm may not read is no reference to anyone. Root may read it.
func gitChangesWithAnUnreadableFile(t *testing.T, made *Copy) {
	t.Helper()

	name := filepath.Join(made.Path(), ".git", "lfs", "x")
	write(t, name, "text\n")
	must(t, chmod(name, 0))
	assertGitChanges(t, made)
	must(t, os.RemoveAll(filepath.Dir(name)))
}

func TestGitChangesWhenGitIsKilledOrStopped(t *testing.T) {
	t.Parallel()

	program, err := exec.LookPath("git")
	must(t, err)

	repo, folder, stop := sample(t), gittest.TempDir(t), make(chan struct{})
	writeProgram(t, folder+"/git", "#!/bin/sh\n[ ! -e '"+folder+"/kill' ] || kill -9 $$\nexec '"+program+"' \"$@\"\n")

	made := created(t, sourceWith(t, repo, t.TempDir(), append(repo.Environ(), "PATH="+folder+":/usr/bin:/bin"), git.StopNow(stop)), plain.commit)
	assertGitChanges(t, made)

	write(t, folder+"/kill", "")

	if changes, err := made.GitChanges(t.Context()); changes != nil || !errors.Is(err, ErrCrashed) {
		t.Errorf("GitChanges = %#v, %v, want %v", changes, err, ErrCrashed)
	}

	close(stop)

	if changes, err := made.GitChanges(t.Context()); changes != nil || !errors.Is(err, git.ErrStopped) {
		t.Errorf("GitChanges = %#v, %v, want %v", changes, err, git.ErrStopped)
	}
}

// Create fails if it cannot remember what GitChanges needs.
func TestGitVanishesAtTheEnd(t *testing.T) {
	t.Parallel()

	source := sourceOf(t, sample(t))
	entries, err := source.read(t.Context(), exact(t, source, plain.commit))
	must(t, err)

	carried, err := source.conversion(t.Context(), entries)
	must(t, err)

	folder, err := Claim(t.Context(), source.Storage)
	must(t, err)
	folder.at("content compared", func() { must(t, os.RemoveAll(filepath.Join(folder.Path(), ".git"))) })

	assertSays(t, source.fill(t.Context(), plain.commit, entries, carried, folder), "could not make its clean copy", ".git")
}
