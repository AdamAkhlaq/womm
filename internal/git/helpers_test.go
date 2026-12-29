package git

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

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

// waitOrLetGo waits until done is closed. If nothing comes of it, it lets go of
// what the test holds, so that done can be closed at all. The test then fails
// because of what was able to happen, such as a marker file that a script writes
// when it is let go.
//
// It cannot make broken code pass. It can fail a correct run, but only one that
// needs more than all the turns, which take at least 30 seconds. The most that a
// correct run was seen to use is 236, on Linux with 32 copies of the tests at
// once. It counts its own turns and not the time, so a machine that stands still
// does not use them up.
func waitOrLetGo(done <-chan struct{}, letGo func()) {
	const turns = 3000

	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()

	for range turns {
		select {
		case <-done:
			return
		case <-tick.C:
		}
	}

	letGo()
	<-done
}

// runOrStop is Run for a command that must end by itself. One that does not is
// stopped, and the error says so.
func runOrStop(t *testing.T, git *Git, command *Command) (output []byte, err error) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})

	go func() {
		defer close(done)

		output, err = git.Run(ctx, command)
	}()

	waitOrLetGo(done, cancel)

	return output, err
}

func assertMissing(t *testing.T, path, complaint string) {
	t.Helper()

	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s (stat gave %v)", complaint, err)
	}
}
