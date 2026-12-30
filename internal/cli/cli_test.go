package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestHelp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		args string
		want string
	}{
		{"--help", "womm - Works On My Machine"},
		{"-h", "womm - Works On My Machine"},
		{"logs --help", "womm logs - show the output of the last run in this folder"},
		{"logs unit -h", "womm logs - show the output of the last run in this folder"},
	}
	for _, tt := range tests {
		t.Run(tt.args, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			if code := Main(t.Context(), strings.Fields(tt.args), &Process{Stdout: &stdout, Stderr: &stderr}); code != 0 {
				t.Errorf("exit code %d, want 0", code)
			}

			firstLine, _, _ := strings.Cut(stdout.String(), "\n")
			if firstLine != tt.want {
				t.Errorf("first line %q, want %q", firstLine, tt.want)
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
	if code := Main(t.Context(), []string{"--version"}, &Process{Stdout: &stdout, Stderr: &stderr}); code != 0 {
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
		help    string
	}{
		{"no arguments", nil, "cannot mark a commit yet", "`womm --no-mark`"},
		{"no mark flag", []string{"--base", "main"}, "cannot mark a commit yet", "`womm --no-mark`"},
		{"no value", []string{"--no-mark", "--base"}, "--base has no value: give the name of a branch, as in `--base main`", "`womm --help`"},
		{"empty value", []string{"--no-mark", "--base="}, "give the name of a branch", "`womm --help`"},
		{"flag as a value", []string{"--base", "--no-mark"}, "give the name of a branch", "`womm --help`"},
		{"dashes as a value", []string{"--no-mark", "--base", "--", "x"}, "--base: give the name of a branch", "`womm --help`"},
		{"value twice", []string{"--no-mark", "--base", "a", "--base=b"}, "--base: the flag is given twice", "`womm --help`"},
		{"flag twice", []string{"--no-mark", "--no-mark"}, "--no-mark: the flag is given twice", "`womm --help`"},
		{"value for a flag without one", []string{"--no-mark=false"}, "--no-mark takes no value. Give it as --no-mark alone", "`womm --help`"},
		{"keep with a value", []string{"--no-mark", "--keep=true"}, "--keep takes no value. Give it as --keep alone", "`womm --help`"},
		{"keep alone", []string{"--keep"}, "cannot mark a commit yet", "`womm --no-mark`"},
		{"keep twice", []string{"--no-mark", "--keep", "--keep"}, "--keep: the flag is given twice", "`womm --help`"},
		{"json twice", []string{"--no-mark", "--json", "--json"}, "--json: the flag is given twice", "`womm --help`"},
		{"empty value for a flag without one", []string{"--no-mark="}, "--no-mark takes no value", "`womm --help`"},
		{"three dashes", []string{"---no-mark"}, `there is no flag "---no-mark"`, "`womm --help`"},
		{"argument after a value", []string{"--no-mark", "--base=main", "x"}, `unexpected argument "x"`, "`womm --help`"},
		{"only without a value", []string{"--only"}, "--only has no value: give the name of a check, as in `--only unit`", "`womm --help`"},
		{"only with an empty value", []string{"--only", "unit", "--only="}, "--only: give the name of a check", "`womm --help`"},
		{"only with a flag as a value", []string{"--only", "--no-mark"}, "--only: give the name of a check", "`womm --help`"},
		{"wip with a base", []string{"--wip", "--base", "main"}, "--wip and --base do not go together", "`womm --help`"},
		{"wip with no base", []string{"--base=none", "--no-mark", "--wip", "--json"}, "Leave one of them out", "`womm --help`"},
		{"wip twice", []string{"--wip", "--wip"}, "--wip: the flag is given twice", "`womm --help`"},
		{"wip with a value", []string{"--wip=true"}, "--wip takes no value", "`womm --help`"},
		{"unknown flag", []string{"--nope"}, `there is no flag "--nope"`, "`womm --help`"},
		{"unknown command", []string{"nope"}, `unknown command "nope"`, "`womm --help`"},
		{"argument after a flag", []string{"--version", "nope"}, `unexpected argument "nope"`, "`womm --help`"},
		{"command after a flag", []string{"--version", "logs"}, `unexpected argument "logs"`, "`womm --help`"},
		{"invalid flag value", []string{"--version=nope"}, "--version takes no value", "`womm --help`"},
		{"unknown flag of a command", []string{"logs", "--nope"}, "-nope", "`womm logs --help`"},
		{"unknown flag after a name", []string{"logs", "unit", "--nope"}, "-nope", "`womm logs --help`"},
		{"no flag after --", []string{"logs", "--", "unit", "--raw"}, `unexpected argument "--raw"`, "`womm logs --help`"},
		{"dashes after --", []string{"logs", "--", "-x", "-y"}, `unexpected argument "-y"`, "`womm logs --help`"},
		{"two names", []string{"logs", "unit", "lint"}, `unexpected argument "lint"`, "`womm logs --help`"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			if code := Main(t.Context(), tt.args, &Process{Stdout: &stdout, Stderr: &stderr}); code != 2 {
				t.Errorf("exit code %d, want 2", code)
			}

			if stdout.Len() > 0 {
				t.Errorf("unexpected standard output: %q", stdout.String())
			}

			for _, want := range []string{tt.problem, tt.help} {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("standard error %q does not contain %q", stderr.String(), want)
				}
			}
		})
	}
}

func TestLongMessageIsCutInTheMiddle(t *testing.T) {
	t.Parallel()

	got := execute(t, &Process{}, "start"+strings.Repeat("x", 1<<20))
	got.assertCode(t, exitUsage, `womm: unknown command "startxxx`, "xxx\n[...]\nxxx", "Run `womm --help` to see what womm accepts.\n")

	if len(got.stderr) > 9000 {
		t.Errorf("the message has %d bytes", len(got.stderr))
	}
}

type failingWriter struct {
	failure error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.failure
}

func TestOutputCannotBeWritten(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	if code := Main(t.Context(), []string{"--version"}, &Process{Stdout: failingWriter{errors.New("disk full")}, Stderr: &stderr}); code != 4 {
		t.Errorf("exit code %d, want 4", code)
	}

	if !strings.Contains(stderr.String(), "disk full") {
		t.Errorf("standard error %q does not say what went wrong", stderr.String())
	}
}
