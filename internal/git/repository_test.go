package git

import (
	"errors"
	"fmt"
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

	git := find(t, repo.Environ())
	gitDir := filepath.Join(repo.Dir(), ".git")
	want := Repository{Root: repo.Dir(), GitDir: gitDir, CommonDir: gitDir}

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo.Dir(), link); err != nil {
		t.Fatal(err)
	}

	assertPlace(t, git, repo.Dir(), want)
	assertPlace(t, git, filepath.Join(repo.Dir(), "sub", "folder"), want)
	assertPlace(t, git, link, want)

	worktree := repo.AddWorktree("other")
	assertPlace(t, git, worktree.Dir(), Repository{
		Root: worktree.Dir(), GitDir: filepath.Join(gitDir, "worktrees", "worktree"), CommonDir: gitDir,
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
			assertPlace(t, find(t, repo.Environ()), dir, Repository{Root: dir, GitDir: gitDir, CommonDir: gitDir})
		})
	}
}

func TestDiscoverShallowClone(t *testing.T) {
	t.Parallel()

	origin, _ := committed(t)
	origin.Commit("second")

	clone := origin.Clone("--depth=1")
	dir := clone.Dir()
	gitDir := filepath.Join(dir, ".git")
	assertPlace(t, find(t, clone.Environ()), dir, Repository{Root: dir, GitDir: gitDir, CommonDir: gitDir, Shallow: true})
}

func TestDiscoverWithoutWorkingTree(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	git := find(t, repo.Environ())
	gitDir := filepath.Join(repo.Dir(), ".git")

	bare := repo.Clone("--bare").Dir()

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(bare, "refs"), link); err != nil {
		t.Fatal(err)
	}

	elsewhere, _ := committed(t)
	elsewhere.Git("config", "core.worktree", t.TempDir())

	strict := find(t, append(repo.Environ(),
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
		{"link into bare that git refuses to read", strict, link, ErrBareRepository},
		{"files kept elsewhere", git, elsewhere.Dir(), ErrOutsideWorkTree},
		{"git directory", git, gitDir, ErrInsideGitDir},
		{"inside git directory", git, filepath.Join(gitDir, "refs"), ErrInsideGitDir},
		{"missing folder", git, filepath.Join(repo.Dir(), "missing"), fs.ErrNotExist},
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
	bare := repo.Clone("--bare")
	worktree := bare.AddWorktree("other")

	assertPlace(t, find(t, repo.Environ()), worktree.Dir(), Repository{
		Root: worktree.Dir(), GitDir: filepath.Join(bare.Dir(), "worktrees", "worktree"), CommonDir: bare.Dir(),
	})

	if head, err := discover(t, worktree).Head(t.Context()); err != nil || head != (Head{Commit: commit, Branch: "other"}) {
		t.Errorf("head = %+v, %v, want %s on other", head, err, commit)
	}
}

func TestRunInSubfolder(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	worktree := repo.AddWorktree("other")
	worktree.Write("sub/b.txt", "")

	output, err := discover(t, worktree).Run(t.Context(), &Command{
		Dir: filepath.Join(worktree.Dir(), "sub"), Args: []string{"rev-parse", "--show-toplevel", "--show-prefix"},
	})
	if want := worktree.Dir() + "\nsub/\n"; err != nil || string(output) != want {
		t.Errorf("output = %q, %v, want %q", output, err, want)
	}
}

// With core.worktree set, the top of the working tree can belong to another
// repository or to none.
func TestMethodsStayWithDiscoveredRepository(t *testing.T) {
	t.Parallel()

	for name, prepare := range map[string]func(t *testing.T, root string){
		"nested in another repository": func(t *testing.T, root string) {
			t.Helper()

			outer := gittest.NewIn(t, root)
			outer.Git("remote", "add", "origin", "https://example.com/outer.git")
			outer.Write("a.txt", "outer\n")
			outer.Commit("outer")
		},
		"dotfiles": func(*testing.T, string) {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := gittest.TempDir(t)
			prepare(t, root)

			inner := gittest.NewIn(t, filepath.Join(root, "inner"))
			inner.Git("remote", "add", "origin", "https://example.com/inner.git")
			inner.Git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/inner")
			inner.Write("a.txt", "inner\n")
			commit := inner.Commit("inner")
			inner.Git("config", "core.worktree", root)

			repository := discover(t, inner)
			if want := filepath.Join(inner.Dir(), ".git"); repository.Root != root || repository.GitDir != want {
				t.Fatalf("repository = %+v, want %s with its files in %s", repository, want, root)
			}

			head, headErr := repository.Head(t.Context())
			branch, _, branchErr := repository.DefaultBranch(t.Context())
			url, _, urlErr := repository.OriginURL(t.Context())
			tree, treeErr := repository.Tree(t.Context(), commit)
			file, fileErr := repository.ReadFile(t.Context(), commit, "a.txt")
			top, topErr := repository.Run(t.Context(), &Command{Args: []string{"rev-parse", "--show-toplevel"}})

			if err := errors.Join(headErr, branchErr, urlErr, treeErr, fileErr, topErr); err != nil {
				t.Fatal(err)
			}

			if head.Commit != commit || branch != "inner" || url != "https://example.com/inner.git" || len(tree) != 1 || string(file) != "inner\n" {
				t.Errorf("read %+v, %q, %q, %v and %q, want the inner repository's", head, branch, url, tree, file)
			}

			if got := withoutLineEnd(top); got != root {
				t.Errorf("Run saw its files in %q, want %q", got, root)
			}
		})
	}
}

// A repository that git cannot use must not be reported as no repository.
func TestDiscoverBrokenRepository(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	git := find(t, repo.Environ())
	worktree := repo.AddWorktree("other")

	if err := os.RemoveAll(filepath.Join(repo.Dir(), ".git", "worktrees")); err != nil {
		t.Fatal(err)
	}

	_, err := git.Discover(t.Context(), worktree.Dir())
	if !exitedWith(err, 128) || errors.Is(err, ErrNotRepository) {
		t.Errorf("error = %v, want git's own", err)
	}
}

func TestDiscoverRefusedRepository(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Git("config", "core.repositoryFormatVersion", "99")

	git := find(t, repo.Environ())

	for _, folder := range []string{repo.Dir(), filepath.Join(repo.Dir(), ".git"), filepath.Join(repo.Dir(), ".git", "refs")} {
		if _, err := git.Discover(t.Context(), folder); !exitedWith(err, 128) {
			t.Errorf("Discover(%q): error = %v, want git's own", folder, err)
		}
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

// HEAD is moved just before each of the commands that Head runs, in turn. Any
// command that read HEAD again would mix the two states.
func TestHeadDuringCheckout(t *testing.T) {
	t.Parallel()

	for _, move := range []struct{ name, from, to string }{
		{"from detached to a branch", "", "feature"},
		{"from a branch to detached", "feature", ""},
		{"from a branch to another", "feature", "other"},
	} {
		t.Run(move.name, func(t *testing.T) {
			t.Parallel()

			repo, first := committed(t)
			heads := map[string]Head{"": {Commit: first}}

			for _, branch := range []string{"feature", "other"} {
				repo.Checkout(branch)
				heads[branch] = Head{Commit: repo.Commit(branch), Branch: branch}
			}

			for _, place := range []*gittest.Repo{repo, repo.AddWorktree("linked")} {
				assertHeadDuringMove(t, place, heads[move.from], heads[move.to])
			}
		})
	}
}

func assertHeadDuringMove(t *testing.T, repo *gittest.Repo, from, to Head) {
	t.Helper()

	const enough = 10

	for start := 1; start <= enough; start++ {
		repo.Git(moveTo(from)...)

		got, err := headMovedBefore(t, repo, start, moveTo(to))
		if err != nil || (got != from && got != to) {
			t.Errorf("moved before command %d: head = %+v, %v, want %+v or %+v", start, got, err, from, to)
		}

		// Head ran fewer commands than this, so every one has had its turn.
		if repo.Git("rev-parse", "HEAD") == from.Commit {
			if start == 1 {
				t.Error("HEAD was never moved, so this test shows nothing")
			}

			return
		}
	}

	t.Errorf("Head ran %d commands or more", enough)
}

// moveTo returns the git command that changes HEAD and nothing else.
func moveTo(head Head) []string {
	if head.Branch == "" {
		return []string{"update-ref", "--no-deref", "HEAD", head.Commit}
	}

	return []string{"symbolic-ref", "HEAD", branchPrefix + head.Branch}
}

// headMovedBefore calls Head with a git that first runs another git command when
// it is started for the given time, counted from 1.
func headMovedBefore(t *testing.T, repo *gittest.Repo, start int, command []string) (Head, error) {
	t.Helper()

	repository := discover(t, repo)
	installed := repository.git.path
	count := filepath.Join(gittest.TempDir(t), "count")
	wrapper := script(t, "git", fmt.Sprintf(`printf x >> '%s'
if [ $(wc -c < '%s') -eq %d ]; then '%s' %s || exit 99; fi
exec '%s' "$@"
`, count, count, start, installed, strings.Join(command, " "), installed))

	repository.git = &Git{path: wrapper, environment: repository.git.environment, stopDelay: repository.git.stopDelay}

	return repository.Head(t.Context())
}

// Checkouts go on for as long as it takes to read HEAD a fixed number of times.
func TestHeadWhileCheckingOut(t *testing.T) {
	t.Parallel()

	const reads = 100

	repo, first := committed(t)
	repo.Checkout("feature")
	second := repo.Commit("second")
	repository := discover(t, repo)

	heads := make(map[Head]int)
	problems := make([]error, 0)
	done := make(chan struct{})

	go func() {
		defer close(done)

		for range reads {
			head, err := repository.Head(t.Context())
			if err != nil {
				problems = append(problems, err)
			}

			heads[head]++
		}
	}()

	for reading := true; reading; {
		repo.Git("checkout", "--quiet", "--detach", gittest.Branch)
		repo.Git("checkout", "--quiet", "feature")

		select {
		case <-done:
			reading = false
		default:
		}
	}

	if err := errors.Join(problems...); err != nil {
		t.Error(err)
	}

	delete(heads, Head{Commit: first})
	delete(heads, Head{Commit: second, Branch: "feature"})

	if len(heads) != 0 {
		t.Errorf("Head gave states that never were, and how often: %+v", heads)
	}
}

func TestHeadOfUnusualReferences(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	repo.Git("tag", "--annotate", "--message=v1", "v1")
	repo.Git("update-ref", "refs/other/thing", commit)
	repo.Git("symbolic-ref", "refs/heads/alias", "refs/heads/"+gittest.Branch)

	for reference, branch := range map[string]string{
		"refs/heads/alias": gittest.Branch,
		"refs/other/thing": "",
		"refs/tags/v1":     "",
	} {
		repo.Git("symbolic-ref", "HEAD", reference)

		want := Head{Commit: commit, Branch: branch}
		if got, err := discover(t, repo).Head(t.Context()); err != nil || got != want {
			t.Errorf("HEAD on %s: head = %+v, %v, want %+v", reference, got, err, want)
		}
	}
}

// Git lists all the worktrees, and each must find itself.
func TestHeadInEachWorktree(t *testing.T) {
	t.Parallel()

	repo, first := committed(t)
	bare := filepath.Join(gittest.TempDir(t), "bare")
	repo.Git("clone", "--quiet", "--bare", ".", bare)

	assertHead := func(folder *gittest.Repo, want Head) {
		t.Helper()

		if got, err := discover(t, folder).Head(t.Context()); err != nil || got != want {
			t.Errorf("in %s: head = %+v, %v, want %+v", folder.Dir(), got, err, want)
		}
	}

	locked := repo.AddWorktree("locked")
	lockedHead := Head{Commit: locked.Commit("on locked"), Branch: "locked"}
	repo.Git("worktree", "lock", "--reason=detached\nbranch refs/heads/wrong", locked.Dir())

	detached := repo.AddWorktree("detached")
	detachedHead := Head{Commit: detached.Commit("on detached")}
	detached.Git("checkout", "--quiet", "--detach")

	unborn := repo.AddWorktree("unborn")
	unborn.Git("checkout", "--quiet", "--orphan", "fresh")

	gone := repo.AddWorktree("gone")
	if err := os.RemoveAll(gone.Dir()); err != nil {
		t.Fatal(err)
	}

	// Git still has the old path of a folder that was moved by other means.
	moved := repo.AddWorktree("moved")
	movedHead := Head{Commit: moved.Commit("on moved"), Branch: "moved"}
	newPlace := gittest.TempDir(t) + "/new\n\nplace "

	if err := os.Rename(moved.Dir(), newPlace); err != nil {
		t.Fatal(err)
	}

	assertHead(repo, Head{Commit: first, Branch: gittest.Branch})
	assertHead(locked, lockedHead)
	assertHead(detached, detachedHead)
	assertHead(gittest.Open(t, newPlace), movedHead)

	if _, err := discover(t, unborn).Head(t.Context()); !errors.Is(err, ErrNoCommits) {
		t.Errorf("error = %v, want ErrNoCommits", err)
	}

	ofBare := filepath.Join(gittest.TempDir(t), "of bare")
	gittest.Open(t, bare).Git("worktree", "add", "--quiet", "-b", "from-bare", ofBare)
	assertHead(gittest.Open(t, ofBare), Head{Commit: first, Branch: "from-bare"})
}

func TestHeadWithRelativeWorktreePath(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	worktree := repo.AddWorktree("other")
	repository := discover(t, worktree)

	// Git before 2.48 neither writes a relative path nor resolves it.
	if _, err := repository.run(t.Context(), "worktree", "repair", "--relative-paths", worktree.Dir()); err != nil {
		t.Skip("this git has no relative worktree paths")
	}

	if recorded, err := os.ReadFile(filepath.Join(repository.GitDir, "gitdir")); err != nil || filepath.IsAbs(string(recorded)) {
		t.Fatalf("git recorded %q, %v, want a relative path", recorded, err)
	}

	want := Head{Commit: commit, Branch: "other"}
	if got, err := discover(t, worktree).Head(t.Context()); err != nil || got != want {
		t.Errorf("head = %+v, %v, want %+v", got, err, want)
	}
}

func TestHeadWithoutOneWorktreeEntry(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	worktree := repo.AddWorktree("other")
	second := repo.AddWorktree("second")
	repository := discover(t, worktree)
	record := filepath.Join(repository.GitDir, "gitdir")

	// Two worktrees that claim one path cannot be told apart.
	if err := os.WriteFile(record, []byte(second.Dir()+"/.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if head, err := repository.Head(t.Context()); err == nil || !strings.Contains(err.Error(), "git lists 2 worktrees") {
		t.Errorf("with a shared path: head = %+v, %v, want an error", head, err)
	}

	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}

	if head, err := repository.Head(t.Context()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without a path: head = %+v, %v, want an error", head, err)
	}
}

func TestHeadOnDamagedBranch(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Write(".git/refs/heads/"+gittest.Branch, "damaged\n")

	if head, err := discover(t, repo).Head(t.Context()); !errors.Is(err, errUnreadableHead) {
		t.Errorf("head = %+v, %v, want errUnreadableHead", head, err)
	}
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

	if err := os.Remove(filepath.Join(repo.Dir(), ".git", "objects", commit[:2], commit[2:])); err != nil {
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

	clone := origin.Clone()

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
		{"empty address", [][2]string{{"remote.origin.url", ""}}, ""},
		{"address cleared again", [][2]string{{"remote.origin.url", address}, {"remote.origin.url", ""}}, ""},
		{"plain", [][2]string{{"remote.origin.url", address}}, address},
		{"rewritten by the developer's own config", [][2]string{{"remote.origin.url", "gh:owner/project.git"}}, address},
		{"separate push address", [][2]string{{"remote.origin.url", address}, {"remote.origin.pushurl", "elsewhere"}}, address},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			for _, setting := range test.config {
				repo.Git("config", "--add", setting[0], setting[1])
			}

			repository, err := find(t, append(repo.Environ(), "GIT_CONFIG_GLOBAL="+global)).Discover(t.Context(), repo.Dir())
			if err != nil {
				t.Fatal(err)
			}

			url, found, err := repository.OriginURL(t.Context())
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
		git := find(t, repo.Environ())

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

	gittest.AssertUnchanged(t, repo.Dir(), func() {
		gittest.AssertUnchanged(t, worktree.Dir(), func() {
			readEverything(repo.Dir())
			readEverything(worktree.Dir())
		})
	})
}
