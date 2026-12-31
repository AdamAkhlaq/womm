package runlog

import (
	"encoding/json"
	"errors"
	"io"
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
	other := filepath.Join(t.TempDir(), "other")

	for i, attempt := range []Attempt{
		{Began: began},
		{Began: began, RunID: "raaaaaaaaaaaa"},
		{Began: began, RunID: "raaaaaaaaaaaa", Ended: began.Add(time.Minute), ExitCode: 130},
		{Began: began.Add(time.Hour)},
		{Began: began},
	} {
		// What a crash or somebody else left. None of it is written to or waited for.
		path := filepath.Join(folder, "last-attempt.new")

		if err := []func() error{
			func() error { return nil },
			func() error { return os.WriteFile(path, []byte(strings.Repeat("x", 5000)), 0o400) },
			func() error { return errors.Join(os.WriteFile(other, []byte("other"), 0o600), os.Symlink(other, path)) },
			func() error { return syscall.Mkfifo(path, 0o600) },
			func() error { return os.Mkdir(path, 0o700) },
		}[i](); err != nil {
			t.Fatal(err)
		}

		// Whoever reads the old one meanwhile has all of it.
		old, oldErr := os.Open(filepath.Join(folder, "last-attempt")) //nolint:gosec // The test chose this path.
		if (oldErr == nil) != (i > 0) {
			t.Fatal(oldErr)
		}

		if err := attempt.Write(folder); err != nil {
			t.Fatal(err)
		}

		if i > 0 {
			if text, err := io.ReadAll(old); err != nil || !json.Valid(text) || string(text) == read(t, filepath.Join(folder, "last-attempt")) {
				t.Errorf("the old file has become %q, %v", text, err)
			}

			_ = old.Close()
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

	if got := read(t, other); got != "other" {
		t.Errorf("the file that a link led to has become %q", got)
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
		"no time":  without("began"),
		"no end":   without("ended"),
		"no code":  without("exit_code"),
		"no id":    without("run_id"),
		"a folder": func(path string) error { return os.Mkdir(path, 0o700) },
		"a pipe":   func(path string) error { return syscall.Mkfifo(path, 0o600) },
		"a link":   func(path string) error { return os.Symlink("elsewhere", path) },
		"very long": func(path string) error {
			return os.WriteFile(path, []byte(`{"began":"2026-12-31T00:00:00Z","x":"`+strings.Repeat("x", 2000)+`"}`), 0o600)
		},
	} {
		folder := t.TempDir()
		if err := (&Attempt{Began: time.Now()}).Write(folder); err != nil {
			t.Fatal(err)
		}

		if err := os.Remove(filepath.Join(folder, "last-attempt")); err != nil {
			t.Fatal(err)
		}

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

	err := attempt.Write(file)
	assertAdvice(t, err, "Make sure that ")

	if !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("Write = %v, want the cause", err)
	}

	folder := t.TempDir()
	mkdir(t, filepath.Join(folder, "last-attempt"))
	assertAdvice(t, attempt.Write(folder), "Make sure that ")

	if left, err := os.ReadDir(folder); err != nil || len(left) != 0 {
		t.Errorf("Write left %v, %v", left, err)
	}

	// Its shortest form is another one.
	if err := attempt.Write(t.TempDir() + "/."); err == nil {
		t.Error("Write took a path that is not clean")
	}

	if _, err := LastAttempt("logs"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("LastAttempt = %v for a relative path", err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // The test chose this path.
	if err != nil {
		t.Fatal(err)
	}

	return string(text)
}

// without writes a whole attempt but for one field.
func without(field string) func(path string) error {
	return func(path string) error {
		fields := map[string]any{"run_id": "", "began": time.Now(), "ended": time.Now(), "exit_code": 1}
		delete(fields, field)

		text, err := json.Marshal(fields)

		return errors.Join(err, os.WriteFile(path, text, 0o600))
	}
}

// With much more in it than womm writes now, the file still counts.
func TestAttemptWithMoreInIt(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "last-attempt"),
		[]byte(`{"run_id":"","began":"2026-12-31T00:00:00Z","x":"`+strings.Repeat("x", 800)+`","ended":"0001-01-01T00:00:00Z","exit_code":0}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if last, err := LastAttempt(folder); err != nil || !last.Ended.IsZero() {
		t.Errorf("LastAttempt = %+v, %v", last, err)
	}
}

// The old attempt would pass for the one that could not be written.
func TestOldAttemptDoesNotStay(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		folder, file os.FileMode
		// blocked is true if something else stands where womm writes.
		blocked bool
	}{
		"it can be removed": {0o700, 0o600, true},
		"it can be emptied": {0o500, 0o600, false},
		"it has to stay":    {0o500, 0o400, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := t.TempDir()
			path := filepath.Join(folder, "last-attempt")

			if err := (&Attempt{Began: time.Now()}).Write(folder); err != nil {
				t.Fatal(err)
			}

			other := filepath.Join(t.TempDir(), "other")
			write(t, other)

			if test.blocked {
				mkdir(t, path+".new")
				mkdir(t, filepath.Join(path+".new", "in it"))
			} else {
				symlink(t, other, path+".new")
			}

			if err := errors.Join(os.Chmod(path, test.file), os.Chmod(folder, test.folder)); err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = os.Chmod(folder, 0o700) }) //nolint:gosec // It is a folder.

			if !test.blocked && os.Mkdir(filepath.Join(folder, "probe"), 0o700) == nil {
				t.Skip("this needs a user whom permission bits stop")
			}

			if err := (&Attempt{Began: time.Now()}).Write(folder); err == nil {
				t.Error("Write says that it wrote")
			}

			if last, err := LastAttempt(folder); err == nil {
				t.Errorf("LastAttempt = %+v, want an error", last)
			}

			// The link to it could not be removed.
			if got := read(t, other); got != "content" {
				t.Errorf("the file that a link led to has become %q", got)
			}
		})
	}
}
