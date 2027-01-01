package run_test

import (
	"context"
	"errors"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/unsupported"
)

// A run that is to mark its commit knows the repository before any command has started.
func TestMarks(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		origin, variable, inConfig string
		marks                      bool
		want                       string
		source                     github.Source
	}{
		"nothing names one":           {marks: true},
		"nothing, without the option": {},
		"origin":                      {origin: "git@github.com:octo/app", marks: true, want: "octo/app", source: github.FromOrigin},
		"origin is elsewhere":         {origin: "https://example.com/octo/app", marks: true},
		"elsewhere, and no option":    {origin: "https://example.com/octo/app"},
		"the variable":                {origin: "https://example.com/octo/app", variable: "octo/other", marks: true, want: "octo/other", source: github.FromEnvironment},
		"womm.yml":                    {variable: "octo/other", inConfig: "octo/third", marks: true, want: "octo/third", source: github.FromConfig},
		"named, without the option":   {origin: "git@github.com:octo/app", variable: "octo/other", inConfig: "octo/third"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := newCached(t)
			c.options.Marks = test.marks
			c.options.Environ = append(c.options.Environ, "WOMM_REPO="+test.variable)

			if test.origin != "" {
				c.repo.Git("remote", "add", "origin", test.origin)
			}

			if test.inConfig != "" {
				c.commit(t, "womm.yml", "version: 1\n", "version: 1\nrepo: "+test.inConfig+"\n")
			}

			if test.marks && test.want == "" {
				subject, err := run.Choose(t.Context(), &c.options)
				if _, ok := errors.AsType[*github.RepositoryError](err); !ok || subject != nil || run.ExitCode(err) != run.ExitUsage {
					t.Errorf("Choose = %v, %v with exit code %d, want that no repository is named", subject, err, run.ExitCode(err))
				}

				if last := lastAttempt(t, c.logsFolder(t)); last.Ended.IsZero() || last.ExitCode != run.ExitUsage {
					t.Errorf("the attempt is %+v, want that it ended with exit code 2", last)
				}

				c.assertLockFree(t)

				return
			}

			subject := c.choose(t)
			if test.want == "" {
				if subject.Repository != (github.Repository{}) {
					t.Errorf("the repository is %v, and nobody asked for it", subject.Repository)
				}
			} else if subject.Repository.String() != test.want || subject.Repository.Source != test.source {
				t.Errorf("the repository is %v from %s, want %s", subject.Repository, subject.Repository.Source, test.want)
			}
		})
	}
}

// Until all is posted, the file says what it says of a run that was killed.
func TestEndOfARunThatMarks(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		setup string
		code  int
		end   int
	}{
		"passed, and could not be marked": {":", run.ExitPassed, 3},
		"failed":                          {"exit 1", run.ExitFailed, run.ExitFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := newCached(t)
			c.options.Marks = true
			c.options.Environ = append(c.options.Environ, "WOMM_REPO=octo/app")
			c.put(t, "setup-hook", test.setup)

			subject := c.choose(t)
			outcome := c.test(t, t.Context(), subject, &run.TestOptions{}, test.code)

			if last := lastAttempt(t, c.logsFolder(t)); last.RunID != outcome.RunID || !last.Ended.IsZero() {
				t.Errorf("before the end the attempt is %+v, want one of run %s without an end", last, outcome.RunID)
			}

			if err := subject.End(test.end); err != nil {
				t.Fatal(err)
			}

			last := lastAttempt(t, c.logsFolder(t))
			if last.RunID != outcome.RunID || last.Ended.Before(last.Began) || last.ExitCode != test.end {
				t.Errorf("the attempt is %+v, want that run %s ended with exit code %d", last, outcome.RunID, test.end)
			}

			// Another run may be at it once the lock is gone.
			if err := errors.Join(subject.Release(), subject.End(run.ExitPassed)); err != nil {
				t.Fatal(err)
			}

			if after := lastAttempt(t, c.logsFolder(t)); *after != *last {
				t.Errorf("after Release the attempt became %+v, want %+v", after, last)
			}
		})
	}
}

// A repository that is found does not hide what is wrong besides, and neither does one that
// is not found.
func marksHidesNoOtherError(t *testing.T) {
	t.Parallel()

	for name, variable := range map[string]string{"found": "WOMM_REPO=octo/app", "not found": "WOMM_REPO="} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := copyAt(t, onBranch("modules"))
			p.options.Marks, p.options.Base = true, new("none")
			p.options.Environ = append(p.options.Environ, variable)

			subject, err := run.Choose(t.Context(), &p.options)
			if _, ok := errors.AsType[*unsupported.ContentError](err); !ok || subject != nil || run.ExitCode(err) != run.ExitCouldNotRun {
				t.Errorf("with a submodule Choose = %v, %v", subject, err)
			}

			p.options.Only = []string{"no-such-check"}

			subject, err = run.Choose(t.Context(), &p.options)
			if _, ok := errors.AsType[*run.UnknownCheckError](err); !ok || subject != nil {
				t.Errorf("with an unknown check Choose = %v, %v", subject, err)
			}
		})
	}
}

// The womm.yml on this branch asks for a newer womm, which may know another way.
func marksAndRequires(t *testing.T) {
	t.Parallel()

	p := copyAt(t, onBranch("feature"))
	p.options.Marks = true

	_, err := run.Choose(t.Context(), &p.options)
	if _, ok := errors.AsType[*github.RepositoryError](err); !ok || !run.RequiresUnchecked(err) {
		t.Errorf("Choose = %v, and that requires is unchecked: %t", err, run.RequiresUnchecked(err))
	}
}

func stoppedWithMarks(t *testing.T) {
	t.Parallel()

	started := filepath.Join(t.TempDir(), "started")
	if err := syscall.Mkfifo(started, 0o600); err != nil {
		t.Fatal(err)
	}

	p := copyAt(t, onBranch("main"))
	p.options.Marks, p.options.Base = true, new("none")

	p.stopAt(t, started, " remote get-url ", false)
	p.stopAt(t, started, " remote get-url ", true)
}

// Only the caller knows when a run that marks is over.
func TestOnlyEndEndsARunThatMarks(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.options.Marks = true
	c.options.Environ = append(c.options.Environ, "WOMM_REPO=octo/app")

	stopped, stop := context.WithCancel(t.Context())
	stop()

	subject := c.choose(t)
	if outcome := c.test(t, stopped, subject, &run.TestOptions{}, run.ExitInterrupted); outcome.Record != nil {
		t.Errorf("a run that was stopped before its first command has the record %+v", outcome.Record)
	}

	if last := lastAttempt(t, c.logsFolder(t)); !last.Ended.IsZero() {
		t.Errorf("Test without any command left the attempt %+v, want no end", last)
	}

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	if last := lastAttempt(t, c.logsFolder(t)); !last.Ended.IsZero() {
		t.Errorf("Release left the attempt %+v, want no end", last)
	}

	// The last one counts, because womm can be told to stop after the first.
	subject = c.choose(t)
	if err := errors.Join(subject.End(run.ExitPassed), subject.End(run.ExitInterrupted)); err != nil {
		t.Fatal(err)
	}

	if last := lastAttempt(t, c.logsFolder(t)); last.ExitCode != run.ExitInterrupted {
		t.Errorf("after two ends the attempt is %+v, want the last exit code", last)
	}
}
