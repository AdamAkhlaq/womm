package run_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

const (
	// No two checks are the same, or they would share a pass.
	confirmedConfig = "version: 1\nbase: main\nmax_age: 3h\nchecks: [{name: unit, run: 'true', max_age: 1h}, {name: lint, run: test ! -e broken}, {name: review, run: ':', advisory: true, max_age: 48h}]\n"

	otherCommit = "0123456789012345678901234567890123456789"
)

func confirmed(t *testing.T) *cached {
	t.Helper()

	c := newCached(t)
	c.repo.Write("womm.yml", confirmedConfig)
	c.repo.Commit("checks")

	return c
}

// fingerprintOf returns that of a check in the run.
func fingerprintOf(t *testing.T, outcome *run.Outcome, check string) fingerprint.Check {
	t.Helper()

	each := outcome.Record.Fingerprints[check]

	made, err := each.Get()
	if err != nil {
		t.Fatal(err)
	}

	return made
}

// assertRefused wants an error with a text, and with ErrPassGone only if a pass is missing.
func assertRefused(t *testing.T, name string, err error, want string, passGone bool) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) || errors.Is(err, run.ErrPassGone) != passGone {
		t.Errorf("%s: ConfirmPass = %v, want %q, and that a pass is gone: %t", name, err, want, passGone)
	}
}

// Everything but one condition holds each time, also the passes in the store.
func TestConfirmPassAsksForEachCondition(t *testing.T) {
	t.Parallel()

	const (
		notIt     = "did not test exactly that commit"
		notPassed = "did not pass as a whole"
	)

	c := confirmed(t)
	subject := c.choose(t)
	head := subject.Snapshot.Commit

	assertRefused(t, "before Test", subject.ConfirmPass(t.Context(), head), "has no result", false)

	outcome := c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	other, err := subject.Project.Run(t.Context(), &git.Command{Args: []string{"rev-parse", "HEAD~1"}})
	if err != nil {
		t.Fatal(err)
	}

	first := strings.TrimSpace(string(other))

	for name, test := range map[string]struct {
		change   func()
		want     string
		passGone bool
	}{
		"a merge":                {func() { subject.Snapshot.Kind = snapshot.Merged }, notIt, false},
		"working files":          {func() { subject.Snapshot.Kind = snapshot.WorkInProgress }, notIt, false},
		"no kind":                {func() { subject.Snapshot.Kind = "" }, notIt, false},
		"another tested commit":  {func() { subject.Snapshot.Commit = first }, notIt, false},
		"another commit at HEAD": {func() { subject.Decision.Head.Commit = first }, notIt, false},
		"other files":            {func() { subject.Snapshot.Tree = otherCommit }, "its files are not the ones", false},
		"no blocking check": {func() {
			for i := range subject.Config.Checks {
				subject.Config.Checks[i].Advisory = true
			}
		}, "without a blocking check", false},
		"no fingerprint": {func() { delete(outcome.Record.Fingerprints, "lint") }, `check "lint" has none`, true},
		"a fingerprint that does not cover everything": {func() {
			outcome.Record.Fingerprints["unit"] = engine.Uncovered(new(fingerprintOf(t, outcome, "unit")), errors.New("something was left"))
		}, `check "unit" has none: something was left`, true},
		"a check failed":        {func() { outcome.Record.Checks[1].State = engine.Failed }, notPassed, false},
		"a check did not run":   {func() { outcome.Record.Checks[1].State = engine.NotStarted }, notPassed, false},
		"setup failed":          {func() { outcome.Record.Setup = []engine.Result{{State: engine.Failed}} }, notPassed, false},
		"before failed":         {func() { outcome.Record.Before = []engine.Result{{State: engine.TimedOut}} }, notPassed, false},
		"stopped":               {func() { outcome.Record.Interrupted = true }, notPassed, false},
		"a partial run":         {func() { outcome.Record.Only = []string{"unit", "lint", "review"} }, notPassed, false},
		"womm could not tell":   {func() { outcome.Record.Err = errors.New("test") }, notPassed, false},
		"no result":             {func() { outcome.Err = errors.New("test") }, notPassed, false},
		"nothing ran":           {func() { outcome.Record = nil }, "has no result", false},
		"an advisory failed":    {func() { outcome.Record.Checks[2].State = engine.Failed }, "", false},
		"an advisory uncovered": {func() { delete(outcome.Record.Fingerprints, "review") }, "", false},
	} {
		taken, decision, config, ended, record := subject.Snapshot, *subject.Decision, *subject.Config, *outcome, *outcome.Record
		subject.Config.Checks, outcome.Record.Checks, outcome.Record.Fingerprints = slices.Clone(config.Checks), slices.Clone(record.Checks), maps.Clone(record.Fingerprints)

		kept := outcome.Record

		test.change()

		err := subject.ConfirmPass(t.Context(), head)
		if test.want != "" {
			assertRefused(t, name, err, test.want, test.passGone)
		} else if err != nil {
			t.Errorf("%s: %v", name, err)
		}

		*kept = record
		subject.Snapshot, *subject.Decision, *subject.Config, *outcome = taken, decision, config, ended

		if err := subject.ConfirmPass(t.Context(), head); err != nil {
			t.Fatalf("without %s: %v", name, err)
		}
	}

	assertRefused(t, "a commit that was not tested", subject.ConfirmPass(t.Context(), first), notIt, false)
	assertRefused(t, "a short name", subject.ConfirmPass(t.Context(), head[:7]), notIt, false)

	stopped, stop := context.WithCancel(t.Context())
	stop()

	// The second is refused before womm starts git, which would notice the stop too.
	for _, commit := range []string{head, first} {
		if err := subject.ConfirmPass(stopped, commit); !errors.Is(err, git.ErrStopped) {
			t.Errorf("%s after a stop: %v", commit, err)
		}
	}

	// HEAD is only read once.
	c.repo.Write("new", "")
	c.repo.Commit("later")

	if err := subject.ConfirmPass(t.Context(), head); err != nil {
		t.Errorf("after HEAD has moved: %v", err)
	}

	assertRefused(t, "the new commit", subject.ConfirmPass(t.Context(), c.repo.Git("rev-parse", "HEAD")), notIt, false)

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	assertRefused(t, "after Release", subject.ConfirmPass(t.Context(), head), "is over", false)
}

// The run passed and has its passes each time, but another one may have run beside it.
func TestConfirmPassLooksAtTheLockFile(t *testing.T) {
	t.Parallel()

	c := confirmed(t)
	subject := c.choose(t)
	c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	path, away := c.lockPath(t), filepath.Join(gittest.TempDir(t), "away")
	folder := filepath.Dir(path)

	must := func(errs ...error) {
		t.Helper()

		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	confirm := func() error { return subject.ConfirmPass(t.Context(), subject.Snapshot.Commit) }

	must(confirm(), os.Rename(path, away))

	err := confirm()
	assertRefused(t, "without the file", err, "womm did not mark the commit: "+path+": the lock file was removed or replaced", false)

	if !errors.Is(err, lock.ErrReplaced) {
		t.Errorf("without the file: %v", err)
	}

	other, err := lock.Acquire(path)
	must(err)
	assertRefused(t, "beside another run", confirm(), "removed or replaced", false)
	must(other.Release(), os.Rename(away, path), confirm())

	// A link to itself fails for every user, also for root.
	must(os.Rename(folder, away), os.Symlink(folder, folder))
	assertRefused(t, "without an answer", confirm(), "could not find out whether the lock file "+path+" is still in its place", false)
	must(os.Remove(folder), os.Rename(away, folder), confirm())

	// It is the last look, so nothing else is read after it.
	must(os.Remove(path), os.RemoveAll(ask(t, subject.Storage.PassesDir)))
	assertRefused(t, "without the passes too", confirm(), "there is no pass for it", true)
}

// The run passed each time, and only what the store has is different.
func TestConfirmPassReadsThePassesAgain(t *testing.T) {
	t.Parallel()

	c := confirmed(t)
	subject := c.choose(t)
	outcome := c.test(t, t.Context(), subject, &run.TestOptions{}, 0)
	head := subject.Snapshot.Commit
	confirm := func() error { return subject.ConfirmPass(t.Context(), head) }

	// As another womm does it.
	begin := func(check string) *passes.Attempt {
		attempt, err := passes.New(ask(t, subject.Storage.PassesDir)).Begin(fingerprintOf(t, outcome, check).Fingerprint)
		if err != nil {
			t.Fatal(err)
		}

		return attempt
	}
	pass := func(check string, age time.Duration) {
		saved, err := begin(check).Save(&passes.Record{
			Name: check, Check: fingerprintOf(t, outcome, check), Passed: true, Tree: subject.Snapshot.Tree, Commit: head, Started: time.Now().Add(-age), Womm: development,
		})
		if !saved || err != nil {
			t.Fatalf("Save = %t, %v", saved, err)
		}
	}

	if err := confirm(); err != nil {
		t.Fatal(err)
	}

	for _, check := range []string{"unit", "lint"} {
		begun := begin(check)
		assertRefused(t, check+" runs again", confirm(), `that of check "`+check+`" does not count now: there is no pass for it (max_age is `, true)

		if err := begun.Discard(); err != nil {
			t.Fatal(err)
		}

		assertRefused(t, check+" failed elsewhere", confirm(), "there is no pass for it", true)
		pass(check, 0)

		if err := confirm(); err != nil {
			t.Errorf("%s passed elsewhere: %v", check, err)
		}
	}

	// Neither limit is near the time that this test takes. That of unit is its own.
	pass("lint", 2*time.Hour)

	if err := confirm(); err != nil {
		t.Errorf("a pass that is not too old: %v", err)
	}

	// The longest limit is that of review, and counts for no other check.
	pass("lint", 4*time.Hour)
	assertRefused(t, "older than the limit of the whole project", confirm(), "its pass is too old (max_age is 3h0m0s). Run womm again", true)
	pass("lint", 0)

	pass("unit", 2*time.Hour)
	assertRefused(t, "an old pass", confirm(), "its pass is too old (max_age is 1h0m0s). Run womm again", true)

	// As if the run had taken as long as that.
	started := &outcome.Record.Checks[0].Started
	before := *started
	*started = time.Now().Add(-2 * time.Hour)

	assertRefused(t, "a long run", confirm(), "(max_age is 1h0m0s). This run has gone on for longer than that", true)

	// A check that did not run itself says nothing about how long that takes.
	*started = time.Time{}

	assertRefused(t, "a check that did not run", confirm(), "(max_age is 1h0m0s). Run womm again", true)

	// Nor does another check.
	*started = time.Now().Add(-5 * time.Hour)

	pass("lint", 4*time.Hour)
	assertRefused(t, "a long run of another check", confirm(), "(max_age is 3h0m0s). Run womm again", true)
	pass("lint", 0)

	*started = before

	pass("unit", -time.Hour)
	assertRefused(t, "a pass from the future", confirm(), "dated in the future", true)
	pass("unit", 0)

	// Nobody relies on this one.
	begin("review")

	if err := confirm(); err != nil {
		t.Errorf("without the pass of an advisory check: %v", err)
	}

	// Both are named.
	begin("unit")
	begin("lint")
	assertRefused(t, "two are gone", confirm(), `check "unit"`, true)
	assertRefused(t, "two are gone", confirm(), `check "lint"`, true)

	// The stop comes while womm is at the last condition but one, when git is done.
	ctx, stop := context.WithCancel(t.Context())
	kept := outcome.Record.Fingerprints["unit"]
	outcome.Record.Fingerprints["unit"] = engine.NotFingerprinted(stoppingError(stop))

	if err := subject.ConfirmPass(ctx, head); !errors.Is(err, git.ErrStopped) {
		t.Errorf("a stop meanwhile: %v", err)
	}

	outcome.Record.Fingerprints["unit"] = kept

	folder := ask(t, subject.Storage.PassesDir)
	if err := errors.Join(os.Rename(folder, folder+"-old"), os.WriteFile(folder, nil, 0o600)); err != nil {
		t.Fatal(err)
	}

	assertRefused(t, "a store that cannot be read", confirm(), "could not look for that of", true)
}

// stoppingError stops womm when it is put into a text.
type stoppingError func()

func (stop stoppingError) Error() string {
	stop()

	return "none"
}

// The run passed, and since then the project has lost a file of the commit.
func TestConfirmPassOfAnIncompleteCommit(t *testing.T) {
	t.Parallel()

	c := confirmed(t)
	subject := c.choose(t)
	c.test(t, t.Context(), subject, &run.TestOptions{}, 0)
	c.loseFile(t)

	err := subject.ConfirmPass(t.Context(), subject.Snapshot.Commit)
	assertRefused(t, "without a file", err, "could not make sure that it tested the files", false)

	if !errors.Is(err, snapshot.ErrIncompleteCommit) {
		t.Errorf("ConfirmPass = %v, want ErrIncompleteCommit", err)
	}
}

// These are the limits of the plan's words, also for a pass that the run has just saved.
func TestConfirmPassOfRuns(t *testing.T) {
	t.Parallel()

	c := confirmed(t)
	confirm := func(name string, wantCode int, want string, passGone bool) {
		t.Helper()

		subject := c.choose(t)
		c.test(t, t.Context(), subject, &run.TestOptions{}, wantCode)

		err := subject.ConfirmPass(t.Context(), c.repo.Git("rev-parse", "HEAD"))
		if want == "" && err != nil {
			t.Errorf("%s: %v", name, err)
		} else if want != "" {
			assertRefused(t, name, err, want, passGone)
		}

		if err := subject.Release(); err != nil {
			t.Error(err)
		}
	}

	c.options.Base = nil
	confirm("on the base branch", 0, "", false)

	c.options.Only = []string{"unit", "lint", "review"}
	confirm("every check by name", 0, "did not pass as a whole", false)

	const (
		none = " has none: womm made no fingerprint for this check"
		left = none + ", because this run left it out. Run womm again with every check, which means without `--only`"
	)

	// The full run before this one has left a good pass of lint.
	c.options.Only = []string{"unit"}
	confirm("without a blocking check", 0, `every blocking check:`+"\n"+`check "lint"`+left, true)

	c.options.Only, c.options.WorkInProgress = nil, true
	confirm("--wip without changes", 0, "did not test exactly", false)

	c.options.WorkInProgress = false

	c.repo.Write("broken", "")
	c.repo.Commit("broken")
	confirm("a failure", 1, `check "lint" does not count now`, true)

	c.repo.Write("womm.yml", strings.Replace(confirmedConfig, "max_age: 1h", "max_age: 0", 1))
	c.repo.Git("rm", "--quiet", "broken")
	c.repo.Commit("never reuse unit")
	confirm("max_age of 0", 0, "too old (max_age is 0s). With 0 no pass ever counts", true)

	c.repo.Write("womm.yml", confirmedConfig+"versions: ['echo >left']\n")
	c.repo.Commit("versions leaves something")
	confirm("a leftover", 0, "no fingerprint covers that", true)

	// Then no check has a fingerprint, whether or not this run left it out.
	c.repo.Write("womm.yml", confirmedConfig+"versions: ['false']\n")
	c.repo.Commit("versions fails")
	confirm("no versions", 4, `check "unit"`+none+"\n"+`check "lint"`+none, true)

	c.options.Only = []string{"unit"}
	confirm("no versions and --only", 4, `check "unit"`+none+"\n"+`check "lint"`+left, true)
}

// The merge changes no file, so OwnFiles is true all the same.
func TestConfirmPassOnABranch(t *testing.T) {
	t.Parallel()

	c := confirmed(t)
	origin := filepath.Join(filepath.Dir(c.repo.Dir()), "origin")
	c.repo.Git("clone", "--quiet", "--bare", ".", origin)
	c.repo.Git("remote", "add", "origin", origin)
	c.repo.Git("checkout", "--quiet", "-b", "feature")
	c.repo.Write("new", "")
	c.repo.Commit("same files")

	c.options.Base = nil

	for _, behind := range []bool{false, true} {
		if behind {
			c.repo.Git("push", "--quiet", "origin", c.repo.Git("commit-tree", "-p", "main", "-m", "the same", "HEAD^{tree}")+":refs/heads/main")
		}

		subject := c.choose(t)
		c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

		if !subject.Snapshot.OwnFiles || subject.Snapshot.Base == "" {
			t.Fatalf("the snapshot is %+v", subject.Snapshot)
		}

		err := subject.ConfirmPass(t.Context(), c.repo.Git("rev-parse", "HEAD"))
		if behind {
			assertRefused(t, "a branch behind its base", err, "did not test exactly", false)
			assertRefused(t, "the merge", subject.ConfirmPass(t.Context(), subject.Snapshot.Commit), "did not test exactly", false)
		} else if err != nil {
			t.Errorf("a branch that has its base: %v", err)
		}

		if err := subject.Release(); err != nil {
			t.Error(err)
		}
	}
}

// The passes of the first run are still there.
func TestConfirmPassAfterAPanic(t *testing.T) {
	t.Parallel()

	c := confirmed(t)
	subject := c.choose(t)
	c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	if err := subject.ConfirmPass(t.Context(), subject.Snapshot.Commit); err != nil {
		t.Fatal(err)
	}

	func() {
		defer func() {
			if recover() == nil {
				t.Error("Test did not panic")
			}
		}()

		subject.Test(t.Context(), nil)
	}()

	assertRefused(t, "after a panic", subject.ConfirmPass(t.Context(), subject.Snapshot.Commit), "has no result", false)
}
