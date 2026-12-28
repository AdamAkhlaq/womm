package snapshot

import (
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestExact(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			repo, first := committed(t, "--object-format="+format)
			repo.Write("womm.yml", "version: 2\n")
			head := repo.Commit("second")
			store := opened(t, repo)

			assertExact(t, store, repo, head)
			assertExact(t, store, repo, first)

			for commit, want := range map[string]string{first: "version: 1\n", head: "version: 2\n"} {
				if got, err := store.ReadFile(t.Context(), commit, "womm.yml"); err != nil || string(got) != want {
					t.Errorf("womm.yml = %q, %v, want %q", got, err, want)
				}
			}

			entries, err := store.Tree(t.Context(), head)
			if err != nil {
				t.Fatal(err)
			}

			paths := make([]string, 0, len(entries))
			for _, entry := range entries {
				paths = append(paths, entry.Path)
			}

			if want := []string{"src/deep/a.txt", "womm.yml"}; !slices.Equal(paths, want) {
				t.Errorf("the tree holds %q, want %q", paths, want)
			}
		})
	}
}

func TestExactOfUnusualCommits(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	empty := repo.Commit("nothing")

	repo.Git("update-index", "--add", "--cacheinfo", "160000,"+empty[:39]+"0,submodule")
	repo.Git("commit", "--quiet", "--message=submodule")

	store := opened(t, repo)
	assertExact(t, store, repo, empty)
	// A submodule's commit is not in the project, and refusing it is not decided
	// here.
	assertExact(t, store, repo, repo.Git("rev-parse", "HEAD"))
}

func TestExactInShallowClone(t *testing.T) {
	t.Parallel()

	repo, first := committed(t)
	repo.Write("womm.yml", "version: 2\n")
	head := repo.Commit("second")

	clone := repo.Clone("--depth=1")
	store := opened(t, clone)
	assertExact(t, store, clone, head)

	if _, err := store.Exact(t.Context(), first); !errors.Is(err, ErrUnknownCommit) {
		t.Errorf("error = %v for a commit beyond the shallow history, want ErrUnknownCommit", err)
	}
}

func TestExactRefuses(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	repo.Git("tag", "--annotate", "--message=tag", "v1")

	store := opened(t, repo)

	for name, test := range map[string]struct {
		commit string
		want   error
	}{
		"an unknown hash":              {strings.Repeat("1", 40), ErrUnknownCommit},
		"a hash of the other length":   {commit + strings.Repeat("1", 24), ErrNotFullHash},
		"nothing":                      {"", ErrNotFullHash},
		"a short hash":                 {commit[:12], ErrNotFullHash},
		"a hash in capitals":           {strings.ToUpper(commit), ErrNotFullHash},
		"a branch":                     {gittest.Branch, ErrNotFullHash},
		"HEAD":                         {"HEAD", ErrNotFullHash},
		"a hash and something after":   {commit + "\n", ErrNotFullHash},
		"a tree":                       {repo.Git("rev-parse", "HEAD^{tree}"), ErrNotCommit},
		"a file":                       {repo.Git("rev-parse", "HEAD:womm.yml"), ErrNotCommit},
		"a tag that leads to a commit": {repo.Git("rev-parse", "v1"), ErrNotCommit},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := store.Exact(t.Context(), test.commit)
			if !errors.Is(err, test.want) || got != (Snapshot{}) {
				t.Errorf("got %+v and %v, want %v", got, err, test.want)
			}

			// Git printed nothing here that the advice could be about.
			if strings.Contains(err.Error(), "alternates") {
				t.Errorf("error = %v, want no word about alternates", err)
			}
		})
	}
}

// 40 digits are a full hash in most projects, and an abbreviation here.
func TestAbbreviatedSHA256IsRefused(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t, "--object-format=sha256")
	store := opened(t, repo)
	short := commit[:40]

	_, exactErr := store.Exact(t.Context(), short)
	_, treeErr := store.Tree(t.Context(), short)
	_, readErr := store.ReadFile(t.Context(), short, "womm.yml")

	for name, err := range map[string]error{"Exact": exactErr, "Tree": treeErr, "ReadFile": readErr} {
		if !errors.Is(err, ErrNotFullHash) {
			t.Errorf("%s: error = %v, want ErrNotFullHash", name, err)
		}
	}
}

func TestExactInPartialClone(t *testing.T) {
	t.Parallel()

	repo, first := committed(t)
	repo.Write("womm.yml", "version: 2\n")
	head := repo.Commit("second")

	for _, filter := range []string{"blob:none", "tree:0"} {
		t.Run(filter, func(t *testing.T) {
			t.Parallel()

			// The checkout fetches what HEAD needs, and nothing older.
			clone := repo.Clone("--filter=" + filter)
			run := prepared(t, clone, t.TempDir())

			gittest.AssertUnchanged(t, clone.Dir(), func() {
				store := run.opened(t)
				assertExact(t, store, repo, head)

				if _, err := store.Exact(t.Context(), first); !errors.Is(err, ErrIncompleteCommit) {
					t.Errorf("error = %v, want ErrIncompleteCommit", err)
				}
			})

			// What the error says to do.
			clone.Git("fetch", "--quiet", "--refetch", "--no-filter", "origin")
			assertExact(t, run.opened(t), repo, first)
		})
	}
}

func TestExactInDamagedProject(t *testing.T) {
	t.Parallel()

	for _, lost := range []string{"HEAD^{tree}", "HEAD:src", "HEAD:src/deep", "HEAD:src/deep/a.txt"} {
		t.Run(lost, func(t *testing.T) {
			t.Parallel()

			repo, commit := committed(t)
			hash := repo.Git("rev-parse", lost)

			if err := os.Remove(filepath.Join(repo.Dir(), ".git", "objects", hash[:2], hash[2:])); err != nil {
				t.Fatal(err)
			}

			if _, err := opened(t, repo).Exact(t.Context(), commit); !errors.Is(err, ErrIncompleteCommit) {
				t.Errorf("error = %v, want ErrIncompleteCommit", err)
			}
		})
	}
}

func TestExactAfterProjectWasRepackedAndPruned(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	store := opened(t, repo)

	repo.Git("gc", "--quiet", "--prune=now")
	assertExact(t, store, repo, commit)

	// The developer rewrites the commit and removes every trace of the old one.
	repo.Git("commit", "--quiet", "--amend", "--message=rewritten")
	repo.Git("reflog", "expire", "--expire=now", "--all")
	repo.Git("gc", "--quiet", "--prune=now")

	if _, err := store.Exact(t.Context(), commit); !errors.Is(err, ErrUnknownCommit) {
		t.Errorf("error = %v for a commit that was pruned, want ErrUnknownCommit", err)
	}

	assertExact(t, store, repo, repo.Git("rev-parse", "HEAD"))
}

// objectPath returns the file of a loose object, which can then be written.
func objectPath(t *testing.T, repo *gittest.Repo, name string) string {
	t.Helper()

	hash := repo.Git("rev-parse", name)
	path := filepath.Join(repo.Dir(), ".git", "objects", hash[:2], hash[2:])

	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func assertUnreadable(t *testing.T, store *Store, commit, reason string) {
	t.Helper()

	got, err := store.Exact(t.Context(), commit)
	if !errors.Is(err, ErrUnreadable) || !strings.Contains(err.Error(), reason) || !strings.Contains(err.Error(), "commit "+commit) || got != (Snapshot{}) {
		t.Errorf("got %+v and %v, want ErrUnreadable with the commit and git's reason, which has %q in it", got, err, reason)
	}
}

func TestExactWithDamagedObject(t *testing.T) {
	t.Parallel()

	for content, damage := range map[string]string{"empty": "", "garbage": "garbage"} {
		for _, object := range []string{"HEAD", "HEAD^{tree}", "HEAD:src", "HEAD:src/deep"} {
			t.Run(content+" "+object, func(t *testing.T) {
				t.Parallel()

				repo, commit := committed(t)
				hash := repo.Git("rev-parse", object)
				path := objectPath(t, repo, object)

				// Git names the file of a folder's object, whose folder is the start of
				// the hash.
				reason := hash[2:]
				if object == "HEAD" {
					reason = "object " + hash
				}

				// Without the folder, git does not see that this is missing.
				remove(t, objectPath(t, repo, "HEAD:src/deep/a.txt"))
				write(t, path, damage)

				assertUnreadable(t, opened(t, repo), commit, reason)
			})
		}
	}
}

// One object cannot be a file and a folder. Listing the tree does not notice.
func TestExactOfContradictoryTree(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	folder := repo.Git("rev-parse", "HEAD:src")

	hash, err := hex.DecodeString(folder)
	if err != nil {
		t.Fatal(err)
	}

	tree := repo.GitInput([]byte("100644 file\x00"+string(hash)+"40000 folder\x00"+string(hash)),
		"hash-object", "-t", "tree", "-w", "--stdin", "--literally")

	assertUnreadable(t, opened(t, repo), repo.Git("commit-tree", "-m", "damaged", tree), folder)
}

func TestExactAtEndOfLongChain(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	cacheDir := t.TempDir()

	// Each clone borrows from the one before. Git follows six such steps.
	for step := 1; step <= 6; step++ {
		repo = borrowFrom(t, repo)

		if step == 5 {
			assertExact(t, prepared(t, repo, cacheDir).opened(t), repo, commit)
		}
	}

	// Work that only a pack holds and nothing refers to any more.
	repo.Write("womm.yml", "stashed\n")
	repo.Git("stash", "--quiet")
	stash := repo.Git("rev-parse", "refs/stash")
	repo.Git("repack", "-a", "-d", "-l", "--quiet")
	repo.Git("stash", "drop", "--quiet")

	run := prepared(t, repo.AddWorktree("other"), cacheDir)

	_, err := run.opened(t).Exact(t.Context(), commit)
	if !errors.Is(err, ErrUnknownCommit) {
		t.Fatalf("error = %v, want ErrUnknownCommit", err)
	}

	for _, want := range []string{"too deep", "`git repack -a` in them first", "run `git repack -a` in the project", "`git rev-parse --git-path objects/info/alternates`"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it to contain %q", err, want)
		}
	}

	// What the error says to do, in a linked worktree.
	worktree := gittest.Open(t, run.folder)
	worktree.Git("repack", "-a", "--quiet")
	remove(t, worktree.Git("rev-parse", "--git-path", "objects/info/alternates"))
	assertExact(t, run.opened(t), repo, commit)

	if got := repo.Git("show", stash+":womm.yml"); got != "stashed" {
		t.Errorf("the dropped stash holds %q", got)
	}
}

// The advice for a long chain ends with the project no longer borrowing. A clone
// that borrows from it then loses what it read through it, unless it has copies.
func TestAdviceForClonesThatBorrowFromProject(t *testing.T) {
	t.Parallel()

	for name, repackFirst := range map[string]bool{"followed": true, "without the first step": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lender, _ := committed(t)
			lender.Checkout("gone")
			lender.Write("a.txt", "only on this branch\n")
			commit := lender.Commit("second")

			project := borrowFrom(t, lender)
			borrower := borrowFrom(t, project)

			// The project no longer refers to the commit. The borrower still does.
			project.Git("checkout", "--quiet", "-b", gittest.Branch, "origin/"+gittest.Branch)
			project.Git("branch", "-D", "--quiet", "gone")
			project.Git("branch", "-D", "--quiet", "--remotes", "origin/gone", "origin/HEAD")
			project.Git("reflog", "expire", "--expire=now", "--all")

			if repackFirst {
				borrower.Git("repack", "-a", "--quiet")
			}

			project.Git("repack", "-a", "--quiet")
			remove(t, filepath.Join(project.Dir(), ".git", "objects", "info", "alternates"))

			answer := borrower.GitInput([]byte(commit+"\n"), "cat-file", "--batch-check=%(objecttype)")
			if kept := answer == "commit"; kept != repackFirst {
				t.Errorf("git says %q of the borrower's commit, want it kept: %t", answer, repackFirst)
			}
		})
	}
}

func borrowFrom(t *testing.T, repo *gittest.Repo) *gittest.Repo {
	t.Helper()

	dir := filepath.Join(gittest.TempDir(t), "clone")
	repo.Git("clone", "--quiet", "--shared", repo.Dir(), dir)

	return gittest.Open(t, dir)
}

// With a promisor remote in the global file, git tries to fetch what is missing
// and fails in another way than for an ordinary missing object.
func TestExactWithGlobalPromisorRemote(t *testing.T) {
	t.Parallel()

	repo, first := committed(t)
	repo.Write("womm.yml", "version: 2\n")
	repo.Commit("second")

	clone := repo.Clone("--filter=blob:none")
	run := prepared(t, clone, t.TempDir())

	clone.Git("config", "--global", "remote.test.url", "file://"+repo.Dir())
	clone.Git("config", "--global", "remote.test.promisor", "true")
	clone.Git("config", "--global", "remote.test.partialCloneFilter", "blob:none")

	gittest.AssertUnchanged(t, clone.Dir(), func() {
		if _, err := run.opened(t).Exact(t.Context(), first); !errors.Is(err, ErrIncompleteCommit) {
			t.Errorf("error = %v, want ErrIncompleteCommit", err)
		}
	})
}

// Git may print a warning that has nothing to do with the object it looks for.
func TestExactKeepsItsAdviceDespiteWarnings(t *testing.T) {
	t.Parallel()

	for place, run := range hostile(t, [][2]string{{"core.fsync", "nonsense"}}) {
		commit, store := head(t, run), run.opened(t)

		entries, err := store.Tree(t.Context(), commit)
		if err != nil {
			t.Fatal(err)
		}

		lost := entries[0].Hash
		remove(t, filepath.Join(run.project.CommonDir, "objects", lost[:2], lost[2:]))

		unknown := strings.Repeat("1", len(commit))

		for asked, want := range map[string]struct {
			err   error
			names string
		}{
			unknown: {ErrUnknownCommit, unknown},
			commit:  {ErrIncompleteCommit, lost},
		} {
			_, err := store.Exact(t.Context(), asked)
			if !errors.Is(err, want.err) || errors.Is(err, ErrUnreadable) {
				t.Errorf("%s: error = %v, want %v", place, err, want.err)

				continue
			}

			for _, part := range []string{asked, want.names, "core.fsync"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("%s: error = %v, want it to contain %q", place, err, part)
				}
			}
		}
	}
}

func TestExactWhenGitMisbehaves(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		command, answer, want string
		unknown               bool
	}{
		"looking up the commit fails": {"--batch-check", "exit 3", "exit code 3", false},
		"looking up the tree fails":   {"^{tree}", "exit 3", "exit code 3", false},
		"the tree is not a hash":      {"^{tree}", "echo nonsense; exit 0", "nonsense", false},
		"the tree is not there":       {"^{tree}", "exit 0", "not a full hash", false},
		"a signal ends the search":    {"cat-file -e", "kill -KILL $$", ErrUnreadable.Error(), true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := script(t, "git", "case \"$*\" in *'"+test.command+"'*) "+test.answer+" ;; esac\nexec '"+installed+"' \"$@\"\n")
			repo, commit := committed(t)
			store := prepared(t, repo, t.TempDir(), "PATH="+filepath.Dir(fake)).opened(t)

			if test.unknown {
				commit = strings.Repeat("1", len(commit))
			}

			got, err := store.Exact(t.Context(), commit)
			if err == nil || !strings.Contains(err.Error(), test.want) || errors.Is(err, ErrNotCommit) || got != (Snapshot{}) {
				t.Errorf("got %+v and %v, want an error with %q in it", got, err, test.want)
			}
		})
	}
}
