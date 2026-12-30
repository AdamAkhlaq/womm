package e2e

import (
	"bufio"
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
		finish(t, womm(t, repo, tt.args...)).assert(t, 0, tt.want, "womm: these logs are from run raaaaaaaaaaaa. ")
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

		want := "womm: there is no flag \"--nope\"\nRun `" + command + " --help` to see what " + command + " accepts.\n"
		if stderr.String() != want {
			t.Errorf("%s: standard error %q, want %q", command, stderr.String(), want)
		}
	}
}

// The program script gives womm a real terminal. Linux and macOS both have it, so
// a test without it is a failure: nothing else shows that womm finds a terminal.
func TestLogsOnATerminal(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	addLog(t, repo, "\x1b[31mred\x1b[0m \x1b]0;title\a end\n")

	// Not /dev/null, which womm takes for a terminal.
	file := filepath.Join(t.TempDir(), "stderr")

	for name, redirection := range map[string]string{"all": "", "standard error in a file": " 2>'" + file + "'"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			output, err := onATerminal(t, repo, "'"+program+"' logs unit"+redirection)
			if err != nil || !strings.Contains(output, "red ^[]0;title^G end\r\n") {
				t.Errorf("%v, with the output %q", err, output)
			}
		})
	}
}

// onATerminal runs a shell command whose standard output is a terminal.
func onATerminal(t *testing.T, repo *gittest.Repo, command string) (string, error) {
	t.Helper()

	script, err := exec.LookPath("script")
	if err != nil {
		t.Fatal(err)
	}

	// Never closed before script ends, or script would send an end of file.
	stdin, unused, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()  //nolint:errcheck // nothing goes through it
	defer unused.Close() //nolint:errcheck // nothing goes through it

	cmd := womm(t, repo)

	cmd.Path = script
	cmd.Args = []string{script, "--quiet", "--return", "--command", command, os.DevNull}
	cmd.Stdin = stdin

	if runtime.GOOS == "darwin" {
		cmd.Args = []string{script, "-q", os.DevNull, "/bin/sh", "-c", command}
	}

	output, err := cmd.CombinedOutput()

	return string(output), err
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

	if !strings.HasPrefix(stderr.String(), "womm: these logs are from run ") || strings.Count(stderr.String(), "\n") != 1 {
		t.Errorf("unexpected standard error: %q", stderr.String())
	}
}

func TestReaderOfStandardErrorIsGone(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	addLog(t, repo, "ok\n")

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close() //nolint:errcheck // nothing goes through it

	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}

	cmd := womm(t, repo, "logs", "unit")
	cmd.Stderr = writer

	if output, err := cmd.Output(); err != nil || string(output) != "ok\n" {
		t.Errorf("%v, with the output %q", err, output)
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

	for _, tt := range []struct {
		command string
		sent    syscall.Signal
	}{
		{"version", syscall.SIGINT},
		{"version", syscall.SIGHUP},
		{"version", syscall.SIGTERM},
		{"rev-parse", syscall.SIGINT},
	} {
		t.Run(tt.command+" "+tt.sent.String(), func(t *testing.T) {
			t.Parallel()
			interruptWhileGitRuns(t, tt.command, tt.sent)
		})
	}
}

// interruptWhileGitRuns sends womm a signal while a stand-in for git is busy with
// a command. It fails if womm ends before that, and does not wait for ever.
func interruptWhileGitRuns(t *testing.T, command string, sent syscall.Signal) {
	t.Helper()

	folder := gittest.TempDir(t)
	path := filepath.Join(folder, "events")

	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	// Open for both, so that neither side waits for the other to open it.
	events, openErr := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The path is in the test's own folder.
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer events.Close() //nolint:errcheck // nothing is kept in it

	// It ends by itself soon after womm would be killed, even if this test is
	// killed too. So no test sends a signal to its process group, whose number would
	// have to come from what the script prints.
	script := `#!/bin/sh
case " $* " in
*" ` + command + ` "*) echo started > '` + path + `'; exec sleep 40 ;;
*" version "*) echo "git version 2.38.0" ;;
esac
`
	writeProgram(t, filepath.Join(folder, "git"), script)

	cmd := womm(t, gittest.Open(t, folder), "logs")
	cmd.Env = append(cmd.Env, "PATH="+folder+":/usr/bin:/bin")

	var output bytes.Buffer

	cmd.Stdout, cmd.Stderr = &output, &output

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	ended := make(chan error, 1)

	go func() {
		ended <- cmd.Wait()

		_, _ = events.WriteString("ended\n")
	}()

	event, readErr := bufio.NewReader(events).ReadString('\n')
	if readErr != nil || event != "started\n" {
		t.Fatalf("womm did not start git: %v, %q, it ended with %v and the output %q", readErr, event, <-ended, output.String())
	}

	if err := cmd.Process.Signal(sent); err != nil {
		t.Error(err)
	}

	err := <-ended
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 130 || output.Len() > 0 {
		t.Errorf("womm ended with %v and the output %q, want exit code 130 and nothing", err, output.String())
	}
}

func writeProgram(t *testing.T, path, content string) {
	t.Helper()

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(path, []byte(content), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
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
