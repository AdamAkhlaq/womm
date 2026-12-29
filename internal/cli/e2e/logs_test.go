package e2e

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestLogs(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)

	output, err := womm(t, repo, "logs").CombinedOutput()
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 4 || !strings.Contains(string(output), "Run womm here first") {
		t.Errorf("without a run: %v, with the output %q", err, output)
	}

	const logged = "\x1b[31mred\x1b[0m\r\n\xff no line break"

	addLog(t, repo, logged)

	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"logs"}, "==> check \"unit\" <==\n" + logged},
		{[]string{"logs", "unit"}, logged},
	} {
		output, err := womm(t, repo, tt.args...).CombinedOutput()
		if err != nil || string(output) != tt.want {
			t.Errorf("%v: %v, with the output %q, want %q", tt.args, err, output, tt.want)
		}
	}
}

func TestUsageErrorGoesToStandardError(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)

	for command, args := range map[string][]string{"womm": {"--nope"}, "womm logs": {"logs", "--nope"}} {
		var stdout, stderr bytes.Buffer

		cmd := womm(t, repo, args...)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr

		err := cmd.Run()
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 2 || stdout.Len() > 0 {
			t.Errorf("%s ended with %v and the standard output %q, want exit code 2 and nothing", command, err, stdout.String())
		}

		want := "womm: flag provided but not defined: -nope\nRun `" + command + " --help` to see what " + command + " accepts.\n"
		if stderr.String() != want {
			t.Errorf("%s: standard error %q, want %q", command, stderr.String(), want)
		}
	}
}

// The program script gives womm a real terminal.
func TestLogsOnATerminal(t *testing.T) {
	t.Parallel()

	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script is not installed")
	}

	// Never closed before script ends, or script would send an end of file.
	stdin, unused, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()  //nolint:errcheck // nothing goes through it
	defer unused.Close() //nolint:errcheck // nothing goes through it

	repo := gittest.New(t)
	addLog(t, repo, "\x1b[31mred\x1b[0m \x1b]0;title\a end\n")

	cmd := womm(t, repo, "logs", "unit")
	if runtime.GOOS == "darwin" {
		cmd.Args = []string{script, "-q", os.DevNull, program, "logs", "unit"}
	} else {
		cmd.Args = []string{script, "--quiet", "--return", "--command", "'" + program + "' logs unit", os.DevNull}
	}

	cmd.Path = script
	cmd.Stdin = stdin

	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "red ^[]0;title^G end\r\n") {
		t.Errorf("%v, with the output %q", err, output)
	}
}

func TestReaderGoesAway(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	// More than a pipe holds, so womm is still writing when the reader goes away.
	addLog(t, repo, strings.Repeat("line\n", 1<<20))

	var stderr bytes.Buffer

	cmd := womm(t, repo, "logs", "unit")
	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	if _, err := io.ReadFull(stdout, make([]byte, 5)); err != nil {
		t.Error(err)
	}

	if err := stdout.Close(); err != nil {
		t.Error(err)
	}

	assertSignalled(t, cmd.Wait(), syscall.SIGPIPE)

	if stderr.Len() > 0 {
		t.Errorf("unexpected standard error: %q", stderr.String())
	}
}

func TestInterruptedWhileTheReaderIsSlow(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	addLog(t, repo, strings.Repeat("line\n", 1<<20))

	cmd := womm(t, repo, "logs", "unit")

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	// From here on nothing is read, so womm fills the pipe and waits.
	if _, err := io.ReadFull(stdout, make([]byte, 5)); err != nil {
		t.Error(err)
	}

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Error(err)
	}

	assertSignalled(t, cmd.Wait(), syscall.SIGINT)
}

func TestInterruptedWhileGitRuns(t *testing.T) {
	t.Parallel()

	for _, sent := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM} {
		t.Run(sent.String(), func(t *testing.T) {
			t.Parallel()
			interruptWhileGitRuns(t, sent)
		})
	}
}

func interruptWhileGitRuns(t *testing.T, sent syscall.Signal) {
	t.Helper()

	repo := gittest.New(t)
	folder := gittest.TempDir(t)
	started := filepath.Join(folder, "started")

	if err := syscall.Mkfifo(started, 0o600); err != nil {
		t.Fatal(err)
	}

	// Says that it runs, then waits to be stopped. It leaves no process behind.
	script := "#!/bin/sh\necho started > '" + started + "'\nexec tail -f /dev/null\n"
	if err := os.WriteFile(filepath.Join(folder, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	cmd := womm(t, repo, "logs")
	cmd.Env = append(cmd.Env, "PATH="+folder+":/usr/bin:/bin")

	var output bytes.Buffer

	cmd.Stdout, cmd.Stderr = &output, &output

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	// Waits until the stand-in for git writes to it.
	if _, err := os.ReadFile(started); err != nil { //nolint:gosec // The path is in the test's own folder.
		t.Error(err)
	}

	if err := cmd.Process.Signal(sent); err != nil {
		t.Error(err)
	}

	err := cmd.Wait()
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 130 || output.Len() > 0 {
		t.Errorf("womm ended with %v and the output %q, want exit code 130 and nothing", err, output.String())
	}
}

// assertSignalled checks that a signal ended womm, which a shell reports as 128
// and the number of the signal.
func assertSignalled(t *testing.T, err error, want syscall.Signal) {
	t.Helper()

	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		t.Errorf("womm ended with %v, want the signal %v", err, want)

		return
	}

	if status, ok := exit.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != want {
		t.Errorf("womm ended with %v, want the signal %v", err, want)
	}
}
