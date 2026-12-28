package runlog

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"testing"
	"time"
)

// mostMemory is many times what the tests use.
const mostMemory = 512 << 20

// TestMain ends the tests if they take up too much memory. A fault in code that
// has to work in bounded memory then fails here, and does not exhaust the machine.
func TestMain(m *testing.M) {
	checkThatReadingEnds()

	go func() {
		sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}

		for range time.Tick(10 * time.Millisecond) {
			metrics.Read(sample)

			if used := sample[0].Value.Uint64(); used > mostMemory {
				// Shows which test it was.
				debug.SetTraceback("all")
				panic(fmt.Sprintf("the tests hold %d bytes of memory, more than the %d allowed", used, mostMemory))
			}
		}
	}()

	os.Exit(m.Run())
}

// ending is a log with one line, at the end of which it fails. A reader that takes
// no notice is stopped at once, where another log would keep it busy for ever.
type ending struct {
	failure error
	reads   int
}

func (e *ending) Read(block []byte) (int, error) {
	e.reads++

	switch {
	case e.reads == 1:
		return copy(block, "line\n"), nil
	case e.reads > 10:
		panic(fmt.Sprintf("the log is still being read after its end, which was: %v", e.failure))
	default:
		return 0, e.failure
	}
}

// checkThatReadingEnds comes before every test, or one of them could hang first.
func checkThatReadingEnds() {
	for _, failure := range []error{io.EOF, errBroken} {
		_, _, findErr := findTail(&ending{failure: failure}, 1)
		_, _, readErr := readLines(&ending{failure: failure}, 1)

		for _, err := range []error{findErr, readErr} {
			if errors.Is(err, errBroken) != errors.Is(failure, errBroken) {
				panic(fmt.Sprintf("reading a log that ends with %v gave %v", failure, err))
			}
		}
	}
}
