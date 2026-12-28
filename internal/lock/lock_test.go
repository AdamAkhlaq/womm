package lock

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func lockPath(t *testing.T) string {
	t.Helper()

	return filepath.Join(t.TempDir(), "folder.lock")
}

func acquire(t *testing.T, path string) *Lock {
	t.Helper()

	held, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { release(t, held) })

	return held
}

func release(t *testing.T, held *Lock) {
	t.Helper()

	if err := held.Release(); err != nil {
		t.Error(err)
	}
}

func assertHeld(t *testing.T, path string) {
	t.Helper()

	second, err := Acquire(path)
	if second != nil {
		release(t, second)
		t.Fatal("the lock was acquired while it was held")
	}

	held, ok := errors.AsType[*HeldError](err)
	if !ok {
		t.Fatalf("got the error %v, want a *HeldError", err)
	}

	if held.Path != path {
		t.Errorf("the error names %q, want %q", held.Path, path)
	}
}

func TestLockIsExclusiveWithinOneProcess(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	first := acquire(t, path)
	assertHeld(t, path)
	// The refused attempt has closed its own descriptor, which must not matter.
	assertHeld(t, path)

	release(t, first)

	second := acquire(t, path)
	// Releasing the first lock again must not end the second one.
	release(t, first)
	assertHeld(t, path)

	release(t, second)
	acquire(t, path)
}

func TestLockIsExclusiveBetweenProcesses(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	mine := acquire(t, path)

	refused := startHelper(t, roleHold, path)
	refused.expect(sayHeld)
	refused.exit()
	assertHeld(t, path)

	release(t, mine)

	startHelper(t, roleHold, path).expect(sayAcquired)
	assertHeld(t, path)
}

func TestLockEndsWithItsProcess(t *testing.T) {
	t.Parallel()

	for name, end := range map[string]func(*helper){
		"killed":                   (*helper).kill,
		"exited without releasing": (*helper).exit,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := lockPath(t)
			holder := startHelper(t, roleHold, path)
			holder.expect(sayAcquired)
			assertHeld(t, path)

			end(holder)
			acquire(t, path)
		})
	}
}

func TestChildDoesNotKeepTheLock(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	holder := startHelper(t, roleHoldWithChild, path)

	// The holder and its child print in either order.
	said := map[string]bool{holder.line(): true, holder.line(): true}
	if !said[sayAcquired] || !said[sayReady] {
		t.Fatalf("the holder and its child said %v", said)
	}

	assertHeld(t, path)
	holder.kill()
	acquire(t, path)

	// The child answers, so it was alive all along.
	holder.endInput()
	holder.expect(sayDone)
}

func TestReleaseDoesNotDependOnCopiesOfTheDescriptor(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	held := acquire(t, path)

	// A process that is being started has such a copy until it runs its program.
	duplicate, err := syscall.Dup(held.fd)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = syscall.Close(duplicate) })

	release(t, held)
	acquire(t, path)
}

func TestLockOutlivesTheLastReferenceToIt(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	if _, err := Acquire(path); err != nil {
		t.Fatal(err)
	}

	// Once the cleanup of something made later has run, the collector has had its
	// chance to close whatever the lost Lock referred to.
	runtime.GC()

	collected := make(chan struct{})
	runtime.AddCleanup(new([64]byte), func(done chan struct{}) { close(done) }, collected)

	for waiting := true; waiting; {
		runtime.GC()

		select {
		case <-collected:
			waiting = false
		default:
		}
	}

	assertHeld(t, path)
}

func TestHeldErrorSaysWhatToDo(t *testing.T) {
	t.Parallel()

	err := &HeldError{Path: "/it's here/folder.lock"}

	const want = `the lock file /it's here/folder.lock is in use, most likely by another womm run. Wait for that run to finish, or stop it, and try again. To see which process has the file open, run: lsof '/it'\''s here/folder.lock'`
	if err.Error() != want {
		t.Errorf("got  %s\nwant %s", err, want)
	}
}

func TestLocksOnDifferentPathsAreIndependent(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	one, two := filepath.Join(folder, "one"), filepath.Join(folder, "two")

	first := acquire(t, one)
	startHelper(t, roleHold, two).expect(sayAcquired)

	release(t, first)
	assertHeld(t, two)
	acquire(t, one)
}

func TestRaceHasOneWinner(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	started, start := pipe(t)
	racers := make([]*helper, 8)

	for i := range racers {
		racers[i] = startHelper(t, roleRace, path, started)
	}

	for _, racer := range racers {
		racer.expect(sayReady)
	}

	if err := start.Close(); err != nil {
		t.Fatal(err)
	}

	count := map[string]int{}
	for _, racer := range racers {
		count[racer.line()]++
	}

	if count[sayAcquired] != 1 || count[sayHeld] != len(racers)-1 {
		t.Errorf("the racers said %v, want exactly one %q and the rest %q", count, sayAcquired, sayHeld)
	}
}

func TestRefusals(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		prepare func(path string) error
		cause   error
		message string
	}{
		"missing folder": {
			prepare: func(path string) error { return os.Remove(filepath.Dir(path)) },
			cause:   fs.ErrNotExist,
			message: "Create that folder",
		},
		"a file in place of its folder": {
			prepare: func(path string) error {
				return errors.Join(os.Remove(filepath.Dir(path)), os.WriteFile(filepath.Dir(path), nil, 0o600))
			},
			cause:   syscall.ENOTDIR,
			message: "Create that folder",
		},
		"a folder in its place": {
			prepare: func(path string) error { return os.Mkdir(path, 0o700) },
			cause:   syscall.EISDIR,
			message: "Remove the folder",
		},
		"a link to a file": {
			prepare: func(path string) error {
				return errors.Join(os.WriteFile(path+".target", nil, 0o600), os.Symlink(path+".target", path))
			},
			cause:   syscall.ELOOP,
			message: "Remove the link",
		},
		"a link to nothing": {
			prepare: func(path string) error { return os.Symlink(path+".target", path) },
			cause:   syscall.ELOOP,
			message: "Remove the link",
		},
		"a named pipe": {
			prepare: func(path string) error { return syscall.Mkfifo(path, 0o600) },
			message: "not a regular file",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "locks", "folder.lock")
			if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := test.prepare(path); err != nil {
				t.Fatal(err)
			}

			held, err := Acquire(path)
			if held != nil {
				release(t, held)
			}

			assertRefused(t, err, test.message)

			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Errorf("got the error %v, want one caused by %v", err, test.cause)
			}
		})
	}
}

func TestRelativePathIsRefused(t *testing.T) {
	t.Parallel()

	held, err := Acquire("folder.lock")
	if held != nil {
		release(t, held)
	}

	assertRefused(t, err, "not absolute")
}

// No file system without locks is at hand, so a bad descriptor stands in for one.
func TestFailureToLockIsNotAcquiredAndNotHeld(t *testing.T) {
	t.Parallel()

	err := take(-1, "/folder.lock")
	assertRefused(t, err, "supports file locks")

	if !errors.Is(err, syscall.EBADF) {
		t.Errorf("got the error %v, want one caused by %v", err, syscall.EBADF)
	}
}

func TestReleaseReportsFailureEveryTime(t *testing.T) {
	t.Parallel()

	broken := &Lock{path: "/folder.lock", fd: -1}
	for range 2 {
		assertRefused(t, broken.Release(), "could not be released")
	}
}

func assertRefused(t *testing.T, err error, message string) {
	t.Helper()

	if err == nil {
		t.Fatal("got no error")
	}

	if _, held := errors.AsType[*HeldError](err); held {
		t.Errorf("got %v, which says that the lock is held", err)
	}

	if !strings.Contains(err.Error(), message) {
		t.Errorf("got the error %q, want it to contain %q", err, message)
	}
}

func TestLockFileIsEmptyAndPrivate(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	held := acquire(t, path)

	check := func(when string) {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}

		if info.Mode() != 0o600 || info.Size() != 0 {
			t.Errorf("%s the lock file has mode %v and %d bytes, want an empty file with mode %v", when, info.Mode(), info.Size(), fs.FileMode(0o600))
		}
	}

	check("while held,")
	release(t, held)
	check("once released,")
}

func TestExistingContentIsLeftAlone(t *testing.T) {
	t.Parallel()

	const content = "written by a later version\n"

	path := lockPath(t)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	release(t, acquire(t, path))

	got, err := os.ReadFile(path) //nolint:gosec // The test chose the path.
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != content {
		t.Errorf("the lock file holds %q, want %q", got, content)
	}
}
