package storage

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// project returns a repository of plain folders, which is all that Open looks
// at. Tests of what git reports use a real one.
func project(t *testing.T) *git.Repository {
	t.Helper()

	root := filepath.Join(gittest.TempDir(t), "project")
	gitDir := filepath.Join(root, ".git")
	mkdir(t, gitDir)

	return &git.Repository{Root: root, GitDir: gitDir, CommonDir: gitDir}
}

func discover(t *testing.T, repo *gittest.Repo, folder string) *git.Repository {
	t.Helper()

	found, err := git.Find(t.Context(), repo.Environ())
	if err != nil {
		t.Fatal(err)
	}

	repository, err := found.Discover(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}

	return repository
}

func opened(t *testing.T) *Storage {
	t.Helper()

	return openedFor(t, t.TempDir(), project(t))
}

func openedFor(t *testing.T, cacheDir string, repository *git.Repository) *Storage {
	t.Helper()

	storage, err := Open(cacheDir, repository)
	if err != nil {
		t.Fatal(err)
	}

	return storage
}

// must returns a function that unwraps the result of a layout method.
func must(t *testing.T) func(string, error) string {
	t.Helper()

	return func(path string, err error) string {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		return path
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()

	info, err := os.Lstat(path)
	if err != nil {
		t.Error(err)

		return
	}

	// A folder made in a setgid one is setgid too, which gives nobody access.
	if got := info.Mode() & (fs.ModeType | fs.ModePerm); got != want {
		t.Errorf("%s has mode %v, want %v", path, got, want)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s exists, or could not be looked at (stat gave %v)", path, err)
	}
}

func assertContent(t *testing.T, path, want string) {
	t.Helper()

	got, err := os.ReadFile(path) //nolint:gosec // The path is in the test's own folder.
	if err != nil {
		t.Error(err)
	} else if string(got) != want {
		t.Errorf("%s holds %.40q, want %.40q", path, got, want)
	}
}
