package lock

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func lockPath(t *testing.T) string {
	t.Helper()

	return filepath.Join(t.TempDir(), "folder.lock")
}

// acquire returns a function that releases the lock, which the end of the test
// does otherwise. It never calls Release twice: if that closed a descriptor
// twice, it could close one that another test has just opened, and hang it.
func acquire(t *testing.T, path string) (releaseOnce func()) {
	t.Helper()

	held, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}

	releaseOnce = sync.OnceFunc(func() { release(t, held) })
	t.Cleanup(releaseOnce)

	return releaseOnce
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
	releaseFirst := acquire(t, path)
	assertHeld(t, path)
	// The refused attempt has closed its own descriptor, which must not matter.
	assertHeld(t, path)

	releaseFirst()
	acquire(t, path)
	assertHeld(t, path)
}

func TestSecondReleaseDoesNotEndALaterLock(t *testing.T) {
	t.Parallel()

	startHelper(t, roleReleaseTwice, lockPath(t)).expect(sayDone)
}

func TestLockIsExclusiveBetweenProcesses(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	releaseMine := acquire(t, path)

	refused := startHelper(t, roleHold, path)
	refused.expect(sayHeld)
	refused.exit()
	assertHeld(t, path)

	releaseMine()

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

	held, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}

	// A process that is being started has such a copy until it runs its program.
	duplicate, err := syscall.Dup(held.fd)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = syscall.Close(duplicate) })

	release(t, held)
	acquire(t, path)
}

func TestAProgramWithTheFileKeepsTheLock(t *testing.T) {
	t.Parallel()

	path := lockPath(t)
	holder := startHelper(t, roleHandOn, path)

	// The holder and its child print in either order.
	said := map[string]bool{holder.line(): true, holder.line(): true}
	if !said[sayAcquired] || !said[sayReady] {
		t.Fatalf("the holder and its child said %v", said)
	}

	holder.kill()
	assertHeld(t, path)

	holder.endInput()
	holder.expect(sayDone)

	// This waits until the child has ended, which is after it has spoken.
	file, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The test made the path.
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close() //nolint:errcheck // nothing is written to it

	if err := flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
}

func TestFileIsACopy(t *testing.T) {
	t.Parallel()

	path := lockPath(t)

	held, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}

	first, err := held.File()
	if err != nil {
		t.Fatal(err)
	}

	second, err := held.File()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close() //nolint:errcheck // nothing is written to it

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	assertHeld(t, path)

	// The second copy is still open, and does not keep the lock.
	release(t, held)
	acquire(t, path)

	for name, lock := range map[string]*Lock{"a released lock": held, "the zero value": {}} {
		if file, err := lock.File(); file != nil || err == nil || !strings.Contains(err.Error(), "Call Acquire first") {
			t.Errorf("the file of %s is %v with the error %v, want an error with advice", name, file, err)
		}
	}
}

func TestInPlace(t *testing.T) {
	t.Parallel()

	// Each gets the path of a held lock, whose folder has nothing else in it.
	for name, test := range map[string]struct {
		change  func(path string) error
		inPlace bool
	}{
		"nothing":            {func(string) error { return nil }, true},
		"written to":         {func(path string) error { return os.WriteFile(path, []byte("x"), 0o600) }, true},
		"no longer readable": {func(path string) error { return os.Chmod(path, 0) }, true},
		"a second name":      {func(path string) error { return os.Link(path, path+"-too") }, true},
		"there and back": {func(path string) error {
			return errors.Join(os.Rename(path, path+"-away"), os.Rename(path+"-away", path))
		}, true},
		"removed":    {os.Remove, false},
		"moved away": {func(path string) error { return os.Rename(path, path+"-away") }, false},
		"made anew":  {func(path string) error { return errors.Join(os.Remove(path), os.WriteFile(path, nil, 0o600)) }, false},
		"another in its place": {func(path string) error {
			return errors.Join(os.WriteFile(path+"-new", nil, 0o600), os.Rename(path+"-new", path))
		}, false},
		"a link to it": {func(path string) error {
			return errors.Join(os.Rename(path, path+"-away"), os.Symlink(path+"-away", path))
		}, false},
		"no folder": {func(path string) error { return os.RemoveAll(filepath.Dir(path)) }, false},
		"a file in place of the folder": {func(path string) error {
			return errors.Join(os.RemoveAll(filepath.Dir(path)), os.WriteFile(filepath.Dir(path), nil, 0o600))
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "locks", "folder.lock")
			if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}

			held, err := Acquire(path)
			if err != nil {
				t.Fatal(err)
			}
			defer release(t, held)

			if err = test.change(path); err != nil {
				t.Fatal(err)
			}

			err = held.InPlace()
			if test.inPlace && err != nil {
				t.Errorf("InPlace = %v, want that it is", err)
			}

			if !test.inPlace && (!errors.Is(err, ErrReplaced) || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "run it again")) {
				t.Errorf("InPlace = %v, want ErrReplaced with the path and advice", err)
			}
		})
	}
}

// This is what the question is for: both locks are held, and only one of them counts.
func TestInPlaceTellsTwoHoldersApart(t *testing.T) {
	t.Parallel()

	path := lockPath(t)

	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release(t, first)

	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}

	second, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release(t, second)

	if err := first.InPlace(); !errors.Is(err, ErrReplaced) {
		t.Errorf("for the first: %v", err)
	}

	if err := second.InPlace(); err != nil {
		t.Errorf("for the second: %v", err)
	}
}

func TestInPlaceNeedsAnAnswer(t *testing.T) {
	t.Parallel()

	folder := filepath.Join(t.TempDir(), "locks")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}

	held, err := Acquire(filepath.Join(folder, "folder.lock"))
	if err != nil {
		t.Fatal(err)
	}

	// A link to itself fails for every user, also for root.
	if err := errors.Join(os.Rename(folder, folder+"-away"), os.Symlink(folder, folder)); err != nil {
		t.Fatal(err)
	}

	if err := held.InPlace(); err == nil || errors.Is(err, ErrReplaced) || !strings.Contains(err.Error(), "could not find out") {
		t.Errorf("InPlace = %v, want that womm could not find out", err)
	}

	release(t, held)

	for name, lock := range map[string]*Lock{"a released lock": held, "the zero value": {}} {
		if err := lock.InPlace(); err == nil || errors.Is(err, ErrReplaced) || !strings.Contains(err.Error(), "Call Acquire first") {
			t.Errorf("for %s InPlace = %v", name, err)
		}
	}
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

	for attempt := 0; ; attempt++ {
		if attempt == 1000 {
			t.Fatal("the garbage collector ran no cleanup")
		}

		runtime.GC()

		select {
		case <-collected:
			assertHeld(t, path)

			return
		default:
		}
	}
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

	releaseFirst := acquire(t, one)
	startHelper(t, roleHold, two).expect(sayAcquired)

	releaseFirst()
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

func TestOnlySuccessIsAcquiredAndOnlyOneErrorIsHeld(t *testing.T) {
	t.Parallel()

	const path = "/folder.lock"

	if err := lockError(path, nil); err != nil {
		t.Errorf("success gave the error %v", err)
	}

	for _, cause := range []error{syscall.EWOULDBLOCK, syscall.EAGAIN} {
		if held, ok := errors.AsType[*HeldError](lockError(path, cause)); !ok || held.Path != path {
			t.Errorf("%v gave %v, want a *HeldError for %s", cause, held, path)
		}
	}

	for _, cause := range []error{
		syscall.ENOLCK, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.EINVAL, syscall.EBADF,
		syscall.EACCES, syscall.EPERM, syscall.EIO, syscall.EINTR, syscall.EDEADLK, syscall.ESTALE,
		errors.New("something unexpected"),
	} {
		err := lockError(path, cause)
		assertRefused(t, err, "could not be locked")

		if !errors.Is(err, cause) {
			t.Errorf("got the error %v, want one caused by %v", err, cause)
		}
	}
}

func TestInterruptedCallIsRepeated(t *testing.T) {
	t.Parallel()

	for _, last := range []error{nil, syscall.EWOULDBLOCK} {
		results := []error{syscall.EINTR, syscall.EINTR, last}
		calls := 0

		err := uninterrupted(func() error {
			if calls == len(results) {
				t.Fatalf("the call was repeated after it gave %v", last)
			}

			calls++

			return results[calls-1]
		})
		if !errors.Is(err, last) || calls != len(results) {
			t.Errorf("got the error %v after %d calls, want %v after %d", err, calls, last, len(results))
		}
	}
}

func TestAttemptsLeaveNoDescriptorOpen(t *testing.T) {
	t.Parallel()

	startHelper(t, roleRepeat, lockPath(t)).expect(sayDone)
}

// A helper does this, since a mistake would close the standard input of all tests.
func TestZeroLockReleasesNothing(t *testing.T) {
	t.Parallel()

	startHelper(t, roleZero, "").expect(sayDone)
}

func TestAdviceOnOpening(t *testing.T) {
	t.Parallel()

	for cause, advice := range map[syscall.Errno]string{
		syscall.ELOOP:      "Remove the link",
		syscall.EISDIR:     "Remove the folder",
		syscall.ENOENT:     "Create that folder",
		syscall.ENOTDIR:    "Create that folder",
		syscall.EACCES:     "may write to both",
		syscall.EPERM:      "may write to both",
		syscall.EROFS:      "may write to both",
		syscall.EMFILE:     "raise the limit",
		syscall.ENFILE:     "raise the limit",
		syscall.ENXIO:      "such as a socket",
		syscall.EOPNOTSUPP: "such as a socket",
		syscall.ENOSPC:     "the disk that holds it",
		syscall.EIO:        "the disk that holds it",
	} {
		if got := adviceOnOpening(cause); !strings.Contains(got, advice) {
			t.Errorf("the advice for %q is %q, want it to contain %q", cause.Error(), got, advice)
		}
	}
}

func TestSocketInItsPlaceIsRefused(t *testing.T) {
	t.Parallel()

	// The path of a socket is limited to about 100 bytes.
	folder, err := os.MkdirTemp("", "lock") //nolint:usetesting // The folder of t.TempDir is too long on macOS.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(folder) })

	path := filepath.Join(folder, "s")

	listener, err := new(net.ListenConfig).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	held, err := Acquire(path)
	if held != nil {
		release(t, held)
	}

	assertRefused(t, err, "such as a socket")
}

func TestReleaseReportsFailureEveryTime(t *testing.T) {
	t.Parallel()

	broken := &Lock{path: "/folder.lock", acquired: true, fd: -1}
	for range 2 {
		err := broken.Release()
		assertRefused(t, err, "unlocking it failed")
		assertRefused(t, err, "closing it failed")
	}
}

func TestReleaseFailsIfEitherStepDoes(t *testing.T) {
	t.Parallel()

	const path = "/folder.lock"

	if err := releaseError(path, nil, nil); err != nil {
		t.Errorf("success gave the error %v", err)
	}

	unlocking := releaseError(path, syscall.ENOLCK, nil)
	assertRefused(t, unlocking, "unlocking it failed")

	closing := releaseError(path, nil, syscall.EIO)
	assertRefused(t, closing, "closing it failed")

	if !errors.Is(unlocking, syscall.ENOLCK) || !errors.Is(closing, syscall.EIO) {
		t.Errorf("got the errors %v and %v, want each to have its cause", unlocking, closing)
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
	releaseIt := acquire(t, path)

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
	releaseIt()
	check("once released,")
}

func TestExistingContentIsLeftAlone(t *testing.T) {
	t.Parallel()

	const content = "written by a later version\n"

	path := lockPath(t)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	acquire(t, path)()

	got, err := os.ReadFile(path) //nolint:gosec // The test chose the path.
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != content {
		t.Errorf("the lock file holds %q, want %q", got, content)
	}
}
