package snapshot

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // It is the checksum of an index.
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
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

	snapshot, err := store.WorkInProgress(t.Context(), tip(repo, "HEAD"))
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

	set(repo, "core.untrackedCache", "true")
	set(repo, "filter.up.clean", "tr a-z A-Z")
	// Every git command that reads files warns about this one.
	set(repo, "core.fsyncObjectFiles", "false")
}

var everything = map[string]*template{
	"sha1":   {make: commitEverything},
	"sha256": {make: commitEverything, initArgs: []string{"--object-format=sha256"}},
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
	repo.Git("update-index", "--assume-unchanged", "unchanged-flag", "both-flags")
	repo.Git("update-index", "--untracked-cache", "--skip-worktree", "skipped-flag", "skipped-gone", "skipped-link", "skipped-folder/file", "both-flags")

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
	setGlobal(repo, "core.excludesFile", excludes)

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
					main, _ = everything[format].copy(t)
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
			set(repo, "index.sparse", "true")
			repo.Git("sparse-checkout", "reapply", "--sparse-index")
			repo.Write("out/present", "changed\n")
			repo.Write("in/file", "changed\n")
		},
		// Git then folds the index of womm up, and unfolds it to look into the folder.
		"sparse index after a conflict": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Write(".gitignore", "*.log\n")
			sparse(repo)
			set(repo, "index.sparse", "true")
			repo.Git("sparse-checkout", "reapply", "--sparse-index")

			blob := repo.Git("rev-parse", ":in/file")
			repo.GitInput(fmt.Appendf(nil, "0 %040d\tin/file\n100644 %[2]s 2\tin/file\n100644 %[2]s 3\tin/file\n", 0, blob), "update-index", "--index-info")
			repo.Write("in/file", "resolved\n")
			repo.Write("out/x.log", "output\n")
		},
		"index that is to be split": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Git("update-index", "--split-index")
			repo.Git("update-index", "--no-split-index")
			set(repo, "core.splitIndex", "true")
			repo.Write("new", "new\n")
		},
		"split index": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			set(repo, "core.splitIndex", "true")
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
			store := run.ready(t)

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
	set(repo, "commit.gpgSign", "true")
	set(repo, "gpg.program", "/missing")
	set(repo, "i18n.commitEncoding", "ISO-8859-1")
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
			set(repo, "core.checkStat", "minimal")
			set(repo, "core.trustctime", "false")
			write(t, path+".new", "version: 2\n")

			if err := errors.Join(os.Chmod(path+".new", 0o644), os.Rename(path+".new", path)); err != nil { //nolint:gosec // This is the mode of the first file.
				t.Fatal(err)
			}
		},
		"nothing but the time at which git saw it": func(t *testing.T, repo *gittest.Repo, path string) {
			t.Helper()
			set(repo, "core.trustctime", "false")
			write(t, path, "version: 2\n")

			// The test cannot set this time of a file, so it sets the one in the index:
			// 62 bytes before the path, in seconds. The last 20 bytes are the checksum.
			index := filepath.Join(repo.Dir(), ".git", "index")

			content, err := os.ReadFile(index) //nolint:gosec // The test made the repository.
			if err != nil {
				t.Fatal(err)
			}

			start := bytes.Index(content, []byte("womm.yml\x00")) - 62
			binary.BigEndian.PutUint32(content[start:], uint32(long.Unix())) //nolint:gosec // It fits until 2106.

			body := content[:len(content)-sha1.Size]
			sum := sha1.Sum(body) //nolint:gosec // This is git's checksum.
			write(t, index, string(append(body, sum[:]...)))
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

			if got, err := store.ReadFileUpTo(t.Context(), snapshot.Commit, "womm.yml", 100); err != nil || string(got) != "version: 2\n" {
				t.Errorf("the snapshot holds %q, %v", got, err)
			}
		})
	}
}

// A setting that came from a disk which ignores capitals makes git take two files
// for one on a disk that tells them apart.
func TestWorkInProgressTellsCapitalsApart(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change      func(dir string) error
		apart, same string
	}{
		"another file": {apart: "WOMM.yml\nsrc\nwomm.yml", same: "src\nwomm.yml", change: func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "WOMM.yml"), []byte("other\n"), 0o600)
		}},
		"another file and a folder .GIT": {apart: "WOMM.yml\nsrc\nwomm.yml", same: "src\nwomm.yml", change: func(dir string) error {
			if err := os.Mkdir(filepath.Join(dir, ".GIT"), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}

			return os.WriteFile(filepath.Join(dir, "WOMM.yml"), []byte("other\n"), 0o600)
		}},
		"another name": {apart: "WOMM.yml\nsrc", same: "src\nwomm.yml", change: func(dir string) error {
			return os.Rename(filepath.Join(dir, "womm.yml"), filepath.Join(dir, "WOMM.yml"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, _ := committed(t)
			set(repo, "core.ignoreCase", "true")

			want := test.apart
			if _, err := os.Lstat(filepath.Join(repo.Dir(), "WOMM.YML")); err == nil {
				want = test.same
			}

			inFolder(t, repo, test.change)

			store := opened(t, repo)

			var snapshot Snapshot

			assertOnlyObjectTimesChange(t, repo.Dir(), func() { snapshot = takeWorkInProgress(t, store, repo) })

			if got := gitOutput(t, store, &git.Command{Args: []string{"ls-tree", "--name-only", snapshot.Commit}}); got != want {
				t.Errorf("the snapshot holds %q, want %q", got, want)
			}
		})
	}
}

func TestWorkInProgressRunsFilters(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Write(".gitattributes", "*.need filter=need\n")
	set(repo, "filter.need.required", "true")
	set(repo, "filter.need.clean", "echo cleaned by \"$NAME${GH_TOKEN+1}${GITHUB_TOKEN+2}${WOMM_GITHUB_TOKEN+3}\"; printf 'no \\033[31mkey\n' >&2; exit $CODE")

	for _, code := range []string{"0", "3"} {
		run := prepared(t, repo, t.TempDir(), "NAME=me", "CODE="+code,
			"GH_TOKEN=a", "GITHUB_TOKEN=b", "WOMM_GITHUB_TOKEN=c")
		store := run.ready(t)

		repo.Write("b.need", "raw "+code+"\n")

		// Git has much to say about this one, which is not why it stops.
		if code == "3" {
			gittest.NewIn(t, filepath.Join(repo.Dir(), "a")).Commit("first")
		}

		snapshot, err := store.WorkInProgress(t.Context(), tip(repo, "HEAD"))
		if code == "3" {
			if !errors.Is(err, ErrNotTakenIn) || !strings.Contains(err.Error(), "b.need") || !strings.Contains(err.Error(), "no key") || strings.Contains(err.Error(), "embedded") || snapshot != (Snapshot{}) {
				t.Errorf("WorkInProgress = %+v, %v, want ErrNotTakenIn with git's words", snapshot, err)
			}

			assertOnlyStore(t, run.snapshots)

			continue
		}

		if err != nil {
			t.Fatal(err)
		}

		if got := gitOutput(t, store, &git.Command{Args: []string{"cat-file", "blob", snapshot.Commit + ":b.need"}}); got != "cleaned by me" {
			t.Errorf("the file holds %q", got)
		}
	}
}

// Git itself stores the file as it is when one of these filters fails.
func TestWorkInProgressRefusesWhatOptionalFilterFailsOn(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	repo.Write(".gitattributes", "file filter=a=B.c\n")
	repo.Write("file", "raw\n")
	// Git runs no filter on this once it is in the index, so only git add can fail.
	makeOld(t, filepath.Join(repo.Dir(), "file"))

	// The settings below come later, so they win over this.
	set(repo, "filter.a=B.c.clean", "")

	// This says that it is a filter which can clean, and that the file failed.
	const answer = `printf '0016git-filter-server\n000eversion=2\n00000015capability=clean\n00000011status=error\n0000'; exec cat >/dev/null`

	for _, test := range []struct {
		settings map[string]string
		fails    bool
	}{
		{settings: map[string]string{"clean": "exit 1"}, fails: true},
		{settings: map[string]string{"clean": "cat", "process": answer}, fails: true},
		{settings: map[string]string{"smudge": "exit 1"}},
		{settings: map[string]string{"clean": ""}},
		{settings: map[string]string{"clean": "exit 1", "process": ""}},
	} {
		repo.Write(".git/config.filter", "")
		set(repo, "include.path", "config.filter")

		for name, value := range test.settings {
			repo.Git("config", "--file", ".git/config.filter", "filter.a=B.c."+name, value)
		}

		// The first of these wins over every file, and the second over the first.
		environ := []string{
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=filter.a=B.c.required", "GIT_CONFIG_VALUE_0=false",
			"GIT_CONFIG_PARAMETERS='filter.a=B.c.required'='false'",
		}
		store := prepared(t, repo, t.TempDir(), environ...).opened(t)

		snapshot, err := store.WorkInProgress(t.Context(), commit)

		switch {
		case !test.fails && err != nil:
			t.Errorf("%v: %v", test.settings, err)
		case !test.fails:
			if got := gitOutput(t, store, &git.Command{Args: []string{"cat-file", "blob", snapshot.Commit + ":file"}}); got != "raw" {
				t.Errorf("%v: the file holds %q", test.settings, got)
			}
		case !errors.Is(err, ErrNotTakenIn) || !strings.Contains(err.Error(), "file: clean filter 'a=B.c' failed") || snapshot != (Snapshot{}):
			t.Errorf("%v: WorkInProgress = %+v, %v, want ErrNotTakenIn that names the file and the filter", test.settings, snapshot, err)
		}
	}
}

// Another program changes something just before or after git takes in the files.
func TestWorkInProgressWhileFilesChange(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	repo, _ := committed(t)
	repo.Write(".gitignore", "ignored\nloop\n")
	repo.Write(".gitattributes", "noisy filter=noisy\n")
	repo.Write("new", "one\n")
	repo.Write("noisy", "content\n")

	for _, name := range []string{"edited", "marked", "there", "away", "loop/file"} {
		repo.Write(name, "one\n")
		repo.Git("add", "--force", name)
	}

	repo.Git("commit", "--quiet", "--message=more")
	commit := tip(repo, "HEAD")

	// Git would look at none of these again, the first one once it has taken it in.
	set(repo, "core.ignoreStat", "true")
	repo.Write("edited", "two\n")
	repo.Git("update-index", "--assume-unchanged", "marked")
	repo.Git("update-index", "--skip-worktree", "there", "away", "loop/file")
	inFolder(t, repo, removing("away"), removing("loop"))

	set(repo, "filter.noisy.clean", "echo noise >&2; cat")
	// Every command warns about this one.
	set(repo, "core.fsyncObjectFiles", "false")

	// Git always reads a file again that is newer than the index.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(repo.Dir(), "noisy"), later, later); err != nil {
		t.Fatal(err)
	}

	fake := script(t, "git", "case \" $* \" in *' add '*) eval \"$WOMM_TEST_FIRST\"; '"+installed+"' \"$@\" || exit; eval \"$WOMM_TEST_THEN\"; exit ;; esac\nexec '"+installed+"' \"$@\"\n")
	cacheDir := t.TempDir()

	for _, test := range []struct {
		first, then, says, undo string
		want                    error
	}{
		{then: "echo x >ignored"},
		{then: "echo two >new", want: ErrFilesChanged, says: `"new": `, undo: "echo one >new"},
		{then: "echo x >newer", want: ErrFilesChanged, says: `"newer": `, undo: "rm newer"},
		{then: "rm womm.yml", want: ErrFilesChanged, says: `"womm.yml": `, undo: "git checkout --quiet womm.yml"},
		{then: "echo three >edited", want: ErrFilesChanged, says: `"edited": `, undo: "echo two >edited"},
		{then: "echo two >marked", want: ErrFilesChanged, says: `"marked": `, undo: "echo one >marked"},
		{then: "echo two >away", want: ErrFilesChanged, says: `"away": `, undo: "rm away"},
		{first: "echo two >away", want: ErrFilesChanged, says: `"away": `, undo: "rm away"},
		{first: "rm there", want: ErrFilesChanged, says: `"there": `, undo: "echo one >there"},
		{first: "echo two >away", then: "rm away"},
		// Git does not follow the link, and only warns that it has no rules now.
		{then: "rm .gitignore; ln -s missing .gitignore", want: ErrNotTakenIn, says: ".gitignore", undo: "rm .gitignore; printf 'ignored\\nloop\\n' >.gitignore"},
		// Nobody can say whether the file behind this link is there.
		{then: "ln -s ./loop loop", want: ErrNotTakenIn, says: "loop/file", undo: "rm loop"},
	} {
		run := prepared(t, repo, cacheDir, "PATH="+filepath.Dir(fake)+":/usr/bin:/bin", "WOMM_TEST_FIRST="+test.first, "WOMM_TEST_THEN="+test.then)

		snapshot, err := run.opened(t).WorkInProgress(t.Context(), commit)
		if !errors.Is(err, test.want) {
			t.Errorf("%s, %s: %v, want %v", test.first, test.then, err, test.want)
		}

		if err != nil && (!strings.Contains(err.Error(), test.says) || snapshot != (Snapshot{})) {
			t.Errorf("%s, %s: WorkInProgress = %+v, %v, want only an error that says %s", test.first, test.then, snapshot, err, test.says)
		}

		assertOnlyStore(t, run.snapshots)

		undo := exec.CommandContext(t.Context(), "/bin/sh", "-c", test.undo) //nolint:gosec // The test wrote the command.
		undo.Dir, undo.Env = repo.Dir(), repo.Environ()

		if output, err := undo.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", test.undo, err, output)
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
		set(repo, "filter.lfs."+setting, "mkdir -p .git/lfs; exec cat")
		set(repo, "filter.lfs.required", required)
		repo.Write("new", "new\n")

		run := prepared(t, repo, t.TempDir())
		store := run.ready(t)

		// What is there already is for internal/unsupported to refuse.
		takeWorkInProgress(t, store, repo)
		repo.Write("b.bin", "content\n")

		assertOnlyObjectTimesChange(t, repo.Dir(), func() {
			snapshot, err := store.WorkInProgress(t.Context(), tip(repo, "HEAD"))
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
	set(repo, "core.sparseCheckout", "true")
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
			set(repo, "add.ignoreErrors", "true")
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
		"a split index that lost its other part": {want: ErrLostIndex, says: "git read-tree HEAD", change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			loseSharedIndex(t, repo)
			set(repo, "core.splitIndex", "false")
		}},
		"a split index whose lost part was removed": {want: ErrLostIndex, says: "git read-tree HEAD", change: func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			remove(t, loseSharedIndex(t, repo))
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
			store := run.ready(t)

			test.change(t, repo)

			assertOnlyObjectTimesChange(t, repo.Dir(), func() {
				snapshot, err := store.WorkInProgress(t.Context(), commit)
				if err == nil || !strings.Contains(err.Error(), test.says) || (test.want != nil && !errors.Is(err, test.want)) || snapshot != (Snapshot{}) {
					t.Errorf("WorkInProgress = %+v, %v, want %v that says %q", snapshot, err, test.want, test.says)
				}

				if errors.Is(err, ErrLostIndex) && strings.Contains(err.Error(), "could not copy") {
					t.Errorf("error = %v, want only what is wrong and what to do", err)
				}
			})
			assertOnlyStore(t, run.snapshots)
		})
	}
}

// loseSharedIndex splits the index and makes it name its other part with zeros,
// as git does when index.skipHash is on. Git 2.38 does not know that setting. It
// returns the path of the other part.
func loseSharedIndex(t *testing.T, repo *gittest.Repo) string {
	t.Helper()

	repo.Git("update-index", "--split-index")

	shared := repo.Git("rev-parse", "--path-format=absolute", "--shared-index-path")

	name, err := hex.DecodeString(strings.TrimPrefix(filepath.Base(shared), "sharedindex."))
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(repo.Dir(), ".git", "index")

	content, err := os.ReadFile(path) //nolint:gosec // The test made the repository.
	if err != nil {
		t.Fatal(err)
	}

	write(t, path, strings.Replace(string(content), string(name), strings.Repeat("\x00", len(name)), 1))

	// A file as new as the index leaves an entry without a name.
	if left := repo.Git("ls-files"); strings.Contains(left, "womm.yml") {
		t.Fatalf("git still lists %q, so this test proves nothing", left)
	}

	return shared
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
	store := prepared(t, repo, t.TempDir(), "PATH="+filepath.Dir(fake)+":/usr/bin:/bin").ready(t)
	head := tip(repo, "HEAD")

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

	if inProject != 7 {
		t.Errorf("git ran %d times in the project, want 7", inProject)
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
	set(repo, "filter.slow.clean", "[ \"$WOMM_TEST_AT\" != filter ] || { echo started 1<>\"$WOMM_TEST_STARTED\"; exec /bin/sleep 30; }; cat")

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

	for _, at := range []string{" rev-parse --shared-index-path ", " update-index ", " config --null ", " --deleted --exclude-standard ", " add ", " --modified "} {
		run := prepared(t, repo, cacheDir, "PATH="+filepath.Dir(fake)+":/usr/bin:/bin", "WOMM_TEST_AT="+at)

		snapshot, err := run.ready(t).WorkInProgress(t.Context(), commit)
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
			set(repo, "core.autocrlf", "true")
			// Every command warns about this one, whatever it can read.
			set(repo, "core.fsyncObjectFiles", "false")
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
			snapshot, err := run.ready(t).WorkInProgress(t.Context(), commit)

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
