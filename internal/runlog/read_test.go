package runlog

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func writeLog(t *testing.T, run Run, command Command, content string) {
	t.Helper()

	file, err := os.OpenFile(logPath(t, run, command), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close() //nolint:errcheck // A failed write is reported.

	if _, err := file.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func assertCommands(t *testing.T, run Run, want ...Command) {
	t.Helper()

	got, err := run.Commands()
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(got, want) {
		t.Errorf("the run has logs of %v, want %v", got, want)
	}
}

// readBoth returns the errors of the two ways to read a log.
func readBoth(run Run, command Command) []error {
	log, openErr := run.Open(command)
	if openErr == nil {
		openErr = log.Close()
	}

	_, tailErr := run.Tail(command, 1)

	return []error{openErr, tailErr}
}

func assertNoLog(t *testing.T, run Run, command Command, found ...Command) {
	t.Helper()

	for _, err := range readBoth(run, command) {
		var missing *NoLogError
		if !errors.As(err, &missing) || missing.Command != command || !slices.Equal(missing.Found, found) {
			t.Errorf("got %v, want no log of %s among %v", err, command, found)
		}
	}
}

func assertRemoved(t *testing.T, run Run, command Command) {
	t.Helper()

	_, listErr := run.Commands()

	for _, err := range append(readBoth(run, command), listErr) {
		var removed *RemovedError
		if !errors.As(err, &removed) || removed.ID != run.ID {
			t.Errorf("got %v, want a RemovedError", err)
		}

		assertAdvice(t, err, "Ask for a more recent run")
	}
}

func TestCommandsInOrder(t *testing.T) {
	t.Parallel()

	run := start(t, t.TempDir())
	assertCommands(t, run)

	want := []Command{
		Versions(1), Versions(2), Versions(10), Setup(), Before(1), Before(11),
		Check("1"), Check("after-1"), Check("lint"), Check("setup"), Check("unit"), Check("unit-2"), After(1),
	}
	for _, command := range want {
		writeLog(t, run, command, "")
	}

	assertCommands(t, run, want...)
}

func TestOnlyLogsAreListed(t *testing.T) {
	t.Parallel()

	run := start(t, t.TempDir())
	writeLog(t, run, Check("unit"), "")

	for _, name := range []string{
		"setup", "setup-1.log", "setup-.log", "setup.log.log", ".log", "-1.log", "unit.log", "other-1.log", "check.log",
		"check-.log", "check-a_b.log", "check-a.log~", "before.log", "before-0.log", "before-01.log",
		"before-+1.log", "before--1.log", "before-x.log", "before-99999999999999999999.log",
	} {
		write(t, filepath.Join(run.path, name))
	}

	mkdir(t, logPath(t, run, Check("folder")))
	symlink(t, logPath(t, run, Check("unit")), logPath(t, run, Check("linked")))
	symlink(t, "missing", logPath(t, run, Check("broken")))

	if err := syscall.Mkfifo(logPath(t, run, Check("pipe")), 0o600); err != nil {
		t.Fatal(err)
	}

	assertCommands(t, run, Check("unit"))

	for _, name := range []string{"folder", "linked", "broken", "pipe", "a_b", "", "../unit", strings.Repeat("a", 5000)} {
		assertNoLog(t, run, Check(name), Check("unit"))
	}

	assertNoLog(t, run, Command{}, Check("unit"))
}

func TestOpen(t *testing.T) {
	t.Parallel()

	run := start(t, t.TempDir())
	content := "\x1b[31mred\x1b[0m\r\n\xff\x00" + strings.Repeat("long", 50_000)
	writeLog(t, run, Setup(), content)

	log, err := run.Open(Setup())
	if err != nil {
		t.Fatal(err)
	}

	// Neither what is added later nor a removal changes what was opened.
	writeLog(t, run, Setup(), "later")

	if err = os.RemoveAll(run.path); err != nil {
		t.Fatal(err)
	}

	got, err := io.ReadAll(io.LimitReader(log, 1<<20))
	if err != nil || string(got) != content {
		t.Errorf("got %d bytes, %v, want the %d that were written first", len(got), err, len(content))
	}

	if err := log.Close(); err != nil {
		t.Error(err)
	}
}

func TestOpenThenEmptied(t *testing.T) {
	t.Parallel()

	run := start(t, t.TempDir())
	writeLog(t, run, Setup(), "content")

	log, err := run.Open(Setup())
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close() //nolint:errcheck // Only read.

	if err := os.Truncate(logPath(t, run, Setup()), 3); err != nil {
		t.Fatal(err)
	}

	if got, err := io.ReadAll(io.LimitReader(log, 100)); err != nil || string(got) != "con" {
		t.Errorf("got %q, %v, want what is left", got, err)
	}
}

func TestTailOfARun(t *testing.T) {
	t.Parallel()

	run := start(t, t.TempDir())
	writeLog(t, run, Check("unit"), "one\ntwo\n")

	for _, test := range []struct {
		total int
		want  []string
	}{
		{2, []string{"one", "two"}},
		{4, []string{"3", "four"}},
	} {
		got, err := run.Tail(Check("unit"), 2)
		if err != nil {
			t.Fatal(err)
		}

		assertExcerpt(t, got, test.total, test.want...)
		writeLog(t, run, Check("unit"), "3\nfour\n")
	}
}

func TestRemovedWhileReading(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	old := start(t, folder)
	writeLog(t, old, Check("lint"), "")
	writeLog(t, old, Check("unit"), "")
	assertCommands(t, old, Check("lint"), Check("unit"))

	// As a reader finds it while another run is removing it.
	if err := os.Remove(logPath(t, old, Check("lint"))); err != nil {
		t.Fatal(err)
	}

	assertNoLog(t, old, Check("lint"), Check("unit"))

	if err := os.Remove(logPath(t, old, Check("unit"))); err != nil {
		t.Fatal(err)
	}

	assertCommands(t, old)
	assertNoLog(t, old, Check("unit"))

	if err := start(t, folder).Prune(1); err != nil {
		t.Fatal(err)
	}

	assertRemoved(t, old, Check("unit"))
	assertRemoved(t, old, Check("../unit"))
}

func TestCannotReadLogs(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	write(t, file)

	// Something else is in the place of the run's folder.
	run := Run{ID: "raaaaaaaaaaaa", number: 1, path: file}
	_, listErr := run.Commands()

	for _, err := range append(readBoth(run, Setup()), listErr) {
		if !errors.Is(err, syscall.ENOTDIR) {
			t.Errorf("got %v, want %v", err, syscall.ENOTDIR)
		}

		assertAdvice(t, err, "Make sure that")
		assertAdvice(t, err, file)
	}
}

func TestLogThatMayNotBeRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root can read every file")
	}

	run := start(t, t.TempDir())
	writeLog(t, run, Setup(), "")

	if err := os.Chmod(logPath(t, run, Setup()), 0); err != nil {
		t.Fatal(err)
	}

	for _, err := range readBoth(run, Setup()) {
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("got %v, want a refusal", err)
		}

		assertAdvice(t, err, "that you may read it")
	}
}

func TestNoLogMessages(t *testing.T) {
	t.Parallel()

	some := &NoLogError{Command: Check("e2e"), Found: []Command{Setup(), Check("unit")}}
	assertAdvice(t, some, `no log of check "e2e". It did not start`)
	assertAdvice(t, some, `Ask for one that has a log: setup, check "unit"`)

	none := &NoLogError{Command: Setup()}
	assertAdvice(t, none, "no log of setup. It did not start")
	assertAdvice(t, none, "no other logs either")
	assertAdvice(t, none, "run womm again")
}
