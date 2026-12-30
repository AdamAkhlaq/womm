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
	pointerFacts         = "oid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393\nsize 12345\n"
	adviceOnPartialClone = "run `git fetch --refetch --no-filter`"

	pointer = "version https://git-lfs.github.com/spec/v1\n" + pointerFacts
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
		{"extension with a long name", start + "ext-0-" + strings.Repeat("a", 850) + " sha256:" + strings.Repeat("a", 64) + "\n" + pointerFacts, true},
		{"extensions first", "ext-0-foo sha256:" + strings.Repeat("a", 64) + "\r\n\next-1-bar sha256:" + strings.Repeat("b", 64) + "\n" + pointer, true},
		{"only extensions", "ext-0-foo\next-1-bar\n", false},
		{"another line first", "extra line\n" + pointer, false},
		{"largest", pointer + strings.Repeat("\n", 4096-len(pointer)), true},
		{"too large", pointer + strings.Repeat("\n", 4097-len(pointer)), false},
		{"other characters", "\u6576\u7372 is not a pointer\n", false},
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

// Git converts what Git LFS made of the file, which is the pointer. Here the
// working file is the pointer already, so that no filter is needed.
func TestEncodedLFSFiles(t *testing.T) {
	t.Parallel()

	for _, encoding := range []string{"UTF-16LE", "UTF-16BE"} {
		t.Run(encoding, func(t *testing.T) {
			t.Parallel()

			// Only an even number of bytes can be taken for UTF-16.
			even := pointer
			if len(even)%2 != 0 {
				even = strings.Replace(even, "size 12345", "size 123456", 1)
			}

			repo := gittest.New(t)
			repo.Write(".gitattributes", "*.txt working-tree-encoding="+encoding+"\n")
			repo.Write("extension.txt", "ext-0-foo sha256:"+strings.Repeat("a", 64)+"\n"+even)
			repo.Write("pointer.txt", even)
			repo.Write("real.txt", "o\x00n\x00e\x00")

			want := []string{"extension.txt", "pointer.txt"}

			for _, char := range "\t\n\v\f\r " {
				path := fmt.Sprintf("white-space-%02x.txt", char)
				repo.Write(path, strings.Repeat(string(char), 2)+even)

				want = append(want, path)
			}

			commit := commitWith(repo)

			if stored := repo.Git("cat-file", "blob", commit+":pointer.txt"); strings.Contains(stored, "version") {
				t.Fatalf("git stored %q, want it converted", stored)
			}

			assertFound(t, repo, commit, nil, want)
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
		"womm cannot test commit " + commit + ", because git does not hold the content",
		"\nSubmodules (12):\n  \"module-00\"\n",
		"  \"module-09\"\n  and 2 more\nTo store their files",
		"\nGit LFS files (12):\n  \"a\\nb\"\n  \"file-00\"\n",
		"remove each submodule with `git rm` and commit that first",
		"get their real content with `git lfs pull` and check that the files hold it",
		"remove `filter=lfs diff=lfs merge=lfs` from every .gitattributes file",
		"and from .git/info/attributes",
		"keep the rest of each line, such as `-text`",
		"  \"file-08\"\n  and 2 more\nTo store the files in git itself",
		"\nwomm goes by how a file begins",
		"Put a line of other text above that beginning",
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

	if submodule == nil || strings.Contains(submodule.Error(), "LFS") || strings.Contains(submodule.Error(), " more") || strings.Contains(submodule.Error(), "seem") {
		t.Errorf("for one submodule: %v", submodule)
	}

	if lfs == nil || strings.Contains(strings.ToLower(lfs.Error()), "submodule") || strings.Contains(lfs.Error(), " more") || !strings.Contains(lfs.Error(), "git does not seem to hold") {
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

	for i := range 5001 {
		content := fmt.Sprintf("file %d\n", i)
		path := fmt.Sprintf("folder-%03d/file-%05d", i/1000, i)

		if i%2500 == 0 {
			content = fmt.Sprintf("%s%d\n", strings.TrimSpace(pointer), i)

			want = append(want, path)
		}

		fmt.Fprintf(&input, "blob\nmark :%d\ndata %d\n%s\n", i+1, len(content), content)
	}

	input.WriteString("commit refs/heads/many\ncommitter womm test <test@example.com> 0 +0000\ndata 0\n")

	for i := range 5001 {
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

// What a partial clone lacks could be a pointer or a submodule, so womm cannot
// say that there is none, and it must not fetch into the project to find out.
func TestPartialClone(t *testing.T) {
	t.Parallel()

	for _, filter := range []string{"blob:none", "tree:0"} {
		t.Run(filter, func(t *testing.T) {
			t.Parallel()

			origin := gittest.New(t)
			origin.Write("a.txt", "one\n")
			commit := origin.Commit("first")

			clone := origin.Clone("--no-checkout", "--filter="+filter)
			repository := discover(t, clone)

			gittest.AssertUnchanged(t, clone.Dir(), func() {
				assertOtherError(t, unsupported.Check(t.Context(), repository, commit), adviceOnPartialClone)
			})

			clone.Git("fetch", "--quiet", "--refetch", "--no-filter")

			if err := unsupported.Check(t.Context(), repository, commit); err != nil {
				t.Errorf("after the advice was followed: %v", err)
			}
		})
	}
}

func TestMissingObject(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"HEAD^{tree}", "HEAD:dir", "HEAD:dir/a.bin"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			repo.Write("dir/a.bin", pointer)
			commit := repo.Commit("first")

			if err := os.Remove(objectPath(repo, name)); err != nil {
				t.Fatal(err)
			}

			assertOtherError(t, unsupported.Check(t.Context(), discover(t, repo), commit), adviceOnPartialClone)
		})
	}
}

// Only the commit itself is tested, so what its history lacks does not matter.
func TestMissingParent(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Commit("first")
	repo.Write("a.bin", pointer)
	commit := repo.Commit("second")

	if err := os.Remove(objectPath(repo, "HEAD^")); err != nil {
		t.Fatal(err)
	}

	assertFound(t, repo, commit, nil, []string{"a.bin"})
}

func TestFileNamedLikeTheCommit(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("a.bin", pointer)
	commit := repo.Commit("first")
	repo.Write(commit, "untracked\n")

	assertFound(t, repo, commit, nil, []string{"a.bin"})
}

func TestDamagedContent(t *testing.T) {
	t.Parallel()

	for name, damage := range map[string]func(t *testing.T, object []byte) []byte{
		"file cut in half": func(_ *testing.T, object []byte) []byte { return object[:len(object)/2] },
		// Git may print such an object without complaint.
		"less than its stated size": func(t *testing.T, _ []byte) []byte {
			t.Helper()

			return compress(t, fmt.Sprintf("blob %d\x00cut short", len(pointer)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			repo.Write("a.bin", pointer)
			commit := repo.Commit("first")
			path := objectPath(repo, "HEAD:a.bin")

			object, err := os.ReadFile(path) //nolint:gosec // The path is in the test's own folder.
			if err != nil {
				t.Fatal(err)
			}

			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(path, damage(t, object), 0o600); err != nil {
				t.Fatal(err)
			}

			assertOtherError(t, unsupported.Check(t.Context(), discover(t, repo), commit), "in commit "+commit)
		})
	}
}

func compress(t *testing.T, content string) []byte {
	t.Helper()

	var compressed bytes.Buffer

	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	return compressed.Bytes()
}

func TestGitFails(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("a.bin", pointer)
	commit := repo.Commit("first")

	for _, command := range []string{"objecttype", "rev-list", "ls-tree", "objectsize", "--batch"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			repository := discoverWith(t, repo, replaceCommand(t, repo, command, "exit 3"))
			err := unsupported.Check(t.Context(), repository, commit)

			want := adviceOnPartialClone
			if command == "objecttype" {
				want = "exit code 3"
			}

			assertOtherError(t, err, want)

			if failure, ok := errors.AsType[*git.CommandError](err); !ok || failure.ExitCode != 3 {
				t.Errorf("error = %v, want one that wraps git's own", err)
			}
		})
	}
}

func TestGitPrintsNonsense(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("a.bin", pointer)
	commit := repo.Commit("first")
	hash := repo.Git("rev-parse", "HEAD:a.bin")

	for _, test := range []struct {
		name, command, output string
	}{
		{"no size", "objectsize", ""},
		{"size without its hash", "objectsize", "5000\n"},
		{"size cut short", "objectsize", hash + " 5000"},
		{"size that is not a number", "objectsize", hash + " large\n"},
		{"file reported as missing", "objectsize", hash + " missing\n"},
		{"no content", "--batch", ""},
		{"content without its header", "--batch", strings.Repeat("nonsense\n", 100)},
		{"content of another size", "--batch", hash + " blob 4\none\n\n" + strings.Repeat("nonsense\n", 100)},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			environ := replaceCommand(t, repo, test.command, "printf '%s' '"+test.output+"'; exit 0")
			err := unsupported.Check(t.Context(), discoverWith(t, repo, environ), commit)
			assertOtherError(t, err, "something womm does not understand")
		})
	}
}

// replaceCommand returns an environment whose git runs a line of shell for the
// commands with an argument that ends in a given text, and is the real git for
// all others.
func replaceCommand(t *testing.T, repo *gittest.Repo, ending, line string) []string {
	t.Helper()

	program, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	content := fmt.Sprintf("#!/bin/sh\nfor argument; do case \"$argument\" in *'%s' | *'%s)') %s ;; esac; done\nexec '%s' \"$@\"\n", ending, ending, line, program)
	folder := t.TempDir()

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(filepath.Join(folder, "git"), []byte(content), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	return append(repo.Environ(), "PATH="+folder+":"+os.Getenv("PATH"))
}
