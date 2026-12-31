package cli

import (
	"io"
	"os"

	"github.com/AdamAkhlaq/womm/internal/storage"
	"github.com/AdamAkhlaq/womm/internal/terminal"
)

// Process is what a command of womm knows about the process it runs in. No
// command looks any of it up itself.
type Process struct {
	// Dir is the folder womm was started in.
	Dir string
	// Environ is the environment, as os.Environ gives it.
	Environ []string
	// CacheDir finds the user's cache folder.
	CacheDir func() (string, error)
	Stdout   io.Writer
	Stderr   io.Writer
	// Terminal is false only if Stdout is certain not to be a terminal.
	Terminal bool
	// TerminalSize returns the size of the terminal that Stdout is at this moment, and
	// false if it is none. Nil is for no terminal.
	TerminalSize func() (columns, rows int, isTerminal bool)
	// Stops is how a run is told to stop.
	Stops Stops
}

// System returns the process as it really is.
func System() *Process {
	return &Process{
		Dir:          ".",
		Environ:      os.Environ(),
		CacheDir:     storage.CacheDir,
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
		Terminal:     maybeTerminal(os.Stdout),
		TerminalSize: func() (columns, rows int, isTerminal bool) { return terminal.Size(os.Stdout) },
		Stops:        stopsOnSignals,
	}
}

// maybeTerminal is also true for other devices, such as /dev/null. The standard
// library cannot tell them apart, and what is safe for a terminal does no harm
// there.
func maybeTerminal(file *os.File) bool {
	info, err := file.Stat()

	return err != nil || info.Mode()&os.ModeCharDevice != 0
}
