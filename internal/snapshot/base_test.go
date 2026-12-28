package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// cloned returns a repository with a little history, and a clone of it.
func cloned(t *testing.T) (origin, project *gittest.Repo) {
	t.Helper()

	origin, _ = committed(t)
	for i := range 20 {
		addFile(origin, fmt.Sprintf("file%d", i))
	}

	project = origin.Clone()

	return origin, project
}

// addFile commits a new file and returns the commit.
func addFile(repo *gittest.Repo, name string) string {
	repo.Write(name, name+"\n")

	return repo.Commit(name)
}

func assertFresh(t *testing.T, store *Store, name, want string) {
	t.Helper()

	base, err := store.FetchBase(t.Context(), name)
	if err != nil || base.Stale != nil || base.Commit != want {
		t.Errorf("FetchBase(%q) = %+v, %v, want %s from origin", name, base, err, want)

		return
	}

	if _, err := store.Exact(t.Context(), want); err != nil {
		t.Errorf("the store cannot use %s: %v", want, err)
	}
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
	last := project.Git("rev-parse", "origin/main")

	assertFresh(t, run.opened(t), "main", last)

	for range 2 {
		next := addFile(origin, last)
		assertFresh(t, run.opened(t), "main", next)

		if got := project.Git("rev-parse", "origin/main"); got != last {
			t.Errorf("origin/main is now %s in the project, want %s", got, last)
		}
	}

	// A branch that goes back is still what origin has.
	origin.Git("reset", "--quiet", "--hard", "HEAD~5")
	assertFresh(t, run.opened(t), "main", origin.Git("rev-parse", "HEAD"))
}

func TestFetchBaseWithUnusualName(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	store := opened(t, project)

	// The first is in the way of the second in git's own folder of references.
	for _, name := range []string{"release", "release/1.0", "it's;$(exit)`x`#\"&|", "é", "a--b", strings.Repeat("long", 50)} {
		origin.Checkout(name)
		assertFresh(t, store, name, origin.Commit("on "+name))
		origin.Git("checkout", "--quiet", "--detach")
		origin.Git("branch", "--quiet", "-D", name)
	}
}

func TestFetchBaseRefusesWhatIsNotBranchName(t *testing.T) {
	t.Parallel()

	_, project := cloned(t)
	store := opened(t, project)
	commit := project.Git("rev-parse", "HEAD")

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
				project.Git("config", "remote.origin.url", shallow.Dir())
			},
			reason: errNothingFetched.Error(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			last := project.Git("rev-parse", "origin/main")
			project.Git("tag", "other")
			addFile(origin, "next")
			origin.Git("branch", "other")
			test.damage(t, origin, project)

			store := opened(t, project)
			if base := assertStale(t, store, last); !strings.Contains(base.Stale.Error(), test.reason) {
				t.Errorf("the reason is %q, want %q in it", base.Stale, test.reason)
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
	assertFresh(t, store, "main", origin.Git("rev-parse", "HEAD"))

	origin.Git("branch", "--quiet", "--move", "main", "trunk")
	// Git lists this one too when it is asked for the other.
	origin.Git("branch", "other/refs/heads/main")

	if err := os.Symlink(origin.Dir(), filepath.Join(project.Dir(), "link")); err != nil {
		t.Fatal(err)
	}

	project.Git("config", "remote.origin.url", "./link")

	if base, err := store.FetchBase(t.Context(), "main"); !errors.Is(err, ErrNoSuchBranch) {
		t.Errorf("FetchBase = %+v, %v, want ErrNoSuchBranch", base, err)
	}
}

// packedObjects returns how many objects the store has received. The setting in
// receivesPacks keeps everything that is sent in packs, objects included that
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

func receivesPacks(project *gittest.Repo) {
	project.Git("config", "--global", "fetch.unpackLimit", "1")
}

func TestFetchBaseDownloadsOnlyWhatIsNew(t *testing.T) {
	t.Parallel()

	// One commit with one new file is 3 objects. Git may add the 2 that it stored
	// the first as a difference from.
	const oneCommit = 5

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
			receivesPacks(project)

			last := origin.Git("rev-parse", "HEAD")
			change(project)

			store := opened(t, project)

			assertFresh(t, store, "main", last)

			if got := packedObjects(t, store); got != 0 {
				t.Errorf("received %d objects for a commit that the project has", got)
			}

			// Another store has fetched nothing yet.
			store = opened(t, project)

			for i := range 3 {
				before := packedObjects(t, store)
				assertFresh(t, store, "main", addFile(origin, fmt.Sprintf("next%d", i)))

				if got := packedObjects(t, store) - before; got < 3 || got > oneCommit {
					t.Errorf("fetch %d received %d objects, want 3 to %d", i, got, oneCommit)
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

	origin.Git("branch", "other", "HEAD~1")
	assertFresh(t, store, "other", origin.Git("rev-parse", "other"))

	if got := references(t, store); strings.Count(got, baseRefs) != 2 {
		t.Errorf("the store's references are %q, want one for each base", got)
	}

	gitOutput(t, store, &git.Command{Args: []string{"prune", "--expire=now"}})

	if _, err := store.Exact(t.Context(), commit); err != nil {
		t.Errorf("after pruning: %v", err)
	}
}

func TestFetchBaseAfterProjectPruned(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	last := origin.Git("rev-parse", "HEAD")
	origin.Checkout("gone")
	addFile(origin, "gone")
	project.Git("fetch", "--quiet", "origin")

	store := opened(t, project)
	gone := origin.Git("rev-parse", "HEAD")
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

func TestFetchBaseByManyAtOnce(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	worktree := project.AddWorktree("other")
	cacheDir := t.TempDir()
	runs := []*opening{prepared(t, project, cacheDir), prepared(t, worktree, cacheDir)}

	var (
		had   = []string{origin.Git("rev-parse", "HEAD")}
		bases = make([]Base, 12)
		errs  = make([]error, len(bases))
		group sync.WaitGroup
	)

	for i := range bases {
		store := runs[i%len(runs)].opened(t)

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

	assertFresh(t, runs[0].opened(t), "main", had[len(had)-1])
}

func TestFetchBaseWhileReferenceIsLocked(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	run := prepared(t, project, t.TempDir())
	store := run.opened(t)
	assertFresh(t, store, "main", origin.Git("rev-parse", "HEAD"))

	_, reference, _ := strings.Cut(references(t, store), " ")
	write(t, filepath.Join(run.snapshots, reference+".lock"), "")

	next := addFile(origin, "next")
	assertFresh(t, store, "main", next)

	if got := references(t, store); !strings.Contains(got, next+" "+newRefs) {
		t.Errorf("nothing keeps %s: the references are %q", next, got)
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
	run := prepared(t, project, t.TempDir())
	run.opened(t)

	marker := filepath.Join(t.TempDir(), "marker")
	trace := filepath.Join(t.TempDir(), "trace")
	hook := script(t, "reference-transaction", "echo ran >'"+marker+"'\n")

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
		project.Git("config", setting[0], setting[1])
		project.Git("config", "--global", setting[0], setting[1])
	}

	remove(t, marker)
	project.MakeIndexStale("womm.yml")
	// Git writes every program that it starts to this file.
	project.Git("config", "--global", "trace2.eventTarget", trace)

	// The origin brings back old content, which the project has already.
	origin.Write("again.txt", "one\n")
	next := origin.Commit("next")
	remove(t, trace)
	remove(t, marker)

	assertOnlyObjectTimesChange(t, project.Dir(), func() {
		assertFresh(t, run.opened(t), "main", next)
	})

	assertMissing(t, marker, "a program of the developer's ran")
	assertMissing(t, filepath.Join(run.snapshots, "FETCH_HEAD"), "runs would overwrite each other's FETCH_HEAD")

	for _, name := range []string{"commit-graph", "commit-graphs"} {
		assertMissing(t, filepath.Join(run.snapshots, "objects", "info", name), "the fetch wrote a commit graph")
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

func TestFetchBaseInIncompleteClone(t *testing.T) {
	t.Parallel()

	for _, option := range []string{"--depth=1", "--filter=blob:none", "--filter=tree:0"} {
		t.Run(option, func(t *testing.T) {
			t.Parallel()

			origin, _ := committed(t)
			last := replaceContent(origin)
			origin.Git("repack", "-adbq")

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
			assertOnlyObjectTimesChange(t, project.Dir(), func() {
				base, err := store.FetchBase(t.Context(), "main")
				if err != nil || base != (Base{Commit: next}) {
					t.Errorf("after a fetch in the project: %+v, %v, want %s", base, err, next)
				}
			})

			gitOutput(t, store, &git.Command{Args: []string{"cat-file", "-e", next + "^{tree}"}})
		})
	}
}

func TestFetchBaseGivesUp(t *testing.T) {
	t.Parallel()

	project, address, _ := withSilentOrigin(t)
	last := project.Git("rev-parse", "HEAD")

	for _, scheme := range []string{"http", "git"} {
		project.Git("config", "remote.origin.url", scheme+"://"+address+"/project")

		store := opened(t, project)
		if store.fetchLimit != time.Minute {
			t.Errorf("the limit is %s", store.fetchLimit)
		}

		store.fetchLimit = time.Nanosecond
		if base := assertStale(t, store, last); base.Stale.Error() != errTooSlow.Error()+" 1ns" {
			t.Errorf("%s: the reason is %q, want only that origin was too slow", scheme, base.Stale)
		}
	}
}

func TestFetchBaseIsStopped(t *testing.T) {
	t.Parallel()

	project, address, connections := withSilentOrigin(t)
	errStopped := errors.New("stopped by the test")

	for _, scheme := range []string{"http", "git"} {
		project.Git("config", "remote.origin.url", scheme+"://"+address+"/project")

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
