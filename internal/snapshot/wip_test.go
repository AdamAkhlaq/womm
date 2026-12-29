package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func takeWorkInProgress(t *testing.T, store *Store, repo *gittest.Repo) Snapshot {
	t.Helper()

	snapshot, err := store.WorkInProgress(t.Context(), repo.Git("rev-parse", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}

	if snapshot.Kind != WorkInProgress || snapshot.Base != "" {
		t.Errorf("WorkInProgress = %+v, want the kind %q and no base", snapshot, WorkInProgress)
	}

	return snapshot
}

// assertHolds compares a snapshot with what git adds in another copy of the same
// working files.
func assertHolds(t *testing.T, store *Store, snapshot Snapshot, twin *gittest.Repo) {
	t.Helper()

	twin.Git("add", "--all", "--sparse")

	if want := twin.Git("write-tree"); snapshot.Tree != want {
		t.Errorf("the snapshot holds\n%s\nand git add --all gives\n%s",
			gitOutput(t, store, &git.Command{Args: []string{"ls-tree", "-r", snapshot.Tree}}), twin.Git("ls-tree", "-r", want))
	}
}

func inFolder(t *testing.T, repo *gittest.Repo, actions ...func(path string) error) {
	t.Helper()

	for _, action := range actions {
		if err := action(repo.Dir()); err != nil {
			t.Fatal(err)
		}
	}
}

func removing(name string) func(string) error {
	return func(dir string) error { return os.RemoveAll(filepath.Join(dir, name)) }
}

func linking(target, name string) func(string) error {
	return func(dir string) error { return os.Symlink(target, filepath.Join(dir, name)) }
}

const decomposed = "e\u0301.txt"

func commitEverything(repo *gittest.Repo) {
	repo.Write(".git/info/exclude", "*.excluded\n")
	repo.Write(".gitignore", "*.log\n/build/\n")
	repo.Write(".gitattributes", "*.crlf text eol=crlf\n*.up filter=up\n")
	repo.Write("sub/.gitignore", "local\n")

	for _, name := range []string{
		"kept", "modified", "deleted", "renamed", "mode", "to-link", "to-folder", "from-folder/file", "staged", "staged-deletion",
		"unchanged-flag", "skipped-flag", "skipped-gone", "skipped-link", "skipped-folder/file", "both-flags", "a.crlf", "a.up", "sub/deep/file",
	} {
		repo.Write(name, name+"\n")
	}

	repo.Write("tracked.log", "tracked\n")
	repo.Git("add", "--force", "tracked.log")
	repo.Commit("everything")
}

// changeEverything brings the working files into every state that can be had at
// once.
func changeEverything(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	repo.Write("staged", "in the index\n")
	repo.Write("intended", "")
	repo.Write("intended-gone", "")
	repo.Write("staged-gone", "x\n")
	repo.Git("rm", "--quiet", "staged-deletion")
	repo.Git("add", "staged", "staged-gone")
	repo.Git("add", "--intent-to-add", "intended", "intended-gone")
	repo.Git("update-index", "--assume-unchanged", "unchanged-flag")
	repo.Git("update-index", "--assume-unchanged", "both-flags")
	repo.Git("update-index", "--skip-worktree", "skipped-flag", "skipped-gone", "skipped-link", "skipped-folder/file", "both-flags")
	repo.Git("update-index", "--untracked-cache")
	repo.Git("config", "core.untrackedCache", "true")
	repo.Git("config", "filter.up.clean", "tr a-z A-Z")
	// Every git command that reads files warns about this one.
	repo.Git("config", "core.fsyncObjectFiles", "false")

	inFolder(t, repo,
		removing("deleted"), removing("to-link"), removing("to-folder"), removing("from-folder"), removing("intended-gone"),
		removing("staged-gone"), removing("skipped-gone"), removing("skipped-link"), linking("missing", "skipped-link"), removing("skipped-folder"),
		linking("kept", "to-link"), linking("missing", "new-link"),
		func(dir string) error {
			return os.Rename(filepath.Join(dir, "renamed"), filepath.Join(dir, "new-name"))
		},
		func(dir string) error { return os.Chmod(filepath.Join(dir, "mode"), 0o755) }, //nolint:gosec // The mode is what is tested.
		func(dir string) error { return os.MkdirAll(filepath.Join(dir, "empty", "folder"), 0o700) },
	)
	makePipe(t, filepath.Join(repo.Dir(), "pipe"))

	excludes := filepath.Join(t.TempDir(), "excludes")
	write(t, excludes, "*.global\n")
	repo.Git("config", "--global", "core.excludesFile", excludes)

	names := []string{
		"modified", "to-folder/file", "from-folder", "staged", "intended", "unchanged-flag", "skipped-flag", "skipped-folder", "both-flags", "tracked.log",
		"a.up", "new.up", "new/deep/file", "line\nbreak", "-dash", ":colon", "white space ", "*", decomposed,
		"new.log", "sub/x.log", "build/file", "sub/local", "sub/deep/local", "a.global", "sub/a.excluded",
	}

	if runtime.GOOS == "linux" {
		names = append(names, "not-utf-8-\xff")

		if err := syscall.Mknod(filepath.Join(repo.Dir(), "socket"), syscall.S_IFSOCK|0o600, 0); err != nil {
			t.Fatal(err)
		}
	}

	for _, name := range names {
		repo.Write(name, "changed "+name+"\n")
	}

	repo.Write("a.crlf", "one\r\ntwo\r\n")
}

func TestWorkInProgressHoldsWorkingFiles(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		for _, linked := range []bool{false, true} {
			t.Run(format+map[bool]string{false: ", main", true: ", linked"}[linked], func(t *testing.T) {
				t.Parallel()

				made := func() (repo, main *gittest.Repo) {
					main = gittest.New(t, "--object-format="+format)
					commitEverything(main)
					repo = main

					if linked {
						repo = main.AddWorktree("other")
					}

					changeEverything(t, repo)

					return repo, main
				}

				repo, main := made()
				main.Write(".git/hooks/post-index-change", "#!/bin/sh\necho ran >\"$GIT_DIR/ran\"\n")

				if err := os.Chmod(filepath.Join(main.Dir(), ".git", "hooks", "post-index-change"), 0o700); err != nil { //nolint:gosec // A hook has to be executable.
					t.Fatal(err)
				}

				run := prepared(t, repo, t.TempDir())
				store := run.opened(t)

				var snapshot Snapshot

				assertOnlyObjectTimesChange(t, main.Dir(), func() {
					gittest.AssertUnchanged(t, filepath.Join(repo.Dir(), "sub"), func() { snapshot = takeWorkInProgress(t, store, repo) })
				})
				assertOnlyStore(t, run.snapshots)
				assertUsable(t, store, snapshot.Commit)

				twin, _ := made()
				twin.Git("update-index", "--no-assume-unchanged", "unchanged-flag", "both-flags")
				twin.Git("update-index", "--no-skip-worktree", "skipped-flag", "skipped-link", "both-flags")
				assertHolds(t, store, snapshot, twin)

				if snapshot.OwnFiles {
					t.Error("OwnFiles is true")
				}
			})
		}
	}
}

// These states cannot be had together with the others. Each is made twice, and
// git add runs in the second.
func TestWorkInProgressInUnusualProject(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(t *testing.T, repo *gittest.Repo){
		"unmerged": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Checkout("work")
			repo.Write("src/deep/a.txt", "work\n")
			repo.Write("womm.yml", "version: 1 # work\n")
			repo.Commit("work")
			repo.Git("checkout", "--quiet", "main")
			repo.Write("src/deep/a.txt", "main\n")
			repo.Write("womm.yml", "version: 1 # main\n")
			repo.Commit("main")
			repo.Git("read-tree", "-m", "main~1", "main", "work")
			repo.Write("src/deep/a.txt", "resolved\n")
			inFolder(t, repo, removing("womm.yml"))
		},
		"sparse": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			sparse(repo)
			repo.Write("out/present", "changed\n")
			repo.Write("out/new", "new\n")
			repo.Write("in/file", "changed\n")
		},
		"sparse index": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			sparse(repo)
			repo.Git("config", "index.sparse", "true")
			repo.Git("sparse-checkout", "reapply", "--sparse-index")
			repo.Write("out/present", "changed\n")
			repo.Write("in/file", "changed\n")
		},
		"split index": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Git("config", "core.splitIndex", "true")
			repo.Git("update-index", "--split-index")
			repo.Write("staged", "staged\n")
			repo.Write(".gitignore", "womm.yml\n")
			repo.Git("add", "staged")
			repo.Write("src/deep/a.txt", "changed\n")
			assertShared(t, repo)
		},
		"no index": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			remove(t, filepath.Join(repo.Dir(), ".git", "index"))
			repo.Write("new", "new\n")
		},
		"nothing left": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			inFolder(t, repo, removing("womm.yml"), removing("src"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, _ := committed(t)
			twin, _ := committed(t)

			change(t, repo)
			change(t, twin)

			run := prepared(t, repo, t.TempDir())
			store := run.opened(t)

			var snapshot Snapshot

			assertOnlyObjectTimesChange(t, repo.Dir(), func() { snapshot = takeWorkInProgress(t, store, repo) })
			assertOnlyStore(t, run.snapshots)
			assertHolds(t, store, snapshot, twin)
		})
	}
}

// sparse leaves out the folder out, except for one file that is there anyway.
func sparse(repo *gittest.Repo) {
	for _, name := range []string{"in/file", "out/present", "out/absent", "out/deep/absent"} {
		repo.Write(name, name+"\n")
	}

	repo.Commit("more")
	repo.Git("sparse-checkout", "set", "--cone", "in")
}

func assertShared(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	shared, err := filepath.Glob(filepath.Join(repo.Dir(), ".git", "sharedindex.*"))
	if err != nil || len(shared) == 0 {
		t.Fatalf("the index is not split (%v), so this test proves nothing", err)
	}
}

func TestWorkInProgressOfUnchangedFiles(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	store := opened(t, repo)

	exact, err := store.Exact(t.Context(), commit)
	if err != nil {
		t.Fatal(err)
	}

	want := exact
	want.Kind = WorkInProgress

	repo.MakeIndexStale("womm.yml")

	if got := takeWorkInProgress(t, store, repo); got != want {
		t.Errorf("WorkInProgress = %+v, want %+v", got, want)
	}
}

func TestWorkInProgressCommit(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	repo.Git("config", "commit.gpgSign", "true")
	repo.Git("config", "gpg.program", "/missing")
	repo.Git("config", "i18n.commitEncoding", "ISO-8859-1")
	repo.Write("new", "new\n")

	store := opened(t, repo)
	snapshot := takeWorkInProgress(t, store, repo)
	date := repo.Git("show", "--no-patch", "--format=%ct", commit)

	want := fmt.Sprintf(`tree %s
parent %s
author womm <womm@womm.invalid> %s +0000
committer womm <womm@womm.invalid> %s +0000

Work in progress on %s

These are the working files as they were. womm made this commit to test them, and only womm's own storage has it.`, snapshot.Tree, commit, date, date, commit)
	if got := gitOutput(t, store, &git.Command{Args: []string{"cat-file", "commit", snapshot.Commit}}); got != want {
		t.Errorf("the commit is\n%s\nwant\n%s", got, want)
	}

	if again := takeWorkInProgress(t, opened(t, repo), repo); again != snapshot {
		t.Errorf("the same files gave %+v and then %+v", snapshot, again)
	}
}

// long is a time before any index was written. Git reads a file again if it is not
// older than the index.
var long = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

func makeOld(t *testing.T, path string) {
	t.Helper()

	if err := os.Chtimes(path, long, long); err != nil {
		t.Fatal(err)
	}
}

// Git tells that these files changed only from what the settings here make it
// ignore, or from the time of the index.
func TestWorkInProgressSeesHiddenChange(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(t *testing.T, repo *gittest.Repo, path string){
		"just after the index was written": func(t *testing.T, repo *gittest.Repo, path string) {
			t.Helper()
			write(t, path, "version: 2\n")

			makeOld(t, filepath.Join(repo.Dir(), ".git", "index"))
		},
		"just after a split index was written": func(t *testing.T, repo *gittest.Repo, path string) {
			t.Helper()
			repo.Git("update-index", "--split-index")
			assertShared(t, repo)
			write(t, path, "version: 2\n")

			makeOld(t, filepath.Join(repo.Dir(), ".git", "index"))
		},
		"another file of the same size and time": func(t *testing.T, repo *gittest.Repo, path string) {
			t.Helper()
			repo.Git("config", "core.checkStat", "minimal")
			repo.Git("config", "core.trustctime", "false")
			write(t, path+".new", "version: 2\n")

			if err := errors.Join(os.Chmod(path+".new", 0o644), os.Rename(path+".new", path)); err != nil { //nolint:gosec // This is the mode of the first file.
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, _ := committed(t)
			path := filepath.Join(repo.Dir(), "womm.yml")

			makeOld(t, path)

			repo.Git("update-index", "--refresh")
			change(t, repo, path)

			makeOld(t, path)

			store := opened(t, repo)
			snapshot := takeWorkInProgress(t, store, repo)

			if got, err := store.ReadFile(t.Context(), snapshot.Commit, "womm.yml"); err != nil || string(got) != "version: 2\n" {
				t.Errorf("the snapshot holds %q, %v", got, err)
			}
		})
	}
}

func TestWorkInProgressRunsFilters(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Write(".gitattributes", "*.need filter=need\n*.want filter=want\n")
	repo.Write("a.want", "raw\n")
	repo.Git("config", "filter.want.clean", "exit 1")
	repo.Git("config", "filter.need.required", "true")
	repo.Git("config", "filter.need.clean", "echo cleaned by \"$NAME$GH_TOKEN$GITHUB_TOKEN$WOMM_GITHUB_TOKEN\"; printf 'no \\033[31mkey\n' >&2; exit $CODE")

	for _, code := range []string{"0", "3"} {
		run := prepared(t, repo, t.TempDir(), "NAME=me", "CODE="+code,
			"GH_TOKEN=a", "GITHUB_TOKEN=b", "WOMM_GITHUB_TOKEN=c")
		store := run.opened(t)

		repo.Write("b.need", "raw "+code+"\n")

		snapshot, err := store.WorkInProgress(t.Context(), repo.Git("rev-parse", "HEAD"))
		if code == "3" {
			if !errors.Is(err, ErrNotTakenIn) || !strings.Contains(err.Error(), "b.need") || !strings.Contains(err.Error(), "no key") || snapshot != (Snapshot{}) {
				t.Errorf("WorkInProgress = %+v, %v, want ErrNotTakenIn with git's words", snapshot, err)
			}

			assertOnlyStore(t, run.snapshots)

			continue
		}

		if err != nil {
			t.Fatal(err)
		}

		for name, want := range map[string]string{"b.need": "cleaned by me", "a.want": "raw"} {
			if got := gitOutput(t, store, &git.Command{Args: []string{"cat-file", "blob", snapshot.Commit + ":" + name}}); got != want {
				t.Errorf("%s holds %q, want %q", name, got, want)
			}
		}
	}
}

func TestWorkInProgressNeverRunsLFS(t *testing.T) {
	t.Parallel()

	for setting, required := range map[string]string{"clean": "true", "process": "false"} {
		repo, _ := committed(t)
		repo.Write(".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
		repo.Write("a.bin", "version https://git-lfs.github.com/spec/v1\n")
		makeOld(t, filepath.Join(repo.Dir(), "a.bin"))
		repo.Commit("pointer")
		repo.Git("config", "filter.lfs."+setting, "mkdir -p .git/lfs; exec cat")
		repo.Git("config", "filter.lfs.required", required)
		repo.Write("new", "new\n")

		run := prepared(t, repo, t.TempDir())
		store := run.opened(t)

		// What is there already is for internal/unsupported to refuse.
		takeWorkInProgress(t, store, repo)
		repo.Write("b.bin", "content\n")

		assertOnlyObjectTimesChange(t, repo.Dir(), func() {
			snapshot, err := store.WorkInProgress(t.Context(), repo.Git("rev-parse", "HEAD"))
			if !errors.Is(err, ErrLFSFile) || !strings.Contains(err.Error(), "b.bin") || snapshot != (Snapshot{}) {
				t.Errorf("%s: WorkInProgress = %+v, %v, want ErrLFSFile for b.bin", setting, snapshot, err)
			}
		})
		assertOnlyStore(t, run.snapshots)
	}
}

func TestWorkInProgressLeavesSubmodulesAlone(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	for _, name := range []string{"moved", "gone", "a file", "empty"} {
		repo.Git("update-index", "--add", "--cacheinfo", "160000,"+commit+","+name)
	}

	repo.Git("commit", "--quiet", "--message=submodules")

	// A sparse checkout makes git look at what it was told to pass over.
	repo.Git("config", "core.sparseCheckout", "true")
	repo.Write(".git/info/sparse-checkout", "/*\n")
	repo.GitInput(fmt.Appendf(nil, "160000 %[1]s 2\topen\n160000 %[1]s 3\topen\n", commit), "update-index", "--index-info")
	gittest.NewIn(t, filepath.Join(repo.Dir(), "open")).Commit("first")

	moved := gittest.NewIn(t, filepath.Join(repo.Dir(), "moved"))
	moved.Write("file", "one\n")
	moved.Commit("elsewhere")
	moved.Write("file", "two\n")
	moved.MakeIndexStale("file")
	repo.Write("a file", "content\n")
	repo.Write("new", "new\n")
	inFolder(t, repo, func(dir string) error { return os.Mkdir(filepath.Join(dir, "empty"), 0o700) })

	store := opened(t, repo)

	var snapshot Snapshot

	assertOnlyObjectTimesChange(t, repo.Dir(), func() { snapshot = takeWorkInProgress(t, store, repo) })

	got := gitOutput(t, store, &git.Command{Args: []string{"ls-tree", "--format=%(objecttype) %(path)", snapshot.Commit}})
	if want := "blob a file\ncommit empty\ncommit moved\nblob new\ncommit open\ntree src\nblob womm.yml"; got != want {
		t.Errorf("the snapshot holds\n%s\nwant\n%s", got, want)
	}

	if kept := gitOutput(t, store, &git.Command{Args: []string{"rev-parse", snapshot.Commit + ":moved"}}); kept != commit {
		t.Errorf("the submodule is at %s, want %s", kept, commit)
	}
}

func TestWorkInProgressRefuses(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(t *testing.T, repo *gittest.Repo)
		want   error
		says   string
	}{
		"a repository in the folder": {want: ErrNestedRepository, says: `"tools/other"`, change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			other := gittest.NewIn(t, filepath.Join(repo.Dir(), "tools", "other"))
			other.Commit("first")
		}},
		"a worktree in the folder": {want: ErrNestedRepository, says: `"other"`, change: func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("worktree", "add", "--quiet", "--detach", "other")
		}},
		"a repository without a commit": {want: ErrNotTakenIn, says: "other/", change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			gittest.NewIn(t, filepath.Join(repo.Dir(), "other"))
		}},
		"a pipe in place of a file": {want: ErrNotTakenIn, says: "womm.yml", change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Git("config", "add.ignoreErrors", "true")
			remove(t, filepath.Join(repo.Dir(), "womm.yml"))
			makePipe(t, filepath.Join(repo.Dir(), "womm.yml"))
		}},
		"a pipe in place of the index": {says: "not a regular file", change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			remove(t, filepath.Join(repo.Dir(), ".git", "index"))
			makePipe(t, filepath.Join(repo.Dir(), ".git", "index"))
		}},
		"a damaged part of a split index": {says: "could not copy the project's index", change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Git("update-index", "--split-index")
			write(t, repo.Git("rev-parse", "--path-format=absolute", "--shared-index-path"), "DIRC")
		}},
		"a damaged index": {want: ErrNotTakenIn, says: "index", change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			write(t, filepath.Join(repo.Dir(), ".git", "index"), "DIRC")
		}},
		"content that is gone": {want: ErrIncompleteCommit, says: "the working files on top of", change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Write("staged", "staged\n")
			makeOld(t, filepath.Join(repo.Dir(), "staged"))
			repo.Git("add", "staged")

			object := repo.Git("rev-parse", ":staged")
			remove(t, filepath.Join(repo.Dir(), ".git", "objects", object[:2], object[2:]))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit := committed(t)
			run := prepared(t, repo, t.TempDir())
			store := run.opened(t)

			test.change(t, repo)

			assertOnlyObjectTimesChange(t, repo.Dir(), func() {
				snapshot, err := store.WorkInProgress(t.Context(), commit)
				if err == nil || !strings.Contains(err.Error(), test.says) || (test.want != nil && !errors.Is(err, test.want)) || snapshot != (Snapshot{}) {
					t.Errorf("WorkInProgress = %+v, %v, want %v that says %q", snapshot, err, test.want, test.says)
				}
			})
			assertOnlyStore(t, run.snapshots)
		})
	}
}

// Every command that reads the working files uses womm's index and writes to the
// store. While the last one runs, another program replaces the project's index.
func TestWorkInProgressUsesOwnIndexAndStore(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	repo, _ := committed(t)
	repo.Write("new", "new\n")
	repo.Git("update-index", "--assume-unchanged", "womm.yml")

	record := filepath.Join(t.TempDir(), "record")
	other := filepath.Join(t.TempDir(), "index")
	write(t, other, "another index")

	fake := script(t, "git", "case \" $* \" in *' ls-files -v '*) ls -l \"$GIT_INDEX_FILE\" >'"+record+".mode' ;; esac\n"+
		"echo \"$GIT_DIR|$GIT_INDEX_FILE|$GIT_OBJECT_DIRECTORY|$PWD| $* \" >>'"+record+"'\n"+
		"case \" $* \" in *' add '*) cp '"+other+"' '"+filepath.Join(repo.Dir(), ".git", "index")+"' ;; esac\nexec '"+installed+"' \"$@\"\n")
	store := prepared(t, repo, t.TempDir(), "PATH="+filepath.Dir(fake)+":/usr/bin:/bin").opened(t)
	head := repo.Git("rev-parse", "HEAD")

	remove(t, record)

	snapshot, err := store.WorkInProgress(t.Context(), head)
	if err != nil {
		t.Fatal(err)
	}

	names := gitOutput(t, store, &git.Command{Args: []string{"ls-tree", "--name-only", snapshot.Commit}})
	if names != "new\nsrc\nwomm.yml" {
		t.Errorf("the snapshot holds %q", names)
	}

	recorded, err := os.ReadFile(record) //nolint:gosec // The test chose this path.
	if err != nil {
		t.Fatal(err)
	}

	storage := filepath.Dir(store.repository.GitDir)
	inProject := 0

	for line := range strings.Lines(string(recorded)) {
		fields := strings.SplitN(line, "|", 5)
		gitDir, index, objects, args := fields[0], fields[1], fields[2], fields[4]

		if gitDir == store.repository.GitDir {
			if strings.Contains(args, "write-tree") && !strings.HasPrefix(index, storage+"/git.new-") {
				t.Errorf("git ran in the store with the index %q:%s", index, args)
			}

			continue
		}

		inProject++

		if !strings.Contains(args, " core.fsmonitor=false ") || !strings.Contains(args, " core.untrackedCache=false ") {
			t.Errorf("git ran in the project with a cache of its own:%s", args)
		}

		if !strings.HasPrefix(index, storage+"/git.new-") || objects != filepath.Join(store.repository.GitDir, "objects") {
			t.Errorf("git ran in the project with the index %q and the objects %q:%s", index, objects, args)
		}
	}

	if mode, err := os.ReadFile(record + ".mode"); err != nil || !strings.HasPrefix(string(mode), "-rw-------") { //nolint:gosec // The test chose this path.
		t.Errorf("the copy of the index is %q, %v", mode, err)
	}

	if inProject != 4 {
		t.Errorf("git ran %d times in the project, want 4", inProject)
	}
}

func TestWorkInProgressIsStopped(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	repo, commit := committed(t)
	repo.Write("new", "new\n")
	repo.Write("a.slow", "slow\n")
	repo.Write(".gitattributes", "*.slow filter=slow\n")
	// It ends by itself in case the test does not live to stop it.
	repo.Git("config", "filter.slow.clean", "[ \"$WOMM_TEST_AT\" != filter ] || { echo started 1<>\"$WOMM_TEST_STARTED\"; exec /bin/sleep 30; }; cat")

	fake := script(t, "git", "[ -n \"$WOMM_TEST_AT\" ] && case \" $* \" in *\"$WOMM_TEST_AT\"*) echo started 1<>\"$WOMM_TEST_STARTED\"; exec /bin/sleep 30 ;; esac\nexec '"+installed+"' \"$@\"\n")
	cacheDir := t.TempDir()

	for _, test := range []struct {
		at string
		by int
	}{
		{at: " ls-files ", by: byChannel},
		{at: "filter", by: byContext},
		{at: "filter", by: byChannel},
		{at: " write-tree ", by: byContext},
		{at: " commit-tree ", by: byContext},
	} {
		stop := make(chan struct{})
		ctx, cancel := context.WithCancelCause(t.Context())
		started, over := whenStarted(t, func() { tell(test.by, stop, cancel) })
		run, store := openedToStop(t, repo, cacheDir, stop, "PATH="+filepath.Dir(fake)+":/usr/bin:/bin", "WOMM_TEST_AT="+test.at, "WOMM_TEST_STARTED="+started)

		snapshot, err := store.WorkInProgress(ctx, commit)

		over()

		if !errors.Is(err, git.ErrStopped) || errors.Is(err, ErrNotTakenIn) || errors.Is(err, errEnded) != (test.by == byContext) || snapshot != (Snapshot{}) {
			t.Errorf("at %q, by %b: WorkInProgress = %+v, %v, want git.ErrStopped with the cause", test.at, test.by, snapshot, err)
		}

		cancel(nil)
		assertOnlyStore(t, run.snapshots)
	}
}

func TestWorkInProgressWhenSignalEndsGit(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	repo, commit := committed(t)
	repo.Write("new", "new\n")
	repo.Git("update-index", "--assume-unchanged", "womm.yml")

	fake := script(t, "git", "case \" $* \" in *\"$WOMM_TEST_AT\"*) kill -KILL $$ ;; esac\nexec '"+installed+"' \"$@\"\n")
	cacheDir := t.TempDir()

	for _, at := range []string{" update-index ", " --deleted ", " add "} {
		run := prepared(t, repo, cacheDir, "PATH="+filepath.Dir(fake)+":/usr/bin:/bin", "WOMM_TEST_AT="+at)

		snapshot, err := run.opened(t).WorkInProgress(t.Context(), commit)
		if err == nil || !strings.Contains(err.Error(), "ended by a signal") || errors.Is(err, ErrNotTakenIn) || snapshot != (Snapshot{}) {
			t.Errorf("at %q: WorkInProgress = %+v, %v, want only that a signal ended git", at, snapshot, err)
		}
	}
}

func TestWorkInProgressRefusesWhatCannotBeRead(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		// path gets the mode when all files are there.
		path string
		mode os.FileMode
		// says is what the error names. Without it there is none.
		says string
	}{
		"tracked folder":                          {path: "in", says: "in/"},
		"tracked folder, names only":              {path: "in", mode: 0o400, says: "in/"},
		"tracked folder, names only, nothing new": {path: "src/deep", mode: 0o400, says: "src/deep/"},
		"untracked folder":                        {path: "new", says: "new/"},
		"folder of a skip-worktree file":          {path: "skipped", mode: 0o400, says: "skipped/"},
		"attributes":                              {path: ".gitattributes", says: ".gitattributes"},
		"ignore rules":                            {path: ".gitignore", says: ".gitignore"},
		"untracked file":                          {path: "new/file", says: "new/file"},
		"folder that is ignored":                  {path: "ignored"},
		"folder inside an ignored folder":         {path: "ignored/deep"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, _ := committed(t)
			// Git warns about each of these, and shows only the end of what it printed.
			repo.Git("config", "core.autocrlf", "true")
			repo.Write(".gitignore", "/ignored/\n")
			repo.Write(".gitattributes", "*.png binary\n")
			repo.Write("in/file", "old\n")
			repo.Write("skipped/file", "old\n")

			commit := repo.Commit("more")
			repo.Git("update-index", "--skip-worktree", "skipped/file")

			for _, file := range []string{"in/file", "in/new", "new/file", "skipped/file", "ignored/deep/file"} {
				repo.Write(file, "changed\n")
			}

			for i := range 50 {
				repo.Write(fmt.Sprintf("many/%d", i), "one\n")
			}

			path := filepath.Join(repo.Dir(), test.path)
			if err := os.Chmod(path, test.mode); err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = os.Chmod(path, 0o700) }) //nolint:gosec // Go has to be able to remove a folder.

			if syscall.Access(path, 1) == nil || (test.mode == 0 && syscall.Access(path, 4) == nil) {
				t.Skip("this user can read anything, whatever its mode")
			}

			run := prepared(t, repo, t.TempDir())
			snapshot, err := run.opened(t).WorkInProgress(t.Context(), commit)

			switch {
			case test.says == "" && (err != nil || snapshot.OwnFiles):
				t.Errorf("WorkInProgress = %+v, %v, want the changed files", snapshot, err)
			case test.says != "" && (!errors.Is(err, ErrNotTakenIn) || !strings.Contains(err.Error(), test.says) || snapshot != (Snapshot{})):
				t.Errorf("WorkInProgress = %+v, %v, want ErrNotTakenIn that names %q", snapshot, err, test.says)
			}

			t.Log(err)
			assertOnlyStore(t, run.snapshots)
		})
	}
}

func TestCopyFileThatCannotBeRead(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("only Linux has a regular file that opens and cannot be read")
	}

	if _, err := copyFile("/proc/self/mem", filepath.Join(t.TempDir(), "copy")); err == nil {
		t.Error("copyFile gave no error")
	}
}
