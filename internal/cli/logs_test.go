package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"
	"unicode"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/lock"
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

	run := newRun(t)
	writeLog(t, run, runlog.Versions(1), "v1\n")
	writeLog(t, run, runlog.Versions(2), "v2\n")
	writeLog(t, run, runlog.Setup(), "installed\n")
	writeLog(t, run, runlog.Before(1), "b1\n")
	writeLog(t, run, runlog.Check("unit"), "\x1b[31mred\x1b[0m")
	writeLog(t, run, runlog.Check("versions"), "a check\n")

	for name, want := range map[string]string{
		"unit":               "\x1b[31mred\x1b[0m",
		"setup":              "installed\n",
		"before":             "==> before command 1 <==\nb1\n",
		"versions command 2": "v2\n",
		"versions":           "==> versions command 1 <==\nv1\n==> versions command 2 <==\nv2\n==> check \"versions\" <==\na check\n",
	} {
		show(&Process{}, run, name).assertShown(t, want)
	}

	for _, name := range []string{"nope", "after", "../setup", "version", "check", ""} {
		got := show(&Process{}, run, name)
		got.assertFailed(t, "the run has no log called \""+name+"\"",
			`Ask for one that has a log: versions command 1, versions command 2, setup, before command 1, check "unit", check "versions".`)

		if got.stdout != "" {
			t.Errorf("%q: unexpected standard output: %q", name, got.stdout)
		}
	}
}

func TestVersionsWithoutTheCheckOfThatName(t *testing.T) {
	t.Parallel()

	run := newRun(t)
	writeLog(t, run, runlog.Versions(1), "v1\n")
	show(&Process{}, run, "versions").assertShown(t, "==> versions command 1 <==\nv1\n")

	noteReused(t, run, "versions")
	show(&Process{}, run, "versions").assertShown(t, "==> versions command 1 <==\nv1\n")
}

func TestLogsOfReusedChecks(t *testing.T) {
	t.Parallel()

	run := newRun(t)
	noteReused(t, run, "unit", "lint")

	const advice = "To run every check again and get its log, run womm with `--fresh`."

	// Nothing else ran.
	show(&Process{}, run).assertFailed(t, `the last run reused an earlier result, so it has no log of check "lint", check "unit". `+advice)

	writeLog(t, run, runlog.Versions(1), "v1\n")
	writeLog(t, run, runlog.Check("e2e"), "ran\n")

	for _, name := range []string{"unit", `check "unit"`} {
		got := show(&Process{}, run, name)
		got.assertFailed(t, `the last run reused an earlier result, so it has no log of check "unit". `+advice)

		if got.stdout != "" || strings.Contains(got.stderr, "lint") {
			t.Errorf("%q: womm showed %q and %q", name, got.stdout, got.stderr)
		}
	}

	show(&Process{}, run, "nope").assertFailed(t, `the run has no log called "nope"`, `versions command 1, check "e2e".`)
	show(&Process{}, run, "e2e").assertShown(t, "ran\n")

	got := show(&Process{}, run)
	if want := "womm: it reused earlier results, which have no log here: check \"lint\", check \"unit\".\n"; got.code != exitOK || which.ReplaceAllString(got.stderr, "") != want {
		t.Errorf("exit code %d and standard error %q, want 0 and %q", got.code, got.stderr, want)
	}

	if want := "==> versions command 1 <==\nv1\n==> check \"e2e\" <==\nran\n"; got.stdout != want {
		t.Errorf("standard output %q, want %q", got.stdout, want)
	}
}

func noteReused(t *testing.T, run runlog.Run, names ...string) {
	t.Helper()

	for _, name := range names {
		if err := run.NoteReused(runlog.Check(name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnknownNameHasAShortError(t *testing.T) {
	t.Parallel()

	run := newRun(t)
	for i := range 23 {
		writeLog(t, run, runlog.Check(fmt.Sprintf("c%02d", i)), "")
	}

	got := show(&Process{}, run, strings.Repeat("\u202e", 10_000))
	got.assertFailed(t, `..."`, `check "c00", check "c01"`, `check "c19" and 3 more.`)

	if len(got.stderr) > 1200 {
		t.Errorf("the message has %d bytes", len(got.stderr))
	}
}

func TestLogsBelongToTheWorkingFolder(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	project.repo.Write("sub/folder/file", "")
	project.repo.Commit("first")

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

//nolint:paralleltest // It changes the time zone, which other tests read.
func TestLogsSayWhen(t *testing.T) {
	local := time.Local //nolint:gosmopolitan // The user reads it.
	time.Local = time.FixedZone("", 5*3600+1800)

	t.Cleanup(func() { time.Local = local })

	run := newRun(t)
	writeLog(t, run, runlog.Check("unit"), "ok\n")

	at := time.Date(2026, 12, 30, 10, 11, 12, 0, time.UTC)
	if err := os.Chtimes(filepath.Dir(logPath(t, run, runlog.Check("unit"))), at, at); err != nil {
		t.Fatal(err)
	}

	want := "womm: these logs are from run " + firstID + ". Its log folder last changed at 2026-12-30 15:41:12 +0530. If a later run ended before its first command, it left no logs.\n"
	if got := show(&Process{}, run); got.stderr != want {
		t.Errorf("standard error %q, want %q", got.stderr, want)
	}

	began := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	for _, tt := range []struct {
		last runlog.Attempt
		want string
	}{
		{runlog.Attempt{RunID: firstID, Began: began, Ended: at, ExitCode: 1}, ", which began at 2026-12-30 15:30:00 +0530 and ended with exit code 1.\n"},
		{runlog.Attempt{RunID: firstID, Began: began}, ", which began at 2026-12-30 15:30:00 +0530. It is still going or was killed, so they may not be all.\n"},
		{runlog.Attempt{Began: began, Ended: at, ExitCode: 2}, ". Its log folder last changed at 2026-12-30 15:41:12 +0530. They are not from the last run, which began at 2026-12-30 15:30:00 +0530 and ended with exit code 2 before its first command, so it has no logs.\n"},
		{runlog.Attempt{Began: began}, ". Its log folder last changed at 2026-12-30 15:41:12 +0530. They are not from the last run, which began at 2026-12-30 15:30:00 +0530 and has no logs yet, or was killed before it had any.\n"},
		// This one began after womm had looked for the runs.
		{runlog.Attempt{RunID: secondID, Began: began}, strings.TrimPrefix(want, "womm: these logs are from run "+firstID)},
	} {
		process := &Process{}

		got := capture(process, func() int { return showLogs(process, run, &tt.last, nil, false) })
		if got.stderr != "womm: these logs are from run "+firstID+tt.want || got.code != exitOK {
			t.Errorf("standard error %q, want the end %q", got.stderr, tt.want)
		}
	}

	help := execute(t, &Process{}, "logs", "--help").stdout
	if !strings.Contains(help, "Standard error says\nwhich run it is and how it ended. A run that ended before its first command has\nno logs. Standard error then says so, and the run before it is shown.\n") {
		t.Errorf("the help %q", help)
	}
}

func TestLogsSayWhichRun(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	run := p.startRun(t, p.repo.Dir(), firstID)
	writeLog(t, run, runlog.Check("lint"), "")
	writeLog(t, run, runlog.Check("unit"), "ok\n")

	want := "womm: these logs are from run " + firstID + ". Its log folder last changed at "
	ended := 0

	p.repo.Write("file", "")
	p.repo.Commit("no womm.yml")

	place, err := openStorage(t.Context(), p.process(p.repo.Dir()))
	if err != nil {
		t.Fatal(err)
	}

	lockFile, err := place.LockPath()
	if err != nil {
		t.Fatal(err)
	}

	attempt := func(name, config string, stops Stops, code int) {
		if config != "" {
			p.repo.Write("womm.yml", "version: 1\n"+config+"\n")
			p.repo.Commit(name)
		}

		process := p.process(p.repo.Dir())
		process.Stops = stops
		execute(t, process, "--no-mark", "--base", "none").assertCode(t, code)

		// Before it has the lock, a run leaves alone what the one before it wrote.
		if name != "held" && name != "stopped" {
			ended = code
		}

		for _, args := range [][]string{{"logs"}, {"logs", "unit"}, {"logs", "nope"}} {
			got := execute(t, p.process(p.repo.Dir()), args...)
			if !strings.HasPrefix(got.stderr, want) || !strings.Contains(got.stderr, fmt.Sprintf(" and ended with exit code %d before its first command, so it has no logs.\n", ended)) || strings.Contains(got.stdout, "womm:") {
				t.Errorf("%s, %q: standard error %q and standard output %q", name, args, got.stderr, got.stdout)
			}
		}
	}

	// None of these runs gets as far as its first command.
	attempt("no womm.yml", "", stops(false, false, false), exitUsage)
	attempt("invalid", "checks: []", stops(false, false, false), exitUsage)
	attempt("missing copy file", "copy: [.missing]\nchecks: [{name: unit, run: 'true'}]", stops(false, false, false), exitCouldNotRun)
	attempt("stopped", "", stops(true, false, false), exitInterrupted)

	held, err := lock.Acquire(lockFile)
	if err != nil {
		t.Fatal(err)
	}

	attempt("held", "", stops(false, false, false), exitCouldNotRun)

	if err = held.Release(); err != nil {
		t.Error(err)
	}

	// A run that cannot write anything down must not leave what the one before it wrote.
	blocked := filepath.Join(filepath.Dir(filepath.Dir(logPath(t, run, runlog.Check("unit")))), "last-attempt.new", "in it")
	if err = os.MkdirAll(blocked, 0o700); err != nil {
		t.Fatal(err)
	}

	process := p.process(p.repo.Dir())
	process.Stops = stops(false, false, false)
	execute(t, process, "--no-mark", "--base", "none").assertCode(t, exitCouldNotRun, "could not write down")

	if got := execute(t, p.process(p.repo.Dir()), "logs"); !strings.HasPrefix(got.stderr, want) || !strings.HasSuffix(got.stderr, ". If a later run ended before its first command, it left no logs.\n") {
		t.Errorf("standard error %q", got.stderr)
	}
}

func TestNoRunHasLogs(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	folder := filepath.Dir(filepath.Dir(logPath(t, p.startRun(t, p.repo.Dir(), firstID), runlog.Check("unit"))))
	began := time.Now()

	for _, tt := range []struct {
		last runlog.Attempt
		want string
	}{
		{runlog.Attempt{Began: began, Ended: began, ExitCode: 2}, "before its first command, so it has no logs. Look at what it said, then run womm again."},
		{runlog.Attempt{Began: began}, "or was killed before it had any. If it is still going, wait and try again. Otherwise run womm again."},
		// Its folder has gone.
		{runlog.Attempt{RunID: firstID, Began: began, Ended: began}, "Run womm here first"},
	} {
		if err := errors.Join(os.RemoveAll(folder), os.Mkdir(folder, 0o700), tt.last.Write(folder)); err != nil {
			t.Fatal(err)
		}

		execute(t, p.process(p.repo.Dir()), "logs").assertFailed(t, tt.want)
	}
}

func TestNewestRunHasNoLogs(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), "of an older run\n")
	project.startRun(t, project.repo.Dir(), secondID)

	got := execute(t, project.process(project.repo.Dir()), "logs", "unit")
	got.assertFailed(t, "wait", "run womm again")

	if got.stdout != "" || strings.Contains(got.stderr, "these logs") {
		t.Errorf("womm showed %q and %q", got.stdout, got.stderr)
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

	// The files of a run go before its folder does.
	for name, remove := range map[string]func(path string) error{
		"file":   os.Remove,
		"folder": func(path string) error { return os.RemoveAll(filepath.Dir(path)) },
	} {
		run := newRun(t)
		writeLog(t, run, runlog.Setup(), "installed\n")
		writeLog(t, run, runlog.Check("unit"), "ok\n")

		stdout := &hook{before: func() {
			if err := remove(logPath(t, run, runlog.Check("unit"))); err != nil {
				t.Error(err)
			}
		}}

		show(&Process{Stdout: stdout}, run).assertFailed(t, errRemoved.Error())

		if got, want := stdout.String(), "==> setup <==\ninstalled\n"; got != want {
			t.Errorf("%s: standard output %q, want %q", name, got, want)
		}

		if name == "folder" {
			show(&Process{}, run).assertFailed(t, errRemoved.Error())
		}
	}
}

func TestLogsThatCannotBeReadAreNotCalledRemoved(t *testing.T) {
	t.Parallel()

	run := newRun(t)
	writeLog(t, run, runlog.Setup(), "installed\n")
	writeLog(t, run, runlog.Check("unit"), "ok\n")

	// Listing or opening anything in a file fails, also for root.
	folder := filepath.Dir(logPath(t, run, runlog.Setup()))
	stdout := &hook{before: func() {
		if err := errors.Join(os.RemoveAll(folder), os.WriteFile(folder, nil, 0o600)); err != nil {
			t.Error(err)
		}
	}}

	for name, got := range map[string]result{
		"before the second log": show(&Process{Stdout: stdout}, run),
		"before the first log":  show(&Process{}, run),
	} {
		got.assertFailed(t, "could not be read: ", syscall.ENOTDIR.Error(), "then try again")

		if strings.Contains(got.stderr, "removed") {
			t.Errorf("%s: the message %q says that the logs were removed", name, got.stderr)
		}
	}
}

func TestLogGrowsWhileItIsShown(t *testing.T) {
	t.Parallel()

	run := newRun(t)
	writeLog(t, run, runlog.Check("unit"), "so far\n")

	stdout := &hook{before: func() { writeLog(t, run, runlog.Check("unit"), "so far\nand more\n") }}

	if got := show(&Process{Stdout: stdout}, run); got.code != exitOK || which.ReplaceAllString(got.stderr, "") != "" {
		t.Errorf("exit code %d and standard error %q", got.code, got.stderr)
	}

	if got, want := stdout.String(), "==> check \"unit\" <==\nso far\n"; got != want {
		t.Errorf("standard output %q, want %q", got, want)
	}
}

func TestLogsCannotBeWritten(t *testing.T) {
	t.Parallel()

	run := newRun(t)
	writeLog(t, run, runlog.Check("unit"), "ok\n")

	for _, tt := range []struct {
		name    string
		failure error
		code    int
		stderr  string
	}{
		{"full disk", syscall.ENOSPC, exitCouldNotRun, "womm: could not write the output: no space left on device\nCheck where the output is being sent, then try again.\n"},
		{"reader gone", &os.PathError{Op: "write", Path: "stdout", Err: syscall.EPIPE}, 141, ""},
	} {
		process := func(terminal bool) *Process {
			return &Process{Stdout: failingWriter{tt.failure}, Terminal: terminal}
		}

		for name, got := range map[string]result{
			"every log":         show(process(false), run),
			"one log":           show(process(false), run, "unit"),
			"one on a terminal": show(process(true), run, "unit"),
			"help":              execute(t, process(false), "logs", "--help"),
		} {
			if got.code != tt.code || which.ReplaceAllString(got.stderr, "") != tt.stderr {
				t.Errorf("%s, %s: exit code %d and standard error %q, want %d and %q", tt.name, name, got.code, got.stderr, tt.code, tt.stderr)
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

	run := newRun(t)
	writeLog(t, run, runlog.Check("unit"), "ok\n")

	stdout := &failingOnce{}
	if got := show(&Process{Stdout: stdout}, run); got.code != exitCouldNotRun || stdout.Len() > 0 {
		t.Errorf("exit code %d and standard output %q, want 4 and nothing", got.code, stdout.String())
	}
}

// full has room for one more character.
type full struct{}

func (full) Write([]byte) (int, error) {
	return 1, syscall.ENOSPC
}

func TestOnlyAPartCouldBeWritten(t *testing.T) {
	t.Parallel()

	run := newRun(t)
	writeLog(t, run, runlog.Check("unit"), "ok\n")
	show(&Process{Stdout: full{}}, run, "unit").assertCode(t, exitCouldNotRun, "could not write the output: no space left")
}

func TestInterruptedBeforeAnythingIsShown(t *testing.T) {
	t.Parallel()

	project := newProject(t)
	writeLog(t, project.startRun(t, project.repo.Dir(), firstID), runlog.Check("unit"), "ok\n")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	process := project.process(project.repo.Dir())
	process.CacheDir = func() (string, error) {
		cancel()

		return project.cache, nil
	}

	got := capture(process, func() int { return Main(ctx, []string{"logs"}, process) })
	if want := (result{code: exitInterrupted}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestSignalAtTheLastMomentCounts(t *testing.T) {
	t.Parallel()

	// Either of two paths may see the signal, so each is likely to be taken.
	for range 200 {
		interrupted, err := untilSignal(t.Context(), func(signals chan<- os.Signal) {
			signals <- os.Interrupt

			signal.Stop(signals)
		}, func(context.Context) error { return nil })
		if !interrupted || err != nil {
			t.Fatalf("interrupted is %t with the error %v, want true and none", interrupted, err)
		}
	}

	interrupted, err := untilSignal(t.Context(), signal.Stop, func(context.Context) error { return errNothingLogged })
	if interrupted || !errors.Is(err, errNothingLogged) {
		t.Errorf("without a signal: interrupted is %t with the error %v", interrupted, err)
	}
}

func TestInterruptedButGitLeftSomething(t *testing.T) {
	t.Parallel()

	left := fmt.Errorf("%w: %w", git.ErrStopped, git.ErrStillRunning)

	interrupted, err := untilSignal(t.Context(), func(signals chan<- os.Signal) {
		signals <- os.Interrupt

		signal.Stop(signals)
	}, func(context.Context) error { return left })

	process := &Process{}
	got := capture(process, func() int { return notFound(process, interrupted, err) })
	got.assertCode(t, exitInterrupted, git.ErrStillRunning.Error())
}

func TestTerminalAndRaw(t *testing.T) {
	t.Parallel()

	const (
		logged = "\x1b[31mred\x1b[0m \x1b]0;title\a\r\n10%\r20%"
		safe   = "red ^[]0;title^G\n10%\n20%"
	)

	project := newProject(t)
	run := project.startRun(t, project.repo.Dir(), firstID)
	writeLog(t, run, runlog.Check("unit"), logged)

	show(&Process{}, run, "unit").assertShown(t, logged)
	show(&Process{Terminal: true}, run, "unit").assertShown(t, safe)
	show(&Process{Terminal: true}, run).assertShown(t, "==> check \"unit\" <==\n"+safe)

	process := project.process(project.repo.Dir())
	process.Terminal = true
	execute(t, process, "logs", "unit", "--raw").assertShown(t, logged)
}

// evil could set a title, clear the screen and turn text round.
const evil = "evil\x1b]0;pwn\a\u009b2J\u202ex"

func TestMessagesCannotDriveATerminal(t *testing.T) {
	t.Parallel()

	plain := newProject(t)

	// Git names a configuration file that it cannot make sense of.
	config := gittest.Open(t, gittest.TempDir(t))
	config.Write(filepath.Join(evil, "config"), "[broken\n")

	environ := append(plain.repo.Environ(), "GIT_CONFIG_GLOBAL="+filepath.Join(config.Dir(), evil, "config"))

	home := gittest.Open(t, gittest.TempDir(t))
	home.Write(filepath.Join(evil, ".cache"), "a file, so womm can make no folder there")

	stand := func(script string) []string {
		path := t.TempDir()

		// A process forked by another test while the file is open for writing would
		// hold it open too, and Linux refuses to run a file in that state.
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()

		if err := os.WriteFile(filepath.Join(path, "git"), []byte("#!/bin/sh\n"+script), 0o700); err != nil { //nolint:gosec // It has to be executable.
			t.Fatal(err)
		}

		return []string{"PATH=" + path}
	}

	for name, process := range map[string]*Process{
		"message of git": {Dir: plain.repo.Dir(), Environ: environ},
		"path": {Dir: plain.repo.Dir(), Environ: plain.repo.Environ(), CacheDir: func() (string, error) {
			return filepath.Join(home.Dir(), evil, ".cache"), nil
		}},
		"failure of a stand-in": {Dir: ".", Environ: stand("echo '" + evil + "' >&2\nexit 1\n")},
		"version":               {Dir: ".", Environ: stand("echo 'git version 2.1 " + evil + "'\n")},
	} {
		got := execute(t, process, "logs")
		got.assertFailed(t, "2J<U+202E>x")
		assertPlain(t, name, got.stderr)
	}

	for _, args := range [][]string{{evil}, {"--" + evil}, {"logs", "--" + evil}, {"logs", "unit", evil}} {
		got := execute(t, &Process{}, args...)
		got.assertCode(t, exitUsage, "pwn")
		assertPlain(t, strings.Join(args, " "), got.stderr)
	}

	process := &Process{Stdout: failingWriter{errors.New(evil)}}
	assertPlain(t, "output", execute(t, process, "--version").stderr)
}

func assertPlain(t *testing.T, name, text string) {
	t.Helper()

	for _, char := range text {
		if char != '\n' && (unicode.IsControl(char) || unicode.Is(unicode.Cf, char)) {
			t.Errorf("%q: the message %q holds %U", name, text, char)

			return
		}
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

	run := newRun(t)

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

		var before, after runtime.MemStats

		runtime.ReadMemStats(&before)

		got := show(&Process{Stdout: stdout, Terminal: tt.terminal}, run, "unit")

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
