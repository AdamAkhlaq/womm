package lock

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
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
	// roleRace waits for descriptor 3 to end and then acts as roleHold.
	roleRace = "race"
	// roleWait reports, waits and reports again.
	roleWait = "wait"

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
	case roleRace:
		fmt.Println(sayReady)

		if err := waitForEnd(os.NewFile(3, "start")); err != nil {
			return err
		}
	}

	_, err := Acquire(path)
	if _, held := errors.AsType[*HeldError](err); held {
		fmt.Println(sayHeld)

		return waitForEnd(os.Stdin)
	}

	if err != nil {
		return err
	}

	if role == roleHoldWithChild {
		child := helperCommand(roleWait, "")
		child.Stdin = os.Stdin
		child.Stdout = os.Stdout

		if err := child.Start(); err != nil {
			return err
		}
	}

	fmt.Println(sayAcquired)

	return waitForEnd(os.Stdin)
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

	tb.Cleanup(func() {
		if !h.ended {
			h.kill()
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

	line, err := h.output.ReadString('\n')
	if err != nil {
		h.tb.Fatalf("the helper ended without saying anything more: %v", err)
	}

	return strings.TrimSuffix(line, "\n")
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
