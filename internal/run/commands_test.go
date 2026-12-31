package run_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/copyfiles"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	// secretFile has every character that is special in an exclude file.
	secretFile = `secret [1]\?*.env` //nolint:gosec // The name of a file.
	secret     = "TOKEN=hush"

	// see writes what a command finds into the folder that the test reads. Git
	// must not know of the copied file, which the project's own list hides.
	see = `printf '%s\n' "$WOMM_ROOT" "$(pwd -P)" "$WOMM_PORT_WEB" "$WOMM_RUN_ID" "$(cat secret*.env)" "git:$(git status --porcelain)" > "$SEEN/$1"` + "\n"

	settings = `version: 1
parallel: 1
copy: ['` + secretFile + `']
ports: [web]
env:
  inherit: [SEEN, HELPER]
`
	oneCheck = "checks: [{name: unit, run: sh see unit}]\n"
	// waits runs until womm stops it, and writes to a pipe when it has begun.
	waits = `WOMM_TEST_STARTED="$SEEN/%[1]s.pipe" WOMM_TEST_FINISHED="$SEEN/%[1]s.finished" exec "$HELPER"`
)

// configs are the files of the project's commits, by name.
var configs = map[string]string{
	"full": settings + `versions: [sh see versions-1]
setup:
  run: sh see setup
  files: [see]
  cache: [modules]
before: [sh see before-1]
after: ['sh see after-1 && WOMM_TEST_LOCK="$SEEN/ports/$WOMM_PORT_WEB" "$HELPER"']
checks:
  - {name: unit, run: sh see unit}
  - {name: advice, run: sh see advice && exit 3, advisory: true}
  - {name: last, run: test -s "$SEEN/unit" && sh see last && echo $WOMM_COMMIT > "$SEEN/commit", needs: [unit], uses_git: true}
`,
	"fails": settings + "versions: ['true']\nchecks: [{name: unit, run: sh see unit && exit 1}]\n",
	"edits": settings + "checks: [{name: unit, run: echo >> src/a.txt}]\n",
	"one":   settings + oneCheck,
	"links": settings + "after: ['cd ../.. && mv copies moved && ln -s moved copies']\n" + oneCheck,
	"waits": settings + "after: [sh see after-1]\nbefore: [sh see before-1]\nchecks: [{name: unit, run: '" + fmt.Sprintf(waits, "unit") + "'}]\n",
	"waits twice": settings + "before: ['true']\nafter: ['" + fmt.Sprintf(waits, "after") + "']\n" +
		"checks: [{name: unit, run: '" + fmt.Sprintf(waits, "unit") + "'}]\n",
}

func TestTest(t *testing.T) {
	t.Parallel()

	commits := makeCommands(t)

	for name, test := range map[string]func(*testing.T, *commands){
		"full":                 fullRun,
		"edits":                checkEdits,
		"one/not prepared":     notPrepared,
		"one/stop in Create":   stopInCreate,
		"one/stop in the copy": stopInCopy,
		"one/stop at first":    stopAtFirst,
		"one/not hidden":       notHidden,
		"links":                onlyWarnings,
		"fails":                keptAndPanics,
		"waits":                stoppedOnce,
		"waits twice":          stoppedTwice,
	} {
		commit, _, _ := strings.Cut(name, "/")

		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, commandsAt(t, commits[commit]))
		})
	}
}

// makeCommands makes a project with one commit for each config. One git command
// makes them all, because starting git is what takes time.
func makeCommands(t *testing.T) map[string]string {
	t.Helper()

	repo := gittest.NewIn(t, filepath.Join(made.dir, "commands"))

	var stream strings.Builder

	add := func(path, content string) {
		fmt.Fprintf(&stream, "M 100644 inline %s\ndata %d\n%s\n", path, len(content), content)
	}

	names := make([]string, 0, len(configs))
	for name, content := range configs {
		names = append(names, name)
		fmt.Fprintf(&stream, "commit refs/heads/%d\ncommitter Test <test@example.com> 1767225600 +0000\ndata 4\ntest\n", len(names))
		add("womm.yml", content)
		add("see", see)
		add("src/a.txt", "one\n")
	}

	repo.GitInput([]byte(stream.String()), "fast-import", "--quiet")
	repo.Write(".git/info/exclude", "secret*\n")
	repo.Write(secretFile, secret)
	repo.Write("src/b.txt", "not committed\n")

	found := map[string]string{}
	for branch, commit := range tips(repo, "") {
		number, err := strconv.Atoi(branch)
		if err != nil {
			t.Fatal(err)
		}

		found[names[number-1]] = commit
	}

	return found
}

// commands is a copy of the project with a folder for what its commands see.
type commands struct {
	*project
	seen string
}

func commandsAt(t *testing.T, commit string) *commands {
	t.Helper()

	dir := filepath.Join(gittest.TempDir(t), "project")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(made.dir, "commands"))); err != nil {
		t.Fatal(err)
	}

	repo := gittest.Open(t, dir)
	repo.Write(".git/HEAD", commit+"\n")

	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	seen := gittest.TempDir(t)
	environ := append(repo.Environ(), "SEEN="+seen, "HELPER="+program, "TMPDIR="+gittest.TempDir(t))

	return &commands{seen: seen, project: &project{repo: repo, options: run.Options{
		Dir: dir, Environ: environ, CacheDir: gittest.TempDir(t), Version: development,
	}}}
}

func (c *commands) choose(t *testing.T) *run.Subject {
	t.Helper()

	subject, err := run.Choose(t.Context(), &c.options)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = subject.Release() })

	return subject
}

// test runs the commands, and reports what is left behind.
func (c *commands) test(t *testing.T, ctx context.Context, subject *run.Subject, options *run.TestOptions, wantCode int) *run.Outcome { //nolint:revive // The test comes first here as in the other helpers.
	t.Helper()

	var outcome *run.Outcome

	c.assertUnchanged(t, func() { outcome = subject.Test(ctx, options) })

	if got := outcome.ExitCode(); got != wantCode {
		t.Fatalf("exit code %d, want %d. Err = %v, Record = %+v", got, wantCode, outcome.Err, outcome.Record)
	}

	c.assertPortsFree(t, subject)

	if text := fmt.Sprintf("%+v %v", outcome, outcome.Err); strings.Contains(text, secret) {
		t.Errorf("the outcome holds a secret: %s", text)
	}

	return outcome
}

func (c *commands) assertPortsFree(t *testing.T, subject *run.Subject) {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(ask(t, subject.Storage.PortsDir), "*"))
	if err != nil {
		t.Fatal(err)
	}

	for _, file := range files {
		held, err := lock.Acquire(file)
		if err != nil {
			t.Errorf("port %s is not free: %v", filepath.Base(file), err)

			continue
		}

		if err := held.Release(); err != nil {
			t.Error(err)
		}
	}
}

func ask(t *testing.T, where func() (string, error)) string {
	t.Helper()

	path, err := where()
	if err != nil {
		t.Fatal(err)
	}

	return path
}

// assertCopy looks whether there is a clean copy.
func assertCopy(t *testing.T, place *storage.Storage, want bool) {
	t.Helper()

	_, err := os.Lstat(ask(t, place.CopyPath))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	if there := err == nil; there != want {
		t.Errorf("there is a clean copy: %t, want %t", there, want)
	}
}

// sawNothing reports a command that ran.
func (c *commands) sawNothing(t *testing.T, outcome *run.Outcome) {
	t.Helper()

	if outcome.Record != nil {
		t.Errorf("Record = %+v, want none", outcome.Record)
	}

	entries, err := os.ReadDir(c.seen)
	if err != nil || len(entries) > 0 {
		t.Errorf("commands ran: %v, %v", entries, err)
	}
}

func assertWarnings(t *testing.T, outcome *run.Outcome, want ...error) {
	t.Helper()

	same := slices.EqualFunc(outcome.Warnings, want, errors.Is)
	if !same {
		t.Errorf("warnings = %v, want %v", outcome.Warnings, want)
	}
}

func fullRun(t *testing.T, c *commands) {
	t.Helper()

	subject := c.choose(t)
	subject.StaleBase = errEnded

	if err := os.Symlink(ask(t, subject.Storage.PortsDir), filepath.Join(c.seen, "ports")); err != nil {
		t.Fatal(err)
	}

	progress := make(chan engine.Result, 20)
	outcome := c.test(t, t.Context(), subject, &run.TestOptions{Progress: progress}, 0)

	assertCopy(t, subject.Storage, false)
	assertWarnings(t, outcome, errEnded)

	if outcome.Err != nil || outcome.Kept != nil {
		t.Errorf("Err = %v and Kept = %+v, want neither", outcome.Err, outcome.Kept)
	}

	record := outcome.Record

	var states []string

	for _, results := range [][]engine.Result{record.Versions, record.Setup, record.Before, record.Checks, record.After} {
		for i := range results {
			states = append(states, fmt.Sprintf("%s: %s", results[i].Command, results[i].State))

			if _, err := os.Stat(results[i].Log); err != nil || !strings.Contains(results[i].Log, outcome.RunID) {
				t.Errorf("the log of %s is %q: %v", results[i].Command, results[i].Log, err)
			}
		}
	}

	// The two more are about the setup cache, which finds nothing to save.
	if len(progress) != 2*len(states)+2 {
		t.Errorf("%d messages of progress, want %d", len(progress), 2*len(states)+2)
	}

	if len(states) != 7 || strings.Count(strings.Join(states, "\n"), ": passed") != 6 || record.Checks[1].ExitCode != 3 {
		t.Errorf("states = %q, want all but the advisory check passed", states)
	}

	if reason := record.Cache.NotSaved; !strings.Contains(reason, "modules") {
		t.Errorf("NotSaved = %q, want that nothing is there", reason)
	}

	path := ask(t, subject.Storage.CopyPath)

	var port string

	for _, name := range []string{"versions-1", "setup", "before-1", "unit", "advice", "last", "after-1"} {
		content, err := os.ReadFile(filepath.Join(c.seen, name)) //nolint:gosec // The path is in the test's own folder.
		if err != nil {
			t.Fatal(err)
		}

		lines := strings.Split(string(content), "\n")
		port = lines[2]

		want := strings.Join([]string{path, path, port, outcome.RunID, secret, "git:", ""}, "\n")
		if string(content) != want {
			t.Errorf("%s saw %q, want %q", name, content, want)
		}
	}

	commit, err := os.ReadFile(filepath.Join(c.seen, "commit"))
	if err != nil || strings.TrimSpace(string(commit)) != subject.Snapshot.Commit {
		t.Errorf("WOMM_COMMIT = %q, %v, want %s", commit, err, subject.Snapshot.Commit)
	}

	if _, err = os.Stat(filepath.Join(ask(t, subject.Storage.PortsDir), port)); port == "" || err != nil { //nolint:gosec // The path is in the test's own folder.
		t.Errorf("port %q was not reserved: %v", port, err)
	}

	runs, err := runlog.Runs(ask(t, subject.Storage.LogsDir))
	if err != nil || len(runs) != 1 || runs[0].ID != outcome.RunID {
		t.Errorf("Runs = %v, %v, want %q", runs, err, outcome.RunID)
	}

	c.assertSources(t, subject)

	if err := subject.Release(); err != nil {
		t.Error(err)
	}

	c.assertLockFree(t)
}

// assertSources looks at what the setup fingerprint gets from git and from the disk.
func (c *commands) assertSources(t *testing.T, subject *run.Subject) {
	t.Helper()

	entries, err := subject.Store.Tree(t.Context(), subject.Snapshot.Commit)
	if err != nil {
		t.Fatal(err)
	}

	files, err := run.SetupFiles(subject, entries)
	if err != nil || len(files) != 1 || files[0].Path != "see" || files[0].Mode != "100644" || files[0].Hash != c.repo.Git("rev-parse", "HEAD:see") {
		t.Errorf("SetupFiles = %+v, %v, want the file see", files, err)
	}

	ended, cancel := context.WithCancel(t.Context())
	cancel()

	run.ForgetFiles(subject)

	if err = run.LookAtFiles(subject, ended); !errors.Is(err, git.ErrStopped) {
		t.Errorf("LookAtFiles = %v after a stop", err)
	}

	// Setup would read other bytes, though nothing in the commit says so.
	attributes := c.repo.Git("rev-parse", "--path-format=absolute", "--git-path", "info/attributes")
	if err = errors.Join(os.MkdirAll(filepath.Dir(attributes), 0o700), os.WriteFile(attributes, []byte("see text eol=crlf\n"), 0o600)); err != nil {
		t.Fatal(err)
	}

	content := strings.ReplaceAll(c.repo.Git("cat-file", "blob", "HEAD:see")+"\n", "\n", "\r\n")
	want := fingerprint.Files{{Path: "see", Mode: "100644", Hash: files[0].Hash, Kind: "file", Written: c.repo.GitInput([]byte(content), "hash-object", "--stdin")}}

	files, copied, err := run.Prepared(t.Context(), subject, files)
	if !slices.Equal(files, want) {
		t.Errorf("the files are %+v, want %+v", files, want)
	}

	if want := map[string][sha256.Size]byte{secretFile: sha256.Sum256([]byte(secret))}; err != nil || !maps.Equal(copied, want) {
		t.Errorf("Prepared = %v, %v, want %v", copied, err, want)
	}
}

// Setup reads other bytes through a link that git wrote as a file. The setting for that
// is in no commit, and the hash of what git wrote is the same.
func TestLinkWrittenAsAFile(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		repo := gittest.New(t, "--object-format="+format)
		repo.Write("womm.yml", "version: 1\nbase: none\nsetup: {run: cat link, files: [link], cache: [modules]}\nchecks: [{name: unit, run: 'true'}]\n")
		repo.Write("a.lock", "one\n")

		if err := os.Symlink("a.lock", filepath.Join(repo.Dir(), "link")); err != nil {
			t.Fatal(err)
		}

		repo.Commit("a link")

		c := &commands{project: &project{repo: repo, options: run.Options{
			Dir: repo.Dir(), Environ: repo.Environ(), CacheDir: gittest.TempDir(t), Version: development,
		}}}

		key := func() string {
			t.Helper()

			subject := c.choose(t)
			defer func() { _ = subject.Release() }()

			found, err := run.CacheKey(t.Context(), subject)
			if err != nil {
				t.Fatal(err)
			}

			return found
		}

		before, again := key(), key()
		repo.Git("config", "--global", "core.symlinks", "false")

		if after := key(); before != again || after == before {
			t.Errorf("%s: the keys are %s, %s and with a file for the link %s", format, before, again, after)
		}
	}
}

// keptAndPanics keeps the copy of a run that fails. The next one removes it, and
// its own too when the engine panics, as it does when it sends on a closed channel.
func keptAndPanics(t *testing.T, c *commands) {
	t.Helper()

	subject := c.choose(t)
	outcome := c.test(t, t.Context(), subject, &run.TestOptions{Keep: true}, 1)
	assertWarnings(t, outcome)

	content, err := os.ReadFile(filepath.Join(assertKept(t, subject, outcome), secretFile))
	if err != nil || string(content) != secret {
		t.Errorf("the kept copy has %q, %v", content, err)
	}

	progress := make(chan engine.Result)
	close(progress)

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()

		subject.Test(t.Context(), &run.TestOptions{Keep: true, Progress: progress})
	}()

	c.assertPortsFree(t, subject)
	assertCopy(t, subject.Storage, false)

	// Nobody knows what a panic left running.
	if err := subject.Release(); err != nil {
		t.Error(err)
	}

	c.assertRunFiles(t, 1)
}

// assertKept returns the path of the copy.
func assertKept(t *testing.T, subject *run.Subject, outcome *run.Outcome) string {
	t.Helper()

	kept := outcome.Kept
	if kept == nil || *kept != (run.Kept{Path: ask(t, subject.Storage.CopyPath), Is: cleancopy.Same}) {
		t.Fatalf("Kept = %+v, want the clean copy", kept)
	}

	return kept.Path
}

func checkEdits(t *testing.T, c *commands) {
	t.Helper()

	subject := c.choose(t)
	outcome := c.test(t, t.Context(), subject, &run.TestOptions{}, 1)

	assertCopy(t, subject.Storage, false)

	if changed := outcome.Record.Changed; len(changed) != 1 || changed[0] != (cleancopy.Change{Path: "src/a.txt", Kind: cleancopy.OtherContent}) {
		t.Errorf("Changed = %q, want src/a.txt", changed)
	}

	subject.Config.Checks[0].Run = `mv "$WOMM_ROOT" "$SEEN/moved"`
	outcome = c.test(t, t.Context(), subject, &run.TestOptions{Keep: true}, 1)

	assertCopy(t, subject.Storage, false)
	assertWarnings(t, outcome)

	if outcome.Kept.Is != cleancopy.Gone || outcome.Kept.Err != nil {
		t.Errorf("Kept = %+v, want that it is gone", outcome.Kept)
	}

	if changed := outcome.Record.Changed; len(changed) != 1 || changed[0] != (cleancopy.Change{Kind: cleancopy.RemovedOrReplaced}) {
		t.Errorf("Changed = %q, want the copy itself", changed)
	}
}

// spoil puts a file in the place of an empty folder.
func (c *commands) spoil(t *testing.T, folder string) {
	t.Helper()

	if err := errors.Join(os.Remove(folder), os.WriteFile(folder, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
}

// notPrepared fails at one step after the other, with one lock.
func notPrepared(t *testing.T, c *commands) {
	t.Helper()

	subject := c.choose(t)
	fails := func(want string) {
		t.Helper()

		outcome := c.test(t, t.Context(), subject, &run.TestOptions{}, 4)
		c.sawNothing(t, outcome)
		assertWarnings(t, outcome)

		if !strings.Contains(fmt.Sprint(outcome.Err), want) {
			t.Errorf("Err = %v, want one that says %q", outcome.Err, want)
		}
	}

	if _, err := run.Choose(t.Context(), &c.options); run.ExitCode(err) != 4 {
		t.Errorf("a second Choose = %v, want exit code 4", err)
	}

	listed := subject.Config.Copy
	subject.Config.Copy = []string{"other.env"}

	// An unfinished copy is not kept.
	outcome := c.test(t, t.Context(), subject, &run.TestOptions{Keep: true}, 4)
	c.sawNothing(t, outcome)
	assertCopy(t, subject.Storage, false)

	if !errors.Is(outcome.Err, copyfiles.ErrMissing) || outcome.Kept != nil {
		t.Errorf("Err = %v and Kept = %+v, want ErrMissing and none", outcome.Err, outcome.Kept)
	}

	subject.Config.Copy = listed

	subject.Config.Env.Inherit = []string{"not a name"}
	fails("not a name")
	assertCopy(t, subject.Storage, false)

	subject.Config.Env.Inherit = nil

	logs := ask(t, subject.Storage.LogsDir)
	c.spoil(t, logs)
	fails(logs)
	assertCopy(t, subject.Storage, false)

	dir := ask(t, subject.Storage.PortsDir)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	outcome = subject.Test(t.Context(), &run.TestOptions{})
	c.sawNothing(t, outcome)
	assertCopy(t, subject.Storage, false)

	if code := outcome.ExitCode(); code != 4 || !strings.Contains(fmt.Sprint(outcome.Err), dir) {
		t.Errorf("exit code %d and Err = %v, want 4 and the folder of the ports", code, outcome.Err)
	}

	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}

	// What an earlier run left behind goes even when no copy can be made.
	path := ask(t, subject.Storage.CopyPath)
	if err := errors.Join(os.Mkdir(path, 0o700), os.WriteFile(filepath.Join(path, "secret.env"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}

	tree := subject.Snapshot.Tree
	subject.Snapshot.Tree = strings.Repeat("1", 40)

	fails(cleancopy.ErrSnapshot.Error())
	assertCopy(t, subject.Storage, false)

	subject.Snapshot.Tree = tree

	folder := filepath.Dir(path)
	if err := errors.Join(os.Mkdir(path, 0o700), os.Rename(folder, folder+"-moved"), os.Symlink(folder+"-moved", folder)); err != nil {
		t.Fatal(err)
	}

	fails(cleancopy.ErrLinkedFolder.Error())

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	fails("has not locked")

	subject = &run.Subject{}
	if err := subject.Test(t.Context(), &run.TestOptions{}).Err; err == nil {
		t.Error("a Subject without a lock was tested")
	}
}

// onlyWarnings has old logs, one of which cannot be removed, and a copy that cannot
// be removed either. The run passes.
func onlyWarnings(t *testing.T, c *commands) {
	t.Helper()

	subject := c.choose(t)
	folder := ask(t, subject.Storage.LogsDir)
	path := func(number int) string { return filepath.Join(folder, fmt.Sprintf("%012d-raaaaaaaaaaaa", number+1)) }

	for number := range 25 {
		if err := os.MkdirAll(filepath.Join(path(number), "inner"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Nothing stops root from removing it.
	if err := os.Chmod(path(3), 0o500); err != nil { //nolint:gosec // The folder has to be readable.
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(path(3), 0o700) }) //nolint:gosec // The test's own folder can now be removed.

	outcome := c.test(t, t.Context(), subject, &run.TestOptions{}, 0)

	want := 20

	if _, err := os.Stat(path(3)); err == nil {
		want++

		if len(outcome.Warnings) == 0 || !strings.Contains(outcome.Warnings[0].Error(), path(3)) {
			t.Fatalf("warnings = %v, want the logs that are still there", outcome.Warnings)
		}

		outcome.Warnings = outcome.Warnings[1:]
	}

	assertWarnings(t, outcome, cleancopy.ErrLinkedFolder)

	if !strings.Contains(fmt.Sprint(outcome.Warnings), "secrets") {
		t.Errorf("warnings = %v, want one that names the secrets", outcome.Warnings)
	}

	runs, err := runlog.Runs(folder)
	if err != nil || len(runs) != want {
		t.Errorf("%d runs are left, %v, want %d", len(runs), err, want)
	}
}

func stopInCreate(t *testing.T, c *commands) {
	t.Helper()
	c.stopGit(t, " read-tree ")
}

func stopInCopy(t *testing.T, c *commands) {
	t.Helper()
	c.stopGit(t, " check-ignore ")
}

// stopGit stops womm while it prepares the copy, in both ways.
func (c *commands) stopGit(t *testing.T, step string) {
	t.Helper()

	started := c.pipe(t, "git")
	c.useStandIn(t, step, fmt.Sprintf("%s='%s' %s='%s' exec '%s'", startedVariable, started, finishedVariable, started+".finished", c.helper()))

	stop := make(chan struct{})
	c.options.StopNow = stop
	subject := c.choose(t)

	for _, byChannel := range []bool{false, true} {
		ctx, cancel := context.WithCancelCause(t.Context())

		go func() {
			if waitFor(started) == nil {
				end(byChannel, stop, cancel)
			}
		}()

		outcome := c.test(t, ctx, subject, &run.TestOptions{Keep: true}, 130)
		cancel(nil)
		assertCopy(t, subject.Storage, false)
		assertWarnings(t, outcome)

		if outcome.Record != nil || !errors.Is(outcome.Err, git.ErrStopped) || errors.Is(outcome.Err, errEnded) == byChannel {
			t.Errorf("by the channel: %t: Record = %v, Err = %v", byChannel, outcome.Record, outcome.Err)
		}

		if c.saw("git.pipe.finished") {
			t.Fatalf("by the channel: %t: git was left to finish", byChannel)
		}
	}
}

// stopAtFirst stops womm before it removes what an earlier run left: by the context,
// by the channel, and then by both. What cannot be removed is a warning each time.
func stopAtFirst(t *testing.T, c *commands) {
	t.Helper()

	stop := make(chan struct{})
	c.options.StopNow = stop
	subject := c.choose(t)
	path := ask(t, subject.Storage.CopyPath)
	folder := filepath.Dir(path)

	ended, cancel := context.WithCancelCause(t.Context())
	cancel(errEnded)

	// interrupt wants a warning with the text, or none and no copy.
	interrupt := func(ctx context.Context, want string) {
		t.Helper()

		outcome := c.test(t, ctx, subject, &run.TestOptions{}, 130)
		c.sawNothing(t, outcome)
		assertCopy(t, subject.Storage, want != "")

		if len(outcome.Warnings) > 1 || (len(outcome.Warnings) == 1) != (want != "") {
			t.Fatalf("warnings = %v, want one that says %q, or none for none", outcome.Warnings, want)
		}

		if outcome.ToldOfLeft != (want != "") {
			t.Errorf("ToldOfLeft = %t with the warnings %v", outcome.ToldOfLeft, outcome.Warnings)
		}

		if text := fmt.Sprint(outcome.Warnings); want != "" && (!strings.Contains(text, want) || !strings.Contains(text, "secrets")) {
			t.Errorf("warnings = %s, want %q and the secrets", text, want)
		}
	}
	old := func() {
		t.Helper()

		if err := errors.Join(os.MkdirAll(path, 0o700), os.WriteFile(filepath.Join(path, "old.env"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	// Not even root removes a copy when their folder is a link.
	stuck := func(ctx context.Context) {
		t.Helper()
		old()

		if err := errors.Join(os.Rename(folder, folder+"-moved"), os.Symlink(folder+"-moved", folder)); err != nil {
			t.Fatal(err)
		}

		interrupt(ctx, cleancopy.ErrLinkedFolder.Error())

		if err := errors.Join(os.Remove(folder), os.Rename(folder+"-moved", folder)); err != nil {
			t.Fatal(err)
		}
	}

	stuck(ended)
	interrupt(ended, "")
	close(stop)
	stuck(t.Context())
	interrupt(t.Context(), "")
	interrupt(ended, "")
	old()

	subject.Config.Copy = nil
	interrupt(ended, "The next run")
}

// notHidden has the exclude file fail, once the copy has been made.
func notHidden(t *testing.T, c *commands) {
	t.Helper()

	script := filepath.Join(gittest.TempDir(t), "script")
	c.useStandIn(t, " check-ignore ", ". '"+script+"'")
	c.options.Environ = append(c.options.Environ, "SEEN="+c.seen)
	subject := c.choose(t)

	list := filepath.Join(ask(t, subject.Storage.CopyPath), ".git", "info")
	if err := os.WriteFile(script, []byte("/bin/rm -rf '"+list+"'; : >'"+list+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	outcome := c.test(t, t.Context(), subject, &run.TestOptions{Keep: true}, 4)
	c.sawNothing(t, outcome)
	assertCopy(t, subject.Storage, false)

	if !strings.Contains(fmt.Sprint(outcome.Err), "exclude file") {
		t.Errorf("Err = %v, want one about the exclude file", outcome.Err)
	}
}

func end(byChannel bool, stop chan struct{}, cancel context.CancelCauseFunc) {
	if byChannel {
		close(stop)
	} else {
		cancel(errEnded)
	}
}

// helper is the program that waits until it is stopped.
func (c *commands) helper() string {
	for _, variable := range c.options.Environ {
		if value, found := strings.CutPrefix(variable, "HELPER="); found {
			return value
		}
	}

	return ""
}

func (c *commands) pipe(t *testing.T, name string) string {
	t.Helper()

	path := filepath.Join(c.seen, name+".pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// saw reports whether a command wrote a file.
func (c *commands) saw(name string) bool {
	_, err := os.Lstat(filepath.Join(c.seen, name))

	return err == nil
}

// stoppedOnce stops womm while a check runs, in both ways. The copy still goes.
func stoppedOnce(t *testing.T, c *commands) {
	t.Helper()

	started := c.pipe(t, "unit")
	stop := make(chan struct{})
	c.options.StopNow = stop
	subject := c.choose(t)

	for _, byChannel := range []bool{false, true} {
		ctx, cancel := context.WithCancelCause(t.Context())

		go func() {
			if waitFor(started) == nil {
				end(byChannel, stop, cancel)
			}
		}()

		outcome := c.test(t, ctx, subject, &run.TestOptions{}, 130)
		cancel(nil)
		assertCopy(t, subject.Storage, false)
		assertWarnings(t, outcome)

		if outcome.Record == nil || !outcome.Record.Interrupted || !errors.Is(outcome.Err, git.ErrStopped) {
			t.Errorf("by the channel: %t: Record = %+v, Err = %v", byChannel, outcome.Record, outcome.Err)
		}

		if c.saw("unit.finished") || !c.saw("before-1") || c.saw("after-1") == byChannel {
			t.Errorf("by the channel: %t: the check finished: %t, before ran: %t, after ran: %t", byChannel, c.saw("unit.finished"), c.saw("before-1"), c.saw("after-1"))
		}

		for _, name := range []string{"before-1", "after-1"} {
			if err := os.RemoveAll(filepath.Join(c.seen, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// The second stop comes while a command of after runs. There are no copied files, so
// the warning names no secrets.
func stoppedTwice(t *testing.T, c *commands) {
	t.Helper()

	started, clearing := c.pipe(t, "unit"), c.pipe(t, "after")
	stop := make(chan struct{})
	c.options.StopNow = stop
	subject := c.choose(t)
	subject.Config.Copy = nil

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)

	go func() {
		if waitFor(started) != nil {
			return
		}

		cancel(errEnded)

		if waitFor(clearing) == nil {
			close(stop)
		}
	}()

	outcome := c.test(t, ctx, subject, &run.TestOptions{}, 130)
	assertCopy(t, subject.Storage, true)

	if len(outcome.Warnings) != 1 || !strings.Contains(outcome.Warnings[0].Error(), "The next run") || strings.Contains(outcome.Warnings[0].Error(), "secrets") {
		t.Errorf("warnings = %v, want only that the next run removes the copy", outcome.Warnings)
	}

	if c.saw("after.finished") {
		t.Error("the command of after was left to finish")
	}
}

// The commands get the commit that is tested, and not the one at HEAD.
func mergeResult(t *testing.T) {
	t.Parallel()

	p := copyAt(t, onBranch("feature"))

	subject, err := run.Choose(t.Context(), &p.options)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = subject.Release() })

	seen := filepath.Join(gittest.TempDir(t), "commit")
	subject.Config.Checks = []config.Check{{Name: "commit", Run: "echo $WOMM_COMMIT > '" + seen + "'", UsesGit: true, Timeout: time.Minute}}

	outcome := subject.Test(t.Context(), &run.TestOptions{})

	got, err := os.ReadFile(seen) //nolint:gosec // The path is in the test's own folder.
	if err != nil || outcome.ExitCode() != 0 {
		t.Fatalf("exit code %d, Err = %v, %v", outcome.ExitCode(), outcome.Err, err)
	}

	if commit := subject.Snapshot.Commit; strings.TrimSpace(string(got)) != commit || commit == subject.Decision.Head.Commit {
		t.Errorf("WOMM_COMMIT = %q, want the merge %s of %s", got, commit, subject.Decision.Head.Commit)
	}
}
