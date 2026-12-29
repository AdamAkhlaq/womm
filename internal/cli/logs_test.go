package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	firstID  = "raaaaaaaaaaaa"
	secondID = "rbbbbbbbbbbbb"
)

func TestLogsOfEveryCommand(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	old := project.startRun(t, project.repo.Dir(), firstID)
	writeLog(t, old, runlog.Check("old"), "of an older run\n")

	run := project.startRun(t, project.repo.Dir(), secondID)
	writeLog(t, run, runlog.After(1), "stopped\n")
	writeLog(t, run, runlog.Check("unit"), "no line break at the end")
	writeLog(t, run, runlog.Check("lint"), "")
	writeLog(t, run, runlog.Before(1), "started\n")
	writeLog(t, run, runlog.Setup(), "installed\n")
	writeLog(t, run, runlog.Versions(1), "go1.27.5\n")

	execute(t, project.process(project.repo.Dir()), "logs").assertShown(t, `==> versions command 1 <==
go1.27.5
==> setup <==
installed
==> before command 1 <==
started
==> check "lint" <==
==> check "unit" <==
no line break at the end
==> after command 1 <==
stopped
`)
}

func TestLogsByName(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	run := project.startRun(t, project.repo.Dir(), firstID)
	writeLog(t, run, runlog.Versions(1), "v1\n")
	writeLog(t, run, runlog.Versions(2), "v2\n")
	writeLog(t, run, runlog.Setup(), "installed\n")
	writeLog(t, run, runlog.Before(1), "b1\n")
	writeLog(t, run, runlog.Check("unit"), "\x1b[31mred\x1b[0m")
	writeLog(t, run, runlog.Check("versions"), "a check\n")

	tests := []struct {
		args string
		want string
	}{
		{"unit", "\x1b[31mred\x1b[0m"},
		{"setup", "installed\n"},
		{"before", "b1\n"},
		{"versions command 2", "v2\n"},
		{"versions", "==> versions command 1 <==\nv1\n==> versions command 2 <==\nv2\n==> check \"versions\" <==\na check\n"},
	}
	for _, tt := range tests {
		t.Run(tt.args, func(t *testing.T) {
			t.Parallel()
			execute(t, project.process(project.repo.Dir()), "logs", tt.args).assertShown(t, tt.want)
		})
	}

	for _, name := range []string{"nope", "after", "../setup", "version", ""} {
		t.Run("unknown "+name, func(t *testing.T) {
			t.Parallel()

			got := execute(t, project.process(project.repo.Dir()), "logs", name)
			got.assertFailed(t, `no log of check "`+name+`"`,
				`versions command 1, versions command 2, setup, before command 1, check "unit", check "versions"`)

			if got.stdout != "" {
				t.Errorf("unexpected standard output: %q", got.stdout)
			}
		})
	}
}

func TestLogsBelongToTheWorkingFolder(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	project.repo.Write("sub/folder/file", "")

	worktree := project.repo.AddWorktree("feature")
	worktree.Write("sub/file", "")

	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), "main\n")
	writeLog(t, project.startRun(t, worktree.Dir(), secondID), runlog.Check("unit"), "linked\n")

	tests := []struct {
		name   string
		folder string
		want   string
	}{
		{"root", project.repo.Dir(), "main\n"},
		{"subfolder", filepath.Join(project.repo.Dir(), "sub", "folder"), "main\n"},
		{"linked worktree", worktree.Dir(), "linked\n"},
		{"subfolder of a linked worktree", filepath.Join(worktree.Dir(), "sub"), "linked\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			execute(t, project.process(tt.folder), "logs", "unit").assertShown(t, tt.want)
		})
	}
}

func TestLogsWriteNothingIntoTheProject(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	project.repo.Write("file", "")
	project.repo.Commit("second")
	project.repo.MakeIndexStale("file")
	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), "ok\n")

	gittest.AssertUnchanged(t, project.repo.Dir(), func() {
		execute(t, project.process(project.repo.Dir()), "logs", "unit").assertShown(t, "ok\n")
	})
}

func TestLogsCannotBeFound(t *testing.T) {
	t.Parallel()

	project := newProject(t)

	tests := []struct {
		name   string
		change func(*Process)
		want   string
	}{
		{"no run yet", func(*Process) {}, "Run womm here first"},
		{"not a repository", func(p *Process) { p.Dir = gittest.TempDir(t) }, git.ErrNotRepository.Error()},
		{"no git", func(p *Process) { p.Environ = []string{"PATH="} }, git.ErrNotInstalled.Error()},
		{"no cache folder", func(p *Process) {
			p.CacheDir = func() (string, error) { return "", storage.ErrNoCacheDir }
		}, storage.ErrNoCacheDir.Error()},
		{"unusable storage", func(p *Process) {
			p.CacheDir = func() (string, error) { return project.repo.Dir(), nil }
		}, storage.ErrInsideProject.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			process := project.process(project.repo.Dir())
			tt.change(process)
			execute(t, process, "logs").assertFailed(t, tt.want)
		})
	}
}

func TestNewestRunHasNoLogs(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), "of an older run\n")
	project.startRun(t, project.repo.Dir(), secondID)

	for _, args := range [][]string{{"logs"}, {"logs", "unit"}} {
		got := execute(t, project.process(project.repo.Dir()), args...)
		got.assertFailed(t, "wait", "run womm again")

		if got.stdout != "" {
			t.Errorf("%v showed %q", args, got.stdout)
		}
	}
}

// hook is a writer that does something before the first write.
type hook struct {
	strings.Builder

	before func()
}

func (h *hook) Write(block []byte) (int, error) {
	if h.before != nil {
		h.before()
		h.before = nil
	}

	return h.Builder.Write(block)
}

func TestRunIsRemovedWhileItIsShown(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	older := project.startRun(t, project.repo.Dir(), firstID)
	writeLog(t, older, runlog.Check("lint"), "of an older run\n")

	run := project.startRun(t, project.repo.Dir(), secondID)
	writeLog(t, run, runlog.Setup(), "installed\n")
	writeLog(t, run, runlog.Check("unit"), "ok\n")

	process := project.process(project.repo.Dir())
	stdout := &hook{before: func() {
		if err := os.RemoveAll(filepath.Dir(logPath(t, run, runlog.Setup()))); err != nil {
			t.Error(err)
		}
	}}
	process.Stdout = stdout

	execute(t, process, "logs").assertFailed(t, secondID, "have been removed")

	if got, want := stdout.String(), "==> setup <==\ninstalled\n"; got != want {
		t.Errorf("standard output %q, want %q", got, want)
	}
}

func TestLogGrowsWhileItIsShown(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	run := project.startRun(t, project.repo.Dir(), firstID)
	writeLog(t, run, runlog.Check("unit"), "so far\n")

	process := project.process(project.repo.Dir())
	stdout := &hook{before: func() { writeLog(t, run, runlog.Check("unit"), "so far\nand more\n") }}
	process.Stdout = stdout

	if got := execute(t, process, "logs"); got.code != exitOK || got.stderr != "" {
		t.Errorf("exit code %d and standard error %q", got.code, got.stderr)
	}

	if got, want := stdout.String(), "==> check \"unit\" <==\nso far\n"; got != want {
		t.Errorf("standard output %q, want %q", got, want)
	}
}

func TestLogsCannotBeWritten(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), "ok\n")

	tests := []struct {
		name    string
		failure error
		code    int
		stderr  string
	}{
		{"full disk", syscall.ENOSPC, exitCouldNotRun, "womm: could not write the output: no space left on device\nCheck where the output is being sent, then try again.\n"},
		{"reader gone", &os.PathError{Op: "write", Path: "stdout", Err: syscall.EPIPE}, 141, ""},
	}
	for _, tt := range tests {
		for _, terminal := range []bool{false, true} {
			for _, args := range [][]string{{"logs"}, {"logs", "unit"}, {"logs", "--help"}} {
				process := project.process(project.repo.Dir())
				process.Stdout = failingWriter{tt.failure}
				process.Terminal = terminal

				got := execute(t, process, args...)
				if got.code != tt.code || got.stderr != tt.stderr {
					t.Errorf("%s, %v: exit code %d and standard error %q, want %d and %q", tt.name, args, got.code, got.stderr, tt.code, tt.stderr)
				}
			}
		}
	}
}

func TestLogCannotBeReadToItsEnd(t *testing.T) {
	t.Parallel()

	broken := errors.New("broken disk")

	for _, terminal := range []bool{false, true} {
		var stdout strings.Builder

		log := io.MultiReader(strings.NewReader("so far"), iotest.ErrReader(broken))

		err := copyLog(&stdout, log, runlog.Check("unit"), terminal)
		if !errors.Is(err, broken) || !strings.Contains(err.Error(), `log of check "unit"`) || stdout.String() != "so far" {
			t.Errorf("terminal %t: got the error %v after %q", terminal, err, stdout.String())
		}
	}
}

// failingOnce fails the first write only.
type failingOnce struct {
	strings.Builder

	failed bool
}

func (w *failingOnce) Write(block []byte) (int, error) {
	if !w.failed {
		w.failed = true

		return 0, syscall.ENOSPC
	}

	return w.Builder.Write(block)
}

func TestNothingFollowsAGapInTheOutput(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), "ok\n")

	stdout := &failingOnce{}
	process := project.process(project.repo.Dir())
	process.Stdout = stdout

	if got := execute(t, process, "logs"); got.code != exitCouldNotRun || stdout.Len() > 0 {
		t.Errorf("exit code %d and standard output %q, want 4 and nothing", got.code, stdout.String())
	}
}

func TestInterruptedBeforeAnythingIsShown(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), "ok\n")

	for _, afterGit := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())

		var stdout, stderr strings.Builder

		process := project.process(project.repo.Dir())
		process.Stdout, process.Stderr = &stdout, &stderr

		if afterGit {
			process.CacheDir = func() (string, error) {
				cancel()

				return project.cache, nil
			}
		} else {
			cancel()
		}

		if code := Main(ctx, []string{"logs"}, process); code != exitInterrupted {
			t.Errorf("after git %t: exit code %d, want 130", afterGit, code)
		}

		if stdout.Len()+stderr.Len() > 0 {
			t.Errorf("after git %t: unexpected output %q and %q", afterGit, stdout.String(), stderr.String())
		}

		cancel()
	}
}

func TestTerminalAndRaw(t *testing.T) {
	t.Parallel()

	const (
		logged = "\x1b[31mred\x1b[0m \x1b]0;title\a\r\n10%\r20%"
		safe   = "red ^[]0;title^G\n10%\n20%"
	)

	project := newProject(t)
	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), logged)

	tests := []struct {
		name     string
		terminal bool
		args     []string
		want     string
	}{
		{"pipe", false, []string{"logs", "unit"}, logged},
		{"pipe, raw", false, []string{"logs", "--raw", "unit"}, logged},
		{"terminal", true, []string{"logs", "unit"}, safe},
		{"terminal, with a heading", true, []string{"logs"}, "==> check \"unit\" <==\n" + safe},
		{"terminal, raw", true, []string{"logs", "--raw", "unit"}, logged},
		{"terminal, raw after the name", true, []string{"logs", "unit", "--raw"}, logged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			process := project.process(project.repo.Dir())
			process.Terminal = tt.terminal
			execute(t, process, tt.args...).assertShown(t, tt.want)
		})
	}
}

// counter counts what is written to it and keeps nothing.
type counter struct {
	size int64
}

func (c *counter) Write(block []byte) (int, error) {
	c.size += int64(len(block))

	return len(block), nil
}

// Every other test waits while this one runs, so what is allocated is its own.
//
//nolint:paralleltest // see above
func TestLongLogTakesLittleMemory(t *testing.T) {
	const most = 4 << 20

	project := newProject(t)
	run := project.startRun(t, project.repo.Dir(), firstID)

	for _, tt := range []struct {
		name     string
		size     int64
		terminal bool
		want     int64
	}{
		{"pipe", 200 << 20, false, 200 << 20},
		// Slower, and each zero is shown as ^@.
		{"terminal", 4 << 20, true, 8 << 20},
	} {
		// One line without an end, that takes no room on the disk.
		writeLog(t, run, runlog.Check("unit"), "")

		if err := os.Truncate(logPath(t, run, runlog.Check("unit")), tt.size); err != nil {
			t.Fatal(err)
		}

		stdout := &counter{}
		process := project.process(project.repo.Dir())
		process.Stdout, process.Terminal = stdout, tt.terminal

		var before, after runtime.MemStats

		runtime.ReadMemStats(&before)

		got := execute(t, process, "logs", "unit")

		runtime.ReadMemStats(&after)

		if got.code != exitOK || stdout.size != tt.want {
			t.Errorf("%s: exit code %d and %d bytes shown, want 0 and %d: %s", tt.name, got.code, stdout.size, tt.want, got.stderr)
		}

		if used := after.TotalAlloc - before.TotalAlloc; used > most {
			t.Errorf("%s: %d bytes were allocated, more than %d", tt.name, used, most)
		}
	}
}

func TestSystemTellsATerminalFromAFile(t *testing.T) {
	t.Parallel()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	file, err := os.Create(filepath.Join(t.TempDir(), "file"))
	if err != nil {
		t.Fatal(err)
	}

	closed, err := os.Create(filepath.Join(t.TempDir(), "closed"))
	if err != nil {
		t.Fatal(err)
	}

	if closeErr := closed.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}

	// A device like a terminal, and there on every system.
	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}

	for _, open := range []io.Closer{reader, writer, file, device} {
		t.Cleanup(func() {
			if err := open.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				t.Error(err)
			}
		})
	}

	for _, tt := range []struct {
		name string
		file *os.File
		want bool
	}{{"pipe", writer, false}, {"file", file, false}, {"device", device, true}, {"unknown", closed, true}} {
		if got := maybeTerminal(tt.file); got != tt.want {
			t.Errorf("%s: got %t, want %t", tt.name, got, tt.want)
		}
	}
}
