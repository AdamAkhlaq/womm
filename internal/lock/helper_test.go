package lock

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary runs itself as a helper when roleVariable is set. A helper
// reports by printing lines, and goes on when its standard input ends.
const (
	roleVariable = "WOMM_LOCK_TEST_ROLE"
	pathVariable = "WOMM_LOCK_TEST_PATH"

	// roleHold takes the lock, reports, waits and exits without releasing it.
	roleHold = "hold"
	// roleHoldWithChild is roleHold, after starting a roleWait process that
	// shares its input and output.
	roleHoldWithChild = "hold-with-child"
	// roleHandOn is roleHoldWithChild, with a child that is given the lock's file.
	roleHandOn = "hand-on"
	// roleRace waits for descriptor 3 to end and then acts as roleHold.
	roleRace = "race"
	// roleWait reports, waits and reports again.
	roleWait = "wait"
	// roleRepeat makes many attempts of every kind with few descriptors to spare.
	roleRepeat = "repeat"
	// roleZero releases a Lock that nobody acquired.
	roleZero = "zero"
	// roleReleaseTwice releases a lock again while a later one is held.
	roleReleaseTwice = "release-twice"

	sayAcquired = "acquired"
	sayHeld     = "held"
	sayReady    = "ready"
	sayDone     = "done"
)

func TestMain(m *testing.M) {
	role := os.Getenv(roleVariable)
	if role == "" {
		os.Exit(m.Run())
	}

	// A helper ends with its input. This only bounds the life of one whose input a
	// broken build has mixed up, and no test waits for it.
	time.AfterFunc(5*time.Minute, func() { os.Exit(1) })

	if err := help(role, os.Getenv(pathVariable)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func help(role, path string) error {
	switch role {
	case roleWait:
		fmt.Println(sayReady)

		if err := waitForEnd(os.Stdin); err != nil {
			return err
		}

		fmt.Println(sayDone)

		return nil
	case roleRepeat:
		return repeat(path)
	case roleZero:
		return releaseZero()
	case roleReleaseTwice:
		return releaseTwice(path)
	case roleRace:
		fmt.Println(sayReady)

		if err := waitForEnd(os.NewFile(3, "start")); err != nil {
			return err
		}
	}

	lock, err := Acquire(path)
	if _, held := errors.AsType[*HeldError](err); held {
		fmt.Println(sayHeld)

		return waitForEnd(os.Stdin)
	}

	if err != nil {
		return err
	}

	if role == roleHoldWithChild || role == roleHandOn {
		child := helperCommand(roleWait, "")
		child.Stdin = os.Stdin
		child.Stdout = os.Stdout

		// Open in both roles, because a child must get it only when it is given.
		file, err := lock.File()
		if err != nil {
			return err
		}
		defer file.Close() //nolint:errcheck // Nothing is written to it.

		if role == roleHandOn {
			child.ExtraFiles = []*os.File{file}
		}

		if err := child.Start(); err != nil {
			return err
		}
	}

	fmt.Println(sayAcquired)

	return waitForEnd(os.Stdin)
}

func repeat(path string) error {
	const descriptors = 64

	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return err
	}

	limit.Cur = descriptors
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return err
	}

	namedPipe := path + ".pipe"
	if err := syscall.Mkfifo(namedPipe, 0o600); err != nil {
		return err
	}

	if _, err := Acquire(path); err != nil {
		return err
	}

	for range 2 * descriptors {
		_, err := Acquire(path)
		if _, held := errors.AsType[*HeldError](err); !held {
			return fmt.Errorf("a held lock gave the error %w", err)
		}

		if _, err = Acquire(namedPipe); err == nil || errors.Is(err, syscall.EMFILE) {
			return fmt.Errorf("a named pipe gave the error %w", err)
		}

		other, err := Acquire(path + ".other")
		if err != nil {
			return err
		}

		if err := other.Release(); err != nil {
			return err
		}
	}

	fmt.Println(sayDone)

	return nil
}

func releaseTwice(path string) error {
	first, err := Acquire(path)
	if err != nil {
		return err
	}

	err = first.Release()
	if err != nil {
		return err
	}

	// This one most likely has the descriptor that the first one had.
	if _, err = Acquire(path); err != nil {
		return err
	}

	err = first.Release()
	if err != nil {
		return err
	}

	_, err = Acquire(path)
	if _, held := errors.AsType[*HeldError](err); !held {
		return fmt.Errorf("the second release ended the later lock, which then gave the error %w", err)
	}

	fmt.Println(sayDone)

	return nil
}

func releaseZero() error {
	var zero Lock
	if zero.Release() == nil {
		return errors.New("releasing the zero value gave no error")
	}

	var stat syscall.Stat_t
	if err := syscall.Fstat(0, &stat); err != nil {
		return fmt.Errorf("standard input was closed: %w", err)
	}

	fmt.Println(sayDone)

	return nil
}

func waitForEnd(file *os.File) error {
	_, err := io.Copy(io.Discard, file)

	return err
}

func helperCommand(role, path string) *exec.Cmd {
	cmd := exec.Command(os.Args[0]) //nolint:gosec,noctx // It runs this test binary, which ends when its input does.
	cmd.Env = []string{roleVariable + "=" + role, pathVariable + "=" + path}
	cmd.Stderr = os.Stderr

	return cmd
}

type helper struct {
	tb     testing.TB
	cmd    *exec.Cmd
	input  *os.File
	output *bufio.Reader
	ended  bool
}

func startHelper(tb testing.TB, role, path string, extra ...*os.File) *helper {
	tb.Helper()

	// These are plain pipes, not those of os/exec, so that they outlive the
	// helper when a child of it still uses them.
	stdin, input := pipe(tb)
	output, stdout := pipe(tb)

	cmd := helperCommand(role, path)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.ExtraFiles = extra

	if err := cmd.Start(); err != nil {
		tb.Fatal(err)
	}

	_ = stdin.Close()
	_ = stdout.Close()

	h := &helper{tb: tb, cmd: cmd, input: input, output: bufio.NewReader(output)}

	// A child of the helper ends when the pipes are closed, which comes after this. So
	// no test sends a signal to a process group, whose number can belong to a stranger
	// once the helper has been waited for.
	tb.Cleanup(func() {
		if !h.ended {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	return h
}

func pipe(tb testing.TB) (reader, writer *os.File) {
	tb.Helper()

	reader, writer, err := os.Pipe()
	if err != nil {
		tb.Fatal(err)
	}

	tb.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})

	return reader, writer
}

func (h *helper) line() string {
	h.tb.Helper()

	line, err := h.output.ReadSlice('\n')
	if err != nil {
		h.tb.Fatalf("the helper said no further line: %v", err)
	}

	return strings.TrimSuffix(string(line), "\n")
}

func (h *helper) expect(want string) {
	h.tb.Helper()

	if got := h.line(); got != want {
		h.tb.Fatalf("the helper said %q, want %q", got, want)
	}
}

func (h *helper) endInput() {
	h.tb.Helper()

	if err := h.input.Close(); err != nil {
		h.tb.Fatal(err)
	}
}

// exit lets the helper finish by itself and waits until it has.
func (h *helper) exit() {
	h.tb.Helper()
	h.endInput()

	h.ended = true

	if err := h.cmd.Wait(); err != nil {
		h.tb.Fatal(err)
	}
}

// kill sends SIGKILL and waits until the helper is gone.
func (h *helper) kill() {
	h.tb.Helper()

	h.ended = true

	if err := h.cmd.Process.Kill(); err != nil {
		h.tb.Fatal(err)
	}

	_ = h.cmd.Wait()
}
