package e2e

import (
	"bufio"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// durations matches what womm prints for the time that something took.
var durations = regexp.MustCompile(`\b(\d+m )?\d+s\b`)

const notMarked = "Not marked: --no-mark was given\n"

// result is what a user gets from womm.
type result struct {
	code           int
	stdout, stderr string
}

func finish(t *testing.T, cmd *exec.Cmd) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	return result{exitCode(t, cmd.Run()), stdout.String(), stderr.String()}
}

func exitCode(t *testing.T, err error) int {
	t.Helper()

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	} else if err != nil {
		t.Error(err)
	}

	return 0
}

// assert checks the exit code, that standard output is as given but for the
// durations, and that standard error has the text, or is empty if that is.
func (r result) assert(t *testing.T, code int, stdout, stderr string) {
	t.Helper()

	if r.code != code {
		t.Errorf("exit code %d, want %d", r.code, code)
	}

	if got := durations.ReplaceAllString(r.stdout, "0s"); got != stdout {
		t.Errorf("standard output %q, want %q", got, stdout)
	}

	if !strings.Contains(r.stderr, stderr) || stderr == "" && r.stderr != "" {
		t.Errorf("standard error %q, want %q", r.stderr, stderr)
	}
}

func assertGone(t *testing.T, folder string) {
	t.Helper()

	if _, err := os.Lstat(folder); !filepath.IsAbs(folder) || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the clean copy %q is still there: %v", folder, err)
	}
}

func TestRun(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)

	// All but the first are tested with --base none.
	for _, tt := range []struct {
		name, config   string
		code           int
		stdout, stderr string
	}{
		{
			"pass", "checks: [{name: unit, run: 'echo \"$WOMM_ROOT\"; cat file'}]", 0,
			"LGTM  1 check passed in 0s\n" + notMarked, "",
		},
		{
			"fail", "checks: [{name: unit, run: 'echo first; yes | head -n 40; exit 3'}]", 1,
			"1 of 1 check did not pass, after 0s\n" + notMarked, "",
		},
		{
			"edit", "checks: [{name: unit, run: echo >> file}]", 1,
			"1 of 1 check did not pass, after 0s\n" + notMarked, "",
		},
		{"missing copy file", "copy: [.env]\nchecks: [{name: unit, run: 'true'}]", 4, "", ".env"},
		{"invalid", "checks: []", 2, "", "womm cannot use womm.yml in commit "},
	} {
		repo.Write("womm.yml", "version: 1\nbase: main\n"+tt.config+"\n")
		repo.Write("file", "committed\n")
		repo.Commit(tt.name)
		repo.Write("file", "not committed\n")

		args := []string{"--no-mark"}
		if tt.name != "pass" {
			args = append(args, "--base", "none")
		}

		gittest.AssertUnchanged(t, repo.Dir(), func() {
			t.Log(tt.name)
			finish(t, womm(t, repo, args...)).assert(t, tt.code, tt.stdout, tt.stderr)
		})

		switch tt.name {
		case "pass":
			folder, seen, _ := strings.Cut(finish(t, womm(t, repo, "logs", "unit")).stdout, "\n")
			assertGone(t, folder)

			if seen != "committed\n" {
				t.Errorf("the check saw %q", seen)
			}
		case "fail":
			finish(t, womm(t, repo, "logs", "unit")).assert(t, 0, "first\n"+strings.Repeat("y\n", 40), "")
		}
	}
}

func TestRunOnABranch(t *testing.T) {
	t.Parallel()

	origin := gittest.New(t)
	origin.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: 'cat *.txt'}]\n")
	origin.Commit("start")

	project := origin.Clone()
	project.Checkout("feature")
	project.Write("b.txt", "from the branch\n")
	project.Commit("feature")

	origin.Write("a.txt", "from the base\n")
	origin.Commit("behind")

	finish(t, womm(t, project, "--no-mark")).assert(t, 0,
		"LGTM  1 check passed in 0s, for the merge result\n"+notMarked, "")
	finish(t, womm(t, project, "logs", "unit")).assert(t, 0, "from the base\nfrom the branch\n", "")

	origin.Write("b.txt", "from the base\n")
	origin.Commit("conflict")

	finish(t, womm(t, project, "--no-mark")).assert(t, 4, "", "the branch conflicts with its base")
}

// held is a womm whose check has started and goes on.
type held struct {
	cmd            *exec.Cmd
	stdout, stderr bytes.Buffer
	// events has a line for each thing that the test waits for.
	events *bufio.Reader
	// folder is that of the clean copy.
	folder string
	exited chan error
}

// hold starts a womm whose check writes to a named pipe. It fails if womm ends
// before that, and does not wait for ever.
func hold(t *testing.T, cmd *exec.Cmd, path string) *held {
	t.Helper()

	pipe := openPipe(t, path)
	h := &held{cmd: cmd, events: bufio.NewReader(pipe), exited: make(chan error, 1)}

	cmd.Stderr = &h.stderr
	if cmd.Stdout == nil {
		cmd.Stdout = &h.stdout
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	go func() {
		h.exited <- cmd.Wait()

		_, _ = pipe.WriteString("womm ended\n")
	}()

	h.folder = h.next(t, "started ")

	return h
}

// openPipe opens a named pipe for both, so that neither side waits for the other
// to open it.
func openPipe(t *testing.T, path string) *os.File {
	t.Helper()

	pipe, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The path is in the test's own folder.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = pipe.Close() })

	return pipe
}

// next waits for an event and returns what its line has after the name.
func (h *held) next(t *testing.T, name string) string {
	t.Helper()

	line, err := h.events.ReadString('\n')

	rest, ok := strings.CutPrefix(line, name)
	if err != nil || !ok {
		t.Fatalf("%q and %v, want %q", line, err, name)
	}

	return strings.TrimSpace(rest)
}

func (h *held) signal(t *testing.T, sent syscall.Signal) {
	t.Helper()

	if err := h.cmd.Process.Signal(sent); err != nil {
		t.Error(err)
	}
}

func (h *held) finish(t *testing.T) result {
	t.Helper()
	h.next(t, "womm ended")

	return result{exitCode(t, <-h.exited), h.stdout.String(), h.stderr.String()}
}

// Every command here ends by itself soon after womm would be killed.
func TestStoppedRun(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	folder := gittest.TempDir(t)
	events, release := filepath.Join(folder, "events"), filepath.Join(folder, "release")

	if err := errors.Join(syscall.Mkfifo(events, 0o600), syscall.Mkfifo(release, 0o600)); err != nil {
		t.Fatal(err)
	}

	commit := func(check, after string) {
		repo.Write("check", check)
		repo.Write("after", after)
		repo.Write("womm.yml", "version: 1\nbase: main\nenv: {set: {EVENTS: '"+events+"', RELEASE: '"+release+"'}}\n"+
			"after: [sh after]\nchecks: [{name: unit, run: exec sh check}]\n")

		repo.Commit("checks")
	}

	const (
		started = `echo "started $WOMM_ROOT" > "$EVENTS"` + "\n"
		first   = "womm: stopping: waiting for what is running to end. Press Ctrl-C again to stop it at once.\n"
		last    = ", so no result counts. Run womm again to start over.\n"
	)

	commit(started+"exec sleep 40\n", `echo cleared > "$EVENTS"`)

	t.Log("a second womm, and one signal")

	h := hold(t, womm(t, repo, "--no-mark"), events)
	finish(t, womm(t, repo, "--no-mark")).assert(t, 4, "", "is in use, most likely by another womm run")
	h.signal(t, syscall.SIGINT)
	h.next(t, "cleared")
	h.finish(t).assert(t, 130, "Stopped after 0s, so no result counts\n"+notMarked, first+"womm: stopped (interrupt signal)"+last)
	assertGone(t, h.folder)

	// Without the second signal, after would go on for longer than the test allows.
	commit(started+"exec sleep 40\n", "trap '' TERM\necho clearing > \"$EVENTS\"\nsleep 40\n")

	t.Log("two signals")

	h = hold(t, womm(t, repo, "--no-mark"), events)
	h.signal(t, syscall.SIGTERM)
	h.next(t, "clearing")
	h.signal(t, syscall.SIGHUP)

	if got := h.finish(t); got.code != 130 || !strings.HasPrefix(got.stderr, first+"womm: stopping at once. ") || !strings.HasSuffix(got.stderr, "womm: stopped (terminated signal)"+last) {
		t.Errorf("exit code %d and standard error %q", got.code, got.stderr)
	}

	commit(started+"read -r line < \"$RELEASE\"\n", "true\n")

	t.Log("no reader, and a signal that womm was started without")

	gate := openPipe(t, release)

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	cmd := womm(t, repo)
	cmd.Path, cmd.Args, cmd.Stdout = "/bin/sh", []string{"sh", "-c", `trap '' HUP; exec "$0" --no-mark`, program}, writer

	h = hold(t, cmd, events)
	if err = errors.Join(reader.Close(), writer.Close()); err != nil {
		t.Error(err)
	}

	h.signal(t, syscall.SIGHUP)

	if _, err = gate.WriteString("go on\n"); err != nil {
		t.Error(err)
	}

	h.finish(t).assert(t, 0, "", "")
	assertGone(t, h.folder)
}
