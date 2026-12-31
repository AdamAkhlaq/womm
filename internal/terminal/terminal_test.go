package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/terminaltest"
)

// asksIsBehind makes this program print what IsBehind says of its standard output.
const asksIsBehind = "asks IsBehind"

func TestMain(m *testing.M) {
	terminaltest.Lead()

	if len(os.Args) == 2 && os.Args[1] == asksIsBehind {
		_, _ = fmt.Println("behind:", IsBehind(os.Stdout))

		os.Exit(0)
	}

	os.Exit(m.Run())
}

func TestIsBehind(t *testing.T) {
	t.Parallel()

	for job, want := range map[terminaltest.Job]string{
		terminaltest.Front: "behind: false\r\n", terminaltest.Background: "behind: true\r\n",
	} {
		t.Run(string(job), func(t *testing.T) {
			t.Parallel()

			asks := exec.CommandContext(t.Context(), os.Args[0], asksIsBehind) //nolint:gosec // This is the program of the test itself.
			if got := terminaltest.Run(t, asks, job); got != want {
				t.Errorf("%q, want %q", got, want)
			}
		})
	}

	// Neither has a job that could be in front.
	_, elsewhere := terminaltest.Open(t)
	if IsBehind(elsewhere) || IsBehind(nil) {
		t.Error("a job is in front of a terminal of no session, or of nothing")
	}
}

func TestSize(t *testing.T) {
	t.Parallel()

	_, terminal := terminaltest.Open(t)

	for _, test := range []struct{ rows, columns, wantRows, wantColumns int }{
		{50, 132, 50, 132}, {1, 40, 1, 40}, {65535, 1, 65535, 1}, {2, 65535, 2, 65535}, {0, 40, 24, 40}, {50, 0, 50, 80}, {0, 0, 24, 80},
	} {
		terminaltest.SetSize(t, terminal, test.columns, test.rows)

		if columns, rows, is := Size(terminal); columns != test.wantColumns || rows != test.wantRows || !is {
			t.Errorf("with %d columns and %d rows, Size = %d, %d, %t", test.columns, test.rows, columns, rows, is)
		}
	}

	// Standard output is mostly opened for writing alone.
	writes, err := os.OpenFile(terminal.Name(), os.O_WRONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writes.Close() //nolint:errcheck // Nothing was written.

	if columns, rows, is := Size(writes); columns != 80 || rows != 24 || !is {
		t.Errorf("for writing alone, Size = %d, %d, %t", columns, rows, is)
	}

	if err := terminal.Close(); err != nil {
		t.Fatal(err)
	}

	assertNone(t, "a closed terminal", terminal)
}

func assertNone(t *testing.T, name string, file *os.File) {
	t.Helper()

	if columns, rows, is := Size(file); columns != 0 || rows != 0 || is {
		t.Errorf("%s: Size = %d, %d, %t, want no terminal", name, columns, rows, is)
	}
}

func TestNoTerminal(t *testing.T) {
	t.Parallel()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	defer reader.Close() //nolint:errcheck // Nothing goes through it.
	defer writer.Close() //nolint:errcheck // Nothing goes through it.

	assertNone(t, "a pipe to read", reader)
	assertNone(t, "a pipe to write", writer)
	assertNone(t, "nothing", nil)

	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// The devices are character devices, as a terminal is.
	for _, name := range []string{path, filepath.Dir(path), os.DevNull, "/dev/zero", "/dev/urandom"} {
		file, err := os.Open(name) //nolint:gosec // The test chose the path.
		if err != nil {
			t.Fatal(err)
		}

		assertNone(t, name, file)

		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}
}
