package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestHelp(t *testing.T) {
	t.Parallel()

	for _, arg := range []string{"--help", "-h"} {
		t.Run(arg, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			if code := Main([]string{arg}, &stdout, &stderr); code != 0 {
				t.Errorf("exit code %d, want 0", code)
			}

			firstLine, _, _ := strings.Cut(stdout.String(), "\n")
			if want := "womm - Works On My Machine"; firstLine != want {
				t.Errorf("first line %q, want %q", firstLine, want)
			}

			if stderr.Len() > 0 {
				t.Errorf("unexpected standard error: %q", stderr.String())
			}
		})
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := Main([]string{"--version"}, &stdout, &stderr); code != 0 {
		t.Errorf("exit code %d, want 0", code)
	}

	if got, want := stdout.String(), "womm "+currentVersion()+"\n"; got != want {
		t.Errorf("standard output %q, want %q", got, want)
	}

	if stderr.Len() > 0 {
		t.Errorf("unexpected standard error: %q", stderr.String())
	}
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		problem string
	}{
		{"no arguments", nil, "cannot run checks yet"},
		{"unknown flag", []string{"--nope"}, "-nope"},
		{"unknown command", []string{"nope"}, `unexpected argument "nope"`},
		{"argument after a flag", []string{"--version", "nope"}, `unexpected argument "nope"`},
		{"invalid flag value", []string{"--version=nope"}, "nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			if code := Main(tt.args, &stdout, &stderr); code != 2 {
				t.Errorf("exit code %d, want 2", code)
			}

			if stdout.Len() > 0 {
				t.Errorf("unexpected standard output: %q", stdout.String())
			}

			for _, want := range []string{tt.problem, "womm --help"} {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("standard error %q does not contain %q", stderr.String(), want)
				}
			}
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("disk full")
}

func TestOutputCannotBeWritten(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	if code := Main([]string{"--version"}, failingWriter{}, &stderr); code != 4 {
		t.Errorf("exit code %d, want 4", code)
	}

	if !strings.Contains(stderr.String(), "disk full") {
		t.Errorf("standard error %q does not say what went wrong", stderr.String())
	}
}
