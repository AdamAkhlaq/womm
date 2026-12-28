package git

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func find(t *testing.T, environ []string) *Git {
	t.Helper()

	git, err := Find(t.Context(), environ)
	if err != nil {
		t.Fatal(err)
	}

	return git
}

func discover(t *testing.T, repo *gittest.Repo) *Repository {
	t.Helper()

	repository, err := find(t, repo.Environ()).Discover(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	return repository
}

func committed(t *testing.T) (repo *gittest.Repo, commit string) {
	t.Helper()

	repo = gittest.New(t)
	repo.Write("a.txt", "one\n")

	commit = repo.Commit("first")

	return repo, commit
}

// script writes a shell script and returns its path.
func script(t *testing.T, name, body string) string {
	t.Helper()

	path := filepath.Join(gittest.TempDir(t), name)

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	return path
}

func assertMissing(t *testing.T, path, complaint string) {
	t.Helper()

	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s (stat gave %v)", complaint, err)
	}
}
