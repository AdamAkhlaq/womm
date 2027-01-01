package run_test

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/run"
)

var advisedProject = template{name: "advised", files: map[string]string{".gitignore": "*.env\n", "womm.yml": `version: 1
base: none
copy: [a.env]
env: {inherit: [TRACKED], inherit_untracked: [UNTRACKED]}
checks:
  - {name: review, run: sh print, advisory: true}
  - {name: unit, run: sh print, timeout: 5m}
`, "print": `cat a.env
printf '%s\n' "$TRACKED" "$UNTRACKED" "$WOMM_ROOT/a" "$HOME/b" "$HOME/keys/very-private"
`}}

// advised is a project with an advisory check and a blocking one that print the same.
type advised struct {
	*commands
	home, tracked, untracked string
}

func newAdvised(t *testing.T) *advised {
	t.Helper()

	repo := advisedProject.copy(t)
	repo.Write("a.env", "PASSWORD=in-a-copy-file\n")

	return &advised{home: gittest.TempDir(t), tracked: "from-the-shell", untracked: "not-part-of-a-pass", commands: &commands{seen: gittest.TempDir(t), project: &project{
		repo: repo, options: run.Options{Dir: repo.Dir(), CacheDir: gittest.TempDir(t), Version: development},
	}}}
}

// run returns what was saved of the two checks.
func (a *advised) run(t *testing.T) (subject *run.Subject, review, unit *passes.Record) {
	t.Helper()

	a.options.Environ = append(a.repo.Environ(), "HOME="+a.home, "TRACKED="+a.tracked, "UNTRACKED="+a.untracked)
	subject = a.choose(t)
	outcome := a.test(t, t.Context(), subject, &run.TestOptions{}, 0)
	assertWarnings(t, outcome)

	return subject, savedResult(t, subject, outcome, "review"), savedResult(t, subject, outcome, "unit")
}

// savedResult reads what is on the disk.
func savedResult(t *testing.T, subject *run.Subject, outcome *run.Outcome, check string) *passes.Record {
	t.Helper()

	store := passes.New(ask(t, subject.Storage.PassesDir))
	defer store.Close()

	found, why, err := store.Find(fingerprintOf(t, outcome, check).Fingerprint, time.Now(), time.Hour)
	if err != nil || found == nil {
		t.Fatalf("%s: Find = %v, %q, %v", check, found, why, err)
	}

	return found
}

// shows compares an output as the run of the subject would show it.
func shows(t *testing.T, subject *run.Subject, record *passes.Record, want string) {
	t.Helper()

	cleaner, _, err := subject.Cleaner("")
	if err != nil {
		t.Fatal(err)
	}

	if got, err := record.Output.Clean(cleaner); err != nil || got.String() != want || record.Output.Cut() || record.Output.LeftOut() != "" {
		t.Errorf("the output is %q, %v, want %q", got, err, want)
	}
}

// textsIn returns all that is in the files of a folder.
func textsIn(t *testing.T, folder string) string {
	t.Helper()

	var all strings.Builder

	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		content, err := os.ReadFile(path) //nolint:gosec // The test's own folder.
		all.Write(content)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return all.String()
}

func TestOutputOfAnAdvisoryCheck(t *testing.T) {
	t.Parallel()

	a := newAdvised(t)
	first, review, unit := a.run(t)

	if run.KeepsCleaner(first) {
		t.Error("the cleaner for what is saved is still there after the run")
	}

	if unit.Output != nil || !unit.Passed {
		t.Errorf("the blocking check has the output %v, want none", unit.Output)
	}

	shows(t, first, review, "PASSWORD=[PASSWORD]\n[TRACKED]\n[UNTRACKED]\n./a\n~/b\n~/keys/very-private\n")

	stored := textsIn(t, ask(t, first.Storage.PassesDir))
	for _, secret := range []string{"in-a-copy-file", "from-the-shell", "not-part-of-a-pass", ask(t, first.Storage.CopyPath)} {
		if strings.Contains(stored, secret) {
			t.Errorf("%q is in the passes: %s", secret, stored)
		}
	}

	if strings.Count(stored, `\n./a\n`+a.home+`/b\n`+a.home+`/keys/very-private\n`) != 1 {
		t.Errorf("the output is not stored once with the whole path of the home folder: %s", stored)
	}

	if err := first.Release(); err != nil {
		t.Fatal(err)
	}

	// What a later run knows is found in what an earlier one saved.
	a.untracked = a.home + "/keys/very-private"
	second, again, _ := a.run(t)

	if again.Check.Fingerprint != review.Check.Fingerprint {
		t.Error("a variable that is not tracked changed the fingerprint")
	}

	shows(t, second, review, "PASSWORD=[PASSWORD]\n[TRACKED]\n[UNTRACKED]\n./a\n~/b\n[UNTRACKED]\n")
}

// Only the variables of inherit_untracked can have another value when a result is reused. The
// secrets of every other kind are those of the run that cleaned it.
func TestOtherSecretsAreAnotherCheck(t *testing.T) {
	t.Parallel()

	a := newAdvised(t)
	seen := map[string]string{}

	for _, step := range []struct {
		name   string
		change func()
		same   string
	}{
		{"the first run", func() {}, ""},
		{"a variable that is not tracked", func() { a.untracked += "-and-more" }, "the first run"},
		{"an inherited variable", func() { a.tracked += "-and-more" }, ""},
		{"a copy file", func() { a.repo.Write("a.env", "PASSWORD=in-a-copy-file-and-more\n") }, ""},
		{"a name in a copy file", func() { a.repo.Write("a.env", "PASSWORD=in-a-copy-file-and-more\nOTHER=another-value\n") }, ""},
	} {
		step.change()

		subject, review, _ := a.run(t)
		if err := subject.Release(); err != nil {
			t.Fatal(err)
		}

		of := review.Check.Fingerprint.String()
		if seen[of] != step.same {
			t.Errorf("after %s the fingerprint is that of %q, want %q", step.name, seen[of], step.same)
		}

		if seen[of] == "" {
			seen[of] = step.name
		}
	}
}

// The first try ends before the check, and what the second one reads is another secret.
func TestOutputAfterASecondCopy(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.commit(t, "womm.yml", "modules/made}", "modules/made}, {name: review, run: cat config/secret.env, advisory: true}")
	c.mustRun(t, "first", true)
	c.put(t, "versions-hook", `echo TOKEN=second-content > "`+filepath.Join(c.repo.Dir(), "config", "secret.env")+`"`)

	ctx := c.spoiling(t, t.Context())
	subject := c.choose(t)

	outcome := subject.Test(ctx, &run.TestOptions{})
	if outcome.ExitCode() != 0 {
		t.Fatalf("exit code %d: %v", outcome.ExitCode(), outcome.Err)
	}

	assertWarnings(t, outcome, engine.ErrRestoreChanged)

	shows(t, subject, savedResult(t, subject, outcome, "review"), "TOKEN=[TOKEN]\n")

	if stored := textsIn(t, ask(t, subject.Storage.PassesDir)); strings.Contains(stored, "second-content") {
		t.Errorf("the second secret is in the passes: %s", stored)
	}
}

// Nothing may wait for the cleaning once womm is told to stop, in either way. The cleaning
// here goes on until the test is over.
func TestStopWhileAnOutputIsCleaned(t *testing.T) {
	t.Parallel()

	for _, byChannel := range []bool{false, true} {
		t.Run(fmt.Sprint(byChannel), func(t *testing.T) {
			t.Parallel()

			a := newAdvised(t)
			stopNow, cleaning, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())

			defer cancel()
			defer close(over)

			a.options.StopNow = stopNow
			a.options.Environ = append(a.repo.Environ(), "HOME="+a.home)
			subject := a.choose(t)

			run.MakeCleanersWith(subject, func(private clean.Private) (*clean.Cleaner, []string) {
				close(cleaning)
				<-over

				return clean.New(private)
			})

			go func() {
				<-cleaning

				if byChannel {
					close(stopNow)
				} else {
					cancel()
				}
			}()

			outcome := a.test(t, ctx, subject, &run.TestOptions{}, 130)
			assertCopy(t, subject.Storage, false)
			assertWarnings(t, outcome)

			if got := len(outcome.Record.PassWarnings); got != 0 {
				t.Errorf("there are %d warnings about passes, want none: %v", got, outcome.Record.PassWarnings)
			}

			store := passes.New(ask(t, subject.Storage.PassesDir))
			defer store.Close()

			of := fingerprintOf(t, outcome, "review").Fingerprint
			if found, why, err := store.Find(of, time.Now(), time.Hour); err != nil || found != nil || why != "there is no pass for it" {
				t.Errorf("Find = %v, %q, %v, want no pass", found, why, err)
			}

			// The attempt is over, so nothing is left of it.
			if left, err := os.ReadDir(filepath.Join(ask(t, subject.Storage.PassesDir), of.String())); err != nil || len(left) > 0 {
				t.Errorf("%v is left of the attempt (%v)", left, err)
			}
		})
	}
}

func TestOutputThatCannotBeCleaned(t *testing.T) {
	t.Parallel()

	a := newAdvised(t)
	a.options.Environ = append(a.repo.Environ(), "HOME="+a.home)
	subject := a.choose(t)
	run.MakeCleanersWith(subject, func(clean.Private) (*clean.Cleaner, []string) { panic("a fault") })

	outcome := a.test(t, t.Context(), subject, &run.TestOptions{}, 0)
	if got := outcome.Record.PassWarnings; len(got) != 1 || !strings.Contains(got[0].Error(), "a fault") {
		t.Errorf("the warnings about passes are %v, want the fault", got)
	}

	of := fingerprintOf(t, outcome, "review").Fingerprint
	if left, err := os.ReadDir(filepath.Join(ask(t, subject.Storage.PassesDir), of.String())); err != nil || len(left) > 0 {
		t.Errorf("%v is left of the attempt (%v), want no pass", left, err)
	}
}
