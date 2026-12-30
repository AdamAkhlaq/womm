package snapshot

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const lines = "1\n2\n3\n4\n5\n6\n7\n8\n9\n"

// emptyProjects are repositories without a commit, by the format of their objects.
var emptyProjects = map[string]*template{
	"sha1":   {},
	"sha256": {initArgs: []string{"--object-format=sha256"}},
}

// diverged returns a repository whose base, main, and whose commit, on the
// branch work, each have a change of their own on top of a common start. Without
// a start of its own, that is the file lines alone.
func diverged(t *testing.T, start, onBase, onWork change) (repo *gittest.Repo, commit, base string) {
	t.Helper()

	repo, _ = emptyProjects["sha1"].copy(t)
	diverge(repo, start, onBase, onWork)

	return repo, tip(repo, "HEAD"), tip(repo, "refs/heads/"+gittest.Branch)
}

func diverge(repo *gittest.Repo, start, onBase, onWork change) {
	var made history

	first := made.commit(writes("lines", lines))
	if start != nil {
		first = made.commit(start, first)
	}

	commit, base := made.diverge(first, onBase, onWork)
	made.makeIn(repo, map[string]int{"work": commit, gittest.Branch: base})
	checkOut(repo, "work")
}

// checkOut writes the working files of a branch in a repository without any.
func checkOut(repo *gittest.Repo, branch string) {
	must(os.WriteFile(filepath.Join(repo.Dir(), ".git", "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0o600))
	repo.Git("reset", "--quiet", "--hard")
}

func makeSimple(repo *gittest.Repo) {
	diverge(repo, writes("src/deep/a.txt", "one\n"), writes("base.txt", "base\n"), writes("work.txt", "work\n"))
}

var simples = map[string]*template{
	"sha1":   {make: makeSimple},
	"sha256": {make: makeSimple, initArgs: []string{"--object-format=sha256"}},
}

// simple returns two branches that git can merge, with objects of the format.
func simpleOf(t *testing.T, format string) (repo *gittest.Repo, commit, base string) {
	t.Helper()

	repo, commit = simples[format].copy(t)

	return repo, commit, tip(repo, "refs/heads/"+gittest.Branch)
}

func simple(t *testing.T) (repo *gittest.Repo, commit, base string) {
	t.Helper()

	return simpleOf(t, "sha1")
}

// plainMerge merges in a new repository that borrows the objects, with git's own
// defaults, and returns the top folder and the commit's own top folder. If there is
// a conflict it returns nothing and the paths that have one, with a NUL after each.
func plainMerge(t *testing.T, repo *gittest.Repo, commit, base string) (merged, own string) {
	t.Helper()

	format := "sha1"
	if len(base) == sha256Length {
		format = "sha256"
	}

	other, _ := emptyProjects[format].copy(t)
	write(t, filepath.Join(other.Dir(), ".git", "objects", "info", "alternates"), filepath.Join(repo.Dir(), ".git", "objects")+"\n")
	write(t, filepath.Join(other.Dir(), ".git", "HEAD"), base+"\n")
	other.Git("reset", "--quiet", "--hard")

	cmd := exec.CommandContext(t.Context(), "git", "merge", "--quiet", "--no-ff", "--no-edit", commit) //nolint:gosec // The test chose the commit.
	cmd.Dir = other.Dir()
	cmd.Env = other.Environ()

	if output, err := cmd.CombinedOutput(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
			t.Fatalf("git merge: %v\n%s", err, output)
		}

		return "", other.Git("diff", "--name-only", "--diff-filter=U", "-z")
	}

	merged, own, _ = strings.Cut(other.Git("rev-parse", "HEAD^{tree}", commit+"^{tree}"), "\n")

	return merged, own
}

// plainMerges holds the trees that plainMerge gave, by the hashes of the commits.
var plainMerges = struct {
	sync.Mutex

	made map[string][2]string
}{made: map[string][2]string{}}

// assertMerged checks a merge commit against the merge that git makes.
func assertMerged(t *testing.T, store *Store, repo *gittest.Repo, commit, base string) Snapshot {
	t.Helper()

	got, err := store.Merge(t.Context(), commit, base)
	if err != nil {
		t.Errorf("Merge: %v", err)

		return got
	}

	// Several tests merge the same two commits.
	pair := commit + base

	plainMerges.Lock()
	trees, known := plainMerges.made[pair]
	plainMerges.Unlock()

	if !known {
		trees[0], trees[1] = plainMerge(t, repo, commit, base)

		plainMerges.Lock()
		plainMerges.made[pair] = trees
		plainMerges.Unlock()
	}

	want, own := trees[0], trees[1]

	if got.Kind != Merged || got.Tree != want || got.Base != base || got.OwnFiles != (want == own) {
		t.Errorf("Merge = %+v, want the tree %q and the base %s", got, want, base)
	}

	// As in assertUsable, this fails if a folder or a file is missing.
	facts, _, _ := strings.Cut(gitOutput(t, store, &git.Command{Args: []string{"rev-list", "--objects", "--no-walk", "--parents", got.Commit}}), "\n")
	if facts != got.Commit+" "+base+" "+commit {
		t.Errorf("the merge commit and its parents are %s, want the parents %s and %s", facts, base, commit)
	}

	return got
}

func manyFiles(folder string) change {
	return func(files files) {
		for i := range 4 {
			writes(fmt.Sprintf("%s/file%d", folder, i), fmt.Sprintf("%d\n%s", i, lines))(files)
		}
	}
}

func TestMergeIsWhatGitMerges(t *testing.T) {
	t.Parallel()

	top, bottom := writes("lines", "top\n"+lines), writes("lines", lines+"bottom\n")
	theirs, ours := writes("lines", "base\n"), writes("lines", "work\n")

	var made history

	common := made.commit(writes("lines", lines))
	sides := map[string][2]int{}

	add := func(name string, start, onBase, onWork change) {
		first := common
		if start != nil {
			first = made.commit(start, common)
		}

		commit, base := made.diverge(first, onBase, onWork)
		sides[name] = [2]int{commit, base}
	}

	for name, test := range map[string]struct{ start, onBase, onWork change }{
		"the same change":         {nil, top, all(top, writes("b", "b\n"))},
		"nothing new on the base": {nil, nothing, top},
		"the same files":          {nil, top, top},
		"renamed and changed":     {nil, moves("lines", "moved"), top},
		"a folder that was moved": {manyFiles("old"), moves("old", "new"), writes("old/file1", "changed\n1\n"+lines)},
		"a union":                 {writes(".gitattributes", "lines merge=union\n"), theirs, ours},
		"attributes for renames":  {writes(".gitattributes", "* -text\n"), moves("lines", "moved"), top},
	} {
		add(name, test.start, test.onBase, test.onWork)
	}

	// None of these has to do with whole commits or with renames. So each gets a
	// folder of its own, and one merge does them all.
	var start, onBase, onWork []change

	for folder, test := range map[string]struct{ start, onBase, onWork change }{
		"different files":          {nothing, writes("a", "different a\n"), writes("b", "different b\n")},
		"one file":                 {writes("lines", lines), top, bottom},
		"a mode and a change":      {writes("lines", lines), executable("lines"), top},
		"a file that was removed":  {writes("a", "removed\n"), removes("a"), nothing},
		"a file becomes a folder":  {writes("a", "becomes\n"), all(removes("a"), writes("a/b", "a folder\n")), nothing},
		"a binary file":            {writes("a", "a\x00a"), writes("a", "a\x00b"), nothing},
		"a submodule":              {nothing, addSubmodule("1"), nothing},
		"a union in a folder":      {all(writes("in/.gitattributes", "a merge=union\n"), writes("in/a", "")), writes("in/a", "base\n"), writes("in/a", "work\n")},
		"a union new on the base":  {writes("lines", lines), all(writes(".gitattributes", "lines merge=union\n"), theirs), ours},
		"a driver nobody has":      {all(writes("lines", lines), writes(".gitattributes", "lines merge=custom\n")), top, bottom},
		"an attributes folder":     {all(writes("lines", lines), writes(".gitattributes/file", "lines merge=union\n")), top, bottom},
		"unusual names":            {writes("é \"\\\t\nx", lines), writes("é \"\\\t\nx", "top\n"+lines), writes("é \"\\\t\nx", lines+"bottom\n")},
		"line endings differ":      {writes("a", "1\r\n2\r\n3\r\n4\r\n5\r\n"), writes("a", "0\r\n1\r\n2\r\n3\r\n4\r\n5\r\n"), writes("a", "1\r\n2\r\n3\r\n4\r\n5\r\n6\r\n")},
		"attributes with a filter": {all(writes("lines", lines), writes(".gitattributes", "* filter=none text eol=crlf\n")), top, bottom},
	} {
		start = append(start, within(folder, test.start))
		onBase = append(onBase, within(folder, test.onBase))
		onWork = append(onWork, within(folder, test.onWork))
	}

	add("changes that have nothing to do with each other", all(start...), all(onBase...), all(onWork...))

	repo, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(repo, nil)
	store := opened(t, repo)

	for name, side := range sides {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertMerged(t, store, repo, hashes[side[0]], hashes[side[1]])
		})
	}
}

func TestMergeRefusesConflicts(t *testing.T) {
	t.Parallel()

	theirs, ours := writes("lines", "base\n"), writes("lines", "work\n")

	type conflict struct {
		start, onBase, onWork change
		paths                 []string
	}

	tests := map[string]conflict{
		"rename, rename": {nil, moves("lines", "a"), moves("lines", "b"), []string{"lines", "a", "b"}},
		"rename, delete": {nil, moves("lines", "a"), removes("lines"), []string{"a"}},
		"new in a folder that was moved": {
			manyFiles("old"), moves("old", "new"), writes("old/another", "another\n"), []string{"new/another"},
		},
		"a folder that was split": {
			manyFiles("old"), all(manyFiles("a"), manyFiles("b"), moves("old/file0", "a/x"), moves("old/file1", "b/x"), removes("old")),
			writes("old/another", "another\n"), nil,
		},
		"attributes that forbid it":     {writes(".gitattributes", "lines -merge\n"), writes("lines", "top\n"+lines), writes("lines", lines+"bottom\n"), []string{"lines"}},
		"attributes only on the branch": {nil, theirs, all(writes(".gitattributes", "lines merge=union\n"), ours), []string{"lines"}},
		// Git stores the target of a link as if it were its content.
		"attributes as a link's target": {links("lines merge=union", ".gitattributes"), theirs, ours, []string{"lines"}},
		"attributes in a link":          {all(writes("target", "lines merge=union\n"), links("target", ".gitattributes")), theirs, ours, []string{"lines"}},
	}

	// None of these has to do with whole commits or with renames. So each gets a
	// folder of its own, and one merge does them all. There are fewer than an error
	// names.
	var (
		start, onBase, onWork []change
		paths                 []string
	)

	for folder, test := range map[string]conflict{
		"content":          {nothing, theirs, ours, []string{"lines"}},
		"modify, delete":   {nothing, theirs, removes("lines"), []string{"lines"}},
		"delete, modify":   {nothing, removes("lines"), ours, []string{"lines"}},
		"add, add":         {nothing, writes("a", "base\n"), writes("a", "work\n"), []string{"a"}},
		"file and folder":  {nothing, writes("a", "base\n"), writes("a/b", "work\n"), []string{"a~BASE"}},
		"file and link":    {nothing, writes("a", "base\n"), links("elsewhere", "a"), []string{"a"}},
		"added with modes": {nothing, writes("a", "a\n"), all(writes("a", "a\n"), executable("a")), []string{"a"}},
		"binary":           {writes("a", "a\x00a"), writes("a", "a\x00b"), writes("a", "a\x00c"), []string{"a"}},
		"submodule":        {addSubmodule("1"), addSubmodule("2"), addSubmodule("3"), []string{"sub"}},
	} {
		start = append(start, within(folder, all(writes("lines", folder+"\n"+lines), test.start)))
		onBase = append(onBase, within(folder, test.onBase))
		onWork = append(onWork, within(folder, test.onWork))

		for _, path := range test.paths {
			paths = append(paths, folder+"/"+path)
		}
	}

	tests["conflicts that have nothing to do with each other"] = conflict{all(start...), all(onBase...), all(onWork...), paths}

	var made history

	common := made.commit(writes("lines", lines))
	sides := map[string][2]int{}

	for name, test := range tests {
		start := common
		if test.start != nil {
			start = made.commit(test.start, common)
		}

		commit, base := made.diverge(start, test.onBase, test.onWork)
		sides[name] = [2]int{commit, base}
	}

	repo, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(repo, nil)
	store := opened(t, repo)

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			commit, base := hashes[sides[name][0]], hashes[sides[name][1]]

			plain, conflicts := plainMerge(t, repo, commit, base)
			if plain != "" {
				t.Errorf("git merges this without a conflict, so this test proves nothing")
			}

			got, err := store.Merge(t.Context(), commit, base)
			if !errors.Is(err, ErrConflict) || got != (Snapshot{}) {
				t.Fatalf("Merge = %+v, %v, want ErrConflict", got, err)
			}

			assertNamed(t, err, strings.Split(conflicts, "\x00"), test.paths, base)

			for _, part := range []string{commit, base, "`git merge origin/`"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error = %v, want it to contain %q", err, part)
				}
			}
		})
	}
}

// assertNamed checks that an error names the paths, and that git merge finds the
// conflicts there. Git calls the base HEAD there, where BASE stands in a path.
func assertNamed(t *testing.T, err error, conflicts, paths []string, base string) {
	t.Helper()

	for _, path := range paths {
		if !slices.Contains(conflicts, strings.ReplaceAll(path, "BASE", "HEAD")) {
			t.Errorf("git merge finds conflicts in %q, not in %q, so this test proves nothing", conflicts, path)
		}

		if name := strings.ReplaceAll(path, "BASE", base); !strings.Contains(err.Error(), fmt.Sprintf("\n  %q", name)) {
			t.Errorf("error = %v, want it to name %q", err, name)
		}
	}
}

func TestMergeNamesOnlySomeConflicts(t *testing.T) {
	t.Parallel()

	many := func(count int, content string) change {
		return func(files files) {
			for i := range count {
				writes(fmt.Sprintf("%02d%s", i, strings.Repeat("x", 2*maxPathLength)), content)(files)
			}
		}
	}

	var made history

	endings := []string{"x\"", "\n  and 1 more", "\n  and 2 more"}
	start := made.commit(nothing)

	for more := range endings {
		made.diverge(start, many(maxConflicts+more, "base\n"), many(maxConflicts+more, "work\n"))
	}

	repo, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(repo, nil)[1:]
	store := opened(t, repo)

	for more, want := range endings {
		t.Run(fmt.Sprintf("%d more", more), func(t *testing.T) {
			t.Parallel()

			_, err := store.Merge(t.Context(), hashes[2*more], hashes[2*more+1])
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

			repo, commit, base := simpleOf(t, format)
			start := repo.Git("merge-base", commit, base)
			trees := map[string]string{}
			tree := func(name string) string {
				if trees[name] == "" {
					trees[name] = repo.Git("rev-parse", name+"^{tree}")
				}

				return trees[name]
			}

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

			repo, commit, base := simpleOf(t, format)

			run := prepared(t, repo, t.TempDir())
			store := run.ready(t)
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

	raw := map[string]string{commit: repo.Git("cat-file", "commit", commit), base: repo.Git("cat-file", "commit", base)}

	// The same commits with dates of the test's choice.
	dated := func(original, date string) string {
		return repo.GitInput([]byte(strings.ReplaceAll(raw[original], "1767323045 +0000", date)+"\n"), "hash-object", "-t", "commit", "-w", "--stdin", "--literally")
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
	last := tip(project, "refs/remotes/origin/main")
	commit := tip(project, "HEAD")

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

	var made history

	start := made.commit(nothing, made.commit(nothing, made.commit(writes("lines", lines))))
	onWork, onBase := made.diverge(start, writes("base.txt", ""), writes("work.txt", ""))
	origin, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(origin, map[string]int{"work": onWork, gittest.Branch: onBase})
	commit, base := hashes[onWork], hashes[onBase]
	checkOut(origin, "work")

	// This lacks the first commit, and the merge does not need it.
	enough := origin.Clone("--depth=3", "--no-single-branch")
	if enough.Git("rev-parse", "--is-shallow-repository") != "true" {
		t.Fatal("the clone is not shallow, so this test proves nothing")
	}

	assertMerged(t, opened(t, enough), origin, commit, base)

	for _, options := range [][]string{{"--depth=2", "--no-single-branch"}, {"--depth=1", "--no-single-branch"}} {
		clone := origin.Clone(options...)
		run := prepared(t, clone, t.TempDir())
		store := run.ready(t)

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

var deepChange = &template{make: func(repo *gittest.Repo) {
	diverge(repo, writes("src/deep/a.txt", lines), writes("src/deep/a.txt", "top\n"+lines), writes("src/deep/a.txt", lines+"bottom\n"))
}}

// Git 2.38 and 2.43 take the first of these for an empty folder and merge.
func TestMergeWithIncompleteAncestor(t *testing.T) {
	t.Parallel()

	repo, commit := deepChange.copy(t)
	base := tip(repo, "refs/heads/"+gittest.Branch)
	store := opened(t, repo)

	for _, lost := range []string{"^{tree}", ":src", ":src/deep", ":src/deep/a.txt"} {
		path := objectPath(t, repo, "HEAD^"+lost)

		whole, err := os.ReadFile(path) //nolint:gosec // The path is in the test's own folder.
		if err != nil {
			t.Fatal(err)
		}

		for content, want := range map[string]error{"": ErrIncompleteCommit, "garbage": ErrUnreadable} {
			remove(t, path)

			if content != "" {
				write(t, path, content)
			}

			got, err := store.Merge(t.Context(), commit, base)
			if !errors.Is(err, want) || got != (Snapshot{}) {
				t.Errorf("%s holds %q: Merge = %+v, %v, want %v", lost, content, got, err, want)
			}
		}

		write(t, path, string(whole))
	}

	// Nothing else was wrong.
	assertMerged(t, store, repo, commit, base)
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
			store := run.ready(t)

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

	var made history

	// Each side adds lines at a place of its own, and a merge has those of both.
	var onWork, onBase string

	holds := func(before, after *string) change {
		return func(files files) {
			writes("lines", "1\n"+*before+"2\n3\n4\n5\n6\n7\n8\n9\n"+*after)(files)
		}
	}
	none := ""
	work := made.commit(holds(&none, &none))
	main := work

	// Each round merges the two branches into each other, so that both of the last
	// commits are common ancestors.
	for round := range 3 {
		workBefore, baseBefore := onWork, onBase
		onWork = fmt.Sprintf("work%d\n", round) + onWork
		onBase = fmt.Sprintf("main%d\n", round) + onBase

		work, main = made.commit(holds(&baseBefore, &onWork), work), made.commit(holds(&onBase, &workBefore), main)
		work, main = made.commit(holds(&onBase, &onWork), work, main), made.commit(holds(&onBase, &onWork), main, work)
	}

	work, main = made.commit(writes("work.txt", "work\n"), work), made.commit(writes("base.txt", "base\n"), main)

	repo, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(repo, map[string]int{"work": work, gittest.Branch: main})
	commit, base := hashes[work], hashes[main]

	if ancestors := strings.Fields(repo.Git("merge-base", "--all", commit, base)); len(ancestors) != 2 {
		t.Fatalf("there are %d common ancestors, so this test proves nothing", len(ancestors))
	}

	store := opened(t, repo)
	assertMerged(t, store, repo, commit, base)

	// This has the common ancestors and not all of theirs.
	clone := repo.Clone("--depth=5", "--no-single-branch")
	if _, err := opened(t, clone).Merge(t.Context(), commit, base); !errors.Is(err, ErrNoSharedHistory) {
		t.Errorf("in a shallow clone: error = %v, want ErrNoSharedHistory", err)
	}

	// Git needs the top folders of older commits to merge the common ancestors, and
	// not every version notices that one is missing.
	remove(t, objectPath(t, repo, base+"~4^{tree}"))

	if got, err := store.Merge(t.Context(), commit, base); !errors.Is(err, ErrIncompleteCommit) || got != (Snapshot{}) {
		t.Errorf("Merge = %+v, %v, want ErrIncompleteCommit", got, err)
	}
}

// Of the three common ancestors, only the first and the last share the newer one
// whose top folder is missing. Not every version of git notices that.
func TestMergeWithIncompleteAncestorOfDistantPair(t *testing.T) {
	t.Parallel()

	var made history

	holds := func(names string) change {
		return func(files files) {
			clear(files)

			for _, name := range names {
				writes(string(name), "version: 1\n")(files)
			}
		}
	}

	// The dates decide in which order git gives the common ancestors.
	made.commitAt(1, holds("o"))
	made.commitAt(2, holds("no"), 0)
	made.commitAt(5, holds("ano"), 1)
	made.commitAt(4, holds("bo"), 0)
	made.commitAt(3, holds("cno"), 1)
	left, right := made.commitAt(6, holds("abcnow"), 2, 3, 4), made.commitAt(6, holds("abcmno"), 4, 3, 2)

	repo, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(repo, map[string]int{"left": left, "right": right})
	newer, first, middle, last, commit, base := hashes[1], hashes[2], hashes[3], hashes[4], hashes[left], hashes[right]

	if got, want := repo.Git("merge-base", "--all", base, commit), first+"\n"+middle+"\n"+last; got != want {
		t.Fatalf("the common ancestors are %s, want %s, so this test proves nothing", got, want)
	}

	store := opened(t, repo)
	assertMerged(t, store, repo, commit, base)
	remove(t, objectPath(t, repo, newer+"^{tree}"))

	if got, err := store.Merge(t.Context(), commit, base); !errors.Is(err, ErrIncompleteCommit) || got != (Snapshot{}) {
		t.Errorf("Merge = %+v, %v, want ErrIncompleteCommit", got, err)
	}
}

func TestMergeAfterMergeOfManyBranches(t *testing.T) {
	t.Parallel()

	var made history

	first := made.commit(writes("lines", lines))
	one, two, three := made.commit(writes("one", "one\n"), first), made.commit(writes("two", "two\n"), first), made.commit(writes("three", "three\n"), first)
	branches := all(writes("one", "one\n"), writes("two", "two\n"), writes("three", "three\n"))

	together := made.commit(branches, first, one, two, three)
	onWork, onBase := made.diverge(together, writes("lines", "top\n"+lines), writes("lines", lines+"bottom\n"))

	// Both merged the same three branches, in another order. Each of the branches is
	// a common ancestor.
	left := made.commit(writes("work.txt", "work\n"), made.commit(branches, one, two, three))
	right := made.commit(writes("base.txt", "base\n"), made.commit(branches, three, two, one))

	repo, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(repo, nil)
	store := opened(t, repo)

	assertMerged(t, store, repo, hashes[onWork], hashes[onBase])

	commit, base := hashes[left], hashes[right]

	if ancestors := strings.Fields(repo.Git("merge-base", "--all", commit, base)); len(ancestors) != 3 {
		t.Fatalf("there are %d common ancestors, so this test proves nothing", len(ancestors))
	}

	assertMerged(t, store, repo, commit, base)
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

	// Every case puts its own misbehaviour here, and all of them use one store.
	misbehaviour := filepath.Join(t.TempDir(), "misbehaviour")
	write(t, misbehaviour, "")

	fake := script(t, "git", ". '"+misbehaviour+"'\nexec '"+installed+"' \"$@\"\n")
	run := prepared(t, repo, t.TempDir(), "PATH="+filepath.Dir(fake))
	store := run.ready(t)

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
		write(t, misbehaviour, "case \" $* \" in *'"+test.command+"'*) "+strings.NewReplacer("TREE", tree, "BASE", base).Replace(test.answer)+" ;; esac\n")

		got, err := store.Merge(t.Context(), commit, base)
		if err == nil || !strings.Contains(err.Error(), test.want) || errors.Is(err, ErrConflict) != test.conflict || got != (Snapshot{}) {
			t.Errorf("%s: Merge = %+v, %v, want an error with %q in it, a conflict: %t", name, got, err, test.want, test.conflict)
		}

		assertOnlyStore(t, run.snapshots)
	}
}

var twoChanges = &template{make: func(repo *gittest.Repo) {
	diverge(repo, writes("a", "a\n"+lines), writes("a", "top\na\n"+lines), writes("a", "a\n"+lines+"bottom\n"))
}}

func TestMergeIsStopped(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	errStopped := errors.New("stopped by the test")

	for name, test := range map[string]struct {
		// Merge is stopped at each of these commands, one after the other.
		commands            []string
		shallow, incomplete bool
		// without is what the merge gives when nobody stops it.
		without error
	}{
		"an ordinary merge":     {commands: []string{"merge-base", "merge-tree", "commit-tree"}},
		"a shallow history":     {commands: []string{"rev-list --quiet"}, shallow: true, without: ErrNoSharedHistory},
		"an incomplete history": {commands: []string{"ls-tree ANCESTOR", "--missing=print ANCESTOR"}, incomplete: true, without: ErrIncompleteCommit},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit := twoChanges.copy(t)
			base := tip(repo, "refs/heads/"+gittest.Branch)
			ancestor := repo.Git("merge-base", commit, base)

			if test.shallow {
				repo = repo.Clone("--depth=1", "--no-single-branch")
			}

			if test.incomplete {
				remove(t, objectPath(t, repo, ancestor+":a"))
			}

			// This tells the test and then waits to be stopped. It ends by itself in
			// case the test does not live to do that.
			at := filepath.Join(t.TempDir(), "at")
			fake := script(t, "git", "read -r command <'"+at+"'\nread -r started <'"+at+".pipe'\n"+
				"case \" $* \" in *\" $command \"*) echo started 1<>\"$started\"; exec /bin/sleep 30 ;; esac\nexec '"+installed+"' \"$@\"\n")

			write(t, at, "nothing\n")
			write(t, at+".pipe", "\n")

			run := prepared(t, repo, t.TempDir(), "PATH="+filepath.Dir(fake))
			store := run.ready(t)

			for _, command := range test.commands {
				ctx, cancel := context.WithCancelCause(t.Context())
				// If git never comes there, the merge ends by itself and the test fails.
				started, over := whenStarted(t, func() { cancel(errStopped) })

				write(t, at, strings.ReplaceAll(command, "ANCESTOR", ancestor)+"\n")
				write(t, at+".pipe", started+"\n")

				got, err := store.Merge(ctx, commit, base)

				over()
				cancel(nil)

				if !errors.Is(err, errStopped) || !errors.Is(err, git.ErrStopped) || errors.Is(err, ErrConflict) || errors.Is(err, ErrNoSharedHistory) || errors.Is(err, ErrUnreadable) || errors.Is(err, ErrIncompleteCommit) || got != (Snapshot{}) {
					t.Errorf("at %s: Merge = %+v, %v, want the reason for stopping", command, got, err)
				}

				assertOnlyStore(t, run.snapshots)
			}

			again := prepared(t, repo, run.cacheDir).opened(t)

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
	onBase := all(writes("lines", "top\n"+lines), moves("old", "new"))
	onWork := all(writes("lines", lines+"bottom\n"), writes("old/file0", "changed\n0\n"+lines), writes("old/file1", "changed\n1\n"+lines))

	var made history

	work, main := made.diverge(made.commit(all(writes("lines", lines), start)), onBase, onWork)
	workAgain, mainAgain := made.commit(writes("conflict", "work\n"), work), made.commit(writes("conflict", "base\n"), main)

	repo, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(repo, map[string]int{gittest.Branch: main})
	checkOut(repo, gittest.Branch)

	commit, base, conflicting, conflictingBase := hashes[work], hashes[main], hashes[workAgain], hashes[mainAgain]
	want := assertMerged(t, opened(t, repo), repo, commit, base)

	settings := append(changeOutcome(program), [2]string{"core.attributesFile", attributes})
	environ := []string{fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(settings))}

	for i, setting := range settings {
		environ = append(environ, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, setting[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, setting[1]))
	}

	// Every version of git runs the driver when it reads this.
	parameters := "GIT_CONFIG_PARAMETERS='merge.default=custom' 'merge.custom.driver=" + program + " %O %A %B'"

	check := func(place string, repo *gittest.Repo, environ ...string) {
		store := prepared(t, repo, t.TempDir(), environ...).ready(t)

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

	write(t, file, "")

	for _, setting := range settings {
		setIn(file, setting[0], setting[1])
	}

	check("the global file", repo, "GIT_CONFIG_GLOBAL="+file)
	check("the system file", repo, "GIT_CONFIG_SYSTEM="+file, "GIT_CONFIG_NOSYSTEM=0")

	for _, setting := range settings {
		set(repo, setting[0], setting[1])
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
	set(repo, "core.logAllRefUpdates", "always")
	worktree := repo.AddWorktree("other")
	worktree.MakeIndexStale("lines")

	for _, from := range []*gittest.Repo{repo, worktree} {
		run := prepared(t, from, t.TempDir())

		// Files, folders and the merge commit are new, so nothing is renewed.
		gittest.AssertUnchanged(t, worktree.Dir(), func() {
			gittest.AssertUnchanged(t, repo.Dir(), func() {
				assertMergeCommit(t, run.ready(t), commit, base)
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

	var made history

	// Each branch joins the two, which have no history in common themselves.
	one, other := made.commit(writes("one", "one\n")), made.commit(writes("other", "other\n"))
	both := all(writes("one", "one\n"), writes("other", "other\n"))
	left := made.commit(writes("left.txt", "left\n"), made.commit(both, one, other))
	right := made.commit(writes("right.txt", "right\n"), made.commit(both, other, one))

	repo, _ := emptyProjects["sha1"].copy(t)
	hashes := made.makeIn(repo, nil)

	assertMerged(t, opened(t, repo), repo, hashes[left], hashes[right])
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

	store := run.ready(t)

	if got, err := store.Merge(t.Context(), commit, outside); err == nil || !strings.Contains(err.Error(), "escapes") || got != (Snapshot{}) {
		t.Errorf("Merge = %+v, %v, want the refusal to write outside", got, err)
	}

	assertOnlyStore(t, run.snapshots)
	write(t, objectPath(t, repo, "HEAD:.gitattributes"), "garbage")

	if got, err := store.Merge(t.Context(), commit, base); !errors.Is(err, ErrUnreadable) || got != (Snapshot{}) {
		t.Errorf("Merge = %+v, %v, want ErrUnreadable", got, err)
	}
}
