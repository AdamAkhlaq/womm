package run_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/setupcache"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// cachedConfig has a setup that counts its starts. Each hook is a script that the test
// writes, and that is in no key.
const cachedConfig = `version: 1
copy: [config/secret.env]
env:
  set: {MODE: fast}
  inherit: [SEEN, REGION, HELPER]
  inherit_untracked: [OTHER]
versions: [cat "$SEEN/version", . "$SEEN/versions-hook"]
setup:
  run: echo x >> "$SEEN/starts" && mkdir modules && cat lock > modules/made && . "$SEEN/setup-hook"
  files: [lock]
  cache: [modules]
checks: [{name: unit, run: cmp lock modules/made}]
`

// cached is a project whose setup is kept.
type cached struct {
	*commands
	starts   int
	progress chan engine.Result
}

var cachedProject = template{name: "cached", files: map[string]string{
	".gitignore": "secret.env\nmodules\n", "womm.yml": cachedConfig, "lock": "one\n", "config/tracked": "one\n",
}}

func newCached(t *testing.T) *cached {
	t.Helper()

	repo := cachedProject.copy(t)
	repo.Write("config/secret.env", secret)

	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	seen := gittest.TempDir(t)
	c := &cached{commands: &commands{seen: seen, project: &project{repo: repo, options: run.Options{
		Dir: repo.Dir(), CacheDir: gittest.TempDir(t), Version: development, Base: new("none"),
		Environ: append(repo.Environ(), "SEEN="+seen, "HELPER="+program, "TMPDIR="+gittest.TempDir(t)),
	}}}}
	c.put(t, "version", "1")
	c.put(t, "versions-hook", ":")
	c.put(t, "setup-hook", ":")

	return c
}

// put writes a file that the commands use.
func (c *cached) put(t *testing.T, name, content string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(c.seen, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// setupStarted reports whether setup has started since the last call.
func (c *cached) setupStarted(t *testing.T) bool {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(c.seen, "starts"))
	if err != nil {
		t.Fatal(err)
	}

	before := c.starts
	c.starts = strings.Count(string(content), "x")

	return c.starts > before
}

// run tests the project once, from Choose to Release, and says whether setup started.
func (c *cached) run(t *testing.T, ctx context.Context, wantCode int) (outcome *run.Outcome, started bool) { //nolint:revive // As in test.
	t.Helper()

	subject := c.choose(t) //nolint:contextcheck // Only the test itself may be stopped.
	outcome = c.test(t, ctx, subject, &run.TestOptions{Progress: c.progress}, wantCode)

	// Also when the commands ran a second time, in another clean copy.
	if record := outcome.Record; wantCode == 0 && len(record.Fingerprints) != len(record.Selected()) {
		t.Errorf("there are %d fingerprints for %d checks", len(record.Fingerprints), len(record.Selected()))
	}

	assertCopy(t, subject.Storage, false)

	if err := subject.Release(); err != nil {
		t.Error(err)
	}

	return outcome, c.setupStarted(t)
}

func (c *cached) mustRun(t *testing.T, name string, wantStarted bool) *run.Outcome {
	t.Helper()

	outcome, started := c.run(t, t.Context(), 0)
	if started != wantStarted {
		t.Errorf("%s: setup started: %t, want %t. Cache = %+v", name, started, wantStarted, outcome.Record.Cache)
	}

	if state := outcome.Record.Setup[0].State; (state == engine.SetupRestored) == wantStarted {
		t.Errorf("%s: setup is %s", name, state)
	}

	assertWarnings(t, outcome)

	if len(outcome.Record.Cache.Warnings) > 0 {
		t.Errorf("%s: warnings = %v", name, outcome.Record.Cache.Warnings)
	}

	return outcome
}

// caches is the folder of all setup caches.
func (c *cached) caches(t *testing.T) string {
	t.Helper()

	return ask(t, c.storage(t).SetupCachesDir)
}

func (c *cached) assertNoCache(t *testing.T) {
	t.Helper()

	entries, err := os.ReadDir(c.caches(t))
	if err != nil || len(entries) != 0 {
		t.Errorf("there is %v, %v, want no cache", entries, err)
	}
}

func (c *cached) commit(t *testing.T, path, old, replacement string) {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(c.repo.Dir(), path)) //nolint:gosec // The path is in the test's own folder.
	if err != nil || !strings.Contains(string(content), old) {
		t.Fatalf("%s does not have %q: %v", path, old, err)
	}

	c.repo.Write(path, strings.Replace(string(content), old, replacement, 1))
	c.repo.Commit("change")
}

// Each source of the key is changed alone, after a run that saved the setup before it.
// What in womm.yml counts, and which values, is in TestSetupInput.
func TestSetupIsReused(t *testing.T) {
	t.Parallel()

	c := newCached(t)

	first := c.mustRun(t, "first", true)
	if got := first.Record.Cache.NotRestored; !strings.Contains(got, "there is no setup cache") {
		t.Errorf("NotRestored = %q", got)
	}

	second := c.mustRun(t, "second", false)
	if got := second.Record.Cache; got.NotRestored != "" || got.NotSaved != "" {
		t.Errorf("Cache = %+v, want no reasons", got)
	}

	secretPath := filepath.Join(c.repo.Dir(), "config", "secret.env")
	config := func(old, replacement string) func() { return func() { c.commit(t, "womm.yml", old, replacement) } }
	environ := func(variable string) func() {
		return func() { c.options.Environ = append(c.options.Environ, variable) }
	}

	for _, step := range []struct {
		name   string
		change func()
		starts bool
	}{
		{"a file of setup.files", func() { c.commit(t, "lock", "one", "two") }, true},
		{"its bytes in the clean copy", func() {
			// No commit says so.
			path := filepath.Join(c.repo.Dir(), ".git", "info", "attributes")
			if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("lock text eol=crlf\n"), 0o600)); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"its mode", func() {
			if err := os.Chmod(filepath.Join(c.repo.Dir(), "lock"), 0o700); err != nil { //nolint:gosec // It has to be executable.
				t.Fatal(err)
			}

			c.repo.Commit("mode")
		}, true},
		{"setup.run", config("run: echo x", "run: echo xy"), true},
		{"setup.cache", config("cache: [modules]", "cache: [modules, '!modules/none']"), true},
		{"an output", func() { c.put(t, "version", "2") }, true},
		{"env.set", config("MODE: fast", "MODE: slow"), true},
		{"a variable", environ("REGION=eu"), true},
		{"a copy file", func() { c.repo.Write("config/secret.env", secret+"2") }, true},
		{"a copy file that can run", func() {
			if err := os.Chmod(secretPath, 0o700); err != nil { //nolint:gosec // It has to be executable.
				t.Fatal(err)
			}
		}, true},

		{"a variable that is not tracked, a check and a file that is not listed", func() {
			environ("OTHER=1")()
			c.repo.Write("config/tracked", "two\n")
			config("checks: [{name: unit,", "# no change\nchecks: [{name: unit, advisory: false,")()
		}, false},
		{"the version before the last", func() { c.repo.Write("config/secret.env", secret+"3") }, true},
		{"and back", func() { c.repo.Write("config/secret.env", secret+"2") }, false},
	} {
		step.change()
		c.mustRun(t, step.name, step.starts)
	}

	// A folder of its own has caches of its own.
	c.repo = c.repo.AddWorktree("other")
	c.repo.Write("config/secret.env", secret+"2")
	c.options.Dir = c.repo.Dir()

	if err := os.Chmod(filepath.Join(c.repo.Dir(), "config", "secret.env"), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	c.mustRun(t, "another worktree", true)
	c.mustRun(t, "another worktree again", false)
}

// Whatever a run keeps has to be found again by `womm clean`.
func TestEverythingKeptIsListed(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.mustRun(t, "first", true)

	listing, err := storage.List(t.Context(), c.options.CacheDir)
	if err != nil || listing.Err != nil {
		t.Fatalf("got the error %v, and the listing %+v", err, listing)
	}

	var kinds []storage.Kind

	for _, owner := range listing.Owners {
		for _, item := range owner.Items {
			kinds = append(kinds, item.Kind)

			if item.Kind == storage.Unknown || item.Kind == storage.Unfinished {
				t.Errorf("the listing has %q as %s. If a package keeps something new there, add a row for it to places in internal/storage/list.go", item.Paths, item.Kind)
			}
		}
	}

	for _, kind := range []storage.Kind{storage.SetupCaches, storage.Logs, storage.Snapshots, storage.Results, storage.Bookkeeping} {
		if !slices.Contains(kinds, kind) {
			t.Errorf("the listing has no %s, only %q", kind, kinds)
		}
	}
}

// The key has the files that setup names, whether they are committed or not.
func TestSetupOfWorkingFiles(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.mustRun(t, "the commit", true)

	c.options.WorkInProgress = true
	c.repo.Write("config/tracked", "edited\n")
	c.repo.Write("new", "one\n")
	c.mustRun(t, "after the commit, with other edits", false)

	c.repo.Write("lock", "two\n")
	c.mustRun(t, "with an edited lockfile", true)

	// The check compares what setup made with the lockfile of its own copy.
	c.options.WorkInProgress = false
	c.mustRun(t, "the commit again", false)

	c.repo.Commit("the lockfile")
	c.mustRun(t, "the commit that has the edits", false)
}

// A partial run and a full one use the same cache, because both save and restore it
// before any check.
func TestOnlySomeChecks(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.commit(t, "womm.yml", "lock modules/made}", `lock modules/made}, {name: other, run: ': >> "$SEEN/other"'}, {name: third, run: 'true', needs: [unit]}`)

	partial := func(ctx context.Context, name string, wantStarted bool) {
		t.Helper()

		c.options.Only = []string{"third"}
		outcome, started := c.run(t, ctx, 0)
		c.options.Only = nil

		record := outcome.Record
		if record.Verdict() != engine.SelectedPassed || !slices.Equal(record.Only, []string{"third"}) || started != wantStarted {
			t.Errorf("%s: %s, Only = %q, setup started: %t", name, record.Verdict(), record.Only, started)
		}

		if checks := record.Checks; checks[0].State != engine.Passed || checks[1].State != engine.NotSelected || checks[2].State != engine.Passed {
			t.Errorf("%s: the checks are %+v", name, checks)
		}

		if _, err := os.Lstat(filepath.Join(c.seen, "other")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the other check ran: %v", name, err)
		}
	}

	partial(t.Context(), "first", true)
	partial(t.Context(), "again", false)

	// The whole project begins again, and the checks that were asked for stay the same.
	partial(c.spoiling(t, t.Context()), "with a cache that cannot be used", true)

	if got := c.mustRun(t, "a full run", false); got.Record.Verdict() != engine.RunPassed || len(got.Record.Only) != 0 {
		t.Errorf("the full run gives %s, with Only = %q", got.Record.Verdict(), got.Record.Only)
	}

	if err := os.Remove(filepath.Join(c.seen, "other")); err != nil {
		t.Fatal(err)
	}

	// The other way round.
	c.put(t, "version", "2")
	c.mustRun(t, "a full run that saves", true)

	if err := os.Remove(filepath.Join(c.seen, "other")); err != nil {
		t.Fatal(err)
	}

	partial(t.Context(), "what a full run saved", false)

	c.options.Only = []string{"third"}
	c.put(t, "versions-hook", "echo > lock")

	if outcome, started := c.run(t, t.Context(), 4); started || !errors.Is(outcome.Record.Err, engine.ErrTouched) || outcome.Record.Checks[1].State != engine.NotSelected {
		t.Errorf("setup started: %t, record = %+v", started, outcome.Record)
	}
}

// This is what must never happen: a setup that changes a file of the commit fails, and
// its cache lets the next run pass.
func TestSetupThatChangesTrackedFiles(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.put(t, "setup-hook", "echo changed > config/tracked")

	for range 2 {
		outcome, started := c.run(t, t.Context(), 1)
		if record := outcome.Record; !started || record.Setup[0].State != engine.Unverified || len(record.Changed) != 1 {
			t.Errorf("setup started: %t, and is %+v. Changed = %q", started, record.Setup[0], record.Changed)
		}

		c.assertNoCache(t)
	}
}

func TestCopyFileThatChanged(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.put(t, "setup-hook", "printf TOKEN=hash > config/secret.env")

	outcome, started := c.run(t, t.Context(), 0)
	if got := outcome.Record.Cache; !started || !strings.Contains(got.NotSaved, `"config/secret.env" is no longer as womm copied it, and a later run would not have that change. Let setup not change it`) || len(got.Warnings) > 0 {
		t.Errorf("setup started: %t, Cache = %+v", started, got)
	}

	c.assertNoCache(t)
	c.put(t, "setup-hook", ":")
	c.mustRun(t, "no change", true)
}

// spoiling changes a file of the commit once, as soon as something was restored next to
// it. The hooks find a file second from then on.
func (c *cached) spoiling(t *testing.T, ctx context.Context) context.Context { //nolint:revive // As in test.
	t.Helper()

	top := ask(t, c.storage(t).CopyPath)
	restored := filepath.Join(top, "modules", "made")

	return &endsWhenThere{Context: ctx, path: restored, gone: restored, end: sync.OnceFunc(func() {
		if err := errors.Join(os.WriteFile(filepath.Join(top, "config", "tracked"), []byte("changed\n"), 0o600), os.WriteFile(filepath.Join(c.seen, "second"), nil, 0o600)); err != nil {
			t.Error(err)
		}
	})}
}

// The files of the commit are not as they were after a restore, so the cache goes and
// everything begins again.
func TestCacheThatCannotBeUsed(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.mustRun(t, "first", true)

	// Restore looks only at the record and at the content.
	folder := c.caches(t)

	mark := filepath.Join(folder, cacheIn(t, folder).Name(), "mark")
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	c.progress = make(chan engine.Result, 20)

	outcome, started := c.run(t, c.spoiling(t, t.Context()), 0)
	assertWarnings(t, outcome, engine.ErrRestoreChanged)

	if text := fmt.Sprint(outcome.Warnings); !strings.Contains(text, "config/tracked") || strings.Contains(text, "Run womm again") {
		t.Errorf("warnings = %s, want the file and no advice to try again", text)
	}

	record := outcome.Record
	if !started || record.Setup[0].State != engine.Passed || record.Cache.Unusable || !strings.Contains(record.Cache.NotRestored, "a warning says") {
		t.Errorf("setup started: %t, record = %+v", started, record)
	}

	if after := cacheIn(t, folder).Name(); after != filepath.Base(filepath.Dir(mark)) {
		t.Errorf("the key is now %q", after)
	}

	if _, err := os.Lstat(mark); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the cache is still the one that could not be used: %v", err)
	}

	// Only the second time saves passes, and each attempt of the first has ended.
	files, err := filepath.Glob(filepath.Join(c.options.CacheDir, "womm", "v*", "projects", "*", "passes", "*", "*"))
	if err != nil || len(files) == 0 || slices.ContainsFunc(files, func(file string) bool { return filepath.Base(file) != "pass" }) {
		t.Errorf("the passes are %q, %v, want some and no mark", files, err)
	}

	// The logs that count are those of the last id.
	attempt := lastAttempt(t, c.logsFolder(t))

	runs, err := runlog.Runs(ask(t, c.storage(t).LogsDir))
	if err != nil || len(runs) != 3 || runs[0].ID != outcome.RunID || !strings.Contains(record.Versions[0].Log, outcome.RunID) {
		t.Errorf("Runs = %v, %v, and the id is %q", runs, err, outcome.RunID)
	}

	if attempt.RunID != outcome.RunID || attempt.Ended.IsZero() {
		t.Errorf("the attempt is %+v, want one with the id %q", attempt, outcome.RunID)
	}

	// Both times count.
	first, last := (<-c.progress).Started, record.Versions[0].Started
	if !first.Before(last) || first.Before(record.Started) || record.Duration < last.Sub(first) {
		t.Errorf("the run started at %v and took %v. The versions commands began at %v and %v", record.Started, record.Duration, first, last)
	}
}

// cacheIn returns the only cache.
func cacheIn(t *testing.T, folder string) os.DirEntry {
	t.Helper()

	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 1 {
		t.Fatalf("there is %v, %v, want one cache", entries, err)
	}

	return entries[0]
}

// Another program changes the cache while it is restored, and womm sees that. A later run
// could not see it any more, so the cache has to go, also if no save replaces it.
func TestCacheThatChangedMeanwhile(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.mustRun(t, "first", true)

	folder := c.caches(t)
	saved := filepath.Join(folder, cacheIn(t, folder).Name(), "content", "modules", "made")

	restored := filepath.Join(ask(t, c.storage(t).CopyPath), "modules", "made")

	c.put(t, "setup-hook", "exit 3")

	var changed error

	// As long as before, and with another time.
	ctx := &endsWhenThere{Context: t.Context(), path: restored, gone: restored, end: sync.OnceFunc(func() {
		changed = errors.Join(os.WriteFile(saved, []byte("two\n"), 0o600), os.Chtimes(saved, time.Time{}, time.Unix(1, 0)))
	})}

	outcome, started := c.run(t, ctx, 1)
	assertWarnings(t, outcome, setupcache.ErrHalfRestored)
	c.assertNoCache(t)

	if text := fmt.Sprint(outcome.Warnings); changed != nil || !started || !strings.Contains(text, "another program changed it") {
		t.Errorf("setup started: %t, with %s, %v", started, text, changed)
	}

	c.put(t, "setup-hook", ":")
	c.mustRun(t, "after that", true)
}

// Setup could make something else of it, and put it back so that nothing shows later. So
// nothing runs, and the cache is still good for the next run.
func TestVersionsCommandThatChangesTheCopy(t *testing.T) {
	t.Parallel()

	for _, cache := range []bool{true, false} {
		c := newCached(t)
		if cache {
			c.mustRun(t, "first", true)
		} else {
			c.commit(t, "womm.yml", "  cache: [modules]\n", "")
		}

		// Something else is there, and nothing that womm made has changed.
		c.put(t, "versions-hook", "echo > config/new")

		outcome, started := c.run(t, t.Context(), 0)
		assertWarnings(t, outcome)

		if got := outcome.Record.Cache; !started || strings.Contains(got.NotRestored, "`versions` command") != cache || (got.NotSaved != "") != cache || got.Saved || len(got.Warnings) > 0 {
			t.Errorf("setup started: %t, Cache = %+v", started, got)
		}

		for _, tt := range []struct {
			change, want string
			always       bool
		}{
			{"echo more >> lock", `"lock" has other content`, true},
			{"echo more >> config/secret.env", "the `copy` file \"config/secret.env\" is no longer as womm copied it", true},
			{`cd .. && mv "$WOMM_ROOT" "$SEEN/moved" && cp -Rp "$SEEN/moved" "$WOMM_ROOT" && rm -r "$SEEN/moved"`, "the clean copy itself was removed or replaced", false},
		} {
			if !cache && !tt.always {
				continue
			}

			c.put(t, "versions-hook", tt.change)

			outcome, started := c.run(t, t.Context(), 4)
			assertWarnings(t, outcome)

			record := outcome.Record
			if text := fmt.Sprint(record.Err); started || !errors.Is(record.Err, engine.ErrTouched) || !strings.Contains(text, ":\n"+tt.want+"\nCorrect") || record.Changed != nil || (record.Touched.CopyFile != "") != strings.Contains(tt.want, "`copy` file") || fmt.Sprint(record.Cache) != fmt.Sprint(engine.CacheRecord{}) {
				t.Errorf("%s: setup started: %t, record = %+v", tt.change, started, record)
			}
		}

		c.put(t, "versions-hook", ":")

		if cache {
			c.mustRun(t, "as before", false)
		}
	}
}

// What is left may be something else than the clean copy, and then that is elsewhere.
func TestWhatCannotBeRemoved(t *testing.T) {
	t.Parallel()

	const (
		secrets = "What is left can include the `copy` files and any secrets in them"
		moved   = "womm does not remove one that was moved"
		find    = "which still holds the `copy` files. Look for it and delete it"
	)

	c := newCached(t)
	subject := c.choose(t)
	aside := func(path string) error { return os.Rename(path, path+".moved") }

	for name, tt := range map[string]struct {
		act         func(path string) error
		wants, nots []string
	}{
		"the copy": {func(string) error { return nil }, []string{secrets}, []string{moved, "In the place of"}},
		"another folder": {
			func(path string) error { return errors.Join(aside(path), os.Mkdir(path, 0o700)) },
			[]string{"something that womm did not make", moved, find},
			[]string{secrets},
		},
		"a link to the copy": {
			func(path string) error { return errors.Join(aside(path), os.Symlink(path+".moved", path)) },
			[]string{"something that womm did not make", moved, find},
			[]string{secrets},
		},
		"nothing": {
			func(path string) error {
				copies := filepath.Dir(path)

				return errors.Join(os.Rename(copies, copies+".moved"), os.Mkdir(copies+".empty", 0o700), os.Symlink(copies+".empty", copies))
			},
			[]string{"there is now nothing", moved, find},
			[]string{secrets},
		},
		"nobody knows": {
			func(path string) error {
				copies := filepath.Dir(path)

				return errors.Join(os.Rename(copies, copies+".moved"), os.Symlink(copies, copies))
			},
			[]string{"Besides that, womm could not find out whether its clean copy is still at", secrets},
			[]string{moved},
		},
	} {
		// They share a working folder, so one comes after the other.
		copies := filepath.Dir(ask(t, subject.Storage.CopyPath))
		err := run.RemoveAfter(t.Context(), subject, tt.act)

		for _, want := range tt.wants {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q", name, err, want)
			}
		}

		for _, not := range tt.nots {
			if err != nil && strings.Contains(err.Error(), not) {
				t.Errorf("%s: %v, want no %q", name, err, not)
			}
		}

		if err := errors.Join(os.RemoveAll(copies), os.RemoveAll(copies+".moved"), os.RemoveAll(copies+".empty")); err != nil {
			t.Fatal(err)
		}
	}

	// Without copy files, nothing is said about them.
	subject.Config.Copy = nil

	if err := run.RemoveAfter(t.Context(), subject, aside); err != nil {
		t.Errorf("after the copy went away: %v", err)
	}

	file := func(path string) error { return errors.Join(os.RemoveAll(path), os.WriteFile(path, nil, 0o600)) }

	err := run.RemoveAfter(t.Context(), subject, file)
	if err == nil || !strings.HasSuffix(err.Error(), moved) {
		t.Errorf("a file in its place: %v, want %q at the end", err, moved)
	}

	// The copy is not finished, but its folder is there and known.
	subject.Config.Copy = []string{"none"}

	err = run.RemoveAfter(t.Context(), subject, file)
	if err == nil || !strings.HasSuffix(err.Error(), find) {
		t.Errorf("a file in the place of a copy that was not finished: %v, want %q at the end", err, find)
	}
}

// All of these change one clean copy, one after the other.
func TestUntouched(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	subject := c.choose(t)

	defer func() { _ = subject.Release() }()

	top, untouched, spoil, err := run.Untouched(t.Context(), subject)
	if err != nil {
		t.Fatal(err)
	}

	const copyChanged = "a copy file: config/secret.env"

	for _, tt := range []struct{ change, want string }{
		{"echo more >> lock", `"lock" has other content`},
		{"echo more >> lock; echo more >> config/secret.env", `"lock" has other content`},
		{"chmod u+x lock", `"lock" is now a program`},
		{"rm lock", `"lock" is missing`},
		{"mv lock real && ln -s real lock", `"lock" is now a link`},
		{"rm config/tracked && mkdir config/tracked", `"config/tracked" is now a folder`},
		{"echo more >> config/secret.env", copyChanged},
		{"printf TOKEN=hash > config/secret.env", copyChanged},
		{"chmod u+x config/secret.env", copyChanged},
		{"rm config/secret.env", copyChanged},
		{"mv config/secret.env config/real && ln -s real config/secret.env", copyChanged},
		{"rm config/secret.env && mkdir config/secret.env", copyChanged},
		{"echo > config/new; echo > new", ""},
		{"git update-ref refs/new HEAD", `".git/refs/new" was added, and git can give other answers because of it`},
		{"git update-ref refs/new HEAD; echo more >> config/secret.env", copyChanged},
		{"git rm -q --cached lock", `"lock" is not in git's index as it is in the commit`},
	} {
		restore := "git update-ref -d refs/new; git read-tree HEAD; rm -rf lock real new config && mkdir config && printf 'one\\n' > lock && printf 'one\\n' > config/tracked && printf " + secret + " > config/secret.env"

		for _, step := range []struct{ command, want string }{{tt.change, tt.want}, {restore, ""}} {
			cmd := exec.CommandContext(t.Context(), "sh", "-c", step.command) //nolint:gosec // The commands are those above.
			cmd.Dir = top

			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v, %s", step.command, err, output)
			}

			changed, err := untouched(t.Context())

			got := strings.Join(cleancopy.Lines(changed.Changes), "\n")
			if changed.CopyFile != "" {
				got += "a copy file: " + changed.CopyFile
			}

			if got != step.want || err != nil {
				t.Errorf("%s, then %s: %q, %v, want %q", tt.change, step.command, got, err, step.want)
			}
		}
	}

	index := filepath.Join(top, ".git", "index")

	good, unread := os.ReadFile(index) //nolint:gosec // The path is in the clean copy.
	if unread != nil {
		t.Fatal(unread)
	}

	for _, tt := range []struct {
		content []byte
		want    string
	}{{[]byte("no index"), "could not compare git's index"}, {good, ""}} {
		if err := os.WriteFile(index, tt.content, 0o600); err != nil {
			t.Fatal(err)
		}

		if changed, err := untouched(t.Context()); (err != nil) != (tt.want != "") || !strings.Contains(fmt.Sprint(err), tt.want) || len(changed.Changes) > 0 {
			t.Errorf("an index of %d bytes: %+v, %v, want %q", len(tt.content), changed, err, tt.want)
		}
	}

	spoil()

	if changed, err := untouched(t.Context()); err == nil || !strings.Contains(err.Error(), "`copy` files could not be compared") {
		t.Errorf("a file that cannot be compared: %+v, %v, want an error", changed, err)
	}
}

// Root may read everything.
func TestCopyFileThatCannotBeCompared(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 && canReadAll(t) {
		t.Skip("this needs a user whom permission bits stop")
	}

	c := newCached(t)
	c.mustRun(t, "first", true)
	c.put(t, "versions-hook", "chmod 0 config/secret.env")

	outcome, started := c.run(t, t.Context(), 4)
	if err := outcome.Record.Err; started || !errors.Is(err, engine.ErrTouched) || !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "`copy` files could not be compared") {
		t.Errorf("setup started: %t, Err = %v", started, err)
	}
}

// The commands run once more after a cache could not be used, and are looked at again.
func TestVersionsCommandThatChangesTheSecondCopy(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.mustRun(t, "first", true)
	c.put(t, "versions-hook", `if test -e "$SEEN/second"; then echo > lock; fi`)

	outcome, started := c.run(t, c.spoiling(t, t.Context()), 4)
	assertWarnings(t, outcome, engine.ErrRestoreChanged)

	if started || !errors.Is(outcome.Record.Err, engine.ErrTouched) {
		t.Errorf("setup started: %t, record = %+v", started, outcome.Record)
	}
}

// If the second setup fails, the run fails, and the cache that was bad is gone.
func TestSecondSetupFails(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.mustRun(t, "first", true)
	c.put(t, "setup-hook", "exit 3")

	outcome, started := c.run(t, c.spoiling(t, t.Context()), 1)
	assertWarnings(t, outcome, engine.ErrRestoreChanged)
	c.assertNoCache(t)

	if !started || outcome.Record.Setup[0].ExitCode != 3 {
		t.Errorf("setup started: %t, and is %+v", started, outcome.Record.Setup[0])
	}
}

// Root may read and remove everything.
func TestCacheThatIsStuck(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 && canReadAll(t) {
		t.Skip("this needs a user whom permission bits stop")
	}

	c := newCached(t)
	c.mustRun(t, "first", true)

	folder := c.caches(t)
	name := cacheIn(t, folder).Name()
	chmod := func(path string, mode os.FileMode) {
		t.Helper()

		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}

	// A file that cannot be read shows only when a part was restored.
	chmod(filepath.Join(folder, name, "content", "modules", "made"), 0)

	outcome, started := c.run(t, t.Context(), 0)
	assertWarnings(t, outcome, setupcache.ErrHalfRestored)

	if !started {
		t.Error("setup did not start after half a restore")
	}

	c.mustRun(t, "after half a restore", false)

	ctx := c.spoiling(t, t.Context())
	chmod(folder, 0o500)
	t.Cleanup(func() { _ = os.Chmod(folder, 0o700) }) //nolint:gosec // The test's own folder can now be removed.

	outcome, _ = c.run(t, ctx, 0)
	assertWarnings(t, outcome, setupcache.ErrNotRemoved, engine.ErrRestoreChanged)

	if text := outcome.Warnings[0].Error(); !strings.Contains(text, name) {
		t.Errorf("warning = %s, want the place of the cache", text)
	}

	if len(outcome.Record.Cache.Warnings) != 1 {
		t.Errorf("warnings = %v, want that the save failed", outcome.Record.Cache.Warnings)
	}
}

func canReadAll(t *testing.T) bool {
	t.Helper()

	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, nil, 0); err != nil {
		t.Fatal(err)
	}

	_, err := os.ReadFile(path) //nolint:gosec // The test made it.

	return err == nil
}

// womm is stopped while it makes the second copy, and then while the second setup runs.
func TestStoppedAfterACacheWasUnusable(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	started := c.pipe(t, "again")
	wait := fmt.Sprintf(waits, "again")
	usual := c.options.Environ
	c.useStandIn(t, " read-tree ", "if test -e '"+c.seen+"/hold' && test -e '"+c.seen+"/second'; then "+
		fmt.Sprintf("%s='%s' %s='%s' exec '%s'", startedVariable, started, finishedVariable, started+".finished", c.helper())+"; fi")
	// The stand-in leaves only git's own environment. It starts a shell for every git, so
	// only the run that needs it has it.
	withStandIn := slices.Concat(c.options.Environ, []string{"SEEN=" + c.seen, "HELPER=" + c.helperPath(t), "PATH=" + standInPath(c) + ":" + os.Getenv("PATH")})
	c.options.Environ = usual

	for _, inSetup := range []bool{false, true} {
		c.mustRun(t, "first", true)

		if inSetup {
			c.put(t, "setup-hook", wait)
		} else {
			c.put(t, "hold", "")

			c.options.Environ = withStandIn
		}

		ctx, cancel := context.WithCancelCause(t.Context())

		go func() {
			if waitFor(started) == nil {
				cancel(errEnded)
			}
		}()

		outcome, _ := c.run(t, c.spoiling(t, ctx), 130)
		cancel(nil)

		c.options.Environ = usual

		assertWarnings(t, outcome, engine.ErrRestoreChanged)
		c.assertNoCache(t)

		if (outcome.Record != nil) != inSetup || !errors.Is(outcome.Err, git.ErrStopped) || c.saw("again.finished") {
			t.Errorf("in setup: %t: Record = %+v, Err = %v", inSetup, outcome.Record, outcome.Err)
		}

		for _, name := range []string{"hold", "second"} {
			if err := os.RemoveAll(filepath.Join(c.seen, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// --keep leaves the copy that the last commands ran in, or the half of a restore.
func TestKeptWithACache(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.put(t, "setup-hook", `mkdir modules/z && touch modules/z/1 modules/z/2; test ! -e "$SEEN/second" || echo again >> modules/made`)
	c.mustRun(t, "first", true)

	kept := func(ctx context.Context, wantCode int) *run.Outcome {
		t.Helper()

		subject := c.choose(t) //nolint:contextcheck // Only the test itself may be stopped.
		defer func() { _ = subject.Release() }()

		outcome := c.test(t, ctx, subject, &run.TestOptions{Keep: true}, wantCode)

		content, err := os.ReadFile(filepath.Join(assertKept(t, subject, outcome), "config", "secret.env"))
		if err != nil || string(content) != secret {
			t.Fatalf("the kept copy has %q, %v", content, err)
		}

		return outcome
	}

	// The check compares what setup made, so it fails too.
	outcome := kept(c.spoiling(t, t.Context()), 1)
	assertWarnings(t, outcome, engine.ErrRestoreChanged)

	for name, want := range map[string]string{"config/tracked": "one\n", "modules/made": "one\nagain\n"} {
		content, err := os.ReadFile(filepath.Join(outcome.Kept.Path, name)) //nolint:gosec // The path is in the test's own folder.
		if err != nil || string(content) != want {
			t.Errorf("%s holds %q, %v, want %q as in the second copy", name, content, err, want)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// The next run removes the copy before anything asks for this folder.
	top := outcome.Kept.Path
	outcome = kept(&endsWhenThere{Context: ctx, end: cancel, path: filepath.Join(top, "modules"), gone: filepath.Join(top, "modules")}, 130)
	assertWarnings(t, outcome)

	if !c.setupStarted(t) {
		t.Error("the second setup did not start")
	}

	if setup := outcome.Record.Setup[0]; setup.State != engine.Interrupted || !errors.Is(setup.Err, setupcache.ErrHalfRestored) {
		t.Errorf("setup is %+v, want half a restore", setup)
	}

	// A folder lists what it holds in any order, so nothing may be there yet.
	if entries, err := os.ReadDir(filepath.Join(top, "modules")); err != nil || len(entries) > 0 {
		t.Errorf("the restore went on after the stop: %v, %v", entries, err)
	}

	// Half a copy is in nobody's way. The cache went, because nobody can say for certain
	// that only the stop was in the way.
	if outcome, started := c.run(t, t.Context(), 1); !started || outcome.Record.Setup[0].State != engine.Passed {
		t.Errorf("setup started: %t, and is %+v", started, outcome.Record.Setup[0])
	}
}

// endsWhenThere ends when somebody asks for it once a path is there, after it was gone.
type endsWhenThere struct {
	context.Context //nolint:containedctx // It is one.

	end        func()
	path, gone string
	wasGone    atomic.Bool
}

func (c *endsWhenThere) Err() error {
	if _, err := os.Lstat(c.gone); err != nil {
		c.wasGone.Store(true)
	}

	if _, err := os.Lstat(c.path); err == nil && c.wasGone.Load() {
		c.end()
	}

	return c.Context.Err()
}

func (c *cached) helperPath(t *testing.T) string {
	t.Helper()

	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	return program
}

func standInPath(c *cached) string {
	path := ""
	for _, variable := range c.options.Environ {
		if value, found := strings.CutPrefix(variable, "PATH="); found {
			path = value
		}
	}

	return path
}

// Without a key nothing is restored or saved, and the run goes on.
func TestSetupWithoutAKey(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	folder := c.caches(t)

	if err := errors.Join(os.Remove(folder), os.WriteFile(folder, nil, 0o600)); err != nil {
		t.Fatal(err)
	}

	outcome, started := c.run(t, t.Context(), 0)
	if got := outcome.Record.Cache; !started || len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0].Error(), folder) || got.NotSaved == "" {
		t.Errorf("setup started: %t, Cache = %+v", started, got)
	}
}

func TestSetupFilesAreAskedFirst(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.commit(t, "womm.yml", "files: [lock]", "files: [lcok]")

	_, err := run.Choose(t.Context(), &c.options)
	if _, refused := errors.AsType[*run.ConfigError](err); !refused || run.ExitCode(err) != 2 || !strings.Contains(err.Error(), "lcok") || run.RequiresUnchecked(err) {
		t.Errorf("Choose = %v, want that womm.yml is refused", err)
	}

	c.assertLockFree(t)
	c.commit(t, "womm.yml", "version: 1\n", "version: 1\nrequires: \">=9.0.0\"\n")

	if _, err = run.Choose(t.Context(), &c.options); !run.RequiresUnchecked(err) || run.ExitCode(err) != 2 {
		t.Errorf("Choose = %v, want that the version was not checked", err)
	}

	// Without a cache, the fingerprints of the checks still depend on them.
	c.commit(t, "womm.yml", "  cache: [modules]\n", "")

	if _, err = run.Choose(t.Context(), &c.options); run.ExitCode(err) != 2 || !strings.Contains(err.Error(), "lcok") {
		t.Errorf("Choose = %v without a cache, want that womm.yml is refused", err)
	}
}

func TestWarningsAboutTheCache(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	folder := c.caches(t)
	c.put(t, "setup-hook", "mkfifo modules/pipe")

	for _, name := range []string{".DS_Store", "notes"} {
		if err := os.WriteFile(filepath.Join(folder, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, want := range [][]string{{`"modules/pipe"`, `"notes"`}, {`"notes"`}} {
		outcome, _ := c.run(t, t.Context(), 0)

		text := fmt.Sprint(outcome.Record.Cache.Warnings)
		if len(outcome.Record.Cache.Warnings) != 1 || strings.Contains(text, "pipe") != (len(want) == 2) || !strings.Contains(text, `"notes"`) || strings.Contains(text, "DS_Store") {
			t.Errorf("warnings = %s, want one with %q", text, want)
		}
	}
}

// The project's own files are not in the cache of a folder that holds both.
func TestCacheWithoutTheProjectsFiles(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.commit(t, "womm.yml", "cache: [modules]", "cache: [modules, config]")
	c.put(t, "setup-hook", "echo made > config/made")
	c.mustRun(t, "first", true)

	content := filepath.Join(c.caches(t), cacheIn(t, c.caches(t)).Name(), "content", "config")

	entries, err := os.ReadDir(content)
	if err != nil || len(entries) != 1 || entries[0].Name() != "made" {
		t.Errorf("the cache has %v, %v, want only what setup made", entries, err)
	}

	c.mustRun(t, "second", false)
}
