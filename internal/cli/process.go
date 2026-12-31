package cli

import (
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	// Live is for live lines. Nil is for no terminal.
	Live *Live
	// Stops is how a run is told to stop.
	Stops Stops
}

// System returns the process as it really is.
func System() *Process {
	return &Process{
		Dir:      ".",
		Environ:  os.Environ(),
		CacheDir: storage.CacheDir,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		Terminal: maybeTerminal(os.Stdout),
		Live:     realLive(),
		Stops:    stopsOnSignals,
	}
}

// signalDelay is more than a signal needs to arrive on a machine that is not very busy.
const signalDelay = 200 * time.Millisecond

// Live is what womm asks about Stdout to draw live lines there, and the time.
type Live struct {
	// Size returns the size of the terminal at this moment, and false if it is none.
	Size func() (columns, rows int, isTerminal bool)
	// Behind reports whether another job has the terminal at this moment.
	Behind func() bool
	// Both is true if Stderr is a terminal too, which is then most likely the same.
	Both bool
	// Continued returns a function that reports whether womm was stopped, as with Ctrl-Z,
	// and goes on since the last call, and one that ends this. If it is late, womm may have
	// been stopped until this moment, and the first waits a little for the signal.
	Continued func() (continued func(late bool) bool, end func())
	// Ticks returns a channel that says when to look again, and a function that ends this.
	Ticks func(every time.Duration) (ticks <-chan time.Time, end func())
	Now   func() time.Time
}

func realLive() *Live {
	_, _, both := terminal.Size(os.Stderr)

	return &Live{
		Size:      func() (columns, rows int, isTerminal bool) { return terminal.Size(os.Stdout) },
		Behind:    func() bool { return terminal.IsBehind(os.Stdout) },
		Both:      both,
		Continued: continuedOnSignal,
		Ticks: func(every time.Duration) (ticks <-chan time.Time, end func()) {
			ticker := time.NewTicker(every)

			return ticker.C, ticker.Stop
		},
		Now: time.Now,
	}
}

func continuedOnSignal() (continued func(late bool) bool, end func()) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGCONT)

	return func(late bool) bool { return arrives(signals, late, signalDelay) }, func() { signal.Stop(signals) }
}

// arrives reports whether there is a signal. If it is late, womm waits for one, but no
// longer than the delay.
func arrives(signals <-chan os.Signal, late bool, delay time.Duration) bool {
	select {
	case <-signals:
		return true
	default:
	}

	if !late {
		return false
	}

	select {
	case <-signals:
		return true
	case <-time.After(delay):
		return false
	}
}

// maybeTerminal is also true for other devices, such as /dev/null. The standard
// library cannot tell them apart, and what is safe for a terminal does no harm
// there.
func maybeTerminal(file *os.File) bool {
	info, err := file.Stat()

	return err != nil || info.Mode()&os.ModeCharDevice != 0
}
