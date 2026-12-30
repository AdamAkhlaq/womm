package snapshot

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

var littleHistory = &template{make: func(repo *gittest.Repo) {
	var made history

	last := made.commit(all(writes("womm.yml", "version: 1\n"), writes("src/deep/a.txt", "one\n")))
	for i := range 20 {
		name := fmt.Sprintf("file%d", i)
		last = made.commit(writes(name, name+"\n"), last)
	}

	made.makeIn(repo, nil)
	checkOut(repo, gittest.Branch)
}}

// clonedHistory is a clone of littleHistory, which has to be made first.
var clonedHistory = &template{make: func(repo *gittest.Repo) {
	repo.Git("remote", "add", "origin", "file://"+littleHistory.dir)
	repo.Git("fetch", "--quiet", "origin")
	repo.Git("reset", "--quiet", "--hard", "origin/main")
	repo.Git("branch", "--quiet", "--set-upstream-to=origin/main")
}}

// cloned returns a repository with a little history, and a clone of it.
func cloned(t *testing.T) (origin, project *gittest.Repo) {
	t.Helper()

	origin, _ = littleHistory.copy(t)
	project, _ = clonedHistory.copy(t)

	config := filepath.Join(project.Dir(), ".git", "config")

	content, err := os.ReadFile(config) //nolint:gosec // The file is in the test's own folder.
	if err != nil {
		t.Fatal(err)
	}

	write(t, config, strings.ReplaceAll(string(content), littleHistory.dir, origin.Dir()))

	return origin, project
}

// addFile commits a new file on the current branch and returns the commit. It
// starts git once, and leaves the index as it was.
func addFile(repo *gittest.Repo, name string) string {
	head, err := os.ReadFile(filepath.Join(repo.Dir(), ".git", "HEAD"))
	must(err)

	repo.Write(name, name+"\n")

	branch := strings.TrimSpace(strings.TrimPrefix(string(head), "ref: "))
	stream := fmt.Sprintf("commit %s\nmark :1\ncommitter test <test@example.com> %d +0000\ndata <<END\n%s\nEND\nfrom %[1]s^0\nM 100644 inline \"%[3]s\"\ndata <<END\n%[3]s\nEND\nget-mark :1\n", branch, testDate, name)

	return repo.GitInput([]byte(stream), "-c", "fastimport.unpackLimit=1", "fast-import", "--quiet")
}

func assertFresh(t *testing.T, store *Store, name, want string) {
	t.Helper()

	base, err := store.FetchBase(t.Context(), name)
	if err != nil || base.Stale != nil || base.Commit != want {
		t.Errorf("FetchBase(%q) = %+v, %v, want %s from origin", name, base, err, want)

		return
	}

	assertUsable(t, store, want)
}

func assertStale(t *testing.T, store *Store, want string) Base {
	t.Helper()

	base, err := store.FetchBase(t.Context(), "main")
	if err != nil || base.Stale == nil || base.Commit != want {
		t.Errorf("FetchBase = %+v, %v, want %s, which is stale", base, err, want)

		return Base{Stale: errors.New("no result")}
	}

	return base
}

func references(t *testing.T, store *Store) string {
	t.Helper()

	return gitOutput(t, store, &git.Command{Args: []string{"for-each-ref", "--format=%(objectname) %(refname)"}})
}

func TestFetchBase(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	run := prepared(t, project, t.TempDir())
	last := tip(project, "refs/remotes/origin/main")

	assertFresh(t, run.opened(t), "main", last)

	for range 2 {
		next := addFile(origin, last)
		assertFresh(t, run.opened(t), "main", next)

		if got := tip(project, "refs/remotes/origin/main"); got != last {
			t.Errorf("origin/main is now %s in the project, want %s", got, last)
		}
	}

	origin.Git("tag", "main", "HEAD~1")
	// A branch that goes back is still what origin has.
	origin.Git("reset", "--quiet", "--hard", "HEAD~5")
	assertFresh(t, run.opened(t), "main", tip(origin, "HEAD"))
}

func TestFetchBaseWithUnusualName(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	store := opened(t, project)

	// The first is in the way of the second in git's own folder of references.
	names := []string{"release", "release/1.0", "it's;$(exit)`x`#\"&|", "é", "a--b", strings.Repeat("long", 50)}

	var made history
	for range names {
		made.commit(writes("file", "content\n"))
	}

	for i, commit := range made.makeIn(origin, nil) {
		reference := filepath.Join(origin.Dir(), ".git", "refs", "heads", names[i])
		must(os.MkdirAll(filepath.Dir(reference), 0o700))
		write(t, reference, commit+"\n")
		assertFresh(t, store, names[i], commit)
		remove(t, reference)
	}
}

func TestFetchBaseRefusesWhatIsNotBranchName(t *testing.T) {
	t.Parallel()

	_, project := cloned(t)
	store := opened(t, project)
	commit := tip(project, "HEAD")

	for _, name := range []string{"", "HEAD", "-main", "--upload-pack=x", "refs/heads/main", commit, "main:main", "a b", "a..b", "@{-1}", "main~1", "main^", "a*", "nul\x00", "line\nbreak"} {
		if base, err := store.FetchBase(t.Context(), name); !errors.Is(err, ErrNotBranchName) {
			t.Errorf("FetchBase(%q) = %+v, %v, want ErrNotBranchName", name, base, err)
		}
	}
}

func TestFetchBaseFallsBack(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		damage func(t *testing.T, origin, project *gittest.Repo)
		reason string
	}{
		"origin cannot be reached": {
			damage: func(t *testing.T, origin, _ *gittest.Repo) {
				t.Helper()

				if err := os.Rename(origin.Dir(), origin.Dir()+"-moved"); err != nil {
					t.Fatal(err)
				}
			},
			reason: "git printed: ",
		},
		"origin has no address": {
			damage: func(_ *testing.T, _, project *gittest.Repo) { project.Git("config", "--unset", "remote.origin.url") },
			reason: errNoOrigin.Error(),
		},
		"origin is shallow": {
			damage: func(_ *testing.T, origin, project *gittest.Repo) {
				// The commit before this one is then in neither place.
				addFile(origin, "after next")

				shallow := origin.Clone("--depth=1")
				shallow.Git("branch", "other")
				set(project, "remote.origin.url", shallow.Dir())
			},
			reason: errNothingFetched.Error(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			last := tip(project, "refs/remotes/origin/main")
			project.Git("tag", "other")
			addFile(origin, "next")
			origin.Git("branch", "other")
			test.damage(t, origin, project)

			store := opened(t, project)
			if base := assertStale(t, store, last); !strings.HasPrefix(base.Stale.Error(), test.reason) || strings.Contains(base.Stale.Error(), "womm's own storage") {
				t.Errorf("the reason is %q, want %q and nothing about womm's storage", base.Stale, test.reason)
			}

			// The project has a tag of this name, which is not what it fetched.
			base, err := store.FetchBase(t.Context(), "other")
			if !errors.Is(err, ErrNoBase) || !strings.Contains(err.Error(), test.reason) {
				t.Errorf("without a copy: %+v, %v, want ErrNoBase and %q", base, err, test.reason)
			}
		})
	}
}

func TestFetchBaseThatOriginDoesNotHave(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	store := opened(t, project)
	commit := tip(origin, "HEAD")
	assertFresh(t, store, "main", commit)

	origin.Git("branch", "--quiet", "--move", "main", "trunk")
	// Git lists this one too when it is asked for the other.
	origin.Git("branch", "other/refs/heads/main")

	if err := os.Symlink(origin.Dir(), filepath.Join(project.Dir(), "link")); err != nil {
		t.Fatal(err)
	}

	set(project, "remote.origin.url", "./link")

	// Git takes each of these for the branch if there is none.
	for _, name := range []string{"HEAD", "refs/refs/heads/main", "refs/tags/refs/heads/main", "refs/heads/refs/heads/main", "refs/remotes/refs/heads/main", "refs/remotes/refs/heads/main/HEAD"} {
		if name != "HEAD" {
			path := filepath.Join(origin.Dir(), ".git", name)
			must(os.MkdirAll(filepath.Dir(path), 0o700))
			write(t, path, commit+"\n")
		}

		if base, err := store.FetchBase(t.Context(), "main"); !errors.Is(err, ErrNoSuchBranch) {
			t.Errorf("with %s: FetchBase = %+v, %v, want ErrNoSuchBranch", name, base, err)
		}

		if name != "HEAD" {
			remove(t, filepath.Join(origin.Dir(), ".git", name))
		}
	}
}

// packedObjects returns how many objects the store has received. The setting in
// receivesPacks is a git that keeps everything that is sent in packs, objects included that
// the project has already.
func packedObjects(t *testing.T, store *Store) int {
	t.Helper()

	for line := range strings.Lines(gitOutput(t, store, &git.Command{Args: []string{"count-objects", "-v"}})) {
		var count int
		if _, err := fmt.Sscanf(line, "in-pack: %d", &count); err == nil {
			return count
		}
	}

	t.Fatal("git did not count its objects")

	return 0
}

const receivesPacks = "exec git -c fetch.unpackLimit=1 \"$@\"\n"

// openedWith returns the store of a project whose git is a shell script. It can
// call the real one by its name. The fetch does not read the developer's files,
// so a test cannot reach it through them.
func openedWith(t *testing.T, project *gittest.Repo, body string) *Store {
	t.Helper()

	own := "PATH=" + os.Getenv("PATH")
	program := script(t, "git", own+"\nexport PATH\n"+body)

	return prepared(t, project, t.TempDir(), "PATH="+filepath.Dir(program)).ready(t)
}

func TestFetchBaseDownloadsOnlyWhatIsNew(t *testing.T) {
	t.Parallel()

	// One commit with one new file is 3 objects. Git may add the 2 that it stored
	// the first as a difference from.
	const wholeCommit = 5

	for name, change := range map[string]func(project *gittest.Repo){
		"fetched before": func(project *gittest.Repo) { project.Git("checkout", "--quiet", "--orphan", "empty") },
		"on a branch": func(project *gittest.Repo) {
			addFile(project, "own work")
			project.Git("remote", "set-branches", "origin", "other")
			project.Git("update-ref", "-d", "refs/remotes/origin/main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			last := tip(origin, "HEAD")
			change(project)

			store := openedWith(t, project, receivesPacks)

			assertFresh(t, store, "main", last)

			if got := packedObjects(t, store); got != 0 {
				t.Errorf("received %d objects for a commit that the project has", got)
			}

			// Another store has fetched nothing yet.
			store = openedWith(t, project, receivesPacks)

			for i := range 3 {
				before := packedObjects(t, store)
				assertFresh(t, store, "main", addFile(origin, fmt.Sprintf("next%d", i)))

				if got := packedObjects(t, store) - before; got < 3 || got > wholeCommit {
					t.Errorf("fetch %d received %d objects, want 3 to %d", i, got, wholeCommit)
				}
			}
		})
	}
}

func TestFetchBaseKeepsWhatItFetched(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	store := opened(t, project)
	commit := addFile(origin, "next")
	assertFresh(t, store, "main", commit)

	if got := references(t, store); strings.Count(got, "\n") != 0 || !strings.HasPrefix(got, commit+" "+baseRefs) {
		t.Errorf("the store's references are %q, want one that keeps %s", got, commit)
	}

	commit = addFile(origin, "after next")
	assertFresh(t, store, "main", commit)

	if got := references(t, store); strings.Count(got, "\n") != 0 || !strings.HasPrefix(got, commit+" "+baseRefs) {
		t.Errorf("after another fetch the references are %q, want one that keeps %s", got, commit)
	}

	origin.Git("branch", "Other", "HEAD~1")
	assertFresh(t, store, "Other", origin.Git("rev-parse", "Other"))

	got := references(t, store)
	for _, name := range []string{"main", "Other"} {
		if want := fmt.Sprintf("%s%x", baseRefs, sha256.Sum256([]byte(name))); strings.Count(got, want) != 1 {
			t.Errorf("the store's references are %q, want one %s for %s", got, want, name)
		}
	}

	gitOutput(t, store, &git.Command{Args: []string{"prune", "--expire=now"}})

	if _, err := store.Exact(t.Context(), commit); err != nil {
		t.Errorf("after pruning: %v", err)
	}
}

func TestFetchBaseAfterProjectPruned(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	last := tip(origin, "HEAD")
	origin.Checkout("gone")
	origin.Write("gone", "gone\n")
	origin.Commit("gone")
	project.Git("fetch", "--quiet", "origin")

	store := opened(t, project)
	gone := tip(origin, "HEAD")
	assertFresh(t, store, "gone", gone)
	assertFresh(t, store, "main", last)

	project.Git("update-ref", "-d", "refs/remotes/origin/gone")
	project.Git("reflog", "expire", "--expire=now", "--all")
	project.Git("gc", "--quiet", "--prune=now")

	if _, err := store.Exact(t.Context(), gone); !errors.Is(err, ErrUnknownCommit) {
		t.Fatalf("the commit is still there (%v), so this test proves nothing", err)
	}

	origin.Git("checkout", "--quiet", "main")
	assertFresh(t, store, "main", addFile(origin, "next"))
}

func TestFetchBaseIntoEmptyProject(t *testing.T) {
	t.Parallel()

	origin, commit := committed(t)
	project := gittest.New(t)
	project.Git("remote", "add", "origin", origin.Dir())
	assertFresh(t, opened(t, project), "main", commit)

	if got := naming([]string{"", ""}); got != "true" {
		t.Errorf("with no commits, git is told to run %q", got)
	}
}

func TestFetchBaseWhenFilesWerePruned(t *testing.T) {
	t.Parallel()

	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("origin moved on %t", moved), func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			store := opened(t, project)
			content := strings.Repeat("a line of the file\n", 100)

			project.Checkout("work")
			project.Write("work", content)
			project.Commit("work")
			project.Git("push", "--quiet", "origin", "work")
			origin.Git("merge", "--quiet", "--no-ff", "--message=merge", "work")

			// The store receives only the merge.
			merged := tip(origin, "HEAD")
			assertFresh(t, store, "main", merged)

			project.Git("checkout", "--quiet", "main")
			project.Git("branch", "--quiet", "-D", "work")
			project.Git("update-ref", "-d", "refs/remotes/origin/work")
			project.Git("reflog", "expire", "--expire=now", "--all")
			project.Git("gc", "--quiet", "--prune=now")

			if _, err := store.Exact(t.Context(), merged); !errors.Is(err, ErrIncompleteCommit) {
				t.Fatalf("the store still has all files (%v), so this test proves nothing", err)
			}

			want := merged
			if moved {
				// Origin sends this as a difference from what was pruned.
				origin.Write("work", content+"more\n")
				want = origin.Commit("next")
			}

			assertFresh(t, store, "main", want)
		})
	}
}

// Git lists the references of the repository it fetches in and then opens each.
// If another run removes one in between, git fails with "bad object". It fails
// in the same way for a file that is listed and leads nowhere, which needs no
// timing.
func TestFetchBaseDoesNotReadReferencesOfOtherRuns(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	run := prepared(t, project, t.TempDir())
	store := run.ready(t)
	assertFresh(t, store, "main", tip(origin, "HEAD"))

	folder := filepath.Join(run.snapshots, "refs", "womm", "other")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(folder, "pruned"), strings.Repeat("12", 20)+"\n")
	write(t, filepath.Join(folder, "empty"), "")

	for i := range 2 {
		assertFresh(t, store, "main", addFile(origin, fmt.Sprintf("next%d", i)))
	}

	assertOnlyStore(t, run.snapshots)
}

func TestFetchBaseReplacesDamagedReference(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	store := opened(t, project)
	assertFresh(t, store, "main", tip(origin, "HEAD"))

	_, name, _ := strings.Cut(references(t, store), " ")
	write(t, filepath.Join(store.repository.GitDir, name), "")

	var next string
	for i := range 2 {
		next = addFile(origin, fmt.Sprintf("next%d", i))
		assertFresh(t, store, "main", next)
	}

	if got := references(t, store); got != next+" "+name {
		t.Errorf("the references are %q, want %s for %s", got, name, next)
	}
}

func TestFetchBaseIntoDamagedStore(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	last := tip(origin, "HEAD")

	// The name of the helper is also part of the path to remove.
	set(project, "credential.helper", "cache")
	set(project, "credential.username", "clone")

	run := prepared(t, project, filepath.Join(gittest.TempDir(t), "home", ".cache"))
	store := run.ready(t)
	assertFresh(t, store, "main", addFile(origin, "next"))

	// Git takes an object to be there if there is a file for it, so it does not
	// write it again.
	tree := origin.Git("rev-parse", "HEAD^{tree}")
	path := filepath.Join(run.snapshots, "objects", tree[:2], tree[2:])
	remove(t, path)
	write(t, path, "")

	reason := assertStale(t, store, last).Stale.Error()
	if !strings.Contains(reason, fmt.Sprintf("when no womm is running, remove %q", run.snapshots)) {
		t.Errorf("the reason is %q, want it to say how to make the store anew", reason)
	}
}

func TestFetchBaseWhenStorageCannotBeUsed(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		// Before this command the shell runs action.
		command, action string
		want            error
		fetches         bool
	}{
		"no place for the folder":      {" " + baseRefs, `mv "$folder" "$folder-moved"`, errNoFolder, false},
		"no repository in the folder":  {" init ", "echo reason >&2; exit 1", errNoFolder, false},
		"files that cannot be read":    {" --missing=print ", "echo reason >&2; exit 1", ErrUnreadable, true},
		"a commit that cannot be read": {" " + tipRef + "^", "echo reason >&2; exit 1", nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			last := tip(project, "HEAD")
			addFile(origin, "next")

			// The store is opened before this file says where it is.
			place := filepath.Join(t.TempDir(), "place")
			fetched := filepath.Join(t.TempDir(), "fetched")
			fake := script(t, "git", "PATH='"+os.Getenv("PATH")+"'\nexport PATH\nfolder=$(cat '"+place+"' 2>/dev/null) && case \" $* \" in\n*'"+test.command+"'*) "+test.action+" ;;\n"+
				"*' fetch '*|*' ls-remote '*) echo x >'"+fetched+"' ;;\nesac\nexec '"+installed+"' \"$@\"\n")
			run := prepared(t, project, t.TempDir(), "PATH="+filepath.Dir(fake))
			store := run.ready(t)

			write(t, place, filepath.Dir(run.snapshots))

			reason := assertStale(t, store, last).Stale
			// Only what went wrong twice, after a fetch, can come from a damaged store.
			if damaged := strings.Contains(reason.Error(), "womm's own storage is damaged"); (test.want != nil && !errors.Is(reason, test.want)) || test.fetches != strings.Contains(reason.Error(), "printed: reason\n") || damaged != test.fetches || strings.Contains(reason.Error(), "--filter") {
				t.Errorf("the reason is %q, want %v, and that the storage is damaged: %t", reason, test.want, test.fetches)
			}

			if !test.fetches {
				assertMissing(t, fetched, "womm asked origin all the same")
			}
		})
	}
}

// Git is started in the store, which is gone by then. That says nothing about
// origin, so the project's copy of the base is no answer.
func TestFetchBaseWhenGitCannotStart(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	_, project := cloned(t)

	// The store is opened before this file says where it is.
	place := filepath.Join(t.TempDir(), "place")
	fake := script(t, "git", "PATH='"+os.Getenv("PATH")+"'\nexport PATH\nfolder=$(cat '"+place+"' 2>/dev/null) && case \" $* \" in\n"+
		"*' config --null --list '*) mv \"$folder\" \"$folder-moved\" ;;\nesac\nexec '"+installed+"' \"$@\"\n")
	run := prepared(t, project, t.TempDir(), "PATH="+filepath.Dir(fake))
	store := run.ready(t)

	write(t, place, filepath.Dir(run.snapshots))

	base, err := store.FetchBase(t.Context(), "main")
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "could not run git") || errors.Is(err, ErrNoBase) || base != (Base{}) {
		t.Errorf("FetchBase = %+v, %v, want only that git could not run, and no base", base, err)
	}
}

// The project has a copy of the base, so to say that there is none would be wrong.
func TestFetchBaseWhenSignalEndsGit(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	origin, project := cloned(t)
	set(project, "remote.origin.url", origin.Dir()+"-moved")

	fake := script(t, "git", "case \" $* \" in *' refs/remotes/origin/main^'*) kill -KILL $$ ;; esac\nexec '"+installed+"' \"$@\"\n")
	store := prepared(t, project, t.TempDir(), "PATH="+filepath.Dir(fake)+":/usr/bin:/bin").ready(t)

	base, err := store.FetchBase(t.Context(), "main")
	if err == nil || !strings.Contains(err.Error(), "ended by a signal") || errors.Is(err, ErrNoBase) || base != (Base{}) {
		t.Errorf("FetchBase = %+v, %v, want only that a signal ended git, and no base", base, err)
	}
}

// Git makes no such branch by itself, but a server can have one.
func TestFetchBaseOfBranchThatHoldsNoCommit(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	last := tip(origin, "HEAD")
	origin.Git("tag", "--annotate", "--message=tag", "of-commit")
	origin.Git("tag", "--annotate", "--message=tag", "of-tree", "HEAD^{tree}")
	origin.Git("tag", "--annotate", "--message=tag", "of-tag", "of-tree")

	store := opened(t, project)

	hold := func(repo *gittest.Repo, reference, name string) {
		write(t, filepath.Join(repo.Dir(), ".git", "refs", reference), repo.Git("rev-parse", name)+"\n")
	}

	// A merge takes the commit that a tag leads to, and so does this.
	hold(origin, "heads/odd", "of-commit")
	assertFresh(t, store, "odd", last)

	for name, kind := range map[string]string{"of-tree": "tree", "of-tag": "tree", "HEAD^{tree}": "tree", "HEAD:womm.yml": "blob"} {
		hold(origin, "heads/odd", name)

		if base, err := store.FetchBase(t.Context(), "odd"); !errors.Is(err, ErrBranchNotCommit) || base != (Base{}) || !strings.HasPrefix(err.Error(), `"odd": it leads to a `+kind+": ") {
			t.Errorf("a branch that holds %s: FetchBase = %+v, %v, want only ErrBranchNotCommit, for a %s", name, base, err, kind)
		}
	}

	// The same holds for the project's own copy.
	project.Git("fetch", "--quiet", "origin", "tag", "of-commit")
	hold(project, "remotes/origin/main", "of-commit")
	set(project, "remote.origin.url", origin.Dir()+"-moved")
	assertStale(t, store, last)
}

func TestFetchBaseInShallowCloneOfOneBranch(t *testing.T) {
	t.Parallel()

	origin, _, base := diverged(t, nil, writes("base.txt", ""), writes("work.txt", ""))
	// Origin takes the history before the clone's commit to be there, and sends
	// only what is new since then.
	clone := origin.Clone("--depth=1")
	run := prepared(t, clone, t.TempDir())

	got, err := run.ready(t).FetchBase(t.Context(), gittest.Branch)
	if !errors.Is(err, ErrNoBase) || !strings.Contains(err.Error(), "`git fetch --unshallow origin`") || strings.Contains(err.Error(), "damaged") {
		t.Errorf("FetchBase = %+v, %v, want ErrNoBase and the advice for shallow clones only", got, err)
	}

	// What the error says to do.
	clone.Git("fetch", "--quiet", "--unshallow", "origin")
	assertFresh(t, prepared(t, clone, run.cacheDir).opened(t), gittest.Branch, base)
}

func TestFetchBaseByManyAtOnce(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	worktree := project.AddWorktree("other")
	cacheDir := t.TempDir()
	run := prepared(t, project, cacheDir)
	stores := []*Store{run.opened(t), prepared(t, worktree, cacheDir).opened(t)}

	var (
		had   = []string{tip(origin, "HEAD")}
		bases = make([]Base, 12)
		errs  = make([]error, len(bases))
		group sync.WaitGroup
	)

	for i := range bases {
		store := stores[i%len(stores)]

		group.Go(func() { bases[i], errs[i] = store.FetchBase(t.Context(), "main") })
	}

	for i := range 5 {
		had = append(had, addFile(origin, fmt.Sprintf("next%d", i)))
	}

	group.Wait()

	for i, base := range bases {
		if errs[i] != nil || base.Stale != nil || !slices.Contains(had, base.Commit) {
			t.Errorf("FetchBase = %+v, %v, want a commit that origin had", base, errs[i])
		}
	}

	assertFresh(t, run.opened(t), "main", had[len(had)-1])
}

func TestFetchBaseWhileReferenceIsLocked(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	run := prepared(t, project, t.TempDir())
	store := run.ready(t)
	assertFresh(t, store, "main", tip(origin, "HEAD"))

	_, reference, _ := strings.Cut(references(t, store), " ")
	write(t, filepath.Join(run.snapshots, reference+".lock"), "")

	next := addFile(origin, "next")
	assertFresh(t, store, "main", next)

	if _, err := store.Exact(t.Context(), next); err != nil {
		t.Errorf("the store cannot use what it fetched: %v", err)
	}

	if got := references(t, store); !strings.HasSuffix(got, " "+reference) {
		t.Errorf("under the lock the references are %q, want %s untouched", got, reference)
	}

	if err := os.Remove(filepath.Join(run.snapshots, reference+".lock")); err != nil {
		t.Fatal(err)
	}

	next = addFile(origin, "after next")
	assertFresh(t, store, "main", next)

	if got := references(t, store); got != next+" "+reference {
		t.Errorf("without the lock the references are %q, want %s", got, next)
	}
}

// assertOnlyObjectTimesChange is gittest.AssertUnchanged, except that the
// modification times of the project's object files may change. The decision note
// on the snapshot store says why.
func assertOnlyObjectTimesChange(t *testing.T, dir string, action func()) {
	t.Helper()

	describe := func() map[string]string {
		found := gittest.Fingerprint(t, dir)

		for path, description := range found {
			fields := strings.Fields(description)
			if strings.HasPrefix(path, ".git/objects/") && strings.HasPrefix(description, "-") {
				found[path] = fields[0] + " " + fields[2]
			}
		}

		return found
	}

	before := describe()

	action()

	for _, path := range gittest.Changes(before, describe()) {
		t.Errorf("%q in %s was changed, added or removed", path, dir)
	}
}

func TestFetchBaseWritesNothingToProjectAndStartsNothing(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	marker := filepath.Join(t.TempDir(), "marker")
	trace := filepath.Join(t.TempDir(), "trace")
	hook := script(t, "reference-transaction", "echo ran >'"+marker+"'\n")
	// Git writes every program that it starts to this file.
	store := openedWith(t, project, "GIT_TRACE2_EVENT='"+trace+"' exec git \"$@\"\n")

	for _, setting := range [][2]string{
		{"maintenance.auto", "true"},
		{"gc.auto", "1"},
		{"gc.autoDetach", "false"},
		{"fetch.writeCommitGraph", "true"},
		{"fetch.prune", "true"},
		{"fetch.recurseSubmodules", "true"},
		{"core.fsmonitor", "true"},
		{"core.logAllRefUpdates", "always"},
		{"core.hooksPath", filepath.Dir(hook)},
		{"core.alternateRefsCommand", "echo ran >'" + marker + "'; true"},
	} {
		set(project, setting[0], setting[1])
		setGlobal(project, setting[0], setting[1])
	}

	remove(t, marker)
	project.MakeIndexStale("womm.yml")

	// The origin brings back old content, which the project has already.
	origin.Write("again.txt", "one\n")
	next := origin.Commit("next")
	remove(t, trace)
	remove(t, marker)

	assertOnlyObjectTimesChange(t, project.Dir(), func() {
		assertFresh(t, store, "main", next)
	})

	assertMissing(t, marker, "a program of the developer's ran")
	assertMissing(t, filepath.Join(store.repository.GitDir, "FETCH_HEAD"), "runs would overwrite each other's FETCH_HEAD")

	for _, name := range []string{"commit-graph", "commit-graphs"} {
		assertMissing(t, filepath.Join(store.repository.GitDir, "objects", "info", name), "the fetch wrote a commit graph")
	}

	started, err := os.ReadFile(trace) //nolint:gosec // The test chose this path.
	if err != nil || !strings.Contains(string(started), `"fetch"`) {
		t.Fatalf("the trace does not show the fetch (%v), so this test proves nothing", err)
	}

	for _, name := range []string{"maintenance", "gc", "commit-graph", "fsmonitor--daemon", "--git-dir=" + filepath.Join(project.Dir(), ".git")} {
		if strings.Contains(string(started), `"`+name+`"`) {
			t.Errorf("git ran with %q", name)
		}
	}
}

// replaceContent gives a repository a file that has changed, and returns the
// commit.
func replaceContent(origin *gittest.Repo) string {
	origin.Write("changing.txt", "old and long gone\n")
	origin.Commit("old")
	origin.Write("changing.txt", "new\n")

	return origin.Commit("new")
}

var replacedContent = &template{make: func(repo *gittest.Repo) {
	firstCommit(repo)
	replaceContent(repo)
	repo.Git("repack", "-adbq")
}}

func TestFetchBaseInIncompleteClone(t *testing.T) {
	t.Parallel()

	for _, option := range []string{"--depth=1", "--filter=blob:none", "--filter=tree:0"} {
		t.Run(option, func(t *testing.T) {
			t.Parallel()

			origin, last := replacedContent.copy(t)
			project := origin.Clone(option)
			store := opened(t, project)

			gittest.AssertUnchanged(t, project.Dir(), func() {
				assertFresh(t, store, "main", last)
			})

			// Told that the project has the last commit, origin takes the old content
			// to be there too, and does not send it.
			origin.Write("again.txt", "old and long gone\n")
			next := origin.Commit("next")

			assertOnlyObjectTimesChange(t, project.Dir(), func() {
				base := assertStale(t, store, last)
				if strings.Contains(base.Stale.Error(), "warning") {
					t.Errorf("the reason holds a warning about womm's own doing: %v", base.Stale)
				}
			})

			project.Git("fetch", "--quiet", "origin")

			if option == "--depth=1" {
				assertFresh(t, store, "main", next)

				return
			}

			// The clone has the commit now, and still not all of its files.
			if base := assertStale(t, store, next); !strings.Contains(base.Stale.Error(), "--refetch") || strings.Contains(base.Stale.Error(), "womm's own storage") {
				t.Errorf("the reason is %q, want the advice for partial clones", base.Stale)
			}

			project.Git("fetch", "--quiet", "--refetch", "--no-filter", "origin")
			assertFresh(t, store, "main", next)
		})
	}
}

func TestFetchBaseGivesUp(t *testing.T) {
	t.Parallel()

	project, address, connections := withSilentOrigin(t)
	last := tip(project, "HEAD")
	ctx, cancel := context.WithCancelCause(t.Context())

	go func() {
		if _, connected := <-connections; connected {
			cancel(errors.New("git asked the server although the limit had passed"))
		}
	}()

	for _, scheme := range []string{"http", "git"} {
		set(project, "remote.origin.url", scheme+"://"+address+"/project")

		store := opened(t, project)
		if store.fetchLimit != time.Minute {
			t.Errorf("the limit is %s", store.fetchLimit)
		}

		store.fetchLimit = time.Nanosecond

		base, err := store.FetchBase(ctx, "main")
		if err != nil || base.Commit != last || base.Stale == nil || !strings.HasPrefix(base.Stale.Error(), "origin did not send everything within 1ns.") {
			t.Errorf("%s: FetchBase = %+v, %v, want %s and only that origin was too slow", scheme, base, err, last)
		}
	}
}

func TestFetchBaseIsStopped(t *testing.T) {
	t.Parallel()

	project, address, connections := withSilentOrigin(t)
	errStopped := errors.New("stopped by the test")

	for _, scheme := range []string{"http", "git"} {
		set(project, "remote.origin.url", scheme+"://"+address+"/project")

		store := opened(t, project)
		ctx, cancel := context.WithCancelCause(t.Context())
		ended := make(chan error, 1)

		go func() {
			_, err := store.FetchBase(ctx, "main")
			ended <- err
		}()

		// Git has asked, and waits for an answer that never comes.
		select {
		case connection := <-connections:
			if _, err := connection.Read(make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
		case err := <-ended:
			t.Fatalf("%s: ended without asking the server: %v", scheme, err)
		}

		cancel(errStopped)

		if err := <-ended; !errors.Is(err, errStopped) {
			t.Errorf("%s: error = %v, want the reason for stopping", scheme, err)
		}
	}
}
