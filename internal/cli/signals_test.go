package cli

import (
	"maps"
	"runtime"
	"syscall"
	"testing"
)

// The numbers are written out, because a table of constants could only repeat a
// wrong name. The tests of each system check its own.
func TestSignalNames(t *testing.T) {
	t.Parallel()

	want := map[syscall.Signal]string{
		1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP", 6: "SIGABRT", 8: "SIGFPE", 9: "SIGKILL", 11: "SIGSEGV",
		13: "SIGPIPE", 14: "SIGALRM", 15: "SIGTERM", 24: "SIGXCPU", 25: "SIGXFSZ", 26: "SIGVTALRM", 27: "SIGPROF",
	}
	own := map[string]map[syscall.Signal]string{
		"linux":  {7: "SIGBUS", 10: "SIGUSR1", 12: "SIGUSR2", 31: "SIGSYS"},
		"darwin": {10: "SIGBUS", 12: "SIGSYS", 30: "SIGUSR1", 31: "SIGUSR2"},
	}
	maps.Copy(want, own[runtime.GOOS])

	if !maps.Equal(signalNames, want) {
		t.Errorf("%v, want %v", signalNames, want)
	}
}
