package git

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func assertPlace(t *testing.T, git *Git, folder string, want Repository) {
	t.Helper()

	got, err := git.Discover(t.Context(), folder)
	if err != nil {
		t.Error(err)

		return
	}

	want.git = git
	if *got != want {
		t.Errorf("Discover(%q) = %+v, want %+v", folder, *got, want)
	}
}

func TestDiscover(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Write("sub/folder/b.txt", "")

	git := find(t, repo.Environ)
	gitDir := filepath.Join(repo.Dir, ".git")
	want := Repository{Root: repo.Dir, GitDir: gitDir, CommonDir: gitDir}

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo.Dir, link); err != nil {
		t.Fatal(err)
	}

	assertPlace(t, git, repo.Dir, want)
	assertPlace(t, git, filepath.Join(repo.Dir, "sub", "folder"), want)
	assertPlace(t, git, link, want)

	worktree := repo.AddWorktree("other")
	assertPlace(t, git, worktree.Dir, Repository{
		Root: worktree.Dir, GitDir: filepath.Join(gitDir, "worktrees", "worktree"), CommonDir: gitDir,
	})
}

func TestDiscoverUnusualFolderNames(t *testing.T) {
	t.Parallel()

	for name, folder := range map[string]string{
		"spaces":                   " a b ",
		"line breaks":              "a\nb\n",
		"bytes that are not UTF-8": "a\xff",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(gittest.TempDir(t), folder)
			if err := os.Mkdir(dir, 0o700); err != nil {
				if runtime.GOOS == "darwin" {
					t.Skipf("this file system refuses the name: %v", err)
				}

				t.Fatal(err)
			}

			repo := gittest.NewIn(t, dir)
			gitDir := filepath.Join(dir, ".git")
			assertPlace(t, find(t, repo.Environ), dir, Repository{Root: dir, GitDir: gitDir, CommonDir: gitDir})
		})
	}
}

func TestDiscoverShallowClone(t *testing.T) {
	t.Parallel()

	origin, _ := committed(t)
	origin.Commit("second")

	parent := gittest.TempDir(t)
	dir := filepath.Join(parent, "clone")
	origin.Git("clone", "--quiet", "--depth=1", "file://"+origin.Dir, dir)

	gitDir := filepath.Join(dir, ".git")
	assertPlace(t, find(t, origin.Environ), dir, Repository{Root: dir, GitDir: gitDir, CommonDir: gitDir, Shallow: true})
}

func TestDiscoverWithoutWorkingTree(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	git := find(t, repo.Environ)
	gitDir := filepath.Join(repo.Dir, ".git")

	bare := filepath.Join(gittest.TempDir(t), "bare")
	repo.Git("clone", "--quiet", "--bare", repo.Dir, bare)

	strict := find(t, append(repo.Environ,
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.bareRepository", "GIT_CONFIG_VALUE_0=explicit"))

	for _, test := range []struct {
		name   string
		git    *Git
		folder string
		want   error
	}{
		{"outside", git, t.TempDir(), ErrNotRepository},
		{"bare", git, bare, ErrBareRepository},
		{"inside bare", git, filepath.Join(bare, "refs"), ErrBareRepository},
		{"bare that git refuses to read", strict, bare, ErrBareRepository},
		{"git directory", git, gitDir, ErrInsideGitDir},
		{"inside git directory", git, filepath.Join(gitDir, "refs"), ErrInsideGitDir},
		{"missing folder", git, filepath.Join(repo.Dir, "missing"), fs.ErrNotExist},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := test.git.Discover(t.Context(), test.folder)
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}

			if !strings.Contains(err.Error(), test.folder) {
				t.Errorf("error = %q, want it to name %s", err, test.folder)
			}
		})
	}
}

func TestDiscoverWorktreeOfBareRepository(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	parent := gittest.TempDir(t)
	bare, worktree := filepath.Join(parent, "bare"), filepath.Join(parent, "worktree")

	repo.Git("clone", "--quiet", "--bare", repo.Dir, bare)
	repo.Git("--git-dir="+bare, "worktree", "add", "--quiet", "--detach", worktree, commit)

	assertPlace(t, find(t, repo.Environ), worktree, Repository{
		Root: worktree, GitDir: filepath.Join(bare, "worktrees", "worktree"), CommonDir: bare,
	})
}

// A repository that git cannot use must not be reported as no repository.
func TestDiscoverBrokenRepository(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	git := find(t, repo.Environ)
	worktree := repo.AddWorktree("other")

	if err := os.RemoveAll(filepath.Join(repo.Dir, ".git", "worktrees")); err != nil {
		t.Fatal(err)
	}

	_, err := git.Discover(t.Context(), worktree.Dir)
	if !exitedWith(err, 128) || errors.Is(err, ErrNotRepository) {
		t.Errorf("error = %v, want git's own", err)
	}
}

func TestHead(t *testing.T) {
	t.Parallel()

	repo, first := committed(t)
	repo.Checkout("feat/one")
	second := repo.Commit("second")
	worktree := repo.AddWorktree("other")

	assertHead := func(repo *gittest.Repo, want Head) {
		t.Helper()

		if got, err := discover(t, repo).Head(t.Context()); err != nil || got != want {
			t.Errorf("head = %+v, %v, want %+v", got, err, want)
		}
	}

	assertHead(repo, Head{Commit: second, Branch: "feat/one"})
	assertHead(worktree, Head{Commit: second, Branch: "other"})

	repo.Git("checkout", "--quiet", "--detach", first)
	assertHead(repo, Head{Commit: first})
}

func TestHeadWithoutCommits(t *testing.T) {
	t.Parallel()

	empty := gittest.New(t)
	orphan, _ := committed(t)
	orphan.Git("checkout", "--quiet", "--orphan", "fresh")

	for name, repo := range map[string]*gittest.Repo{"new repository": empty, "orphan branch": orphan} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := discover(t, repo).Head(t.Context()); !errors.Is(err, ErrNoCommits) {
				t.Errorf("error = %v, want ErrNoCommits", err)
			}
		})
	}
}

func TestHeadWithMissingCommit(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	repository := discover(t, repo)

	if err := os.Remove(filepath.Join(repo.Dir, ".git", "objects", commit[:2], commit[2:])); err != nil {
		t.Fatal(err)
	}

	_, err := repository.Head(t.Context())
	if !exitedWith(err, 128) {
		t.Errorf("error = %v, want git's own", err)
	}
}

func TestDefaultBranch(t *testing.T) {
	t.Parallel()

	origin, _ := committed(t)
	origin.Git("branch", "--move", "release/next")

	dir := filepath.Join(gittest.TempDir(t), "clone")
	origin.Git("clone", "--quiet", origin.Dir, dir)

	clone := &gittest.Repo{Dir: dir, Environ: origin.Environ}

	if branch, recorded, err := discover(t, clone).DefaultBranch(t.Context()); err != nil || !recorded || branch != "release/next" {
		t.Errorf("clone: %q, %t, %v, want release/next", branch, recorded, err)
	}

	if branch, recorded, err := discover(t, origin).DefaultBranch(t.Context()); err != nil || recorded || branch != "" {
		t.Errorf("no origin: %q, %t, %v, want not recorded", branch, recorded, err)
	}
}

func TestOriginURL(t *testing.T) {
	t.Parallel()

	const address = "git@github.com:owner/project.git"

	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[url \"git@github.com:\"]\n\tinsteadOf = gh:\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name   string
		config [][2]string
		want   string
	}{
		{"no remote", nil, ""},
		{"another remote", [][2]string{{"remote.upstream.url", address}}, ""},
		{"no address", [][2]string{{"remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"}}, ""},
		{"plain", [][2]string{{"remote.origin.url", address}}, address},
		{"rewritten by the developer's own config", [][2]string{{"remote.origin.url", "gh:owner/project.git"}}, address},
		{"separate push address", [][2]string{{"remote.origin.url", address}, {"remote.origin.pushurl", "elsewhere"}}, address},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			for _, setting := range test.config {
				repo.Git("config", setting[0], setting[1])
			}

			repo.Environ = append(repo.Environ, "GIT_CONFIG_GLOBAL="+global)

			url, found, err := discover(t, repo).OriginURL(t.Context())
			if err != nil || url != test.want || found != (test.want != "") {
				t.Errorf("origin = %q, %t, %v, want %q", url, found, err, test.want)
			}
		})
	}
}

func TestNothingIsWritten(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Git("remote", "add", "origin", "https://example.com/owner/project.git")
	repo.Git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	worktree := repo.AddWorktree("other")
	repo.MakeIndexStale("a.txt")
	worktree.MakeIndexStale("a.txt")

	readEverything := func(folder string) {
		git := find(t, repo.Environ)

		repository, err := git.Discover(t.Context(), folder)
		if err != nil {
			t.Fatal(err)
		}

		head, err := repository.Head(t.Context())
		if err != nil {
			t.Fatal(err)
		}

		_, recorded, branchErr := repository.DefaultBranch(t.Context())
		_, found, originErr := repository.OriginURL(t.Context())
		_, treeErr := repository.Tree(t.Context(), head.Commit)
		_, fileErr := repository.ReadFile(t.Context(), head.Commit, "a.txt")
		_, missingErr := repository.ReadFile(t.Context(), head.Commit, "missing")

		if err := errors.Join(branchErr, originErr, treeErr, fileErr); err != nil || !recorded || !found || !errors.Is(missingErr, ErrFileNotInCommit) {
			t.Errorf("a function did not do its work: recorded %t, found %t, %v, %v", recorded, found, err, missingErr)
		}
	}

	gittest.AssertUnchanged(t, repo.Dir, func() {
		gittest.AssertUnchanged(t, worktree.Dir, func() {
			readEverything(repo.Dir)
			readEverything(worktree.Dir)
		})
	})
}
