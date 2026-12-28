package runlog

import (
	"fmt"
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
