package ports

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary runs itself as a helper when folderVariable is set. A helper
// prints a line when it is ready, waits for descriptor 3 to end, reserves
// portsPerHelper ports and prints them on one line. When its standard input ends
// it exits without releasing them.
const (
	folderVariable = "WOMM_PORTS_TEST_FOLDER"
	portsPerHelper = 100
	sayReady       = "ready"
)

func TestMain(m *testing.M) {
	folder := os.Getenv(folderVariable)
	if folder == "" {
		os.Exit(m.Run())
	}

	// A helper ends with its input, and so with the tests. This only bounds the
	// life of one in a broken build, and no test waits for it.
	time.AfterFunc(5*time.Minute, func() { os.Exit(1) })

	if err := help(folder); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func help(folder string) error {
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
		cmd := exec.CommandContext(t.Context(), os.Args[0]) //nolint:gosec // It runs this test binary.
		cmd.Env = []string{folderVariable + "=" + folder}
		cmd.Stderr = os.Stderr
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
