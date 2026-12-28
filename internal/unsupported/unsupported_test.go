package unsupported_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/unsupported"
)

const (
	pointerFacts = "oid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393\nsize 12345\n"
	pointer      = "version https://git-lfs.github.com/spec/v1\n" + pointerFacts
)

func discover(t *testing.T, repo *gittest.Repo) *git.Repository {
	t.Helper()

	return discoverWith(t, repo, repo.Environ())
}

func discoverWith(t *testing.T, repo *gittest.Repo, environ []string) *git.Repository {
	t.Helper()

	program, err := git.Find(t.Context(), environ)
	if err != nil {
		t.Fatal(err)
	}

	repository, err := program.Discover(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	return repository
}

// commitWith commits the working files together with submodules at the paths.
// Only their entries exist, as in a clone that never fetched them.
func commitWith(repo *gittest.Repo, submodules ...string) string {
	repo.Git("add", "--all")

	var entries strings.Builder
	for _, path := range submodules {
		fmt.Fprintf(&entries, "160000 %s\t%s\x00", strings.Repeat("1", 40), path)
	}

	repo.GitInput([]byte(entries.String()), "update-index", "-z", "--index-info")

	return repo.Git("commit-tree", "-m", "files", repo.Git("write-tree"))
}

func assertFound(t *testing.T, repo *gittest.Repo, commit string, submodules, lfsFiles []string) {
	t.Helper()

	err := unsupported.Check(t.Context(), discover(t, repo), commit)

	if len(submodules) == 0 && len(lfsFiles) == 0 {
		if err != nil {
			t.Errorf("error = %v, want none", err)
		}

		return
	}

	found, ok := errors.AsType[*unsupported.ContentError](err)
	if !ok {
		t.Fatalf("error = %v, want a ContentError", err)
	}

	if found.Commit != commit {
		t.Errorf("commit = %s, want %s", found.Commit, commit)
	}

	assertPaths(t, "submodules", &found.Submodules, submodules)
	assertPaths(t, "LFS files", &found.LFSFiles, lfsFiles)
}

func assertPaths(t *testing.T, kind string, got *unsupported.Paths, want []string) {
	t.Helper()

	if !slices.Equal(got.Listed, want) || got.Total != len(want) {
		t.Errorf("%s = %q of %d, want %q", kind, got.Listed, got.Total, want)
	}
}

func TestSubmodules(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		gitmodules bool
		submodules []string
	}{
		{"none", false, nil},
		{"only .gitmodules", true, nil},
		{"at the root", true, []string{"module"}},
		{"nested", true, []string{"vendor/deep/module"}},
		{"without .gitmodules", false, []string{"module"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			repo.Write("a.txt", "one\n")

			if test.gitmodules {
				repo.Write(".gitmodules", "[submodule \"module\"]\n\tpath = module\n\turl = https://example.com/module\n")
			}

			assertFound(t, repo, commitWith(repo, test.submodules...), test.submodules, nil)
		})
	}
}

func TestLFSFiles(t *testing.T) {
	t.Parallel()

	const start = "version https://git-lfs.github.com/spec/v1\n"

	for _, test := range []struct {
		name, content string
		want          bool
	}{
		{"pointer", pointer, true},
		{"extension", start + "ext-0-foo sha256:" + strings.Repeat("a", 64) + "\n" + pointerFacts, true},
		{"former name", "version https://hawser.github.com/spec/v1\n" + pointerFacts, true},
		{"first name", "version http://git-media.io/v/2\n" + pointerFacts, true},
		{"later version", "version https://git-lfs.github.com/spec/v2\n" + pointerFacts, true},
		{"windows line endings", strings.ReplaceAll(pointer, "\n", "\r\n"), true},
		{"white space before", "\n \t\n" + pointer, true},
		{"cut short", strings.TrimSpace(start), true},
		{"largest", pointer + strings.Repeat("\n", 1024-len(pointer)), true},
		{"too large", pointer + strings.Repeat("\n", 1025-len(pointer)), false},
		{"empty", "", false},
		{"ordinary", "one\n", false},
		{"mentioned later", "A pointer starts with:\n" + pointer, false},
		{"another version line", "version https://example.com/spec/v1\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			repo.Write("a.txt", "one\n")
			repo.Write("dir/file", test.content)
			repo.Write("z.txt", "two\n")

			var want []string
			if test.want {
				want = []string{"dir/file"}
			}

			assertFound(t, repo, commitWith(repo), nil, want)
		})
	}
}

// The content decides, whatever the attributes say.
func TestAttributesDoNotDecide(t *testing.T) {
	t.Parallel()

	for _, attributes := range []string{
		"*.bin filter=lfs diff=lfs merge=lfs -text\n",
		"[attr]large filter=lfs\n*.bin large\n",
		"*.bin filter=lfs\n*.bin -filter\n",
		"*.bin filter=lfs\n*.bin !filter\n",
		"*.other filter=lfs\n",
	} {
		t.Run(attributes, func(t *testing.T) {
			t.Parallel()

			// Git has no filter named lfs here, so it stores the files as they are.
			repo := gittest.New(t)
			repo.Write("dir/.gitattributes", attributes)
			repo.Write("dir/real.bin", "real content\n")
			assertFound(t, repo, commitWith(repo), nil, nil)

			repo.Write("dir/pointer.bin", pointer)
			assertFound(t, repo, commitWith(repo), nil, []string{"dir/pointer.bin"})
		})
	}
}

func TestSameContentAtSeveralPaths(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("a", pointer)
	repo.Write("b/tool", pointer)

	if err := os.Chmod(filepath.Join(repo.Dir(), "b", "tool"), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	// Git LFS does not touch links.
	if err := os.Symlink(pointer, filepath.Join(repo.Dir(), "link")); err != nil {
		t.Fatal(err)
	}

	assertFound(t, repo, commitWith(repo), nil, []string{"a", "b/tool"})
}

func TestSymbolicLinkAlone(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	hash := repo.GitInput([]byte(pointer), "hash-object", "-w", "--stdin")
	repo.GitInput([]byte("120000 "+hash+"\tlink\n"), "update-index", "--index-info")

	assertFound(t, repo, repo.Git("commit-tree", "-m", "link", repo.Git("write-tree")), nil, nil)
}

func TestEmptyCommit(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	assertFound(t, repo, repo.Commit("empty"), nil, nil)
}

func TestSHA256Repository(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t, "--object-format=sha256")
	repo.Write("a.bin", pointer)
	assertFound(t, repo, repo.Commit("first"), nil, []string{"a.bin"})
}

func TestMessage(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	submodules := make([]string, 12)

	for i := range submodules {
		submodules[i] = fmt.Sprintf("module-%02d", i)
	}

	for i := range 11 {
		repo.Write(fmt.Sprintf("file-%02d", i), fmt.Sprintf("%s%d\n", strings.TrimSpace(pointer), i))
	}

	repo.Write("a\nb", pointer)

	commit := commitWith(repo, submodules...)
	err := unsupported.Check(t.Context(), discover(t, repo), commit)

	found, ok := errors.AsType[*unsupported.ContentError](err)
	if !ok {
		t.Fatalf("error = %v, want a ContentError", err)
	}

	if found.Submodules.Total != 12 || len(found.Submodules.Listed) != 10 || found.LFSFiles.Total != 12 || len(found.LFSFiles.Listed) != 10 {
		t.Errorf("found %+v, want 12 of each and 10 listed", found)
	}

	message := err.Error()
	for _, want := range []string{
		"womm cannot test commit " + commit,
		"\nSubmodules (12):\n  \"module-00\"\n",
		"  \"module-09\"\n  and 2 more\nReplace each submodule",
		"\nGit LFS files (12):\n  \"a\\nb\"\n  \"file-00\"\n",
		"  \"file-08\"\n  and 2 more\nStore the files in git itself",
	} {
		if !strings.Contains(message, want) {
			t.Errorf("the message lacks %q:\n%s", want, message)
		}
	}
}

func TestMessageNamesOnlyWhatWasFound(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	submodule := unsupported.Check(t.Context(), discover(t, repo), commitWith(repo, "module"))

	other := gittest.New(t)
	other.Write("a.bin", pointer)
	lfs := unsupported.Check(t.Context(), discover(t, other), commitWith(other))

	if submodule == nil || strings.Contains(submodule.Error(), "LFS") || strings.Contains(submodule.Error(), " more") {
		t.Errorf("for one submodule: %v", submodule)
	}

	if lfs == nil || strings.Contains(strings.ToLower(lfs.Error()), "submodule") || strings.Contains(lfs.Error(), " more") {
		t.Errorf("for one Git LFS file: %v", lfs)
	}
}

// More small files than are read at once, with a pointer in every part.
func TestManyFiles(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)

	var (
		input strings.Builder
		want  []string
	)

	for i := range 20_001 {
		content := fmt.Sprintf("file %d\n", i)
		path := fmt.Sprintf("folder-%03d/file-%05d", i/1000, i)

		if i%10_000 == 0 {
			content = fmt.Sprintf("%s%d\n", strings.TrimSpace(pointer), i)

			want = append(want, path)
		}

		fmt.Fprintf(&input, "blob\nmark :%d\ndata %d\n%s\n", i+1, len(content), content)
	}

	input.WriteString("commit refs/heads/many\ncommitter womm test <test@example.com> 0 +0000\ndata 0\n")

	for i := range 20_001 {
		fmt.Fprintf(&input, "M 100644 :%d folder-%03d/file-%05d\n", i+1, i/1000, i)
	}

	repo.GitInput([]byte(input.String()), "fast-import", "--quiet")
	assertFound(t, repo, repo.Git("rev-parse", "many"), nil, want)
}

// objectPath returns where git keeps one object of a new repository.
func objectPath(repo *gittest.Repo, name string) string {
	hash := repo.Git("rev-parse", name)

	return filepath.Join(repo.Dir(), ".git", "objects", hash[:2], hash[2:])
}

func assertOtherError(t *testing.T, err error, want string) {
	t.Helper()

	if _, isContent := errors.AsType[*unsupported.ContentError](err); err == nil || isContent || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want one that says %q and is not a ContentError", err, want)
	}
}

func TestNotACommit(t *testing.T) {
	t.Parallel()

	// With something to find, a ContentError would show that the name was taken.
	repo := gittest.New(t)
	repo.Write("a.bin", pointer)
	commit := repo.Commit("first")
	repo.Git("tag", "-a", "-m", "annotated", "v1")

	repository := discover(t, repo)

	for name, want := range map[string]string{
		strings.Repeat("1", 40):               "has no commit",
		"":                                    "has no commit",
		commit[:10]:                           "not the full hash of a commit",
		"HEAD":                                "not the full hash of a commit",
		commit + "\n" + commit:                "not the full hash of a commit",
		repo.Git("rev-parse", "HEAD^{tree}"):  "not the full hash of a commit",
		repo.Git("rev-parse", "HEAD:a.bin"):   "not the full hash of a commit",
		repo.Git("rev-parse", "refs/tags/v1"): "not the full hash of a commit",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertOtherError(t, unsupported.Check(t.Context(), repository, name), want)
		})
	}
}

func TestStopped(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	commit := repo.Commit("first")
	repository := discover(t, repo)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := unsupported.Check(ctx, repository, commit); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want one that wraps context.Canceled", err)
	}
}

func TestProjectIsUnchanged(t *testing.T) {
	t.Parallel()

	origin := gittest.New(t)
	origin.Write(".gitattributes", "*.bin filter=lfs\n")
	origin.Write("a.bin", pointer)
	commit := origin.Commit("first")

	clone := origin.Clone()
	worktree := clone.AddWorktree("other")

	// If git ran the filter, it would leave a file in the project.
	clone.Git("config", "filter.lfs.clean", "touch filtered; cat")
	clone.Git("config", "filter.lfs.smudge", "touch filtered; cat")

	for _, repo := range []*gittest.Repo{clone, worktree} {
		repo.MakeIndexStale("a.bin")

		// The clone holds the git directory of both.
		for _, dir := range []string{repo.Dir(), clone.Dir()} {
			gittest.AssertUnchanged(t, dir, func() { assertFound(t, repo, commit, nil, []string{"a.bin"}) })
		}
	}
}

// What a partial clone lacks could be a pointer, so womm cannot say that there
// is none, and it must not fetch the file into the project to find out.
func TestPartialClone(t *testing.T) {
	t.Parallel()

	origin := gittest.New(t)
	origin.Write("a.txt", "one\n")
	commit := origin.Commit("first")

	clone := origin.Clone("--no-checkout", "--filter=blob:none")
	repository := discover(t, clone)

	gittest.AssertUnchanged(t, clone.Dir(), func() {
		assertOtherError(t, unsupported.Check(t.Context(), repository, commit), "git fetch --refetch --no-filter")
	})

	clone.Git("fetch", "--quiet", "--refetch", "--no-filter")

	if err := unsupported.Check(t.Context(), repository, commit); err != nil {
		t.Errorf("after the advice was followed: %v", err)
	}
}

// Git 2.38 reports a file that a partial clone lacks in the same way.
func TestMissingContent(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("a.bin", pointer)
	commit := repo.Commit("first")

	if err := os.Remove(objectPath(repo, "HEAD:a.bin")); err != nil {
		t.Fatal(err)
	}

	assertOtherError(t, unsupported.Check(t.Context(), discover(t, repo), commit), "lacks the content of some files")
}

func TestDamagedContent(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("a.bin", pointer)
	commit := repo.Commit("first")

	// The object names its full size and holds less.
	var damaged bytes.Buffer

	compressor := zlib.NewWriter(&damaged)
	if _, err := fmt.Fprintf(compressor, "blob %d\x00cut short", len(pointer)); err != nil {
		t.Fatal(err)
	}

	if err := compressor.Close(); err != nil {
		t.Fatal(err)
	}

	path := objectPath(repo, "HEAD:a.bin")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, damaged.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	assertOtherError(t, unsupported.Check(t.Context(), discover(t, repo), commit), "could not look for Git LFS files in commit "+commit)
}

// Git 2.43 fails, though with another exit code, for a file that a partial clone lacks.
func TestGitFails(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("a.bin", pointer)
	commit := repo.Commit("first")

	program, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	folder := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *objectsize*) exit 3 ;; esac\nexec '%s' \"$@\"\n", program)

	writeProgram(t, filepath.Join(folder, "git"), script)

	repository := discoverWith(t, repo, append(repo.Environ(), "PATH="+folder+":"+os.Getenv("PATH")))
	err = unsupported.Check(t.Context(), repository, commit)
	assertOtherError(t, err, "git fetch --refetch --no-filter")

	if failure, ok := errors.AsType[*git.CommandError](err); !ok || failure.ExitCode != 3 {
		t.Errorf("error = %v, want one that wraps git's own", err)
	}
}

func writeProgram(t *testing.T, path, content string) {
	t.Helper()

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(path, []byte(content), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}
}
