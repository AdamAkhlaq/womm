package snapshot

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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

				if _, err := store.ReadFileUpTo(t.Context(), commit, "womm.yml", 100); err != nil {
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
	hash := gitOutput(t, first.opened(t), &git.Command{Args: []string{"hash-object", "-w", "--stdin"}, Stdin: []byte("kept")})
	before := gittest.Fingerprint(t, first.snapshots)

	for _, from := range []*gittest.Repo{repo, worktree} {
		store := prepared(t, from, cacheDir).opened(t)
		assertExact(t, store, repo, commit)

		if got := gitOutput(t, store, &git.Command{Args: []string{"cat-file", "blob", hash}}); got != "kept" {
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

// renamed gives a folder another name and returns its new path.
func renamed(t *testing.T, path, name string) string {
	t.Helper()

	to := filepath.Join(filepath.Dir(path), name)
	if err := os.Rename(path, to); err != nil {
		t.Fatal(err)
	}

	return to
}

func TestStoreOfProjectWithUnusualPath(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"with space", "line\nbreak", "\nstart", "end\n", `quo"te`, `"quoted"`, `back\slash`, "both\\n\n\"", "co:lon", "#hash", "tab\t", "return\r", "é",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			made, commit := committed(t)
			repo := gittest.Open(t, renamed(t, made.Dir(), name))
			assertExact(t, prepared(t, repo, t.TempDir()).opened(t), repo, commit)
		})
	}
}

var twoCommits = &template{make: func(repo *gittest.Repo) {
	var made history

	made.commit(writes("file", "new\n"), made.commit(writes("file", "old\n")))
	made.makeIn(repo, nil)
	checkOut(repo, gittest.Branch)
}}

// Most tests use ready, so only this one opens the store for such projects. What
// is wrong with a commit is for Exact to say, and Open is not to look.
func TestOpenForUnusualProject(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(t *testing.T, repo *gittest.Repo) *gittest.Repo
		want   error
	}{
		"no commit": {want: ErrUnknownCommit, change: func(t *testing.T, _ *gittest.Repo) *gittest.Repo {
			t.Helper()
			empty, _ := emptyProjects["sha1"].copy(t)

			return empty
		}},
		"shallow": {change: func(_ *testing.T, repo *gittest.Repo) *gittest.Repo { return repo.Clone("--depth=1") }},
		"a file is missing": {want: ErrIncompleteCommit, change: func(t *testing.T, repo *gittest.Repo) *gittest.Repo {
			t.Helper()
			remove(t, objectPath(t, repo, "HEAD:file"))

			return repo
		}},
		"an older commit is missing": {change: func(t *testing.T, repo *gittest.Repo) *gittest.Repo {
			t.Helper()
			remove(t, objectPath(t, repo, "HEAD^"))

			return repo
		}},
		"a branch without its commit": {change: func(t *testing.T, repo *gittest.Repo) *gittest.Repo {
			t.Helper()
			write(t, filepath.Join(repo.Dir(), ".git", "refs", "heads", "gone"), strings.Repeat("1", sha1Length)+"\n")

			return repo
		}},
		"a damaged index": {change: func(t *testing.T, repo *gittest.Repo) *gittest.Repo {
			t.Helper()
			write(t, filepath.Join(repo.Dir(), ".git", "index"), "damaged")

			return repo
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit := twoCommits.copy(t)
			repo = test.change(t, repo)
			store := prepared(t, repo, t.TempDir()).opened(t)

			if test.want == nil {
				assertExact(t, store, repo, commit)
			} else if _, err := store.Exact(t.Context(), commit); !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}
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
	want := filepath.Join(repo.Dir(), ".git", "objects") + "\n"

	for name, damage := range map[string]func(){
		"missing":        func() { remove(t, alternates) },
		"without folder": func() { remove(t, info) },
		"empty":          func() { write(t, alternates, "") },
		"longer": func() {
			write(t, alternates, want+"/missing\n")
		},
		"another project": func() { write(t, alternates, filepath.Join(other.Dir(), ".git", "objects")+"\n") },
	} {
		damage()

		store, err := run.open(t.Context())
		if err != nil {
			t.Errorf("%s: %v", name, err)

			continue
		}

		assertExact(t, store, repo, commit)

		got, err := os.ReadFile(alternates) //nolint:gosec // The path is in the test's own folder.
		if err != nil || string(got) != want {
			t.Errorf("%s: the alternates are %q, %v, want %q", name, got, err, want)
		}
	}
}

func makePipe(t *testing.T, path string) {
	t.Helper()

	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

// openPipe makes a named pipe and holds both ends of it open.
func openPipe(t *testing.T, path string) *os.File {
	t.Helper()
	makePipe(t, path)

	pipe, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The path is in the test's own folder.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = pipe.Close() })

	return pipe
}

// whenStarted makes a named pipe and calls tell once a script has written a line
// to it. After over, which the test calls when no script can come any more, it
// never does. A test that ends before it calls over is over too.
//
// The test holds both ends for all that time. Opening one alone waits for the
// other, and where a signal interrupts that on macOS just when the script comes,
// the pipe is closed again and what the script wrote is lost.
func whenStarted(t *testing.T, tell func()) (path string, over func()) {
	t.Helper()

	const end = "over\n"

	path = filepath.Join(t.TempDir(), "started")
	pipe := openPipe(t, path)
	done := make(chan struct{})

	go func() {
		defer close(done)

		line, err := bufio.NewReader(pipe).ReadString('\n')
		if err != nil {
			t.Error(err)

			return
		}

		if line != end {
			tell()
		}
	}()

	over = sync.OnceFunc(func() {
		if _, err := pipe.WriteString(end); err != nil {
			t.Error(err)
		}

		<-done
	})

	// This runs before the pipe is closed, so the reader never outlives the test.
	t.Cleanup(over)

	return path, over
}

// Opening the first pipe in the ordinary way would wait for a writer, and
// reading the second for what its writer sends.
func TestReadRegularNeverWaits(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	quiet, open := filepath.Join(folder, "quiet"), filepath.Join(folder, "open")

	makePipe(t, quiet)
	openPipe(t, open)

	for _, path := range []string{quiet, open, folder} {
		if got, err := readRegular(path); err == nil {
			t.Errorf("%s: got %q, want an error", path, got)
		}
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
		"a file": {"is not a real folder", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			write(t, path, "mine")
		}},
		"a link to nothing": {"is not a real folder", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			link(t, path+"-missing", path)
		}},
		"an empty folder": {"has no real folder objects", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path)
			remove(t, filepath.Join(path, ".git"))
		}},
		"a half-made repository": {"is not a sound repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			copyBare(t, path)
			remove(t, filepath.Join(path, "refs"))
		}},
		"a repository with a broken setting": {"is not a sound repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			copyBare(t, path)
			write(t, filepath.Join(path, "config"), "[core")
		}},
		"a repository with damaged references": {"is not a sound repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			copyBare(t, path)
			write(t, filepath.Join(path, "packed-refs"), "damaged\n")
		}},
		"a repository with a working tree": {"has no real folder objects", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path)
		}},
		"a git directory with a working tree": {"is not a bare repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()

			if err := os.Rename(filepath.Join(gittest.New(t).Dir(), ".git"), path); err != nil {
				t.Fatal(err)
			}
		}},
		"a named pipe for alternates": {"has something other than a file at", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			copyBare(t, path)

			// With a writer, a git that opens the pipe ends when this process does.
			openPipe(t, filepath.Join(path, "objects", "info", "alternates"))
		}},
		"a folder for alternates": {"has something other than a file at", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			copyBare(t, path)

			if err := os.Mkdir(filepath.Join(path, "objects", "info", "alternates"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		"a repository that does not say what it is": {"is not a bare repository", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			copyBare(t, path)
			write(t, filepath.Join(path, "config"), "")
		}},
		"other objects": {"holds sha256 objects", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			gittest.NewIn(t, path, "--bare", "--object-format=sha256")
		}},
		"a link to a bare repository": {"is not a real folder", func(t *testing.T, _ *gittest.Repo, path string) {
			t.Helper()
			link(t, gittest.New(t, "--bare").Dir(), path)
		}},
		"a link to the project's objects/info": {"has no real folder objects/info", func(t *testing.T, repo *gittest.Repo, path string) {
			t.Helper()
			copyBare(t, path)
			remove(t, filepath.Join(path, "objects", "info"))
			link(t, filepath.Join(repo.Dir(), ".git", "objects", "info"), filepath.Join(path, "objects", "info"))
		}},
		"a link to the project's objects": {"has no real folder objects", func(t *testing.T, repo *gittest.Repo, path string) {
			t.Helper()
			copyBare(t, path)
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

var bareProject = &template{initArgs: []string{"--bare"}}

func copyBare(t *testing.T, path string) {
	t.Helper()

	repo, _ := bareProject.copy(t)
	if err := os.Rename(repo.Dir(), path); err != nil {
		t.Fatal(err)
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

	if _, err := run.open(t.Context()); !errors.Is(err, syscall.ENOTDIR) || !strings.Contains(err.Error(), "try again") {
		t.Errorf("error = %v, want the reason and advice", err)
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

	// The context ends between making the store and looking at it.
	ctx, cancel = context.WithCancel(t.Context())
	run.beforeRename = cancel

	if _, err := run.open(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnusableStore) {
		t.Errorf("error = %v, want the context's and not a complaint about the store", err)
	}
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
