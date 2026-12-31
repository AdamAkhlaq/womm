package survivors

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/lock"
)

func TestWhatAKilledRunLeftIsFound(t *testing.T) {
	t.Parallel()

	for _, role := range []string{roleCommand, roleOrphan, roleDaemon} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()

			folder := newFolder(t)
			womm := begin(t, role, folder)
			womm.kill()

			files := runs(t, folder)
			if len(files) != 1 {
				t.Fatalf("the killed run left %q, want one file", files)
			}

			// Found each time, not only the first.
			for range 2 {
				assertStillRunning(t, Look(folder), files, womm.started)

				run, err := Begin(folder)
				if run != nil {
					t.Fatal("a run began while something of a killed one was running")
				}

				assertStillRunning(t, err, files, womm.started)
			}

			if left := runs(t, folder); !slices.Equal(left, files) {
				t.Errorf("a refused run left %q, want %q as before", left, files)
			}

			womm.letGo(t, files[0])

			if err := Look(folder); err != nil {
				t.Errorf("Look() = %v once nothing is left, want nil", err)
			}

			if left := runs(t, folder); !slices.Equal(left, files) {
				t.Errorf("after a look there is %q, want %q as before", left, files)
			}

			next := begun(t, folder)
			if got := runs(t, folder); len(got) != 1 || got[0] == files[0] {
				t.Errorf("the folder has %q, want one file that is not that of the killed run", got)
			}

			end(t, next)
		})
	}
}

func assertStillRunning(t *testing.T, err error, files []string, process int) {
	t.Helper()

	running, ok := errors.AsType[*StillRunningError](err)
	if !ok {
		t.Fatalf("got the error %v, want a *StillRunningError", err)
	}

	if !slices.Equal(running.Files, files) {
		t.Errorf("the error names %q, want %q", running.Files, files)
	}

	ids := make([]int, len(running.Processes))
	for i, each := range running.Processes {
		ids[i] = each.ID

		if each.Name == "" {
			t.Errorf("process %d has no name", each.ID)
		}
	}

	if want := runtime.GOOS == "linux"; slices.Contains(ids, process) != want {
		t.Errorf("the error names the processes %v, and %d among them is %t, want %t", ids, process, !want, want)
	}
}

func TestAKilledRunThatLeftNothingDoesNotMatter(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	begin(t, roleNothing, folder).kill()

	// This is what a kill between making the file and locking it leaves.
	write(t, filepath.Join(folder, named("B")))

	if files := runs(t, folder); len(files) != 2 {
		t.Fatalf("the killed runs left %q, want two files", files)
	}

	run := begun(t, folder)
	if files := runs(t, folder); !slices.Equal(files, []string{run.path}) {
		t.Errorf("the folder has %q, want only %q", files, run.path)
	}

	end(t, run)
}

func TestADaemonOfARunThatEndedDoesNotMatter(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	womm := begin(t, roleClean, folder)

	if files := runs(t, folder); len(files) != 0 {
		t.Errorf("a run that ended left %q", files)
	}

	// The daemon runs until the test ends, and has the file open.
	end(t, begun(t, folder))
	womm.kill()
	end(t, begun(t, folder))
}

func TestEveryRunIsLookedAt(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	first, free, last := filepath.Join(folder, named("A")), filepath.Join(folder, named("B")), filepath.Join(folder, named("C"))

	for _, path := range []string{first, free, last} {
		write(t, path)
	}

	releases := []func(){hold(t, first), hold(t, last)}

	_, err := Begin(folder)
	if running, ok := errors.AsType[*StillRunningError](err); !ok || !slices.Equal(running.Files, []string{first, last}) {
		t.Errorf("got the error %v, want a *StillRunningError with two files", err)
	}

	if files := runs(t, folder); !slices.Equal(files, []string{first, last}) {
		t.Errorf("the folder has %q, want the two that are held", files)
	}

	for _, release := range releases {
		release()
	}

	end(t, begun(t, folder))
}

func TestOnlyWommsOwnFilesAreTouched(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	// No two may differ in capitals alone, because a disk can ignore those.
	others := []string{
		".DS_Store", "run-", named(""), named("AA"), named("a"), named("1"), "x" + named("A"), named("A") + ".txt", "RUN-" + strings.Repeat("B", 26),
	}

	var want []string
	for _, name := range others {
		write(t, filepath.Join(folder, name))
		want = append(want, filepath.Join(folder, name))
	}

	slices.Sort(want)
	end(t, begun(t, folder))

	if files := runs(t, folder); !slices.Equal(files, want) {
		t.Errorf("the folder has %q, want %q", files, want)
	}
}

func TestLinksAreNotFollowed(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	target := filepath.Join(filepath.Dir(folder), "elsewhere", named("A"))
	write(t, target)

	link := filepath.Join(folder, named("B"))
	write(t, link)

	if err := errors.Join(os.Remove(link), os.Symlink(target, link)); err != nil {
		t.Fatal(err)
	}

	_ = assertRefused(t, folder, "Remove the link")

	linked := folder + " linked"
	if err := os.Symlink(filepath.Dir(target), linked); err != nil {
		t.Fatal(err)
	}

	if err := assertRefused(t, linked, "Remove it"); !errors.Is(err, ErrLinkedFolder) {
		t.Errorf("a linked folder gives the error %v, want ErrLinkedFolder", err)
	}

	// The folder above holds those of all working folders.
	if err := assertRefused(t, filepath.Join(linked, "runs"), "Remove it"); !errors.Is(err, ErrLinkedFolder) {
		t.Errorf("a folder below a link gives the error %v, want ErrLinkedFolder", err)
	}

	if files := runs(t, filepath.Dir(target)); !slices.Equal(files, []string{target}) {
		t.Errorf("behind the links there is %q, want %q as before", files, target)
	}
}

func TestFolderThatCannotBeUsed(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(newFolder(t), "runs")
	if err := assertRefused(t, missing, "try again"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got the error %v, want one caused by fs.ErrNotExist", err)
	}

	file := newFolder(t)
	write(t, file)

	if err := assertRefused(t, file, "Remove it"); !errors.Is(err, ErrLinkedFolder) {
		t.Errorf("a file in its place gives the error %v, want ErrLinkedFolder", err)
	}
}

func TestFolderWithARelativePath(t *testing.T) {
	// What a broken check makes must not land among the sources.
	t.Chdir(t.TempDir())

	_ = assertRefused(t, "runs", "Give its full path")

	if err := Look("runs"); err == nil || !strings.Contains(err.Error(), "Give its full path") {
		t.Errorf("Look() = %v, want an error with advice", err)
	}

	if _, err := os.Lstat("runs"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("looking for the folder of a relative path gives the error %v, want fs.ErrNotExist", err)
	}
}

func TestEnd(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	run := begun(t, folder)

	// Somebody emptied the cache folder.
	if err := os.Remove(run.path); err != nil {
		t.Fatal(err)
	}

	end(t, run)
	end(t, run)

	if _, err := run.File().Stat(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the file of a run that ended gives the error %v, want os.ErrClosed", err)
	}

	// What cannot be removed must not make the run look as if it went on.
	run = begun(t, folder)
	if err := os.Remove(run.path); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(run.path, "in the way"))

	first, second := run.End(), run.End()
	if first == nil || second == nil || !strings.Contains(first.Error(), "The next run tries again") || first.Error() != second.Error() {
		t.Errorf("End() = %v and then %v, want the same error with advice", first, second)
	}
}

func TestTheLockEndsAlthoughTheFileStays(t *testing.T) {
	t.Parallel()

	run := begun(t, newFolder(t))

	kept, err := run.lock.File()
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close() //nolint:errcheck // Nothing is written to it.

	// Another name for the same file shows whether it is locked.
	other := run.path + ".other"
	if err := os.Link(run.path, other); err != nil {
		t.Fatal(err)
	}

	end(t, run)
	hold(t, other)
}

func TestOnlyHoldersAreNamed(t *testing.T) {
	t.Parallel()

	folder := newFolder(t)
	womm := begin(t, roleCommand, folder)
	womm.kill()

	files := runs(t, folder)

	// As a backup or lsof would.
	reader, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close() //nolint:errcheck // It was only read.

	hold(t, filepath.Join(filepath.Dir(folder), "another lock"))

	for _, each := range holders("/proc", files) {
		if each.ID == os.Getpid() {
			t.Error("this process is named, which has the file open and holds another lock")
		}
	}

	if found := holders(filepath.Join(folder, "missing"), files); found != nil {
		t.Errorf("without /proc, womm names %v", found)
	}
}

// A made-up /proc, so that macOS runs this too.
func TestHoldersOfSeveralFiles(t *testing.T) {
	t.Parallel()

	proc := t.TempDir()
	made := func(process, name, file, info string) {
		folder := filepath.Join(proc, process)
		write(t, filepath.Join(folder, "fd", "0"))
		write(t, filepath.Join(folder, "fdinfo", "83"))

		if err := errors.Join(
			os.WriteFile(filepath.Join(folder, "comm"), []byte(name), 0o600),
			os.WriteFile(filepath.Join(folder, "fdinfo", "83"), []byte(info), 0o600),
			os.Symlink(file, filepath.Join(folder, "fd", "83")),
		); err != nil {
			t.Fatal(err)
		}
	}

	const locked = "pos:\t0\nlock:\t1: FLOCK  ADVISORY  WRITE 1 00:00:0 0 EOF\n"
	made("100", "one two\n", "/a", locked)
	made("20", "sh\n", "/b", locked)
	made("30", "backup\n", "/a", "pos:\t0\n")
	made("40", "other\n", "/c", locked)
	made("self", "sh\n", "/a", locked)

	want := []Process{{20, "sh"}, {100, "one two"}}
	if got := holders(proc, []string{"/a", "/b"}); !slices.Equal(got, want) {
		t.Errorf("holders() = %v, want %v", got, want)
	}
}

func TestMessage(t *testing.T) {
	t.Parallel()

	const (
		start  = `an earlier womm run in this folder was killed, or could not stop everything, and something that it started is still running`
		middle = `. It could write into a new clean copy, so womm runs nothing here until it has ended. Stop it or wait for it, then run womm again. To see all that is running, run: lsof '/it'\''s here/a' '/b'`
		linux  = "\nor, if lsof is not installed: fuser -v '/it'\\''s here/a' '/b'"
		end    = "\nIf that shows nothing, it may belong to another user. Then run the same with sudo."
	)

	many := make([]Process, 12)
	for i := range many {
		many[i] = Process{ID: i + 1, Name: "sh"}
	}

	tests := map[string]struct {
		system    string
		processes []Process
		want      string
	}{
		"on macOS":        {"darwin", nil, start + middle + end},
		"none to be seen": {"linux", nil, start + middle + linux + end},
		"some": {
			"linux",
			[]Process{{4221, "sh"}, {4230, "a\x1b[2J"}},
			start + `: process 4221 ("sh"), process 4230 ("a\x1b[2J")` + middle + linux + end,
		},
		"too many": {
			"linux",
			many,
			start + `: process 1 ("sh"), process 2 ("sh"), process 3 ("sh"), process 4 ("sh"), process 5 ("sh"), process 6 ("sh"), process 7 ("sh"), process 8 ("sh"), process 9 ("sh"), process 10 ("sh") and 2 more` + middle + linux + end,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := &StillRunningError{Files: []string{"/it's here/a", "/b"}, Processes: test.processes}
			if got := err.message(test.system); got != test.want {
				t.Errorf("got  %s\nwant %s", got, test.want)
			}
		})
	}
}

func begun(t *testing.T, folder string) *Run {
	t.Helper()

	run, err := Begin(folder)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = run.End() })

	return run
}

func end(t *testing.T, run *Run) {
	t.Helper()

	if err := run.End(); err != nil {
		t.Error(err)
	}
}

func hold(t *testing.T, path string) (release func()) {
	t.Helper()

	held, err := lock.Acquire(path)
	if err != nil {
		t.Fatal(err)
	}

	release = func() {
		if err := held.Release(); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(release)

	return release
}

func assertRefused(t *testing.T, folder, advice string) error {
	t.Helper()

	run, err := Begin(folder)
	if run != nil || err == nil || !strings.Contains(err.Error(), advice) {
		t.Fatalf("Begin(%q) = %v, %v, want an error with %q", folder, run, err, advice)
	}

	return err
}
