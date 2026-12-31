package runlog

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAttempt(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	if last, err := LastAttempt(folder); last != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("LastAttempt = %+v, %v, want ErrNotExist", last, err)
	}

	began := time.Now()

	for i, attempt := range []Attempt{
		{Began: began},
		{Began: began, RunID: "raaaaaaaaaaaa"},
		{Began: began, RunID: "raaaaaaaaaaaa", Ended: began.Add(time.Minute), ExitCode: 130},
		{Began: began.Add(time.Hour)},
	} {
		// What a crash left.
		if i > 0 {
			if err := os.WriteFile(filepath.Join(folder, "last-attempt.new"), []byte(strings.Repeat("x", 5000)), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		if err := attempt.Write(folder); err != nil {
			t.Fatal(err)
		}

		last, err := LastAttempt(folder)
		if err != nil {
			t.Fatal(err)
		}

		if last.RunID != attempt.RunID || last.ExitCode != attempt.ExitCode || !last.Began.Equal(attempt.Began) || !last.Ended.Equal(attempt.Ended) || last.Ended.IsZero() != attempt.Ended.IsZero() {
			t.Errorf("LastAttempt = %+v, want %+v", last, attempt)
		}

		if info, err := os.Lstat(filepath.Join(folder, "last-attempt")); err != nil || info.Mode() != 0o600 {
			t.Errorf("the file: %v, %v, want mode 0600", info, err)
		}
	}

	// It is no run, and stays when old runs go.
	if _, err := Runs(folder); err == nil {
		t.Error("Runs counts the attempt")
	}

	run := start(t, folder)
	if err := run.Prune(1); err != nil {
		t.Error(err)
	}

	assertRuns(t, folder, run)

	if _, err := LastAttempt(folder); err != nil {
		t.Error(err)
	}
}

func TestAttemptThatCannotBeRead(t *testing.T) {
	t.Parallel()

	for name, put := range map[string]func(path string) error{
		"empty":    func(path string) error { return os.WriteFile(path, nil, 0o600) },
		"half":     func(path string) error { return os.WriteFile(path, []byte(`{"run_id":"raaa`), 0o600) },
		"no time":  func(path string) error { return os.WriteFile(path, []byte(`{"exit_code":1}`), 0o600) },
		"a folder": func(path string) error { return os.Mkdir(path, 0o700) },
		"a pipe":   func(path string) error { return syscall.Mkfifo(path, 0o600) },
		"a link":   func(path string) error { return os.Symlink("elsewhere", path) },
		"very long": func(path string) error {
			return os.WriteFile(path, []byte(`{"began":"2026-12-31T00:00:00Z","x":"`+strings.Repeat("x", 2000)+`"}`), 0o600)
		},
	} {
		folder := t.TempDir()
		if err := put(filepath.Join(folder, "last-attempt")); err != nil {
			t.Fatal(err)
		}

		if last, err := LastAttempt(folder); last != nil || err == nil {
			t.Errorf("%s: LastAttempt = %+v, %v, want an error", name, last, err)
		}
	}
}

func TestAttemptThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	attempt := &Attempt{Began: time.Now()}
	file := filepath.Join(t.TempDir(), "file")
	write(t, file)
	assertAdvice(t, attempt.Write(file), "Make sure that ")

	folder := t.TempDir()
	mkdir(t, filepath.Join(folder, "last-attempt"))
	assertAdvice(t, attempt.Write(folder), "Make sure that ")

	if err := attempt.Write("logs"); err == nil {
		t.Error("Write took a relative path")
	}

	if _, err := LastAttempt("logs"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("LastAttempt = %v for a relative path", err)
	}
}
