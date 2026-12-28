package ports

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The test binary runs itself as a helper when roleVariable is set.
const (
	roleVariable   = "WOMM_PORTS_TEST_ROLE"
	folderVariable = "WOMM_PORTS_TEST_FOLDER"

	// roleReserve prints a line when it is ready, waits for descriptor 3 to end,
	// reserves portsPerHelper ports and prints them on one line. When its standard
	// input ends it exits without releasing them.
	roleReserve = "reserve"
	// roleStart starts roleInspect processes while it tests ports, and prints how
	// many of them inherited a socket.
	roleStart = "start"
	// roleInspect exits with inheritedCode if it inherited a network socket.
	roleInspect = "inspect"

	portsPerHelper = 100
	sayReady       = "ready"
	inheritedCode  = 3
	// descriptors is more than a helper ever has open.
	descriptors = 256
)

func TestMain(m *testing.M) {
	role := os.Getenv(roleVariable)
	if role == "" {
		os.Exit(m.Run())
	}

	// A helper ends with its input, and so with the tests, or when its work is
	// done. This only bounds the life of one in a broken build, and no test waits
	// for it.
	time.AfterFunc(5*time.Minute, func() { os.Exit(1) })

	if err := help(role); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func help(role string) error {
	switch role {
	case roleReserve:
		return helpReserve(os.Getenv(folderVariable))
	case roleStart:
		return helpStart()
	case roleInspect:
		for fd := 3; fd < descriptors; fd++ {
			switch name, _ := syscall.Getsockname(fd); name.(type) {
			case *syscall.SockaddrInet4, *syscall.SockaddrInet6:
				os.Exit(inheritedCode)
			}
		}

		return nil
	default:
		return fmt.Errorf("there is no role %q", role)
	}
}

func helpStart() error {
	const starters, startsEach, testers = 4, 25, 4

	// Whatever this process itself inherited goes no further.
	for fd := 3; fd < descriptors; fd++ {
		syscall.CloseOnExec(fd)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var tests, starts sync.WaitGroup

	failures := make(chan error, testers+starters)

	for range testers {
		tests.Go(func() {
			for ctx.Err() == nil {
				// With 0 the system picks a port that nobody else uses.
				if _, err := isFree(0); err != nil {
					failures <- err

					return
				}
			}
		})
	}

	var inherited atomic.Int32

	for range starters {
		starts.Go(func() {
			for range startsEach {
				cmd := exec.CommandContext(ctx, os.Args[0]) //nolint:gosec // It runs this test binary.
				// Under the race detector a process otherwise waits a second to exit.
				cmd.Env = []string{roleVariable + "=" + roleInspect, "GORACE=atexit_sleep_ms=0"}

				err := cmd.Run()
				if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == inheritedCode {
					inherited.Add(1)
				} else if err != nil {
					failures <- err

					return
				}
			}
		})
	}

	starts.Wait()
	cancel()
	tests.Wait()
	close(failures)

	fmt.Printf("%d of %d inherited a socket\n", inherited.Load(), starters*startsEach)

	return <-failures
}

func helpReserve(folder string) error {
	fmt.Println(sayReady)

	if _, err := io.Copy(io.Discard, os.NewFile(3, "start")); err != nil {
		return err
	}

	reservation, err := Reserve(folder, manyNames(portsPerHelper))
	if err != nil {
		return err
	}

	numbers := make([]string, 0, portsPerHelper)
	for _, port := range reservation.Ports() {
		numbers = append(numbers, strconv.Itoa(port))
	}

	fmt.Println(strings.Join(numbers, " "))

	_, err = io.Copy(io.Discard, os.Stdin)

	return err
}

func helperCommand(t *testing.T, role, folder string) *exec.Cmd {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), os.Args[0]) //nolint:gosec // It runs this test binary.
	cmd.Env = []string{roleVariable + "=" + role, folderVariable + "=" + folder}
	cmd.Stderr = os.Stderr

	return cmd
}

func manyNames(count int) []string {
	names := make([]string, count)
	for i := range names {
		names[i] = "port" + strconv.Itoa(i)
	}

	return names
}

type helper struct {
	cmd   *exec.Cmd
	ports []int
}

// startHelpers lets several helpers reserve at the same time, and returns once
// all of them hold their ports.
func startHelpers(t *testing.T, folder string, count int) []*helper {
	t.Helper()

	start, begin, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = start.Close()
		_ = begin.Close()
	})

	helpers := make([]*helper, count)
	outputs := make([]*bufio.Reader, count)

	for i := range helpers {
		cmd := helperCommand(t, roleReserve, folder)
		cmd.ExtraFiles = []*os.File{start}

		// Kept open until the helper has been waited for, or until this process ends.
		if _, err := cmd.StdinPipe(); err != nil {
			t.Fatal(err)
		}

		output, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}

		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}

		helpers[i], outputs[i] = &helper{cmd: cmd}, bufio.NewReader(output)

		t.Cleanup(helpers[i].kill)
	}

	for _, output := range outputs {
		if got := line(t, output); got != sayReady {
			t.Fatalf("a helper said %q, want %q", got, sayReady)
		}
	}

	if err := begin.Close(); err != nil {
		t.Fatal(err)
	}

	for i, output := range outputs {
		for number := range strings.FieldsSeq(line(t, output)) {
			port, err := strconv.Atoi(number)
			if err != nil {
				t.Fatal(err)
			}

			helpers[i].ports = append(helpers[i].ports, port)
		}

		slices.Sort(helpers[i].ports)
	}

	return helpers
}

func line(t *testing.T, output *bufio.Reader) string {
	t.Helper()

	text, err := output.ReadString('\n')
	if err != nil {
		t.Fatalf("a helper said no further line: %v", err)
	}

	return strings.TrimSuffix(text, "\n")
}

// kill sends SIGKILL and waits until the helper is gone. Further calls do nothing.
func (h *helper) kill() {
	_ = h.cmd.Process.Kill()
	_ = h.cmd.Wait()
}
