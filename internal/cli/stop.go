package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// Stops says when a run is told to stop. The context ends first, and the channel
// is closed if womm is told again. Neither happens any more once end has returned.
type Stops func(ctx context.Context) (run context.Context, stopNow <-chan struct{}, end func())

// stopsOnSignals catches the signals that end a run, so that womm can put away its
// clean copy, which can hold secrets. After end, a signal ends womm at once again.
func stopsOnSignals(ctx context.Context) (run context.Context, stopNow <-chan struct{}, end func()) {
	run, cancel := context.WithCancelCause(ctx)
	atOnce := make(chan struct{})
	signals := make(chan os.Signal, 8)

	for _, each := range []os.Signal{os.Interrupt, syscall.SIGHUP, syscall.SIGTERM} {
		// One that womm was started without, as with nohup, stays ignored.
		if !signal.Ignored(each) {
			signal.Notify(signals, each)
		}
	}

	// A write to a reader that went away then fails and does not end womm, until it
	// exits. Ignoring the signal would pass that on to every command of the project.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)

	var watch sync.WaitGroup

	watch.Go(func() { hear(signals, cancel, atOnce) })

	return run, atOnce, func() {
		signal.Stop(signals)
		// Those that came before are still heard.
		close(signals)
		watch.Wait()
	}
}

// hear ends the context at the first signal and closes the channel at the second.
// Further ones do nothing.
func hear(signals <-chan os.Signal, cancel context.CancelCauseFunc, atOnce chan<- struct{}) {
	told, hungUp := 0, false

	for received := range signals {
		// A terminal that closes can send this more than once.
		if received == syscall.SIGHUP && hungUp {
			continue
		}

		hungUp = received == syscall.SIGHUP
		told++

		switch told {
		case 1:
			cancel(fmt.Errorf("%s signal", received))
		case 2:
			close(atOnce)
		}
	}
}

// sayStopping tells the user what womm waits for after each request to stop, until
// nothing is left to wait for. It closes said after the first time, or once there will be none.
func sayStopping(ctx context.Context, stopNow, ended <-chan struct{}, said chan<- struct{}, stderr io.Writer) {
	if !comes(ctx.Done(), ended) {
		close(said)

		return
	}

	report(stderr, "stopping: waiting for what is running to end. Press Ctrl-C again to stop it at once.\n")
	close(said)

	if comes(stopNow, ended) {
		report(stderr, "stopping at once. If womm does not end, end it with `kill -9` and its process id. Whatever the checks started may then go on until you stop it. The next run in this folder removes the clean copy once that has ended.\n")
	}
}

// comes waits for one of two channels, and says whether the first is closed.
func comes(wanted, ended <-chan struct{}) bool {
	select {
	case <-wanted:
		return true
	case <-ended:
	}

	select {
	case <-wanted:
		return true
	default:
		return false
	}
}
