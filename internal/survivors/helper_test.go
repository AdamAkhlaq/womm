package survivors

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary acts as womm, or as a program that a command starts, when roleVariable
// is set. Whatever runs until the test lets it go reads from a pipe that only the test
// holds open for writing, so it ends with the test binary in any case. Nothing but a
// stand-in for womm, which is a child of the test, is ever sent a signal.
const (
	roleVariable = "WOMM_SURVIVORS_TEST_ROLE"

	// folderName is the last part of the folder of the runs. A stand-in starts in the
	// folder above.
	folderName = "it's here"

	// These begin a run and start a command, which gets the file as descriptor 3.
	roleCommand = "command"      // a shell that waits
	roleOrphan  = "orphan"       // a shell that leaves another one behind and ends
	roleDaemon  = "daemon"       // a program that starts one in a session of its own and ends
	roleClean   = "clean"        // as roleDaemon, and then the run ends
	roleNothing = "nothing"      // a shell that ends
	roleLeave   = "leave-daemon" // the program that roleDaemon starts

	// waits prints its number, and ends with its input.
	waits = `echo $$; read -r _ || :`
)

func TestMain(m *testing.M) {
	role := os.Getenv(roleVariable)
	if role == "" {
		os.Exit(m.Run())
	}

	// A stand-in is killed or ends by itself. This only bounds the life of one that a
	// broken build has mixed up, and no test waits for it.
	time.AfterFunc(5*time.Minute, func() { os.Exit(1) })

	if err := act(role); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

func act(role string) error {
	if role == roleLeave {
		return start(os.NewFile(3, "run"), "/bin/sh", "-c", waits).Start()
	}

	above, err := os.Getwd()
	if err != nil {
		return err
	}

	run, err := Begin(filepath.Join(above, folderName))
	if err != nil {
		return err
	}

	command := start(run.File(), "/bin/sh", "-c", waits)

	switch role {
	case roleOrphan:
		// A shell gives what it starts in the background an empty input otherwise.
		command = start(run.File(), "/bin/sh", "-c", `exec 4<&0; sh -c '`+waits+`' <&4 &`)
	case roleDaemon, roleClean:
		command = start(run.File(), os.Args[0])
		command.Env = append(os.Environ(), roleVariable+"="+roleLeave)
	case roleNothing:
		command = start(run.File(), "/bin/sh", "-c", "echo $$")
	}

	err = command.Start()
	if err != nil {
		return err
	}

	if role != roleCommand {
		err = command.Wait()
		if err != nil {
			return err
		}
	}

	if role == roleClean {
		err = run.End()
		if err != nil {
			return err
		}
	}

	fmt.Println("started")

	_, err = io.Copy(io.Discard, os.NewFile(3, "stay"))

	return err
}

// start prepares a program as womm starts one: in a session of its own, with the file.
func start(run *os.File, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...) //nolint:gosec,noctx // It ends when its input does.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{run}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	return cmd
}

// standIn is a run of womm in a process of its own.
type standIn struct {
	cmd *exec.Cmd
	// started is what its command printed, which is a process number.
	started int
	// let ends the command, and stay the stand-in.
	let, stay *os.File
}

// begin starts a stand-in, and returns once its command runs.
func begin(t *testing.T, role, folder string) *standIn {
	t.Helper()

	input, let := pipe(t)
	output, printed := pipe(t)
	staying, stay := pipe(t)

	cmd := exec.CommandContext(t.Context(), os.Args[0]) //nolint:gosec // It runs this test binary.
	cmd.Env = append(os.Environ(), roleVariable+"="+role)
	cmd.Dir = filepath.Dir(folder)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, printed, printed
	cmd.ExtraFiles = []*os.File{staying}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	womm := &standIn{cmd: cmd, let: let, stay: stay}
	t.Cleanup(womm.kill)

	_, _, _ = input.Close(), printed.Close(), staying.Close()

	// The two print in either order.
	lines := bufio.NewScanner(output)
	for range 2 {
		if !lines.Scan() {
			t.Fatalf("the stand-in for womm ended too early: %v", lines.Err())
		}

		if lines.Text() == "started" {
			continue
		}

		number, err := strconv.Atoi(lines.Text())
		if err != nil {
			t.Fatalf("the stand-in for womm said %q", lines.Text())
		}

		womm.started = number
	}

	return womm
}

func pipe(t *testing.T) (reader, writer *os.File) {
	t.Helper()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _, _ = reader.Close(), writer.Close() })

	return reader, writer
}

// kill ends the stand-in with SIGKILL, if it has not ended, and waits for it.
func (s *standIn) kill() {
	if s.cmd.ProcessState == nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	}
}

// letGo ends what survived, and returns when nothing keeps the run's file any more.
func (s *standIn) letGo(t *testing.T, path string) {
	t.Helper()

	file, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The test made the path.
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close() //nolint:errcheck // Nothing is written to it.

	if err := s.let.Close(); err != nil {
		t.Fatal(err)
	}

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

// runs returns the paths of all that is in the folder.
func runs(t *testing.T, folder string) []string {
	t.Helper()

	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}

	paths := make([]string, len(entries))
	for i, entry := range entries {
		paths[i] = filepath.Join(folder, entry.Name())
	}

	return paths
}

// newFolder returns the path for the folder of the runs, which does not exist yet. On
// macOS the folder of the tests is behind a link, and womm's storage never is.
func newFolder(t *testing.T) string {
	t.Helper()

	above, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	return filepath.Join(above, folderName)
}

func write(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// named returns a name of womm's own that ends in a letter.
func named(letter string) string {
	return "run-" + strings.Repeat("A", 25) + letter
}
