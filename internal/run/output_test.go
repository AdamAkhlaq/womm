package run

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// keeping returns the outputs of a run with these secrets.
func keeping(t *testing.T, private clean.Private, logs runlog.Run) outputs {
	t.Helper()

	return (&Subject{hidden: func() clean.Private { return private }, newCleaner: clean.New}).keepOutputs(t.Context(), logs)
}

// kept is for a run that nobody stops.
func kept(t *testing.T, keep outputs, command runlog.Command) *passes.Output {
	t.Helper()

	output, err := keep(command)
	if output == nil || err != nil {
		t.Fatalf("there is no output: %v", err)
	}

	return output
}

// printed writes the log of a check.
func printed(t *testing.T, logs runlog.Run, check, text string) runlog.Command {
	t.Helper()

	command := runlog.Check(check)

	path, err := logs.LogPath(command)
	if err == nil {
		err = os.WriteFile(path, []byte(text), 0o600)
	}

	if err != nil {
		t.Fatal(err)
	}

	return command
}

func TestKeepOutputs(t *testing.T) {
	t.Parallel()

	logs, err := runlog.Start(gittest.TempDir(t), "rabcdefgh2345")
	if err != nil {
		t.Fatal(err)
	}

	const million = 1 << 20

	readable := clean.Private{CopyFiles: map[string][]byte{"a.env": []byte("KEY=" + strings.Repeat("-", 300) + "x")}}
	unreadable := clean.Private{CopyFiles: map[string][]byte{"a.env": []byte("no such line")}}
	reader, _ := clean.New(clean.Private{})

	for name, test := range map[string]struct {
		private clean.Private
		printed string
		text    string
		cut     bool
		leftOut passes.Reason
	}{
		"some":             {readable, "one\n" + strings.Repeat("-", 300) + "x\n", "one\n[KEY]\n", false, ""},
		"nothing":          {readable, "", "", false, ""},
		"more than a read": {readable, "first\n" + strings.Repeat("\x1b[m", million/3) + "\n", "\n", true, ""},
		"hard to search":   {readable, strings.Repeat("-", 200_000), "", false, passes.TooHard},
		"one long line":    {readable, strings.Repeat("y", million+1), "", false, passes.LongLine},
		"unknown secrets":  {unreadable, "one\n", "", false, passes.UnknownSecrets},
		"nothing but them": {unreadable, "", "", false, passes.UnknownSecrets},
	} {
		got := kept(t, keeping(t, test.private, logs), printed(t, logs, strings.ReplaceAll(name, " ", "-"), test.printed))

		if got.Cut() != test.cut || got.LeftOut() != test.leftOut {
			t.Errorf("%s: cut: %t, left out: %q, want %t and %q", name, got.Cut(), got.LeftOut(), test.cut, test.leftOut)
		}

		if text, err := got.Clean(reader); text.String() != test.text || (err == nil) != (test.leftOut == "") {
			t.Errorf("%s: the output is %.100q, %v, want %.100q", name, text, err, test.text)
		}
	}

	got := kept(t, keeping(t, readable, logs), runlog.Check("no-log"))
	if got.LeftOut() != passes.NoLog {
		t.Errorf("without a log, %q is the reason, want %q", got.LeftOut(), passes.NoLog)
	}
}

// To make a cleaner can take a second.
func TestOneCleanerForAllChecks(t *testing.T) {
	t.Parallel()

	logs, err := runlog.Start(gittest.TempDir(t), "rabcdefgh2345")
	if err != nil {
		t.Fatal(err)
	}

	var made atomic.Int64

	keep := (&Subject{hidden: func() clean.Private { return clean.Private{} }, newCleaner: func(private clean.Private) (*clean.Cleaner, []string) {
		made.Add(1)

		return clean.New(private)
	}}).keepOutputs(t.Context(), logs)

	if made.Load() != 0 {
		t.Error("a cleaner was made before any check needed it")
	}

	command := printed(t, logs, "review", "one\n")

	var checks sync.WaitGroup
	for range 8 {
		checks.Go(func() {
			if got, err := keep(command); err != nil || got == nil || got.LeftOut() != "" {
				t.Errorf("the output is %v, %v, want one", got, err)
			}
		})
	}

	checks.Wait()

	if made.Load() != 1 {
		t.Errorf("%d cleaners were made, want 1", made.Load())
	}
}

// Once womm is told to stop, in either way, a check waits for no cleaning. That ends later,
// and nobody waits for its result then. Whatever waits for ever here is a deadlock at once.
func TestStopLeavesTheCleaningBehind(t *testing.T) {
	t.Parallel()

	for _, byChannel := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			stopNow, over := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())

			defer cancel()

			subject := &Subject{hidden: func() clean.Private { return clean.Private{} }, stopNow: stopNow, newCleaner: func(private clean.Private) (*clean.Cleaner, []string) {
				<-over

				return clean.New(private)
			}}

			go func() {
				synctest.Wait()

				if byChannel {
					close(stopNow)
				} else {
					cancel()
				}
			}()

			if output, err := subject.keepOutputs(ctx, runlog.Run{})(runlog.Check("review")); output != nil || err != nil {
				t.Errorf("the output is %v, %v, want nothing", output, err)
			}

			close(over)
		})
	}
}

// A panic beside the run would end womm, and leave the clean copy.
func TestCleaningThatPanics(t *testing.T) {
	t.Parallel()

	keep := (&Subject{hidden: func() clean.Private { panic("a fault") }, newCleaner: clean.New}).keepOutputs(t.Context(), runlog.Run{})

	output, err := keep(runlog.Check("review"))
	if output != nil || err == nil || !strings.Contains(err.Error(), "a fault") || !strings.Contains(err.Error(), runlog.Check("review").String()) {
		t.Errorf("the output is %v, %v, want an error", output, err)
	}
}
