package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// linkedAt adds a worktree in a folder of the caller's choice, with a commit of
// its own on a branch of its own.
func linkedAt(t *testing.T, repo *gittest.Repo, folder, branch string) (*Repository, Head) {
	t.Helper()

	repo.Git("worktree", "add", "--quiet", "-b", branch, folder)

	worktree := gittest.Open(t, folder)
	head := Head{Commit: worktree.Commit("on " + branch), Branch: branch}

	return discover(t, worktree), head
}

// record changes the path that git has recorded for a linked worktree.
func record(t *testing.T, repository *Repository, content string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(repository.GitDir, "gitdir"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func rename(t *testing.T, from, to string) {
	t.Helper()

	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func relative(t *testing.T, from, to string) string {
	t.Helper()

	path, err := filepath.Rel(from, to)
	if err != nil {
		t.Fatal(err)
	}

	return path
}

func assertHeadIs(t *testing.T, repository *Repository, want Head) {
	t.Helper()

	if got, err := repository.Head(t.Context()); err != nil || got != want {
		t.Errorf("head = %+v, %v, want %+v", got, err, want)
	}
}

func assertHeadRefused(t *testing.T, repository *Repository, reason string) {
	t.Helper()

	if head, err := repository.Head(t.Context()); err == nil || !strings.Contains(err.Error(), reason) || !strings.Contains(err.Error(), "git worktree repair") {
		t.Errorf("head = %+v, %v, want an error with %q and advice", head, err, reason)
	}
}

// Git before 2.48 lists a relative path as it is written, and newer git resolves
// it, whichever of them wrote it.
func TestHeadByRecordedPath(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		// record returns the content of the gitdir file for a worktree.
		record func(t *testing.T, base string, repository *Repository) string
	}{
		{"relative", func(t *testing.T, _ string, r *Repository) string {
			t.Helper()

			return relative(t, r.GitDir, r.Root) + "/.git\n"
		}},
		{"relative to a missing folder", func(t *testing.T, base string, r *Repository) string {
			t.Helper()

			return relative(t, r.GitDir, base) + "/missing/folder/.git\n"
		}},
		{"relative through a link and back", func(t *testing.T, base string, r *Repository) string {
			t.Helper()

			// Without following the link this would be base/other, another worktree.
			return relative(t, r.GitDir, base) + "/link/../other/.git\n"
		}},
		{"relative with a space in front", func(_ *testing.T, _ string, _ *Repository) string { return " missing/.git\n" }},
		{"through a link", func(_ *testing.T, base string, _ *Repository) string { return base + "/link/../other/.git\n" }},
		{"no .git at the end", func(_ *testing.T, base string, _ *Repository) string { return base + "/missing\n" }},
		{"white space at the end", func(_ *testing.T, _ string, r *Repository) string { return r.Root + "/.git \t\r\n\n" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			base := gittest.TempDir(t)
			repo := gittest.NewIn(t, filepath.Join(base, "project"))
			repo.Commit("first")

			if err := os.MkdirAll(filepath.Join(base, "far", "deep"), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.Symlink("far/deep", filepath.Join(base, "link")); err != nil {
				t.Fatal(err)
			}

			linkedAt(t, repo, filepath.Join(base, "other"), "wrong")
			repository, want := linkedAt(t, repo, filepath.Join(base, "far", "other"), "right")

			record(t, repository, test.record(t, base, repository))
			assertHeadIs(t, repository, want)
		})
	}
}

// Git has places of its own for these names in a linked worktree, and does not
// use them for the path it lists. Each record would lead there to the worktree
// that is gone. Before 2.48 this only shows that they are found as written.
func TestHeadByRecordThatStartsWithGitsNames(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ name, hooksPath string }{
		{name: "refs"},
		{name: "objects"},
		{name: "logs"},
		{name: "info"},
		{name: "hooks"},
		{name: "hooks", hooksPath: "own/hooks"},
	} {
		t.Run(test.name+" "+test.hooksPath, func(t *testing.T) {
			t.Parallel()

			repo, _ := committed(t)
			gone, moved := filepath.Join(repo.Dir(), "gone"), filepath.Join(gittest.TempDir(t), "moved")
			linkedAt(t, repo, gone, "wrong")
			rename(t, gone, moved)

			if test.hooksPath != "" {
				repo.Git("config", "core.hooksPath", filepath.Join(repo.Dir(), test.hooksPath))
			}

			repository, want := linkedAt(t, repo, filepath.Join(gittest.TempDir(t), "linked"), "right")
			record(t, repository, test.name+"/../../gone/.git\n")
			assertHeadIs(t, repository, want)
		})
	}
}

// The git that runs this test does one of the two, so both are played here.
func TestHeadByRelativePathInEitherForm(t *testing.T) {
	t.Parallel()

	for _, written := range []bool{true, false} {
		t.Run(fmt.Sprintf("listed as written %t", written), func(t *testing.T) {
			t.Parallel()

			repo, commit := committed(t)
			worktree := repo.AddWorktree("other")
			repository := discover(t, worktree)

			recorded := relative(t, repository.GitDir, repository.Root)
			record(t, repository, recorded+"/.git\n")

			listed := repository.Root
			if written {
				listed = recorded
			}

			useScript(t, repository, fmt.Sprintf(`case "$*" in *"worktree list"*)
	printf 'worktree /a\0HEAD %[1]s\0branch refs/heads/wrong\0\0'
	printf 'worktree %%s\0HEAD %[1]s\0branch refs/heads/other\0\0' '%[2]s'
	exit ;;
esac
exec '%[3]s' "$@"
`, commit, listed, repository.git.path))
			assertHeadIs(t, repository, Head{Commit: commit, Branch: "other"})

			worktree.Write(".git", "damaged\n")
			assertHeadRefused(t, repository, "is not this worktree")
		})
	}
}

// A worktree with a relative path is moved by hand, and another takes its place.
func TestHeadWhenAnotherWorktreeTookThePlace(t *testing.T) {
	t.Parallel()

	base := gittest.TempDir(t)
	repo := gittest.NewIn(t, filepath.Join(base, "project"))
	repo.Commit("first")

	place, moved, elsewhere := filepath.Join(base, "place"), filepath.Join(base, "moved"), filepath.Join(base, "elsewhere")

	mine, want := linkedAt(t, repo, place, "mine")
	other, otherHead := linkedAt(t, repo, elsewhere, "other")

	record(t, mine, relative(t, mine.GitDir, place)+"/.git\n")
	rename(t, place, moved)
	rename(t, elsewhere, place)
	record(t, other, place+"/.git\n")

	mine, other = discover(t, gittest.Open(t, moved)), discover(t, gittest.Open(t, place))
	assertHeadRefused(t, mine, "place")

	gittest.Open(t, moved).Git("worktree", "repair")
	assertHeadIs(t, mine, want)
	assertHeadIs(t, other, otherHead)
}

func TestHeadWhenWorktreesWereSwapped(t *testing.T) {
	t.Parallel()

	base := gittest.TempDir(t)
	repo := gittest.NewIn(t, filepath.Join(base, "project"))
	repo.Commit("first")

	a, b, spare := filepath.Join(base, "a"), filepath.Join(base, "b"), filepath.Join(base, "spare")

	_, headA := linkedAt(t, repo, a, "on-a")
	_, headB := linkedAt(t, repo, b, "on-b")

	rename(t, a, spare)
	rename(t, b, a)
	rename(t, spare, b)

	nowInA, nowInB := discover(t, gittest.Open(t, a)), discover(t, gittest.Open(t, b))
	assertHeadRefused(t, nowInA, "is not this worktree")
	assertHeadRefused(t, nowInB, "is not this worktree")

	// What the message says to do.
	gittest.Open(t, a).Git("worktree", "repair")
	gittest.Open(t, b).Git("worktree", "repair")
	assertHeadIs(t, nowInA, headB)
	assertHeadIs(t, nowInB, headA)
}

func TestHeadChecksRecordedFolder(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, folder string)
		refused bool
	}{
		{"nothing there", func(*testing.T, string) {}, false},
		{"a file", func(t *testing.T, folder string) {
			t.Helper()
			gittest.Open(t, filepath.Dir(folder)).Write(filepath.Base(folder), "")
		}, false},
		{"an ordinary folder", func(t *testing.T, folder string) {
			t.Helper()
			gittest.Open(t, filepath.Dir(folder)).Write(filepath.Base(folder)+"/a.txt", "")
		}, false},
		{"another repository", func(t *testing.T, folder string) {
			t.Helper()
			gittest.NewIn(t, folder)
		}, true},
		{"a damaged .git", func(t *testing.T, folder string) {
			t.Helper()
			gittest.Open(t, filepath.Dir(folder)).Write(filepath.Base(folder)+"/.git", "damaged\n")
		}, true},
		{"a .git that cannot be followed", func(t *testing.T, folder string) {
			t.Helper()
			gittest.Open(t, filepath.Dir(folder)).Write(filepath.Base(folder)+"/a.txt", "")

			if err := os.Symlink(".git", filepath.Join(folder, ".git")); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			base := gittest.TempDir(t)
			repo := gittest.NewIn(t, filepath.Join(base, "project"))
			repo.Commit("first")

			place, moved := filepath.Join(base, "place"), filepath.Join(base, "moved")
			_, want := linkedAt(t, repo, place, "mine")
			rename(t, place, moved)
			test.prepare(t, place)

			repository := discover(t, gittest.Open(t, moved))
			if test.refused {
				assertHeadRefused(t, repository, "is not this worktree")
			} else {
				assertHeadIs(t, repository, want)
			}
		})
	}
}

// Git then reports the link and not the folder it leads to.
func TestHeadWhenDotGitIsLink(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	worktree := repo.AddWorktree("other")
	repository := discover(t, worktree)
	link := filepath.Join(worktree.Dir(), ".git")

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(repository.GitDir, link); err != nil {
		t.Fatal(err)
	}

	assertHeadIs(t, discover(t, worktree), Head{Commit: commit, Branch: "other"})
}

func TestHeadReportsFailedList(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repository := discover(t, repo)
	useScript(t, repository, "exit 3\n")

	if head, err := repository.Head(t.Context()); !exitedWith(err, 3) {
		t.Errorf("head = %+v, %v, want git's own error", head, err)
	}
}

func TestHeadWithoutOneWorktreeEntry(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	worktree := repo.AddWorktree("other")
	second := repo.AddWorktree("second")
	repository := discover(t, worktree)

	record(t, repository, second.Dir()+"/.git\n")
	assertHeadRefused(t, repository, "git lists 2 worktrees")

	// Git leaves out a worktree with an empty record.
	for _, content := range []string{"", "a\x00b/.git\n", "/a\x00b/.git\n"} {
		record(t, repository, content)
		assertHeadRefused(t, repository, "git lists 0 worktrees")
	}

	if err := os.Remove(filepath.Join(repository.GitDir, "gitdir")); err != nil {
		t.Fatal(err)
	}

	if head, err := repository.Head(t.Context()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without a record: head = %+v, %v, want an error", head, err)
	}
}

// The main worktree is never a match for a linked one, even at the same path.
func TestHeadOfWorktreeRecordedAtMain(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	base := gittest.TempDir(t)
	bare := filepath.Join(base, "bare")
	repo.Git("clone", "--quiet", "--bare", ".", bare)

	repository, want := linkedAt(t, gittest.Open(t, bare), filepath.Join(base, "linked"), "linked")

	for _, path := range []string{bare, relative(t, repository.GitDir, bare)} {
		record(t, repository, path+"/.git\n")
		assertHeadIs(t, repository, want)
	}
}

func TestHeadRefusesUnexpectedOutput(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	linked := repo.AddWorktree("other")
	zeros := strings.Repeat("0", len(commit))

	for _, test := range []struct{ name, list, commit string }{
		{"nothing", ``, commit},
		{"only zero bytes", `\0\0\0`, commit},
		{"no HEAD", `worktree /a\0\0`, commit},
		{"a bare repository", `worktree /a\0bare\0\0`, commit},
		{"a name for a hash", `worktree /a\0HEAD main\0branch refs/heads/main\0\0`, commit},
		{"a short hash", `worktree /a\0HEAD ` + commit[:10] + `\0detached\0\0`, commit},
		{"detached at no commit", `worktree /a\0HEAD ` + zeros + `\0detached\0\0`, "damaged"},
		{"no hash for the commit", `worktree /a\0HEAD ` + commit + `\0detached\0\0`, "damaged"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			for _, place := range []*gittest.Repo{repo, linked} {
				repository := discover(t, place)
				useScript(t, repository, fmt.Sprintf(`case "$*" in
*"worktree list"*) printf '%s' ;;
*) echo '%s' ;;
esac
`, test.list, test.commit))

				if head, err := repository.Head(t.Context()); err == nil || errors.Is(err, ErrNoCommits) {
					t.Errorf("in %s: head = %+v, %v, want an error about the output", place.Dir(), head, err)
				}
			}
		})
	}
}

// Being stopped is not a reason to tell anyone to repair a worktree.
func TestHeadStoppedWhileCheckingFolder(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repository := discover(t, repo.AddWorktree("other"))
	release, releaseWriter := fifo(t, "release")
	started, _, reader := scriptOutput(t, "started")

	useScript(t, repository, fmt.Sprintf(`case "$*" in *resolve-git-dir*)
	exec 4<'%s' 3>'%s'
	echo started >&3
	read -r line <&4 ;;
esac
exec '%s' "$@"
`, release, started, repository.git.path))

	reason := errors.New("the test stopped it")
	ctx, cancel := context.WithCancelCause(t.Context())
	done := make(chan struct{})

	var headErr error

	go func() {
		defer close(done)

		_, headErr = repository.Head(ctx)
	}()

	reached := make(chan error, 1)

	go func() {
		_, err := bufio.NewReader(reader).ReadString('\n')
		reached <- err
	}()

	select {
	case err := <-reached:
		if err != nil {
			t.Fatal(err)
		}
	case <-done:
		t.Fatalf("Head ended with %v and never checked the folder", headErr)
	}

	cancel(reason)
	waitOrLetGo(done, func() { _ = releaseWriter.Close() })

	if !errors.Is(headErr, reason) {
		t.Errorf("error = %v, want it to wrap the cause", headErr)
	}
}

// Nothing is at the recorded place, which is fine once git has said so. Without
// an answer from git it is not.
func TestCheckOwnFolderNeedsAnswer(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	missing := filepath.Join(repo.Dir(), "missing")
	repository := discover(t, repo)

	if err := repository.checkOwnFolder(t.Context(), missing); err != nil {
		t.Errorf("error = %v, want none when git answers", err)
	}

	notEmpty := *repository.git
	notEmpty.stopDelay = 0
	notEmpty.group = grouper{kill: neverGone(), limit: time.Millisecond}

	stopNow := make(chan struct{})
	close(stopNow)

	stopped := *repository.git
	stopped.stopNow = stopNow

	unstartable := *repository.git
	unstartable.path = filepath.Join(repo.Dir(), "no-git-here")

	for name, test := range map[string]struct {
		git  Git
		want error
	}{
		"group that never empties": {notEmpty, ErrStillRunning},
		"stopped":                  {stopped, ErrStopped},
		"cannot be started":        {unstartable, os.ErrNotExist},
	} {
		other := *repository
		other.git = &test.git

		if err := other.checkOwnFolder(t.Context(), missing); !errors.Is(err, test.want) {
			t.Errorf("%s: error = %v, want %v", name, err, test.want)
		}
	}

	useScript(t, repository, "kill -KILL $$\n")

	if err := repository.checkOwnFolder(t.Context(), missing); !exitedWith(err, -1) {
		t.Errorf("git was killed: error = %v, want one about the signal", err)
	}
}
