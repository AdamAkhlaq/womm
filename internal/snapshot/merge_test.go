package snapshot

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const lines = "1\n2\n3\n4\n5\n6\n7\n8\n9\n"

type change func(repo *gittest.Repo)

func writes(name, content string) change {
	return func(repo *gittest.Repo) { repo.Write(name, content) }
}

func runs(args ...string) change {
	return func(repo *gittest.Repo) { repo.Git(args...) }
}

func links(target, name string) change {
	return func(repo *gittest.Repo) { must(os.Symlink(target, filepath.Join(repo.Dir(), name))) }
}

func executable(name string) change {
	return func(repo *gittest.Repo) {
		must(os.Chmod(filepath.Join(repo.Dir(), name), 0o700)) //nolint:gosec // It has to be executable.
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func all(changes ...change) change {
	return func(repo *gittest.Repo) {
		for _, one := range changes {
			one(repo)
		}
	}
}

func writeLines(repo *gittest.Repo) {
	repo.Write("lines", lines)
	repo.Commit("start")
}

var commonStart = &template{make: writeLines}

// diverged returns a repository whose base, main, and whose commit, on the
// branch work, each have a change of their own on top of a common start. Without
// a start of its own, that is the file lines alone.
func diverged(t *testing.T, start, onBase, onWork change, initArgs ...string) (repo *gittest.Repo, commit, base string) {
	t.Helper()

	if len(initArgs) == 0 {
		repo, _ = commonStart.copy(t)
	} else {
		repo = gittest.New(t, initArgs...)
		writeLines(repo)
	}

	if start != nil {
		start(repo)
		repo.Commit("start of this test")
	}

	repo.Checkout("work")
	onWork(repo)
	commit = repo.Commit("on work")

	repo.Git("checkout", "--quiet", gittest.Branch)
	onBase(repo)
	base = repo.Commit("on main")
	repo.Git("checkout", "--quiet", "work")

	return repo, commit, base
}

// simple returns two branches that git can merge.
func simple(t *testing.T, initArgs ...string) (repo *gittest.Repo, commit, base string) {
	t.Helper()

	return diverged(t, writes("src/deep/a.txt", "one\n"), writes("base.txt", "base\n"), writes("work.txt", "work\n"), initArgs...)
}

// plainMerge merges in a new clone with git's own defaults, and returns the top
// folder, or nothing if there is a conflict.
func plainMerge(t *testing.T, repo *gittest.Repo, commit, base string) string {
	t.Helper()

	clone := gittest.Open(t, repo.Clone().Dir())
	clone.Git("checkout", "--quiet", "--detach", base)

	cmd := exec.CommandContext(t.Context(), "git", "merge", "--quiet", "--no-ff", "--no-edit", commit) //nolint:gosec // The test chose the commit.
	cmd.Dir = clone.Dir()
	cmd.Env = clone.Environ()

	if output, err := cmd.CombinedOutput(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
			t.Fatalf("git merge: %v\n%s", err, output)
		}

		return ""
	}

	return clone.Git("rev-parse", "HEAD^{tree}")
}

// assertMerged checks a merge commit against the merge that git makes.
func assertMerged(t *testing.T, store *Store, repo *gittest.Repo, commit, base string) Snapshot {
	t.Helper()

	got, err := store.Merge(t.Context(), commit, base)
	if err != nil {
		t.Errorf("Merge: %v", err)

		return got
	}

	want := plainMerge(t, repo, commit, base)
	own := repo.Git("rev-parse", commit+"^{tree}")

	if got.Kind != Merged || got.Tree != want || got.Base != base || got.OwnFiles != (want == own) {
		t.Errorf("Merge = %+v, want the tree %q and the base %s", got, want, base)
	}

	facts := gitOutput(t, store, &git.Command{Args: []string{"rev-list", "--no-walk", "--parents", got.Commit}})
	if facts != got.Commit+" "+base+" "+commit {
		t.Errorf("the merge commit and its parents are %s, want the parents %s and %s", facts, base, commit)
	}

	assertUsable(t, store, got.Commit)

	return got
}

func addSubmodule(digit string) change {
	return func(repo *gittest.Repo) {
		repo.Git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat(digit, 40)+",sub")
		// Without the folder, adding everything would remove the entry again.
		must(os.MkdirAll(filepath.Join(repo.Dir(), "sub"), 0o700))
	}
}

func manyFiles(folder string) change {
	return func(repo *gittest.Repo) {
		for i := range 4 {
			repo.Write(fmt.Sprintf("%s/file%d", folder, i), fmt.Sprintf("%d\n%s", i, lines))
		}
	}
}

func nothing(*gittest.Repo) {}

func TestMergeIsWhatGitMerges(t *testing.T) {
	t.Parallel()

	top, bottom := writes("lines", "top\n"+lines), writes("lines", lines+"bottom\n")
	theirs, ours := writes("lines", "base\n"), writes("lines", "work\n")

	for name, test := range map[string]struct{ start, onBase, onWork change }{
		"different files":          {nil, writes("a", "a\n"), writes("b", "b\n")},
		"one file":                 {nil, top, bottom},
		"the same change":          {nil, top, all(top, writes("b", "b\n"))},
		"nothing new on the base":  {nil, nothing, top},
		"the same files":           {nil, top, top},
		"renamed and changed":      {nil, runs("mv", "lines", "moved"), top},
		"a folder that was moved":  {manyFiles("old"), runs("mv", "old", "new"), writes("old/file1", "changed\n1\n"+lines)},
		"a mode and a change":      {nil, executable("lines"), top},
		"a file that was removed":  {writes("a", "a\n"), runs("rm", "--quiet", "a"), top},
		"a file becomes a folder":  {writes("a", "a\n"), all(runs("rm", "--quiet", "a"), writes("a/b", "b\n")), top},
		"a binary file":            {writes("a", "a\x00a"), writes("a", "a\x00b"), top},
		"a submodule":              {nil, addSubmodule("1"), top},
		"a union":                  {writes(".gitattributes", "lines merge=union\n"), theirs, ours},
		"a union in a folder":      {all(writes("in/.gitattributes", "a merge=union\n"), writes("in/a", "")), writes("in/a", "base\n"), writes("in/a", "work\n")},
		"a union new on the base":  {nil, all(writes(".gitattributes", "lines merge=union\n"), theirs), ours},
		"a driver nobody has":      {writes(".gitattributes", "lines merge=custom\n"), top, bottom},
		"an attributes folder":     {writes(".gitattributes/file", "lines merge=union\n"), top, bottom},
		"unusual names":            {writes("é \"\\\t\nx", lines), writes("é \"\\\t\nx", "top\n"+lines), writes("é \"\\\t\nx", lines+"bottom\n")},
		"attributes for renames":   {writes(".gitattributes", "* -text\n"), runs("mv", "lines", "moved"), top},
		"line endings differ":      {writes("a", "1\r\n2\r\n3\r\n4\r\n5\r\n"), writes("a", "0\r\n1\r\n2\r\n3\r\n4\r\n5\r\n"), writes("a", "1\r\n2\r\n3\r\n4\r\n5\r\n6\r\n")},
		"attributes with a filter": {writes(".gitattributes", "* filter=none text eol=crlf\n"), top, bottom},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit, base := diverged(t, test.start, test.onBase, test.onWork)
			assertMerged(t, opened(t, repo), repo, commit, base)
		})
	}
}

func TestMergeRefusesConflicts(t *testing.T) {
	t.Parallel()

	theirs, ours := writes("lines", "base\n"), writes("lines", "work\n")

	for name, test := range map[string]struct {
		start, onBase, onWork change
		paths                 []string
	}{
		"content":          {nil, theirs, ours, []string{"lines"}},
		"modify, delete":   {nil, theirs, runs("rm", "--quiet", "lines"), []string{"lines"}},
		"delete, modify":   {nil, runs("rm", "--quiet", "lines"), ours, []string{"lines"}},
		"rename, rename":   {nil, runs("mv", "lines", "a"), runs("mv", "lines", "b"), []string{"lines", "a", "b"}},
		"rename, delete":   {nil, runs("mv", "lines", "a"), runs("rm", "--quiet", "lines"), []string{"a"}},
		"add, add":         {nil, writes("a", "base\n"), writes("a", "work\n"), []string{"a"}},
		"file and folder":  {nil, writes("a", "base\n"), writes("a/b", "work\n"), []string{"a~BASE"}},
		"file and link":    {nil, writes("a", "base\n"), links("elsewhere", "a"), []string{"a"}},
		"added with modes": {nil, writes("a", "a\n"), all(writes("a", "a\n"), executable("a")), []string{"a"}},
		"binary":           {writes("a", "a\x00a"), writes("a", "a\x00b"), writes("a", "a\x00c"), []string{"a"}},
		"submodule":        {addSubmodule("1"), addSubmodule("2"), addSubmodule("3"), []string{"sub"}},
		"new in a folder that was moved": {
			manyFiles("old"), runs("mv", "old", "new"), writes("old/another", "another\n"), []string{"new/another"},
		},
		"a folder that was split": {
			manyFiles("old"), all(manyFiles("a"), manyFiles("b"), runs("mv", "old/file0", "a/x"), runs("mv", "old/file1", "b/x"), runs("rm", "--quiet", "-r", "old")),
			writes("old/another", "another\n"), nil,
		},
		"attributes that forbid it":     {writes(".gitattributes", "lines -merge\n"), writes("lines", "top\n"+lines), writes("lines", lines+"bottom\n"), []string{"lines"}},
		"attributes only on the branch": {nil, theirs, all(writes(".gitattributes", "lines merge=union\n"), ours), []string{"lines"}},
		// Git stores the target of a link as if it were its content.
		"attributes as a link's target": {links("lines merge=union", ".gitattributes"), theirs, ours, []string{"lines"}},
		"attributes in a link":          {all(writes("target", "lines merge=union\n"), links("target", ".gitattributes")), theirs, ours, []string{"lines"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit, base := diverged(t, test.start, test.onBase, test.onWork)

			if plain := plainMerge(t, repo, commit, base); plain != "" {
				t.Errorf("git merges this without a conflict, so this test proves nothing")
			}

			got, err := opened(t, repo).Merge(t.Context(), commit, base)
			if !errors.Is(err, ErrConflict) || got != (Snapshot{}) {
				t.Fatalf("Merge = %+v, %v, want ErrConflict", got, err)
			}

			for _, name := range test.paths {
				name = strings.ReplaceAll(name, "BASE", base)
				if !strings.Contains(err.Error(), fmt.Sprintf("\n  %q", name)) {
					t.Errorf("error = %v, want it to name %q", err, name)
				}
			}

			for _, part := range []string{commit, base, "`git merge origin/`"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error = %v, want it to contain %q", err, part)
				}
			}
		})
	}
}

func TestMergeNamesOnlySomeConflicts(t *testing.T) {
	t.Parallel()

	for more, want := range []string{"x\"", "\n  and 1 more", "\n  and 2 more"} {
		t.Run(fmt.Sprintf("%d more", more), func(t *testing.T) {
			t.Parallel()

			many := func(content string) change {
				return func(repo *gittest.Repo) {
					for i := range maxConflicts + more {
						repo.Write(fmt.Sprintf("%02d%s", i, strings.Repeat("x", 2*maxPathLength)), content)
					}
				}
			}

			repo, commit, base := diverged(t, nil, many("base\n"), many("work\n"))
			_, err := opened(t, repo).Merge(t.Context(), commit, base)

			if !errors.Is(err, ErrConflict) || !strings.HasSuffix(err.Error(), want) || strings.Count(err.Error(), "\n  \"") != maxConflicts {
				t.Errorf("error = %v, want %d conflicts and %q at the end", err, maxConflicts, want)
			}

			if strings.Contains(err.Error(), strings.Repeat("x", maxPathLength)) {
				t.Errorf("error = %v, want shorter names", err)
			}
		})
	}
}

func storedObjects(t *testing.T, store *Store) string {
	t.Helper()

	return gitOutput(t, store, &git.Command{Args: []string{"count-objects", "-v"}})
}

func TestMergeWithoutMergeCommit(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			repo, commit, base := simple(t, "--object-format="+format)
			start := repo.Git("merge-base", commit, base)
			tree := func(name string) string { return repo.Git("rev-parse", name+"^{tree}") }

			repo.Git("checkout", "--quiet", "--detach", start)
			sameFiles := repo.Commit("nothing new")
			repo.Git("checkout", "--quiet", "work")

			store := opened(t, repo)
			objects := storedObjects(t, store)

			gittest.AssertUnchanged(t, repo.Dir(), func() {
				for name, test := range map[string]struct {
					commit, base string
					want         Snapshot
				}{
					"the commit contains the base": {commit, start, Snapshot{Kind: Exact, Commit: commit, Tree: tree(commit), Base: start, OwnFiles: true}},
					"the commit is the base":       {commit, commit, Snapshot{Kind: Exact, Commit: commit, Tree: tree(commit), Base: commit, OwnFiles: true}},
					"the base contains the commit": {start, base, Snapshot{Kind: Merged, Commit: base, Tree: tree(base), Base: base}},
					"and has the same files":       {start, sameFiles, Snapshot{Kind: Merged, Commit: sameFiles, Tree: tree(start), Base: sameFiles, OwnFiles: true}},
				} {
					if got, err := store.Merge(t.Context(), test.commit, test.base); err != nil || got != test.want {
						t.Errorf("%s: Merge = %+v, %v, want %+v", name, got, err, test.want)
					}
				}
			})

			if got := storedObjects(t, store); got != objects {
				t.Errorf("the store went from %s to %s, want nothing new", objects, got)
			}
		})
	}
}

func TestMergeCommit(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			repo, commit, base := simple(t, "--object-format="+format)

			run := prepared(t, repo, t.TempDir())
			store := run.opened(t)
			got := assertMerged(t, store, repo, commit, base)

			want := strings.Join([]string{
				"womm <womm@womm.invalid> 1767323045 +0000", "womm <womm@womm.invalid> 1767323045 +0000",
				"Merge " + commit + " into " + base, "",
				"This is what the base would contain after the merge. womm made this commit to test it, and only womm's own storage has it.",
			}, "\n")

			format := &git.Command{Args: []string{"rev-list", "--no-walk", "--no-commit-header", "--date=raw", "--format=%an <%ae> %ad%n%cn <%ce> %cd%n%B", got.Commit}}
			if facts := strings.TrimSpace(gitOutput(t, store, format)); facts != want {
				t.Errorf("the merge commit is\n%s\nwant\n%s", facts, want)
			}

			// Another store, as on another day.
			for _, other := range []*Store{store, opened(t, repo)} {
				if again, err := other.Merge(t.Context(), commit, base); err != nil || again != got {
					t.Errorf("Merge = %+v, %v the next time, want %+v", again, err, got)
				}
			}

			assertOnlyStore(t, run.snapshots)

			if got := references(t, store); got != "" {
				t.Errorf("the store has the references %q, want none", got)
			}
		})
	}
}

func TestMergeCommitIsNotOlderThanItsParents(t *testing.T) {
	t.Parallel()

	repo, commit, base := simple(t)
	store := opened(t, repo)

	// The same commits with dates of the test's choice.
	dated := func(original, date string) string {
		raw := repo.Git("cat-file", "commit", original)

		return repo.GitInput([]byte(strings.ReplaceAll(raw, "1767323045 +0000", date)+"\n"), "hash-object", "-t", "commit", "-w", "--stdin", "--literally")
	}

	for name, test := range map[string]struct{ commit, base, want string }{
		"the base is newer":   {"1767323045 +0100", "1767323046 -0200", "1767323046"},
		"the commit is newer": {"1767323047 +0100", "1767323046 -0200", "1767323047"},
		"a damaged date":      {"x +0100", "1767323046 -0200", "1767323046"},
		"no usable date":      {"x +0100", "y -0200", "0"},
	} {
		got, err := store.Merge(t.Context(), dated(commit, test.commit), dated(base, test.base))
		if err != nil {
			t.Errorf("%s: %v", name, err)

			continue
		}

		if date := repo.GitInput(nil, "--git-dir="+store.repository.GitDir, "show", "-s", "--date=raw", "--format=%ad, %cd", got.Commit); date != test.want+" +0000, "+test.want+" +0000" {
			t.Errorf("%s: the dates are %s, want %s", name, date, test.want)
		}
	}
}

func TestMergeRefusesWhatExactRefuses(t *testing.T) {
	t.Parallel()

	repo, commit, base := simple(t)
	repo.Git("tag", "--annotate", "--message=tag", "v1")

	store := opened(t, repo)

	for name, test := range map[string]struct {
		hash string
		want error
	}{
		"an unknown hash": {strings.Repeat("1", 40), ErrUnknownCommit},
		"a short hash":    {commit[:12], ErrNotFullHash},
		"a branch":        {gittest.Branch, ErrNotFullHash},
		"an option":       {"--all", ErrNotFullHash},
		"a tree":          {repo.Git("rev-parse", "HEAD^{tree}"), ErrNotCommit},
		"a tag":           {repo.Git("rev-parse", "v1"), ErrNotCommit},
	} {
		for side, given := range map[string][2]string{"commit": {test.hash, base}, "base": {commit, test.hash}} {
			got, err := store.Merge(t.Context(), given[0], given[1])
			if !errors.Is(err, test.want) || got != (Snapshot{}) || strings.HasPrefix(err.Error(), "the base: ") != (side == "base") {
				t.Errorf("%s as the %s: Merge = %+v, %v, want %v", name, side, got, err, test.want)
			}
		}
	}
}

func TestMergeWithFetchedBase(t *testing.T) {
	t.Parallel()

	origin, _, _ := simple(t)
	project := origin.Clone()
	last := project.Git("rev-parse", "origin/main")
	commit := project.Git("rev-parse", "HEAD")

	origin.Git("checkout", "--quiet", gittest.Branch)
	next := addFile(origin, "next")
	store := opened(t, project)
	assertFresh(t, store, gittest.Branch, next)

	if _, err := opened(t, project).Exact(t.Context(), next); !errors.Is(err, ErrUnknownCommit) {
		t.Fatalf("the project has the new base (%v), so this test proves nothing", err)
	}

	// Listing references would fail on this one, as it can when another run changes
	// one at that moment.
	folder := filepath.Join(store.repository.GitDir, "refs", "womm", "other")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(folder, "pruned"), strings.Repeat("12", 20)+"\n")

	assertMerged(t, store, origin, commit, next)
	assertMerged(t, store, origin, commit, last)
}

func TestMergeWithoutSharedHistory(t *testing.T) {
	t.Parallel()

	repo, commit, _ := simple(t)
	repo.Git("checkout", "--quiet", "--orphan", "other")
	repo.Write("lines", "other\n")
	other := repo.Commit("other")

	_, err := opened(t, repo).Merge(t.Context(), commit, other)
	if !errors.Is(err, ErrNoSharedHistory) || !strings.Contains(err.Error(), "--base none") || strings.Contains(err.Error(), "Git printed") {
		t.Errorf("error = %v, want ErrNoSharedHistory", err)
	}
}

func TestMergeInShallowClone(t *testing.T) {
	t.Parallel()

	before := func(repo *gittest.Repo) {
		repo.Commit("first")
		repo.Commit("second")
	}
	origin, commit, base := diverged(t, before, writes("base.txt", ""), writes("work.txt", ""))

	// This lacks the first commit, and the merge does not need it.
	enough := origin.Clone("--depth=3", "--no-single-branch")
	if enough.Git("rev-parse", "--is-shallow-repository") != "true" {
		t.Fatal("the clone is not shallow, so this test proves nothing")
	}

	assertMerged(t, opened(t, enough), origin, commit, base)

	for _, options := range [][]string{{"--depth=2", "--no-single-branch"}, {"--depth=1", "--no-single-branch"}} {
		clone := origin.Clone(options...)
		run := prepared(t, clone, t.TempDir())
		store := run.opened(t)

		gittest.AssertUnchanged(t, clone.Dir(), func() {
			_, err := store.Merge(t.Context(), commit, base)
			if !errors.Is(err, ErrNoSharedHistory) || errors.Is(err, ErrUnreadable) || !strings.Contains(err.Error(), "`git fetch --unshallow origin`") {
				t.Errorf("%s: error = %v, want ErrNoSharedHistory", options[0], err)
			}
		})

		// What the error says to do.
		clone.Git("fetch", "--quiet", "--unshallow", "origin")
		assertMerged(t, prepared(t, clone, run.cacheDir).opened(t), origin, commit, base)
	}

	// This has only the branch that was checked out.
	single := origin.Clone("--depth=1")
	single.Git("fetch", "--quiet", "--unshallow", "origin")
	store := opened(t, single)
	assertFresh(t, store, gittest.Branch, base)
	assertMerged(t, store, origin, commit, base)
}

func TestMergeWithDamagedHistory(t *testing.T) {
	t.Parallel()

	for _, damage := range []string{"missing", "garbage"} {
		t.Run(damage, func(t *testing.T) {
			t.Parallel()

			repo, commit, base := simple(t)
			path := objectPath(t, repo, "HEAD^")
			remove(t, path)

			if damage == "garbage" {
				write(t, path, damage)
			}

			if _, err := opened(t, repo).Merge(t.Context(), commit, base); !errors.Is(err, ErrUnreadable) || errors.Is(err, ErrNoSharedHistory) {
				t.Errorf("error = %v, want ErrUnreadable", err)
			}
		})
	}
}

// Git 2.38 and 2.43 take the first of these for an empty folder and merge.
func TestMergeWithIncompleteAncestor(t *testing.T) {
	t.Parallel()

	for _, lost := range []string{"^{tree}", ":src", ":src/deep", ":src/deep/a.txt"} {
		for content, want := range map[string]error{"": ErrIncompleteCommit, "garbage": ErrUnreadable} {
			t.Run(lost+" "+content, func(t *testing.T) {
				t.Parallel()

				repo, commit, base := diverged(t, writes("src/deep/a.txt", lines), writes("src/deep/a.txt", "top\n"+lines), writes("src/deep/a.txt", lines+"bottom\n"))
				path := objectPath(t, repo, "HEAD^"+lost)
				remove(t, path)

				if content != "" {
					write(t, path, content)
				}

				got, err := opened(t, repo).Merge(t.Context(), commit, base)
				if !errors.Is(err, want) || got != (Snapshot{}) {
					t.Errorf("Merge = %+v, %v, want %v", got, err, want)
				}
			})
		}
	}
}

func TestMergeInPartialClone(t *testing.T) {
	t.Parallel()

	origin, commit, base := diverged(t, nil, writes("lines", "top\n"+lines), writes("lines", lines+"bottom\n"))
	origin.Git("checkout", "--quiet", "--detach", base)
	origin.Git("rm", "--quiet", "lines")
	origin.Write("other", "")
	easy := origin.Commit("needs nothing old")
	origin.Git("branch", "easy")
	origin.Git("checkout", "--quiet", "work")

	for _, filter := range []string{"blob:none", "tree:0"} {
		t.Run(filter, func(t *testing.T) {
			t.Parallel()

			clone := origin.Clone("--filter=" + filter)
			run := prepared(t, clone, t.TempDir())
			store := run.opened(t)

			incomplete := func(what string) {
				gittest.AssertUnchanged(t, clone.Dir(), func() {
					if got, err := store.Merge(t.Context(), commit, base); !errors.Is(err, ErrIncompleteCommit) || got != (Snapshot{}) {
						t.Errorf("without %s: Merge = %+v, %v, want ErrIncompleteCommit", what, got, err)
					}
				})
			}

			incomplete("the files of the base")

			// Checking out brings the files of the base. The common ancestor still
			// lacks some.
			clone.Git("checkout", "--quiet", base)
			clone.Git("checkout", "--quiet", "work")

			if _, err := store.Exact(t.Context(), base); err != nil {
				t.Fatalf("the base is still not complete (%v), so this test proves nothing", err)
			}

			incomplete("those of the common ancestor")

			clone.Git("checkout", "--quiet", easy)

			if _, err := store.Merge(t.Context(), easy, commit); filter == "blob:none" && !errors.Is(err, ErrConflict) {
				t.Errorf("error = %v, want the conflict", err)
			}

			// What the error says to do.
			clone.Git("fetch", "--quiet", "--refetch", "--no-filter", "origin")
			assertMerged(t, run.opened(t), origin, commit, base)
		})
	}
}

func TestMergeWithSeveralCommonAncestors(t *testing.T) {
	t.Parallel()

	// Each round merges the two branches into each other, so that both of the last
	// commits are common ancestors.
	cross := func(repo *gittest.Repo, rounds int) (commit, base string) {
		for round := range rounds {
			for _, side := range [][2]string{{"work", "9"}, {gittest.Branch, "1"}} {
				repo.Git("checkout", "--quiet", side[0])
				repo.Write("lines", strings.Replace(repo.Git("show", "HEAD:lines")+"\n", side[1], fmt.Sprintf("%s\n%s%d", side[1], side[0], round), 1))
				repo.Commit(side[0])
			}

			commit, base = repo.Git("rev-parse", "work"), repo.Git("rev-parse", gittest.Branch)
			repo.Git("merge", "--quiet", "--no-edit", commit)
			repo.Git("checkout", "--quiet", "work")
			repo.Git("merge", "--quiet", "--no-edit", base)
		}

		repo.Write("work.txt", "work\n")
		commit = repo.Commit("work")
		repo.Git("checkout", "--quiet", gittest.Branch)

		return commit, addFile(repo, "base.txt")
	}

	repo, _, _ := simple(t)
	commit, base := cross(repo, 3)

	if ancestors := strings.Fields(repo.Git("merge-base", "--all", commit, base)); len(ancestors) != 2 {
		t.Fatalf("there are %d common ancestors, so this test proves nothing", len(ancestors))
	}

	assertMerged(t, opened(t, repo), repo, commit, base)

	// This has the common ancestors and not all of theirs.
	clone := repo.Clone("--depth=5", "--no-single-branch")
	if _, err := opened(t, clone).Merge(t.Context(), commit, base); !errors.Is(err, ErrNoSharedHistory) {
		t.Errorf("in a shallow clone: error = %v, want ErrNoSharedHistory", err)
	}

	// Git needs the top folders of older commits to merge the common ancestors, and
	// not every version notices that one is missing.
	remove(t, objectPath(t, repo, base+"~4^{tree}"))

	if got, err := opened(t, repo).Merge(t.Context(), commit, base); !errors.Is(err, ErrIncompleteCommit) || got != (Snapshot{}) {
		t.Errorf("Merge = %+v, %v, want ErrIncompleteCommit", got, err)
	}
}

// Of the three common ancestors, only the first and the last share the newer one
// whose top folder is missing. Not every version of git notices that.
func TestMergeWithIncompleteAncestorOfDistantPair(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	blob := repo.Git("rev-parse", "HEAD:womm.yml")

	treeOf := func(names string) string {
		var entries strings.Builder
		for _, name := range names {
			fmt.Fprintf(&entries, "100644 blob %s\t%c\n", blob, name)
		}

		return repo.GitInput([]byte(entries.String()), "mktree")
	}

	// The dates decide in which order git gives the common ancestors.
	commitOf := func(date int, names string, parents ...string) string {
		var raw strings.Builder

		fmt.Fprintf(&raw, "tree %s\n", treeOf(names))

		for _, parent := range parents {
			fmt.Fprintf(&raw, "parent %s\n", parent)
		}

		fmt.Fprintf(&raw, "author x <x@example.com> %d +0000\ncommitter x <x@example.com> %d +0000\n\n%s\n", date, date, names)

		return repo.GitInput([]byte(raw.String()), "hash-object", "-t", "commit", "-w", "--stdin")
	}

	oldest := commitOf(1, "o")
	newer := commitOf(2, "no", oldest)
	first, middle, last := commitOf(5, "ano", newer), commitOf(4, "bo", oldest), commitOf(3, "cno", newer)
	commit, base := commitOf(6, "abcnow", first, middle, last), commitOf(6, "abcmno", last, middle, first)

	repo.Git("branch", "left", commit)
	repo.Git("branch", "right", base)

	if got, want := repo.Git("merge-base", "--all", base, commit), first+"\n"+middle+"\n"+last; got != want {
		t.Fatalf("the common ancestors are %s, want %s, so this test proves nothing", got, want)
	}

	assertMerged(t, opened(t, repo), repo, commit, base)
	remove(t, objectPath(t, repo, newer+"^{tree}"))

	if got, err := opened(t, repo).Merge(t.Context(), commit, base); !errors.Is(err, ErrIncompleteCommit) || got != (Snapshot{}) {
		t.Errorf("Merge = %+v, %v, want ErrIncompleteCommit", got, err)
	}
}

func TestMergeAfterMergeOfManyBranches(t *testing.T) {
	t.Parallel()

	start := func(repo *gittest.Repo) {
		repo.Commit("first")

		for _, name := range []string{"one", "two", "three"} {
			repo.Checkout(name)
			addFile(repo, name)
			repo.Git("checkout", "--quiet", gittest.Branch)
		}

		repo.Git("merge", "--quiet", "--no-edit", "one", "two", "three")
	}

	repo, commit, base := diverged(t, start, writes("lines", "top\n"+lines), writes("lines", lines+"bottom\n"))
	assertMerged(t, opened(t, repo), repo, commit, base)

	// Both merged the same three branches, in another order. Each of the branches is
	// a common ancestor.
	repo.Git("checkout", "--quiet", "--detach", "one")
	repo.Git("merge", "--quiet", "--no-edit", "two", "three")
	commit = addFile(repo, "work.txt")
	repo.Git("branch", "left")
	repo.Git("checkout", "--quiet", "--detach", "three")
	repo.Git("merge", "--quiet", "--no-edit", "two", "one")
	base = addFile(repo, "base.txt")
	repo.Git("branch", "right")

	if ancestors := strings.Fields(repo.Git("merge-base", "--all", commit, base)); len(ancestors) != 3 {
		t.Fatalf("there are %d common ancestors, so this test proves nothing", len(ancestors))
	}

	assertMerged(t, opened(t, repo), repo, commit, base)
}

// Whatever a git prints and however it exits, a conflict is never a snapshot.
func TestMergeWhenGitMisbehaves(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	repo, commit, base := simple(t)
	tree := repo.Git("rev-parse", base+"^{tree}")

	for name, test := range map[string]struct {
		command, answer, want string
		conflict              bool
	}{
		"success with a conflict":         {" merge-tree ", `printf 'TREE\0lines\0'; exit 0`, `"lines"`, true},
		"success with a message":          {" merge-tree ", `printf 'TREE\0\0one'; exit 0`, `"one"`, true},
		"failure with a tree and no name": {" merge-tree ", `printf 'TREE\0'; exit 1`, "named no file", true},
		"failure with nothing":            {" merge-tree ", "exit 1", "does not understand", false},
		"success with nothing":            {" merge-tree ", "exit 0", "does not understand", false},
		"an answer that was cut":          {" merge-tree ", "printf TREE; exit 0", "does not understand", false},
		"no hash":                         {" merge-tree ", `printf 'nonsense\0'; exit 0`, "does not understand", false},
		"another failure with a tree":     {" merge-tree ", `printf 'TREE\0'; echo reason >&2; exit 3`, "reason", false},
		"a signal":                        {" merge-tree ", `printf 'TREE\0'; kill -KILL $$`, ErrUnreadable.Error(), false},
		"a commit of other files":         {" commit-tree ", "echo BASE; exit 0", "top folder", false},
		"no commit":                       {" commit-tree ", "echo nonsense; exit 0", ErrNotFullHash.Error(), false},
		"no commit was made":              {" commit-tree ", "echo reason >&2; exit 3", "reason", false},
		"no common ancestor was found":    {" merge-base ", "echo reason >&2; exit 3", "reason", false},
		"the date is not known":           {"--format=%ct", "echo reason >&2; exit 3", "reason", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			answer := strings.NewReplacer("TREE", tree, "BASE", base).Replace(test.answer)
			fake := script(t, "git", "case \" $* \" in *'"+test.command+"'*) "+answer+" ;; esac\nexec '"+installed+"' \"$@\"\n")
			run := prepared(t, repo, t.TempDir(), "PATH="+filepath.Dir(fake))

			got, err := run.opened(t).Merge(t.Context(), commit, base)
			if err == nil || !strings.Contains(err.Error(), test.want) || errors.Is(err, ErrConflict) != test.conflict || got != (Snapshot{}) {
				t.Errorf("Merge = %+v, %v, want an error with %q in it, a conflict: %t", got, err, test.want, test.conflict)
			}

			assertOnlyStore(t, run.snapshots)
		})
	}
}

func TestMergeIsStopped(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	errStopped := errors.New("stopped by the test")

	for name, test := range map[string]struct {
		command             string
		shallow, incomplete bool
		// without is what the merge gives when nobody stops it.
		without error
	}{
		"looking for common ancestors":   {command: "merge-base"},
		"walking a shallow history":      {command: "rev-list --quiet", shallow: true, without: ErrNoSharedHistory},
		"reading an ancestor's folder":   {command: "ls-tree ANCESTOR", incomplete: true, without: ErrIncompleteCommit},
		"merging":                        {command: "merge-tree"},
		"finding out why a merge failed": {command: "--missing=print ANCESTOR", incomplete: true, without: ErrIncompleteCommit},
		"making the merge commit":        {command: "commit-tree"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit, base := diverged(t, writes("a", "a\n"+lines), writes("a", "top\na\n"+lines), writes("a", "a\n"+lines+"bottom\n"))
			ancestor := repo.Git("merge-base", commit, base)
			command := strings.ReplaceAll(test.command, "ANCESTOR", ancestor)

			if test.shallow {
				repo = repo.Clone("--depth=1", "--no-single-branch")
			}

			if test.incomplete {
				remove(t, objectPath(t, repo, ancestor+":a"))
			}

			cacheDir := t.TempDir()
			pipe := filepath.Join(t.TempDir(), "pipe")
			makePipe(t, pipe)

			// This waits for the test to read the pipe, and then to be stopped. It ends
			// by itself in case the test does not live to do that.
			fake := script(t, "git", "case \" $* \" in *' "+command+" '*) echo started >'"+pipe+"'; exec /bin/sleep 30 ;; esac\nexec '"+installed+"' \"$@\"\n")
			run := prepared(t, repo, cacheDir, "PATH="+filepath.Dir(fake))
			store := run.opened(t)

			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)

			go func() {
				// If git never comes here, the merge ends by itself and the test fails.
				if content, err := os.ReadFile(pipe); err == nil && string(content) == "started\n" { //nolint:gosec // The test chose this path.
					cancel(errStopped)
				}
			}()

			got, err := store.Merge(ctx, commit, base)
			if !errors.Is(err, errStopped) || !errors.Is(err, git.ErrStopped) || errors.Is(err, ErrConflict) || errors.Is(err, ErrNoSharedHistory) || errors.Is(err, ErrUnreadable) || errors.Is(err, ErrIncompleteCommit) || got != (Snapshot{}) {
				t.Errorf("Merge = %+v, %v, want the reason for stopping", got, err)
			}

			assertOnlyStore(t, run.snapshots)

			again := prepared(t, repo, cacheDir).opened(t)

			if test.without == nil {
				assertMerged(t, again, repo, commit, base)
			} else if _, err := again.Merge(t.Context(), commit, base); !errors.Is(err, test.without) {
				t.Errorf("without a stop: error = %v, want %v", err, test.without)
			}
		})
	}
}

// A real process that cannot be stopped would hold the test up for ten seconds,
// so the errors are made here.
func TestExplainFailedMergeKeepsWhatIsNotAnAnswer(t *testing.T) {
	t.Parallel()

	answer := &git.CommandError{ExitCode: 128, Stderr: "reason"}

	for name, reason := range map[string]error{
		"git may still be running": fmt.Errorf("git: %w", git.ErrStillRunning),
		"womm was stopped":         fmt.Errorf("git: %w", git.ErrStopped),
		"git could not be started": errors.New("could not run git"),
	} {
		for place, test := range map[string]struct{ merge, check error }{
			"the merge": {reason, ErrIncompleteCommit},
			"the check": {answer, reason},
		} {
			check := func(context.Context, string) error { return test.check }

			if got := explainFailedMerge(t.Context(), check, []string{"ancestor"}, test.merge); !errors.Is(got, reason) || got.Error() != reason.Error() {
				t.Errorf("%s, says %s: error = %v, want it as it is", name, place, got)
			}
		}
	}
}

// The first ancestor that cannot be read does not end the search, because another
// can say what to do.
func TestExplainFailedMergeAsksAboutEveryAncestor(t *testing.T) {
	t.Parallel()

	answer := &git.CommandError{ExitCode: 128, Stderr: "reason"}

	for last, want := range map[error]error{ErrIncompleteCommit: ErrIncompleteCommit, ErrUnreadable: ErrUnreadable, nil: ErrUnreadable} {
		var asked []string

		check := func(_ context.Context, commit string) error {
			asked = append(asked, commit)

			if commit == "first" {
				return fmt.Errorf("first: %w", ErrUnreadable)
			}

			return last
		}

		got := explainFailedMerge(t.Context(), check, []string{"first", "last"}, answer)
		if !errors.Is(got, want) || !strings.Contains(got.Error(), "reason") || len(asked) != 2 {
			t.Errorf("when the last gives %v: error = %v after asking about %q, want %v and git's reason", last, got, asked, want)
		}
	}
}

// changeOutcome are settings with which git would refuse or change the merge in
// TestMergeIgnoresSettings, or run a program.
func changeOutcome(program string) [][2]string {
	return [][2]string{
		{"merge.renames", "false"},
		{"diff.renames", "false"},
		{"merge.renameLimit", "1"},
		{"diff.renameLimit", "1"},
		{"merge.directoryRenames", "false"},
		{"merge.renormalize", "true"},
		{"merge.conflictStyle", "diff3"},
		{"merge.verbosity", "5"},
		{"diff.algorithm", "patience"},
		{"merge.default", "custom"},
		{"merge.custom.name", "custom"},
		{"merge.custom.driver", program + " %O %A %B"},
		{"merge.custom.recursive", "custom"},
		{"diff.custom.textconv", program},
		{"diff.external", program},
		{"filter.custom.clean", program},
		{"filter.custom.smudge", program},
		{"filter.custom.required", "true"},
		{"commit.gpgSign", "true"},
		{"gpg.program", program},
		{"user.signingKey", "test"},
		{"user.name", "A developer"},
		{"user.email", "developer@example.com"},
		{"i18n.commitEncoding", "ISO-8859-1"},
	}
}

func TestMergeIgnoresSettings(t *testing.T) {
	t.Parallel()

	marker := filepath.Join(t.TempDir(), "marker")
	program := script(t, "program", "echo ran >'"+marker+"'\n")
	attributes := filepath.Join(t.TempDir(), "attributes")
	write(t, attributes, "* merge=union\nlines -merge\n")

	start := all(manyFiles("old"), writes(".gitattributes", "lines merge=custom diff=custom filter=custom\n"), writes("conflict", "start\n"))
	onBase := all(writes("lines", "top\n"+lines), runs("mv", "old", "new"))
	onWork := all(writes("lines", lines+"bottom\n"), writes("old/file0", "changed\n0\n"+lines), writes("old/file1", "changed\n1\n"+lines))
	repo, commit, base := diverged(t, start, onBase, onWork)
	want := assertMerged(t, opened(t, repo), repo, commit, base)

	repo.Git("checkout", "--quiet", "--detach", commit)
	repo.Write("conflict", "work\n")
	conflicting := repo.Commit("work")
	repo.Git("branch", "conflicting")
	repo.Git("checkout", "--quiet", "--detach", base)
	repo.Write("conflict", "base\n")
	conflictingBase := repo.Commit("base")

	settings := append(changeOutcome(program), [2]string{"core.attributesFile", attributes})
	environ := []string{fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(settings))}

	for i, setting := range settings {
		environ = append(environ, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, setting[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, setting[1]))
	}

	// Every version of git runs the driver when it reads this.
	parameters := "GIT_CONFIG_PARAMETERS='merge.default=custom' 'merge.custom.driver=" + program + " %O %A %B'"

	check := func(place string, repo *gittest.Repo, environ ...string) {
		store := prepared(t, repo, t.TempDir(), environ...).opened(t)

		if got, err := store.Merge(t.Context(), commit, base); err != nil || got != want {
			t.Errorf("settings in %s: Merge = %+v, %v, want %+v", place, got, err, want)
		}

		if got, err := store.Merge(t.Context(), conflicting, conflictingBase); !errors.Is(err, ErrConflict) {
			t.Errorf("settings in %s: Merge = %+v, %v, want ErrConflict", place, got, err)
		}

		assertMissing(t, marker, "settings in "+place+": a program of the developer's ran")
	}

	check("variables", repo, environ...)
	check("parameters", repo, parameters)

	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "git"), 0o700); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(home, "git", "attributes"), "* merge=union\n")
	check("the usual attributes file", repo, "XDG_CONFIG_HOME="+home)

	file := filepath.Join(t.TempDir(), "file")

	for _, setting := range settings {
		repo.Git("config", "--file", file, setting[0], setting[1])
	}

	check("the global file", repo, "GIT_CONFIG_GLOBAL="+file)
	check("the system file", repo, "GIT_CONFIG_SYSTEM="+file, "GIT_CONFIG_NOSYSTEM=0")

	for _, setting := range settings {
		repo.Git("config", setting[0], setting[1])
	}

	cmd := exec.CommandContext(t.Context(), "git", "merge-tree", "--write-tree", base, commit) //nolint:gosec // The test chose the commits.
	cmd.Dir, cmd.Env = repo.Dir(), repo.Environ()

	if output, err := cmd.CombinedOutput(); !exists(marker) {
		t.Errorf("git does not run the program in the project either (%v, %s), so this test proves nothing", err, output)
	}

	remove(t, marker)

	if err := os.MkdirAll(filepath.Join(repo.Dir(), ".git", "info"), 0o700); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(repo.Dir(), ".git", "info", "attributes"), "* merge=union\n")
	check("the project", repo)
}

func TestMergeWritesNothingToProjectButTimes(t *testing.T) {
	t.Parallel()

	repo, commit, base := simple(t)
	repo.Git("config", "core.logAllRefUpdates", "always")
	worktree := repo.AddWorktree("other")
	worktree.MakeIndexStale("lines")

	for _, from := range []*gittest.Repo{repo, worktree} {
		run := prepared(t, from, t.TempDir())

		// Files, folders and the merge commit are new, so nothing is renewed.
		gittest.AssertUnchanged(t, worktree.Dir(), func() {
			gittest.AssertUnchanged(t, repo.Dir(), func() {
				assertMergeCommit(t, run.opened(t), commit, base)
			})
		})
	}

	// The merged files are those of the commit, so the project has their folder.
	repo.Git("checkout", "--quiet", "--detach", base)
	repo.Git("reset", "--quiet", "--hard", commit+"^")
	repo.Write("work.txt", "work\n")
	same := repo.Commit("the same change")
	store := opened(t, repo)

	assertOnlyObjectTimesChange(t, repo.Dir(), func() {
		if got := assertMergeCommit(t, store, commit, same); !got.OwnFiles || got.Tree != repo.Git("rev-parse", commit+"^{tree}") {
			t.Errorf("Merge = %+v, want the commit's own files", got)
		}
	})
}

func assertMergeCommit(t *testing.T, store *Store, commit, base string) Snapshot {
	t.Helper()

	got, err := store.Merge(t.Context(), commit, base)
	if err != nil || got.Kind != Merged || got.Commit == commit || got.Commit == base {
		t.Errorf("Merge = %+v, %v, want a merge commit", got, err)
	}

	return got
}

func TestMergeOfHistoriesJoinedTwice(t *testing.T) {
	t.Parallel()

	repo, first := committed(t)
	repo.Git("checkout", "--quiet", "--orphan", "other")
	repo.Git("rm", "--quiet", "-r", "--force", ".")
	other := addFile(repo, "other")

	// Each branch joins the two, which have no history in common themselves.
	join := func(branch, from, with string) string {
		repo.Git("checkout", "--quiet", "-b", branch, from)
		repo.Git("merge", "--quiet", "--no-edit", "--allow-unrelated-histories", with)

		return addFile(repo, branch+".txt")
	}

	commit, base := join("left", first, other), join("right", other, first)
	assertMerged(t, opened(t, repo), repo, commit, base)
}

func TestMergeWithUnusableAttributes(t *testing.T) {
	t.Parallel()

	repo, commit, base := diverged(t, writes(".gitattributes", "lines merge=union\n"), writes("lines", "base\n"), writes("lines", "work\n"))

	// This one would be written outside the folder that womm makes for it.
	blob := repo.Git("rev-parse", "HEAD:.gitattributes")
	inner := repo.GitInput([]byte("100644 blob "+blob+"\t.gitattributes\n"), "mktree")

	hash, err := hex.DecodeString(inner)
	if err != nil {
		t.Fatal(err)
	}

	tree := repo.GitInput([]byte("40000 ..\x00"+string(hash)), "hash-object", "-t", "tree", "-w", "--stdin", "--literally")
	outside := repo.Git("commit-tree", "-p", commit+"^", "-m", "outside", tree)
	run := prepared(t, repo, t.TempDir())

	if got, err := run.opened(t).Merge(t.Context(), commit, outside); err == nil || !strings.Contains(err.Error(), "escapes") || got != (Snapshot{}) {
		t.Errorf("Merge = %+v, %v, want the refusal to write outside", got, err)
	}

	assertOnlyStore(t, run.snapshots)
	write(t, objectPath(t, repo, "HEAD:.gitattributes"), "garbage")

	if got, err := run.opened(t).Merge(t.Context(), commit, base); !errors.Is(err, ErrUnreadable) || got != (Snapshot{}) {
		t.Errorf("Merge = %+v, %v, want ErrUnreadable", got, err)
	}
}
