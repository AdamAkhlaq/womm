package snapshot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestNothingIsWrittenToProject(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	worktree := repo.AddWorktree("other")

	for name, from := range map[string]*gittest.Repo{"clone": repo, "worktree": worktree} {
		from.MakeIndexStale("womm.yml")

		run := prepared(t, from, t.TempDir())

		for _, folder := range []string{repo.Dir(), worktree.Dir()} {
			gittest.AssertUnchanged(t, folder, func() {
				store := run.opened(t)
				assertExact(t, store, repo, commit)

				if _, err := store.ReadFile(t.Context(), commit, "womm.yml"); err != nil {
					t.Errorf("%s: %v", name, err)
				}

				if _, err := run.opened(t).Tree(t.Context(), commit); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			})
		}
	}
}

func TestStoreIsKeptAndShared(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	worktree := repo.AddWorktree("other")
	cacheDir := t.TempDir()

	first := prepared(t, repo, cacheDir)
	hash := run(t, first.opened(t), &git.Command{Args: []string{"hash-object", "-w", "--stdin"}, Stdin: []byte("kept")})
	before := gittest.Fingerprint(t, first.snapshots)

	for _, from := range []*gittest.Repo{repo, worktree} {
		store := prepared(t, from, cacheDir).opened(t)
		assertExact(t, store, repo, commit)

		if got := run(t, store, &git.Command{Args: []string{"cat-file", "blob", hash}}); got != "kept" {
			t.Errorf("the object holds %q", got)
		}
	}

	for _, path := range gittest.Changes(before, gittest.Fingerprint(t, first.snapshots)) {
		t.Errorf("opening the store again changed %q", path)
	}

	assertOnlyStore(t, first.snapshots)
}

func TestStoreReadsBorrowedObjects(t *testing.T) {
	t.Parallel()

	lender, commit := committed(t)
	cacheDir := t.TempDir()

	for name, objects := range map[string]string{
		"absolute": filepath.Join(lender.Dir(), ".git", "objects"),
		"relative": "../../../lender/.git/objects",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			parent := gittest.TempDir(t)
			if err := os.Symlink(lender.Dir(), filepath.Join(parent, "lender")); err != nil {
				t.Fatal(err)
			}

			repo := gittest.NewIn(t, filepath.Join(parent, "project"))
			write(t, filepath.Join(repo.Dir(), ".git", "objects", "info", "alternates"), objects+"\n")
			repo.Git("update-ref", "refs/heads/"+gittest.Branch, commit)

			assertExact(t, prepared(t, repo, cacheDir).opened(t), repo, commit)
		})
	}
}

func TestStoreOfProjectWithUnusualPath(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"with space", "line\nbreak", "\nstart", "end\n", `quo"te`, `"quoted"`, `back\slash`, "both\\n\n\"", "co:lon", "#hash", "tab\t", "return\r", "é",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.NewIn(t, filepath.Join(gittest.TempDir(t), name))
			repo.Write("a.txt", "one\n")

			commit := repo.Commit("first")
			assertExact(t, opened(t, repo), repo, commit)
		})
	}
}

func TestStoreAfterProjectMoved(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	cacheDir := t.TempDir()
	old := prepared(t, repo, cacheDir)
	old.opened(t)

	moved := repo.Dir() + "-moved"
	if err := os.Rename(repo.Dir(), moved); err != nil {
		t.Fatal(err)
	}

	assertExact(t, prepared(t, gittest.Open(t, moved), cacheDir).opened(t), gittest.Open(t, moved), commit)

	// Another project takes the old place, and with it the old store.
	replacement := gittest.NewIn(t, repo.Dir())
	replacement.Write("a.txt", "another project\n")
	next := replacement.Commit("first")

	store := prepared(t, replacement, cacheDir).opened(t)
	assertExact(t, store, replacement, next)

	if _, err := store.Exact(t.Context(), commit); !errors.Is(err, ErrUnknownCommit) {
		t.Errorf("error = %v for a commit of the project that moved away, want ErrUnknownCommit", err)
	}
}

func TestOpenRepairsAlternates(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	other := gittest.New(t)
	run := prepared(t, repo, t.TempDir())
	run.opened(t)

	info := filepath.Join(run.snapshots, "objects", "info")
	alternates := filepath.Join(info, "alternates")

	for name, damage := range map[string]func(){
		"missing":         func() { remove(t, alternates) },
		"without folder":  func() { remove(t, info) },
		"empty":           func() { write(t, alternates, "") },
		"another project": func() { write(t, alternates, filepath.Join(other.Dir(), ".git", "objects")+"\n") },
	} {
		damage()

		store, err := run.open(t.Context())
		if err != nil {
			t.Errorf("%s: %v", name, err)

			continue
		}

		assertExact(t, store, repo, commit)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()

	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRefusesWhatIsNotItsStore(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		reason string
		place  func(t *testing.T, repo *gittest.Repo, path string)
	}{
		"a file": {"is not a folder", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			write(t, path, "mine")
		}},
		"a link to nothing": {"is not a folder", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			link(t, path+"-missing", path)
		}},
		"an empty folder": {"is not a sound repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path)
			remove(t, filepath.Join(path, ".git"))
		}},
		"a half-made repository": {"is not a sound repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path, "--bare")
			remove(t, filepath.Join(path, "refs"))
		}},
		"a repository with a broken setting": {"is not a sound repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path, "--bare")
			write(t, filepath.Join(path, "config"), "[core")
		}},
		"a repository with a working tree": {"is not a sound repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path)
		}},
		"a git directory with a working tree": {"is not a bare repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			link(t, filepath.Join(gittest.New(t).Dir(), ".git"), path)
		}},
		"other objects": {"holds sha256 objects", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path, "--bare", "--object-format=sha256")
		}},
		"the project's objects": {"leads to the project's own objects", func(t *testing.T, repo *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path, "--bare")
			remove(t, filepath.Join(path, "objects"))
			link(t, filepath.Join(repo.Dir(), ".git", "objects"), filepath.Join(path, "objects"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, _ := committed(t)
			run := prepared(t, repo, t.TempDir())
			test.place(t, repo, run.snapshots)

			gittest.AssertUnchanged(t, repo.Dir(), func() {
				gittest.AssertUnchanged(t, run.cacheDir, func() {
					_, err := run.open(t.Context())
					if !errors.Is(err, ErrUnusableStore) || !strings.Contains(err.Error(), test.reason) || !strings.Contains(err.Error(), run.snapshots) {
						t.Errorf("error = %v, want one that says %q and names %s", err, test.reason, run.snapshots)
					}
				})
			})

			// What the error says to do.
			remove(t, run.snapshots)
			run.opened(t)
		})
	}
}

func link(t *testing.T, target, path string) {
	t.Helper()

	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestOpenLeavesNothingWhenItFails(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	run := prepared(t, repo, t.TempDir())

	// Something that is not a folder takes the place at the last moment.
	run.beforeRename = func() { write(t, run.snapshots, "mine") }

	if _, err := run.open(t.Context()); err == nil || !strings.Contains(err.Error(), "try again") {
		t.Errorf("error = %v, want one that gives advice", err)
	}

	assertOnlyStore(t, run.snapshots)
	remove(t, run.snapshots)

	run.beforeRename = func() {}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := run.open(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want the context's", err)
	}

	assertOnlyStore(t, run.snapshots)
	assertMissing(t, run.snapshots, "a store was made after the context ended")
}

func TestOpenWhileAnotherIsHalfWay(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	run := prepared(t, repo, t.TempDir())
	other := startHelper(t, repo, run.cacheDir, commit)

	assertMissing(t, run.snapshots, "a store that is not ready can be seen")

	store := run.opened(t)
	assertExact(t, store, repo, commit)

	before := gittest.Fingerprint(t, run.snapshots)

	other.letGo(t)
	other.assertPrints(t, repo.Git("rev-parse", "HEAD^{tree}"))

	for _, path := range gittest.Changes(before, gittest.Fingerprint(t, run.snapshots)) {
		t.Errorf("the slower womm changed %q in the store", path)
	}

	assertOnlyStore(t, run.snapshots)
}

func TestOpenByManyAtOnce(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	folders := []*gittest.Repo{repo, repo.AddWorktree("second"), repo.AddWorktree("third"), repo.AddWorktree("fourth")}
	run := prepared(t, repo, t.TempDir())

	others := make([]*helper, 0, len(folders))
	for _, folder := range folders {
		others = append(others, startHelper(t, folder, run.cacheDir, commit))
	}

	for _, other := range others {
		other.letGo(t)
	}

	for _, other := range others {
		other.assertPrints(t, repo.Git("rev-parse", "HEAD^{tree}"))
	}

	assertOnlyStore(t, run.snapshots)
	assertExact(t, run.opened(t), repo, commit)
}

func TestOpenAfterAnotherWasKilledHalfWay(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	run := prepared(t, repo, t.TempDir())
	other := startHelper(t, repo, run.cacheDir, commit)

	if err := other.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}

	if err := other.cmd.Wait(); err == nil {
		t.Error("the other womm was not killed")
	}

	assertMissing(t, run.snapshots, "the killed womm left something where the store goes")
	assertExact(t, run.opened(t), repo, commit)
}
