package gittest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCommitHashesAreReproducible(t *testing.T) {
	t.Parallel()

	repo := New(t)
	repo.Write("a.txt", "one\n")

	const want = "dc407ec3b7f14887e41a270fd1e51ecc0da08bb2"
	if got := repo.Commit("first"); got != want {
		t.Errorf("commit = %s, want %s. Something from this machine changed it", got, want)
	}
}

func TestNewRepositoryHasNoHooks(t *testing.T) {
	t.Parallel()

	repo := New(t)
	if _, err := os.Stat(filepath.Join(repo.Dir(), ".git", "hooks")); !os.IsNotExist(err) {
		t.Errorf("the new repository has a hooks folder (stat gave %v)", err)
	}
}

func TestFoldersHaveLinksResolved(t *testing.T) {
	t.Parallel()

	target := TempDir(t)

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if got := NewIn(t, link).Dir(); got != target {
		t.Errorf("NewIn: folder = %s, want %s", got, target)
	}

	if got := Open(t, link).Dir(); got != target {
		t.Errorf("Open: folder = %s, want %s", got, target)
	}
}

func TestClone(t *testing.T) {
	t.Parallel()

	repo := New(t)
	repo.Commit("first")
	commit := repo.Commit("second")

	clone := repo.Clone("--depth=1")
	if got := clone.Git("rev-list", "HEAD"); got != commit {
		t.Errorf("history = %q, want only %s", got, commit)
	}

	if got := clone.Git("remote", "get-url", "origin"); got != "file://"+repo.Dir() {
		t.Errorf("origin = %q, want %s", got, repo.Dir())
	}

	if got := repo.Clone("--bare").Git("rev-parse", "--is-bare-repository"); got != "true" {
		t.Errorf("bare = %s", got)
	}
}

func TestCommitLeavesNothingRunning(t *testing.T) {
	t.Parallel()

	trace := filepath.Join(t.TempDir(), "trace")
	repo := New(t)
	repo.environ = append(repo.environ, "GIT_TRACE="+trace)
	repo.Commit("first")

	commands, err := os.ReadFile(trace) //nolint:gosec // The path is in the test's own folder.
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(commands), "git commit") || strings.Contains(string(commands), "maintenance") {
		t.Errorf("want a commit and no maintenance, got the commands:\n%s", commands)
	}
}

func TestChangesShowsWhatDiffers(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name   string
		action func(t *testing.T, repo *Repo)
		want   []string
	}{
		{"nothing", func(*testing.T, *Repo) {}, []string{}},
		{"content", func(_ *testing.T, repo *Repo) { repo.Write("a.txt", "two\n") }, []string{"a.txt"}},
		{"new file", func(_ *testing.T, repo *Repo) { repo.Write("dir/new", "") }, []string{"dir", "dir/new"}},
		{"mode", func(t *testing.T, repo *Repo) {
			t.Helper()

			if err := os.Chmod(filepath.Join(repo.Dir(), "a.txt"), 0o400); err != nil {
				t.Fatal(err)
			}
		}, []string{"a.txt"}},
		{"link target", func(t *testing.T, repo *Repo) {
			t.Helper()

			link := filepath.Join(repo.Dir(), "link")
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}

			if err := os.Symlink("elsewhere", link); err != nil {
				t.Fatal(err)
			}
		}, []string{".", "link"}},
		{"a file that came and went", func(t *testing.T, repo *Repo) {
			t.Helper()
			repo.Write("dir/passing", "")

			if err := os.Remove(filepath.Join(repo.Dir(), "dir", "passing")); err != nil {
				t.Fatal(err)
			}
		}, []string{"dir"}},
		{"the index, refreshed by an ordinary command", func(_ *testing.T, repo *Repo) { repo.Git("status") }, []string{".git", ".git/index"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo := New(t)
			repo.Write("a.txt", "one\n")
			repo.Write("dir/b.txt", "one\n")

			if err := os.Symlink("a.txt", filepath.Join(repo.Dir(), "link")); err != nil {
				t.Fatal(err)
			}

			repo.Commit("first")
			repo.MakeIndexStale("a.txt")

			before := Fingerprint(t, repo.Dir())

			test.action(t, repo)

			if got := Changes(before, Fingerprint(t, repo.Dir())); !slices.Equal(got, test.want) {
				t.Errorf("changes = %q, want %q", got, test.want)
			}
		})
	}
}

// A test that forgets to say who stands in for GitHub must not reach the real one.
func TestEnvironLeadsToNoGitHub(t *testing.T) {
	t.Parallel()

	last := map[string]string{}

	for _, variable := range Environ(t) {
		name, value, _ := strings.Cut(variable, "=")
		last[name] = value
	}

	for name, want := range map[string]string{
		"WOMM_GITHUB_TOKEN": "made-up-token", "GH_TOKEN": "", "GITHUB_TOKEN": "", "WOMM_TEST_API_URL": "no stand-in for GitHub",
	} {
		// The value itself could be a real token.
		if got, set := last[name]; !set || got != want {
			t.Errorf("%s is not set to %q", name, want)
		}
	}
}
