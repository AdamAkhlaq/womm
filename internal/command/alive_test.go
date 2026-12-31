package command

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/survivors"
)

func standInProcess(t *testing.T, files []*os.File, args ...string) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stand := exec.CommandContext(t.Context(), self, append([]string{standIn}, args...)...) //nolint:gosec // the test binary itself
	stand.ExtraFiles = files

	return stand
}

// A process of its own is handed files here as womm could be, two of them below and
// above the number of Command.Alive, and one at that number.
func TestAliveIsTheOnlyFileAdded(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "alive")
	for _, name := range []string{path, filepath.Join(dir, "handed")} {
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	handed, err := os.Open(filepath.Join(dir, "handed")) //nolint:gosec // the test chose the path
	if err != nil {
		t.Fatal(err)
	}
	defer handed.Close() //nolint:errcheck // it was not written to

	// The first of these is descriptor 3.
	files := make([]*os.File, 88)
	files[5-3], files[83-3], files[90-3] = handed, handed, handed

	output, err := standInProcess(t, files, "run-with-files", dir, path, standInCommand(t, "print-alive", path)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	// Those up to 90 are not passed on here.
	others := slices.DeleteFunc(slices.Clone(handedToTests), func(file int) bool { return file <= 90 })
	want := fmt.Sprintf("exited <nil>\n%v false\nexited <nil>\n%v true\n",
		slices.Concat([]int{0, 1, 2, 5, 83, 90}, others), slices.Concat([]int{0, 1, 2, 83, 90}, others))
	if string(output) != want {
		t.Errorf("without and with the file:\n%s\nwant\n%s", output, want)
	}
}

func TestAliveWithALowFileLimit(t *testing.T) {
	t.Parallel()

	output, err := standInProcess(t, nil, "run-with-few-files", t.TempDir()).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	const want = "exited <nil>\nran\nnot started the command could not be given its files, because at most 64 files may be open at once. The hard limit, which `ulimit -Hn` shows, is too low, and only root can raise it. Open a new shell if it was lowered in this one. Otherwise raise it to at least 256 where it is set, such as with Docker's `--ulimit nofile=256`. Then run womm again: "
	if !strings.HasPrefix(string(output), want) {
		t.Errorf("without and with the file:\n%s\nwant\n%s", output, want)
	}
}

func TestOnlyAliveNeedsAHighLimit(t *testing.T) {
	t.Parallel()

	for alive, want := range map[*os.File]string{nil: "could not start the shell", os.Stdin: "could not be given its files"} {
		err := newRunner().startError(&Command{Dir: "/", Alive: alive}, syscall.EBADF)
		if !errors.Is(err, syscall.EBADF) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hard limit") != (alive != nil) {
			t.Errorf("with a file %t: error = %v, want %q", alive != nil, err, want)
		}
	}
}

func TestClosedAliveStartsNothing(t *testing.T) {
	t.Parallel()

	c := newCommand(t, "echo ran")
	alive, err := os.Create(filepath.Join(c.Dir, "alive"))
	if err != nil {
		t.Fatal(err)
	}
	if err := alive.Close(); err != nil {
		t.Fatal(err)
	}
	c.Alive = alive
	result := Run(t.Context(), c)
	if result.Outcome != NotStarted || result.Err == nil || !strings.Contains(result.Err.Error(), "was closed before the command started") {
		t.Errorf("result = %+v, want not started", result)
	}
	if _, err := os.Stat(c.LogPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the log gives the error %v, want none to be there", err)
	}
}

func TestNextRunFindsTheCommandOfAKilledOne(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"the command":                 "echo $$ 1<> %s; %s",
		"something in its background": "{ echo $$ 1<> %s; %s; } & wait",
		"a program that it runs":      `/bin/sh -c 'echo $$ 1<> "$1"; eval "$2"' sh %s '%s'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, release := killedWomm(t, text)

			runs := filepath.Join(dir, "runs")
			_, err := survivors.Begin(runs)
			running, ok := errors.AsType[*survivors.StillRunningError](err)
			if !ok {
				t.Fatalf("the next run gets the error %v, want a *StillRunningError", err)
			}
			if named := slices.ContainsFunc(running.Processes, func(p survivors.Process) bool { return p.Name == "sh" }); named != (runtime.GOOS == "linux") {
				t.Errorf("the processes are %v, want a shell among them on Linux", running.Processes)
			}

			release()
			waitUntilFree(t, running.Files[0])
			run, err := survivors.Begin(runs)
			if err != nil {
				t.Fatal(err)
			}
			if err := run.End(); err != nil {
				t.Error(err)
			}
		})
	}
}

// killedWomm kills a stand-in for womm once the command that it runs has started, and
// returns the folder that it kept its things in. The text has the places for the path
// of a pipe that tells of the start and for what the command does then, which goes on
// until release is called.
func killedWomm(t *testing.T, text string) (dir string, release func()) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// The command waits on this pipe in place of that of all tests.
	path := filepath.Join(dir, "release")
	if err = syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	release = func() { _ = held.Close() }
	t.Cleanup(release)

	started := newPipe(t)
	womm := standInProcess(t, nil, "run-as-womm", dir, lifeline+"="+path+"\nexport "+lifeline+"\n"+fmt.Sprintf(text, started.path, forever))
	womm.Stdout, womm.Stderr = os.Stdout, os.Stderr
	if err = womm.Start(); err != nil {
		t.Fatal(err)
	}
	started.next(t)
	if err = womm.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = womm.Wait()

	return dir, release
}

// waitUntilFree returns when nothing has the lock any more.
func waitUntilFree(t *testing.T, path string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // the test chose the path
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close() //nolint:errcheck // nothing is written to it

	// Closing alone would not end this lock: another test can be starting a program at
	// this moment, which has a copy of the file until it runs.
	for _, how := range []int{syscall.LOCK_EX, syscall.LOCK_UN} {
		err := syscall.Flock(int(file.Fd()), how)
		for errors.Is(err, syscall.EINTR) {
			err = syscall.Flock(int(file.Fd()), how)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}
