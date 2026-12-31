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

func TestSize(t *testing.T) {
	t.Parallel()

	terminal := open(t)

	for _, test := range []struct{ rows, columns, wantRows, wantColumns int }{
		{50, 132, 50, 132}, {1, 40, 1, 40}, {65535, 1, 65535, 1}, {2, 65535, 2, 65535}, {0, 40, 24, 40}, {50, 0, 50, 80}, {0, 0, 24, 80},
	} {
		// As the kernel has it: the rows first.
		wanted := [4]uint16{uint16(test.rows), uint16(test.columns)}                           //nolint:gosec // They all fit.
		if err := control(terminal, syscall.TIOCSWINSZ, unsafe.Pointer(&wanted)); err != nil { //nolint:gosec // The kernel fills or reads exactly this.
			t.Fatal(err)
		}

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
