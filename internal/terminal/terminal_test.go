package terminal

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// open returns a new terminal, as a program that runs in it has it.
func open(t *testing.T) *os.File {
	t.Helper()

	missing := t.Skipf
	if os.Getenv("CI") != "" {
		missing = t.Fatalf
	}

	pair, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		missing("this machine gives no terminal: %v", err)
	}

	t.Cleanup(func() { _ = pair.Close() })

	path, err := other(pair)
	if err != nil {
		missing("this machine gives no terminal: %v", err)
	}

	terminal, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0) //nolint:gosec // The kernel made the path.
	if err != nil {
		missing("this machine gives no terminal: %v", err)
	}

	t.Cleanup(func() { _ = terminal.Close() })

	return terminal
}

func TestWidth(t *testing.T) {
	t.Parallel()

	terminal := open(t)

	for _, test := range []struct{ columns, want int }{{132, 132}, {40, 40}, {1, 1}, {65535, 65535}, {0, 80}} {
		// As the kernel has it: the rows first.
		wanted := [4]uint16{24, uint16(test.columns)}                                          //nolint:gosec // They all fit.
		if err := control(terminal, syscall.TIOCSWINSZ, unsafe.Pointer(&wanted)); err != nil { //nolint:gosec // The kernel fills or reads exactly this.
			t.Fatal(err)
		}

		if columns, is := Width(terminal); columns != test.want || !is {
			t.Errorf("with %d columns, Width = %d, %t, want %d", test.columns, columns, is, test.want)
		}
	}

	// Standard output is mostly opened for writing alone.
	writes, err := os.OpenFile(terminal.Name(), os.O_WRONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writes.Close() //nolint:errcheck // Nothing was written.

	if columns, is := Width(writes); columns != 80 || !is {
		t.Errorf("for writing alone, Width = %d, %t", columns, is)
	}

	if err := terminal.Close(); err != nil {
		t.Fatal(err)
	}

	assertNone(t, "a closed terminal", terminal)
}

func assertNone(t *testing.T, name string, file *os.File) {
	t.Helper()

	if columns, is := Width(file); columns != 0 || is {
		t.Errorf("%s: Width = %d, %t, want no terminal", name, columns, is)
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
