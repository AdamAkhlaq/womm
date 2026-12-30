package git

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// commitEntries commits entries straight from the index, so that a path needs
// no file and can hold bytes that the file system refuses.
func commitEntries(repo *gittest.Repo, entries []TreeEntry) string {
	var input bytes.Buffer
	for _, entry := range entries {
		fmt.Fprintf(&input, "%s %s\t%s\x00", entry.Mode, entry.Hash, entry.Path)
	}

	repo.GitInput(input.Bytes(), "update-index", "-z", "--index-info")

	return repo.Git("commit-tree", "-m", "entries", repo.Git("write-tree"))
}

func assertTree(t *testing.T, repo *gittest.Repo, commit string, want []TreeEntry) {
	t.Helper()

	got, err := discover(t, repo).Tree(t.Context(), commit)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(got, want) {
		t.Errorf("tree has %d entries and starts with %+q, want %d and %+q",
			len(got), got[:min(len(got), 10)], len(want), want[:min(len(want), 10)])
	}
}

func TestTree(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t, "--object-format="+format)
			blob := repo.GitInput([]byte("x"), "hash-object", "-w", "--stdin")
			want := []TreeEntry{
				{Mode: "100644", Type: TypeBlob, Hash: blob, Path: " spaces "},
				{Mode: "100644", Type: TypeBlob, Hash: blob, Path: "dir/tab\tand \"quote\""},
				{Mode: "100755", Type: TypeBlob, Hash: blob, Path: "executable"},
				{Mode: "100644", Type: TypeBlob, Hash: blob, Path: "line\nbreak\n"},
				{Mode: "120000", Type: TypeBlob, Hash: blob, Path: "link"},
				{Mode: "160000", Type: TypeCommit, Hash: strings.Repeat("1", len(blob)), Path: "module"},
				{Mode: "100644", Type: TypeBlob, Hash: blob, Path: "not utf-8 \xff\xfe"},
				{Mode: "100644", Type: TypeBlob, Hash: blob, Path: "\u00e9"},
			}

			assertTree(t, repo, commitEntries(repo, want), want)
		})
	}
}

func TestTreeOfEmptyCommit(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	assertTree(t, repo, repo.Commit("empty"), []TreeEntry{})
}

func TestTreeOfManyFiles(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	blob := repo.GitInput([]byte("x"), "hash-object", "-w", "--stdin")
	want := make([]TreeEntry, 100_000)

	for i := range want {
		want[i] = TreeEntry{Mode: "100644", Type: TypeBlob, Hash: blob, Path: fmt.Sprintf("folder-%03d/file-%03d", i/1000, i%1000)}
	}

	assertTree(t, repo, commitEntries(repo, want), want)
}

func TestParseTreeRefusesDamage(t *testing.T) {
	t.Parallel()

	hash := strings.Repeat("a", 40)

	for _, output := range []string{
		"100644 blob " + hash + "\tcut short",
		"100644 blob " + hash + "\t\x00",
		"100644 blob " + hash + "\x00",
		"100644 blob abc\tpath\x00",
		"100644 " + hash + "\tpath\x00",
	} {
		if entries, err := parseTree([]byte(output)); err == nil {
			t.Errorf("parseTree(%q) = %v, want an error", output, entries)
		}
	}
}

func TestReadFile(t *testing.T) {
	t.Parallel()

	const content = "one\r\ntwo\x00\xff"

	repo := gittest.New(t)
	repo.Write(".gitattributes", "*.txt eol=crlf\n")
	repo.Write("filtered.txt", "line\n")
	repo.Write("dir/raw", content)
	repo.Write("a*", "star")
	repo.Write("ab", "not star")
	repo.Write("tool", "run me")

	if err := os.Chmod(filepath.Join(repo.Dir(), "tool"), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	if err := os.Symlink("ab", filepath.Join(repo.Dir(), "link")); err != nil {
		t.Fatal(err)
	}

	commit := repo.Commit("first")
	repo.Write("dir/raw", "changed since")
	repo.Write("new", "not committed")

	repository := discover(t, repo)

	for _, test := range []struct {
		path, content string
		err           error
	}{
		{path: "dir/raw", content: content},
		{path: "filtered.txt", content: "line\n"},
		{path: "a*", content: "star"},
		{path: "tool", content: "run me"},
		{path: "new", err: ErrFileNotInCommit},
		{path: "b*", err: ErrFileNotInCommit},
		{path: ":(top)ab", err: ErrFileNotInCommit},
		{path: "raw", err: ErrFileNotInCommit},
		{path: "dir", err: ErrNotRegularFile},
		{path: "link", err: ErrNotRegularFile},
		{path: "", err: ErrUncleanPath},
		{path: ".", err: ErrUncleanPath},
		{path: "..", err: ErrUncleanPath},
		{path: "../ab", err: ErrUncleanPath},
		{path: "./dir/raw", err: ErrUncleanPath},
		{path: "dir//raw", err: ErrUncleanPath},
		{path: "dir/", err: ErrUncleanPath},
		{path: "/dir/raw", err: ErrUncleanPath},
	} {
		got, err := repository.ReadFile(t.Context(), commit, test.path)
		if string(got) != test.content || !errors.Is(err, test.err) {
			t.Errorf("ReadFile(%q) = %q, %v, want %q, %v", test.path, got, err, test.content, test.err)
		}
	}
}

func TestReadFileUpTo(t *testing.T) {
	t.Parallel()

	const content = "ten bytes\n"

	for _, format := range []string{"sha1", "sha256"} {
		repo := gittest.New(t, "--object-format="+format)
		repo.Write("dir/file", content)
		repo.Write("empty", "")

		if err := os.Symlink("dir/file", filepath.Join(repo.Dir(), "link")); err != nil {
			t.Fatal(err)
		}

		commit := repo.Commit("first")
		repository := discover(t, repo)

		for _, test := range []struct {
			path  string
			limit int
			want  string
			err   error
		}{
			{"dir/file", len(content), content, nil},
			{"dir/file", len(content) - 1, "", ErrFileTooLarge},
			{"dir/file", 0, "", ErrFileTooLarge},
			{"dir/file", math.MaxInt, content, nil},
			{"empty", 0, "", nil},
			{"missing", 0, "", ErrFileNotInCommit},
			{"link", 0, "", ErrNotRegularFile},
			{"dir", 0, "", ErrNotRegularFile},
			{"./empty", 0, "", ErrUncleanPath},
		} {
			got, err := repository.ReadFileUpTo(t.Context(), commit, test.path, test.limit)
			if string(got) != test.want || !errors.Is(err, test.err) {
				t.Errorf("%s: %q up to %d = %q, %v, want %q, %v", format, test.path, test.limit, got, err, test.want, test.err)
			}
		}

		_, err := repository.ReadFileUpTo(t.Context(), commit, "dir/file", 9)
		if want := fmt.Sprintf("\"dir/file\" in commit %s has more than 9 bytes: %v", commit, ErrFileTooLarge); err == nil || err.Error() != want {
			t.Errorf("error = %v, want %s", err, want)
		}
	}
}

func TestReadFileUpToHoldsNoHugeFile(t *testing.T) { //nolint:paralleltest // It measures what the whole process allocates.
	const huge, enough = 64 << 20, 8 << 20

	repo := gittest.New(t)
	repo.Write("huge", strings.Repeat("0123456789abcde\n", huge/16))
	commit := repo.Commit("first")

	for _, test := range []struct {
		name, script string
		read         bool
	}{
		{"as git has it", "", false},
		{"with a size that is wrong", `case "$*" in *"cat-file -s"*) echo 3; exit ;; esac`, true},
	} {
		repository := discover(t, repo)
		marker := filepath.Join(t.TempDir(), "marker")
		useScript(t, repository, fmt.Sprintf(`%s
case "$*" in *"cat-file blob"*) : >'%s' ;; esac
exec '%s' "$@"
`, test.script, marker, repository.git.path))

		var before, after runtime.MemStats

		runtime.ReadMemStats(&before)

		content, err := repository.ReadFileUpTo(t.Context(), commit, "huge", 1000)

		runtime.ReadMemStats(&after)

		if len(content) != 0 || !errors.Is(err, ErrFileTooLarge) {
			t.Errorf("%s: %d bytes, %v, want ErrFileTooLarge", test.name, len(content), err)
		}

		if exists(marker) != test.read {
			t.Errorf("%s: the content was read: %t, want %t", test.name, !test.read, test.read)
		}

		if took := after.TotalAlloc - before.TotalAlloc; took > enough {
			t.Errorf("%s: womm took %d bytes of memory, want at most %d", test.name, took, enough)
		}
	}
}

func TestReadFileUpToWithoutSize(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)

	for answer, want := range map[string]string{
		"echo -; exit":         "git cat-file -s printed something womm does not understand",
		"echo why >&2; exit 7": "why",
	} {
		repository := discover(t, repo)
		useScript(t, repository, fmt.Sprintf(`case "$*" in *"cat-file -s"*) %s ;; esac
exec '%s' "$@"
`, answer, repository.git.path))

		if content, err := repository.ReadFileUpTo(t.Context(), commit, "a.txt", 100); len(content) != 0 || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q, %v, want an error with %q", answer, content, err, want)
		}
	}
}

func TestReadingNeedsFullHash(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	repository := discover(t, repo)

	for _, name := range []string{"HEAD", "main", commit[:10], "--name-only", ""} {
		if _, err := repository.Tree(t.Context(), name); err == nil {
			t.Errorf("Tree(%q) gave no error", name)
		}
	}

	missing := strings.Repeat("1", 40)
	if _, err := repository.ReadFile(t.Context(), missing, "a.txt"); !exitedWith(err, 128) || errors.Is(err, ErrFileNotInCommit) {
		t.Errorf("a commit that does not exist: error = %v, want git's own", err)
	}
}

// What git reads must be what GitHub has, whatever this clone substitutes.
func TestLocalSubstitutesAreIgnored(t *testing.T) {
	t.Parallel()

	repo, first := committed(t)
	repo.Write("a.txt", "two\n")
	second := repo.Commit("second")

	repo.Git("replace", second, first)
	repo.Write(".git/info/grafts", second+"\n")

	repository := discover(t, repo)

	if got, err := repository.ReadFile(t.Context(), second, "a.txt"); err != nil || string(got) != "two\n" {
		t.Errorf("a.txt = %q, %v, want the content of the real commit", got, err)
	}

	if parent, err := repository.run(t.Context(), "rev-parse", "--verify", second+"^"); err != nil || withoutLineEnd(parent) != first {
		t.Errorf("parent = %q, %v, want %s", parent, err, first)
	}
}

func TestPartialCloneFetchesNothing(t *testing.T) {
	t.Parallel()

	origin, commit := committed(t)
	clone := origin.Clone("--no-checkout", "--filter=blob:none")
	repository := discover(t, clone)

	gittest.AssertUnchanged(t, clone.Dir(), func() {
		if _, err := repository.Tree(t.Context(), commit); err != nil {
			t.Error(err)
		}

		_, err := repository.ReadFile(t.Context(), commit, "a.txt")
		_, limitedErr := repository.ReadFileUpTo(t.Context(), commit, "a.txt", 100)

		if !exitedWith(err, 128) || !exitedWith(limitedErr, 128) {
			t.Errorf("errors = %v and %v, want git's own for a missing object", err, limitedErr)
		}
	})
}

func TestPartialCloneFetchesNothingWithNetwork(t *testing.T) {
	t.Parallel()

	origin, commit := committed(t)
	clone := origin.Clone("--no-checkout", "--filter=blob:none")
	repository := discover(t, clone)

	// An older git has no way to turn this off for a command that may contact a
	// remote.
	if _, err := repository.Run(t.Context(), &Command{Args: []string{"--no-lazy-fetch", "version"}}); exitedWith(err, 129) {
		t.Skip("this git always fetches missing objects")
	}

	gittest.AssertUnchanged(t, clone.Dir(), func() {
		_, err := repository.Run(t.Context(), &Command{Args: []string{"cat-file", "blob", commit + ":a.txt"}, Network: true})
		if !exitedWith(err, 128) {
			t.Errorf("with Network: error = %v, want git's own for a missing object", err)
		}
	})
}

func TestReadFileWithBothFormsOfAnAccent(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Git("config", "core.precomposeUnicode", "true")

	entries := []TreeEntry{
		{Mode: modeRegular, Hash: repo.GitInput([]byte("decomposed"), "hash-object", "-w", "--stdin"), Path: "e\u0301.txt"},
		{Mode: modeRegular, Hash: repo.GitInput([]byte("composed"), "hash-object", "-w", "--stdin"), Path: "\u00e9.txt"},
	}
	commit := commitEntries(repo, entries)
	repository := discover(t, repo)

	for path, want := range map[string]string{"e\u0301.txt": "decomposed", "\u00e9.txt": "composed"} {
		if got, err := repository.ReadFile(t.Context(), commit, path); err != nil || string(got) != want {
			t.Errorf("ReadFile(%+q) = %q, %v, want %q", path, got, err, want)
		}
	}
}
