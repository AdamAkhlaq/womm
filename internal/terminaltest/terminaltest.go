// Package terminaltest gives tests a real terminal, and starts programs in it. Only tests
// may import it.
package terminaltest

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

const (
	// leads is the first argument that makes the program of a test do Lead.
	leads = "terminaltest: lead a session"

	// last is printed once the program has ended.
	last = "\x00the end\x00"
)

// Open returns a new terminal, as a program that runs in it has it, and the other side of it,
// where what the program prints comes out. Neither is the terminal of the test itself.
//
// Without one the test is skipped, but fails in CI.
func Open(tb testing.TB) (pair, terminal *os.File) {
	tb.Helper()

	missing := tb.Skipf
	if os.Getenv("CI") != "" {
		missing = tb.Fatalf
	}

	pair, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		missing("this machine gives no terminal: %v", err)
	}

	tb.Cleanup(func() { _ = pair.Close() })

	path, err := other(pair)
	if err != nil {
		missing("this machine gives no terminal: %v", err)
	}

	terminal, err = os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0) //nolint:gosec // The kernel made the path.
	if err != nil {
		missing("this machine gives no terminal: %v", err)
	}

	tb.Cleanup(func() { _ = terminal.Close() })

	return pair, terminal
}

// SetSize changes the size of a terminal, as a window does.
func SetSize(tb testing.TB, terminal *os.File, columns, rows int) {
	tb.Helper()

	// As the kernel has it: the rows first.
	wanted := [4]uint16{uint16(rows), uint16(columns)}                                     //nolint:gosec // They all fit.
	if err := control(terminal, syscall.TIOCSWINSZ, unsafe.Pointer(&wanted)); err != nil { //nolint:gosec // The kernel reads exactly this.
		tb.Fatal(err)
	}
}

// Job says which job a program is in its terminal.
type Job string

const (
	// Front is the job that has the terminal.
	Front Job = "front"
	// Background is another one, as after "&" in a shell.
	Background Job = "background"
)

// Run runs a program in a session of its own, whose terminal is a new one. It returns what
// the program printed, whatever its exit code.
//
// The session is led by the program of the test, so its TestMain has to call Lead.
func Run(tb testing.TB, cmd *exec.Cmd, job Job) string {
	tb.Helper()

	self, err := os.Executable()
	if err != nil {
		tb.Fatal(err)
	}

	released, release, err := os.Pipe()
	if err != nil {
		tb.Fatal(err)
	}

	pair, terminal := Open(tb)

	cmd.Args = append([]string{self, leads, string(job), cmd.Path}, cmd.Args[1:]...)
	cmd.Path = self
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, terminal, terminal
	cmd.ExtraFiles = []*os.File{released}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}

	err = cmd.Start()
	// Without these the reading below ends if the program does so too early.
	if err = errors.Join(err, terminal.Close(), released.Close()); err != nil {
		tb.Fatal(err)
	}

	var text strings.Builder

	block := make([]byte, 4096)

	for err == nil && !strings.HasSuffix(text.String(), last) {
		var count int

		count, err = pair.Read(block)
		_, _ = text.Write(block[:count])
	}

	if err = errors.Join(err, release.Close()); err != nil {
		tb.Errorf("the output is not whole: %v", err)
	}

	err = cmd.Wait()
	if _, ok := errors.AsType[*exec.ExitError](err); err != nil && !ok {
		tb.Error(err)
	}

	return strings.TrimSuffix(text.String(), last)
}

// Lead does nothing in a program that Run did not start. Otherwise it runs what it was told
// to, and ends as that does, but not before the test has read everything: on macOS a
// terminal is taken from everybody once its session has no leader.
func Lead() {
	if len(os.Args) < 4 || os.Args[1] != leads {
		return
	}

	const release = 3

	syscall.CloseOnExec(release)

	cmd := exec.Command(os.Args[3], os.Args[4:]...) //nolint:gosec,noctx // The test chose it, and it ends by itself.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: Job(os.Args[2]) == Background}

	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		_, _ = fmt.Println(err)
	}

	_, _ = os.Stdout.WriteString(last)
	_, _ = os.NewFile(release, "release").Read(make([]byte, 1))

	os.Exit(cmd.ProcessState.ExitCode())
}

// control does not use Fd, which can change how the file behaves for everybody.
func control(file *os.File, request uintptr, argument unsafe.Pointer) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}

	var failure syscall.Errno

	err = raw.Control(func(fd uintptr) {
		_, _, failure = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(argument))
	})
	if err == nil && failure != 0 {
		err = failure
	}

	return err
}
