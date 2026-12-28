package command

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// TestProbeZombieGroup is temporary. It fails on purpose, so that CI shows what
// the system answers for a group whose only member is a zombie.
func TestProbeZombieGroup(t *testing.T) {
	t.Parallel()

	process, err := os.StartProcess("/bin/sh", []string{"sh", "-c", "exit 0"}, &os.ProcAttr{
		Sys: &syscall.SysProcAttr{Setpgid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	state := ""
	for !strings.HasPrefix(state, "Z") {
		output, err := exec.CommandContext(t.Context(), "ps", "-o", "stat=", "-p", strconv.Itoa(process.Pid)).Output() //nolint:gosec // a process id
		if err != nil {
			t.Fatal(err)
		}
		state = strings.TrimSpace(string(output))
	}
	for _, signal := range []syscall.Signal{0, syscall.SIGTERM, syscall.SIGKILL} {
		t.Logf("%s: state %s, kill(-group, %d) = %v, kill(pid, %d) = %v", runtime.GOOS, state,
			signal, syscall.Kill(-process.Pid, signal), signal, syscall.Kill(process.Pid, signal))
	}
	if _, err := process.Wait(); err != nil {
		t.Error(err)
	}
	t.Fatalf("%s: after the wait, kill(-group, 0) = %v", runtime.GOOS, syscall.Kill(-process.Pid, 0))
}
