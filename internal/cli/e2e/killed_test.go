package e2e

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// killable is a project in which something waits until the test lets it go on.
type killable struct {
	repo           *gittest.Repo
	events         string
	gate           *os.File
	started, waits string
}

func newKillable(t *testing.T) *killable {
	t.Helper()

	folder := gittest.TempDir(t)
	events, release := filepath.Join(folder, "events"), filepath.Join(folder, "release")

	if err := errors.Join(syscall.Mkfifo(events, 0o600), syscall.Mkfifo(release, 0o600)); err != nil {
		t.Fatal(err)
	}

	return &killable{
		repo: gittest.New(t), events: events, gate: openPipe(t, release),
		// Opened first, because after a kill the test may be gone before the other end is.
		started: "exec 4< '" + release + "'\necho \"started $PWD\" > '" + events + "'\n",
		waits:   "read -r line <&4\n",
	}
}

func (k *killable) goOn(t *testing.T) {
	t.Helper()

	if _, err := k.gate.WriteString("go on\n"); err != nil {
		t.Error(err)
	}
}

// kill ends womm so that it cannot stop anything.
func (h *held) kill(t *testing.T) {
	t.Helper()
	h.signal(t, syscall.SIGKILL)
	h.next(t, "womm ended")

	if err := <-h.exited; err == nil {
		t.Error("womm was not killed")
	}
}

// runFiles are the files by which womm finds what a killed run left.
func runFiles(t *testing.T, repo *gittest.Repo) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(cacheDir(t, repo.Environ()), "womm", "runs", "*", "run-*"))
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// waitUntilFree returns once nothing has the file of the killed run any more. Neither a
// kill nor the end of a command is over at once.
func waitUntilFree(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	files := runFiles(t, repo)
	if len(files) != 1 {
		t.Fatalf("the files of runs are %q, want one", files)
	}

	file, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}

	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
	if err = errors.Join(err, syscall.Flock(int(file.Fd()), syscall.LOCK_UN), file.Close()); err != nil {
		t.Fatal(err)
	}
}

func assertStillRunning(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	got := finish(t, womm(t, repo, "--no-mark"))
	if got.code != 4 || got.stdout != "" || !strings.Contains(got.stderr, "something that it started is still running") || !strings.Contains(got.stderr, runFiles(t, repo)[0]) {
		t.Errorf("%+v, want exit code 4 and what is still running", got)
	}
}

func assertRunPasses(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	if got := finish(t, womm(t, repo, "--no-mark")); got.code != 0 {
		t.Errorf("%+v, want that it passes", got)
	}

	if files := runFiles(t, repo); len(files) != 0 {
		t.Errorf("the run left %q", files)
	}
}

func TestCommandOfAKilledRun(t *testing.T) {
	t.Parallel()

	k := newKillable(t)
	k.repo.Write("check", k.started+k.waits+"echo late > late\n")
	k.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: sh check}]\n")
	k.repo.Commit("check")

	h := hold(t, womm(t, k.repo, "--no-mark"), k.events)
	h.kill(t)

	assertStillRunning(t, k.repo)
	assertHolds(t, h.folder, "check", "started")

	k.goOn(t)
	waitUntilFree(t, k.repo)

	// The old check was still in its own copy, and not in one that womm had just made.
	assertHolds(t, h.folder, "late", "late")

	k.goOn(t)
	assertRunPasses(t, k.repo)
}

// The filter is started by git, while womm makes the clean copy.
func TestGitOfAKilledRun(t *testing.T) {
	t.Parallel()

	k := newKillable(t)
	k.repo.Write(".gitattributes", "file filter=slow\n")
	k.repo.Write("file", "committed\n")
	k.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n")
	k.repo.Commit("filter")

	filter := filepath.Join(filepath.Dir(k.events), "filter")
	if err := os.WriteFile(filter, []byte(k.started+k.waits+"cat\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	k.repo.Git("config", "filter.slow.smudge", "sh '"+filter+"'")

	h := hold(t, womm(t, k.repo, "--no-mark"), k.events)
	h.kill(t)

	assertStillRunning(t, k.repo)
	k.goOn(t)
	waitUntilFree(t, k.repo)

	k.repo.Git("config", "filter.slow.smudge", "cat")
	assertRunPasses(t, k.repo)
}

// A womm that a check starts was really started by that run, but what it starts itself
// belongs to its own run only.
//
// A check has none of the variables with which gittest.Environ keeps womm away from GitHub, so
// for the inner one only --no-mark does.
func TestKilledRunInsideAnother(t *testing.T) {
	t.Parallel()

	inner, outer := newKillable(t), newKillable(t)
	inner.repo.Write("check", inner.started+inner.waits)
	inner.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: sh check}]\n")
	inner.repo.Commit("check")

	outer.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: sh check}]\n")
	outer.repo.Write("check", `echo "started $$" > '`+outer.events+"'\ncd '"+inner.repo.Dir()+"' || exit\nHOME='"+homeOf(t, inner.repo.Environ())+"' exec '"+program+"' --no-mark\n")
	outer.repo.Commit("check")

	events := openPipe(t, inner.events)
	h := hold(t, womm(t, outer.repo, "--no-mark"), outer.events)

	// The check has become the inner womm by the time that the inner check runs.
	within := &held{events: bufio.NewReader(events)}
	within.next(t, "started ")

	number, err := strconv.Atoi(h.folder)
	if err != nil {
		t.Fatal(err)
	}

	h.kill(t)
	assertStillRunning(t, outer.repo)

	if err = syscall.Kill(number, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}

	// This would wait for the inner check if that had the file of the outer run.
	waitUntilFree(t, outer.repo)
	assertStillRunning(t, inner.repo)

	inner.goOn(t)
	waitUntilFree(t, inner.repo)
	inner.goOn(t)
	assertRunPasses(t, inner.repo)
}
