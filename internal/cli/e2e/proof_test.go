package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// The tests in this file are the rows of section 14 of the build plan, "Proof that womm never
// marks a commit that did not pass". Two rows need what comes with the reuse of passes, and
// mark_test.go has a status that GitHub refuses, a branch behind its base, and the flags with
// which womm posts nothing.
//
// Two things cannot be tried here. A build for tests does not enforce `requires`, and a
// release refuses the stand-in for GitHub: TestReleaseEnforcesRequires is in internal/cli.
// And nothing shortens the five minutes that a command of `before` or `after` has.

// proof is a project for one row. Its commands find the test's own folder in $OUT.
type proof struct {
	*marked

	outside string
}

const proofHead = "version: 1\nbase: none\nparallel: 1\n"

// newProof commits womm.yml and the files that prepare writes. GitHub knows the commit.
func newProof(t *testing.T, config string, prepare func(t *testing.T, p *proof)) *proof {
	t.Helper()

	p := &proof{newMarked(t), gittest.TempDir(t)}
	p.repo.Write("file", "committed\n")
	p.repo.Write("womm.yml", strings.ReplaceAll(config, "$OUT", p.outside))

	if prepare != nil {
		prepare(t, p)
	}

	p.commit = p.repo.Commit("row")
	p.server.AddCommit(7, p.commit)

	return p
}

// came checks everything that a run leaves for others: its exit code, what it posted, the
// passes, and the end that it wrote down.
func (p *proof) came(t *testing.T, got result, code int, passes string, posted ...string) {
	t.Helper()

	if got.code != code {
		t.Errorf("exit code %d, want %d: %q and %q", got.code, code, got.stdout, got.stderr)
	}

	p.assertPosted(t, posted...)
	assertPasses(t, p.repo, passes)

	if last := p.attempt(t); last.Ended.IsZero() || last.ExitCode != code {
		t.Errorf("the last attempt is %+v, want one that ended with exit code %d", last, code)
	}
}

func (p *proof) attempt(t *testing.T) *runlog.Attempt {
	t.Helper()

	store, err := storage.Open(cacheDir(t, p.repo.Environ()), &git.Repository{Root: p.repo.Dir(), CommonDir: filepath.Join(p.repo.Dir(), ".git")})
	if err != nil {
		t.Fatal(err)
	}

	folder, err := store.LogsDir()
	if err != nil {
		t.Fatal(err)
	}

	last, err := runlog.LastAttempt(folder)
	if err != nil {
		t.Fatal(err)
	}

	return last
}

func (p *proof) assertNotAsked(t *testing.T) {
	t.Helper()

	if asked := p.server.Requests(); len(asked) != 0 {
		t.Errorf("womm asked GitHub %v", asked)
	}
}

func (p *proof) pipe(t *testing.T, name string) string {
	t.Helper()

	path := filepath.Join(p.outside, name)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestProofOfAFailure(t *testing.T) {
	t.Parallel()

	const two = "checks: [{name: lint, run: 'true'}, {name: unit, run: ': > $OUT/started'}]\n"

	for name, row := range map[string]struct {
		config, passes, posted string
	}{
		"a check times out": {"checks: [{name: lint, run: 'true'}, {name: unit, run: exec sleep 40, timeout: 1s}]\n", "lint", "1 of 2 checks failed"},
		"a need fails":      {"checks: [{name: lint, run: 'false'}, {name: unit, needs: [lint], run: ': > $OUT/started'}]\n", "", "1 of 2 checks failed"},
		"setup fails":       {"setup: {run: 'false'}\n" + two, "", "setup failed"},
		"setup times out":   {"setup: {run: exec sleep 40, timeout: 1s}\n" + two, "", "setup failed"},
		"before fails":      {"before: ['true', 'false']\n" + two, "", "before command 2 failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newProof(t, proofHead+row.config, nil)
			p.came(t, finish(t, p.womm(t)), 1, row.passes, "failure: "+row.posted)
			assertGone(t, filepath.Join(p.outside, "started"))
		})
	}
}

// Each of the two waits for the other, so both were running when the file changed.
func TestProofOfFilesThatChange(t *testing.T) {
	t.Parallel()

	p := newProof(t, "version: 1\nbase: none\nparallel: 2\nchecks:\n"+
		"  - {name: lint, run: 'echo lint > $OUT/a; read -r line < $OUT/b'}\n"+
		"  - {name: unit, run: 'read -r line < $OUT/a; echo >> file; echo unit > $OUT/b'}\n", nil)
	p.pipe(t, "a")
	p.pipe(t, "b")

	got := finish(t, p.womm(t))
	p.came(t, got, 1, "", "failure: files changed in the clean copy")

	for _, name := range []string{"lint", "unit"} {
		if !strings.Contains(got.stdout, "FAIL "+name) {
			t.Errorf("%s is not among those that do not count: %q", name, got.stdout)
		}
	}
}

// Nothing runs, so nobody asks GitHub for anything.
func TestProofOfARefusedRun(t *testing.T) {
	t.Parallel()

	const one = "checks: [{name: unit, run: ': > $OUT/started'}]\n"

	lfs := func(_ *testing.T, p *proof) {
		p.repo.Write(".gitattributes", "*.bin filter=lfs\n")
		p.repo.Write("a.bin", "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("1", 64)+"\nsize 5\n")
	}
	submodule := func(t *testing.T, p *proof) {
		t.Helper()
		gittest.NewIn(t, filepath.Join(p.repo.Dir(), "library")).Git("commit", "--quiet", "--allow-empty", "--message=library")
	}

	for name, row := range map[string]struct {
		config, want string
		code         int
		prepare      func(t *testing.T, p *proof)
	}{
		"no checks":           {"checks: []\n", "nothing to run", 2, nil},
		"only advisory":       {"checks: [{name: unit, run: ': > $OUT/started', advisory: true}]\n", "advisory", 2, nil},
		"not YAML":            {"checks: [\n", "not valid YAML", 2, nil},
		"an unknown setting":  {"chekcs: []\n" + one, "chekcs", 2, nil},
		"a tag":               {"checks: [{name: !!str unit, run: ': > $OUT/started'}]\n", "tag", 2, nil},
		"an alias":            {"checks: [{name: &a unit, run: *a}]\n", "alias", 2, nil},
		"a name in two lists": {"env: {inherit: [REGION], inherit_untracked: [REGION]}\n" + one, "REGION", 2, nil},
		"files match nothing": {"checks: [{name: unit, files: [file, flie], run: ': > $OUT/started'}]\n", `"flie"`, 2, nil},
		"needs an advisory":   {"checks: [{name: unit, needs: [review], run: ': > $OUT/started'}, {name: review, run: 'true', advisory: true}]\n", "advisory", 2, nil},
		"no copy file":        {"copy: [secret]\n" + one, `"secret"`, 4, nil},
		"versions":            {"versions: ['false']\n" + one, "versions command 1", 4, nil},
		"a submodule":         {one, `"library"`, 4, submodule},
		"Git LFS":             {one, `"a.bin"`, 4, lfs},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newProof(t, proofHead+row.config, row.prepare)
			got := finish(t, p.womm(t))
			p.came(t, got, row.code, "")

			if !strings.Contains(got.stdout+got.stderr, row.want) {
				t.Errorf("%+v, want %q", got, row.want)
			}

			assertGone(t, filepath.Join(p.outside, "started"))

			p.assertNotAsked(t)
		})
	}
}

// onBranch gives the project a base, which is its first commit, and a commit of its own.
func (p *proof) onBranch(t *testing.T) (origin *gittest.Repo) {
	t.Helper()

	origin = p.repo
	p.repo = origin.Clone()
	p.repo.Checkout("feature")
	p.repo.Write("file", "from the branch\n")
	p.commit = p.repo.Commit("feature")
	p.server.AddCommit(7, p.commit)

	return origin
}

const onMain = "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}]\n"

func TestProofOfAConflict(t *testing.T) {
	t.Parallel()

	p := newProof(t, onMain, nil)
	origin := p.onBranch(t)
	origin.Write("file", "from the base\n")
	origin.Commit("conflict")

	got := finish(t, p.womm(t))
	p.came(t, got, 4, "")
	got.assertText(t, "the branch conflicts with its base")
	p.assertNotAsked(t)
}

// Without its base, womm goes by the one that it knows from before. The commit holds that, so
// what was tested are its own files.
func TestProofOfAStaleBase(t *testing.T) {
	t.Parallel()

	p := newProof(t, onMain, nil)
	origin := p.onBranch(t)
	origin.Write("newer", "")
	origin.Commit("newer")

	away := filepath.Join(p.outside, "away")
	if err := os.Rename(origin.Dir(), away); err != nil {
		t.Fatal(err)
	}

	got := finish(t, p.womm(t))
	p.came(t, got, 0, "unit", "success: 1 check passed")
	got.assertText(t, `the base "main" could not be fetched, so womm used what the project last fetched of it`)

	t.Log("the base that womm knows has moved on")

	if err := os.Rename(away, origin.Dir()); err != nil {
		t.Fatal(err)
	}

	p.repo.Git("fetch", "--quiet", "origin")

	if err := os.Rename(origin.Dir(), away); err != nil {
		t.Fatal(err)
	}

	got = finish(t, p.womm(t))
	p.came(t, got, 0, "unit"+" unit", "success: 1 check passed")

	if !strings.Contains(got.stdout, "is behind main") {
		t.Errorf("standard output %q, want that the commit is behind", got.stdout)
	}
}

func TestProofOfASecondRun(t *testing.T) {
	t.Parallel()

	p := newProof(t, proofHead+"checks: [{name: unit, run: 'echo started $WOMM_ROOT > $OUT/events; read -r line < $OUT/release'}]\n", nil)
	events, gate := p.pipe(t, "events"), openPipe(t, p.pipe(t, "release"))

	h := hold(t, p.womm(t), events)

	second := finish(t, p.womm(t))
	if second.code != 4 || second.stdout != "" {
		t.Errorf("the second run: %+v", second)
	}

	second.assertText(t, "is in use, most likely by another womm run")
	p.assertPosted(t)

	// This is still the first run's. The second had nothing to write it with.
	if last := p.attempt(t); !last.Ended.IsZero() {
		t.Errorf("the last attempt is %+v, want one that goes on", last)
	}

	release(t, gate, "go on")
	p.came(t, h.finish(t), 0, "unit", "success: 1 check passed")
}

// Something that the command started has a pipe open. The pipe has nobody at the other end as
// soon as that is over.
func TestProofOfAStop(t *testing.T) {
	t.Parallel()

	const step = `[ "$(cat phase)" = "$1" ] || exit 0
exec 3> "$OUT/alive"
sleep 40 &
echo "started $WOMM_ROOT" > "$OUT/events"
read -r line < "$OUT/release"
`

	for _, phase := range []string{"setup", "check", "after"} {
		for _, sent := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
			t.Run(fmt.Sprintf("%s, %s", phase, sent), func(t *testing.T) {
				t.Parallel()

				p := newProof(t, proofHead+"env: {set: {OUT: '$OUT'}}\nsetup: {run: sh step setup}\nafter: [sh step after]\n"+
					"checks: [{name: lint, run: 'true'}, {name: unit, run: sh step check}]\n", func(_ *testing.T, p *proof) {
					p.repo.Write("phase", phase)
					p.repo.Write("step", step)
				})
				events, gate, alive := p.pipe(t, "events"), openPipe(t, p.pipe(t, "release")), reader(t, p.pipe(t, "alive"))

				// What womm says goes where the command writes, so that the test can wait for it.
				cmd := p.womm(t)
				cmd.Path, cmd.Args = "/bin/sh", []string{"sh", "-c", `exec "$0" 2> "$1"`, program, events}

				h := hold(t, cmd, events)
				h.signal(t, sent)
				h.next(t, "womm: stopping: waiting")

				if phase == "after" {
					release(t, gate, "go on")
				}

				h.next(t, "womm: stopped ("+sent.String()+" signal)")
				p.came(t, h.finish(t), 130, map[string]string{"setup": "", "check": "lint", "after": "lint unit"}[phase])
				assertGone(t, h.folder)
				assertNobodyWrites(t, alive)

				p.assertNotAsked(t)
			})
		}
	}
}

// reader opens a named pipe for reading, and does not wait for somebody to write.
func reader(t *testing.T, path string) int {
	t.Helper()

	pipe, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = syscall.Close(pipe) })

	return pipe
}

// assertNobodyWrites fails if a process still has the pipe open for writing. Only without one
// does reading come to an end instead of having to wait.
func assertNobodyWrites(t *testing.T, pipe int) {
	t.Helper()

	if n, err := syscall.Read(pipe, make([]byte, 1)); n != 0 || err != nil {
		t.Errorf("something that the run started is still there: %d and %v", n, err)
	}
}

func TestProofOfABackgroundProcess(t *testing.T) {
	t.Parallel()

	p := newProof(t, proofHead+"checks: [{name: unit, run: 'exec 3> $OUT/alive; sleep 40 & echo $! > $OUT/started'}]\n", nil)
	alive := reader(t, p.pipe(t, "alive"))

	got := finish(t, p.womm(t))
	assertNobodyWrites(t, alive)
	p.came(t, got, 0, "unit", "success: 1 check passed")

	if text, err := os.ReadFile(filepath.Join(p.outside, "started")); err != nil || len(text) < 2 {
		t.Errorf("the check started %q, %v", text, err)
	}
}

func TestProofOfACommitThatIsNotOnGitHub(t *testing.T) {
	t.Parallel()

	p := newProof(t, proofHead+"checks: [{name: unit, run: 'true'}]\n", nil)
	p.repo.Write("file", "not pushed\n")
	p.commit = p.repo.Commit("not pushed")
	got := finish(t, p.womm(t))
	p.came(t, got, 3, "unit")

	if strings.Contains(got.stdout, "\nMarked") || strings.Contains(got.stdout, "LGTM") {
		t.Errorf("womm claims to have marked: %q", got.stdout)
	}
}

// The run has the pass of one, and is still in two, when one fails in another folder.
func TestProofOfAPassThatAnotherRunTakes(t *testing.T) {
	t.Parallel()

	p := newProof(t, proofHead+"checks: [{name: one, run: test ! -e $OUT/broken}, {name: two, run: 'echo started $WOMM_ROOT > $OUT/events; read -r line < $OUT/release'}]\n", nil)
	events, gate := p.pipe(t, "events"), openPipe(t, p.pipe(t, "release"))

	h := hold(t, p.womm(t), events)
	assertPasses(t, p.repo, "one")

	if err := os.WriteFile(filepath.Join(p.outside, "broken"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if other := finish(t, womm(t, p.repo.AddWorktree("other"), "--no-mark", "--only=one")); other.code != 1 {
		t.Errorf("the other run: %+v", other)
	}

	assertPasses(t, p.repo, "")
	release(t, gate, "go on")

	got := h.finish(t)
	p.came(t, got, 3, "two")

	if !strings.Contains(got.stdout, "\nNot marked: a pass that the commit needs does not count any more\n") {
		t.Errorf("standard output %q, want that a pass is gone", got.stdout)
	}
}

// The commit that HEAD moves to would fail. assertPosted knows the first one only.
func TestProofOfAMovingHead(t *testing.T) {
	t.Parallel()

	p := newProof(t, proofHead+"checks: [{name: unit, run: 'echo started $WOMM_ROOT > $OUT/events; read -r line < $OUT/release; test ! -e broken'}]\n", nil)
	events, gate := p.pipe(t, "events"), openPipe(t, p.pipe(t, "release"))

	h := hold(t, p.womm(t), events)

	p.repo.Write("broken", "")
	p.server.AddCommit(7, p.repo.Commit("moves"))
	release(t, gate, "go on")

	p.came(t, h.finish(t), 0, "unit", "success: 1 check passed")
}

func TestProofOfWhatNeverBlocks(t *testing.T) {
	t.Parallel()

	for name, row := range map[string]struct{ config, said string }{
		"an advisory check": {"checks: [{name: unit, run: 'true'}, {name: review, run: exit 3, advisory: true}]\n", "note review   advisory, exit 3"},
		"after fails":       {"after: ['false']\nchecks: [{name: unit, run: 'true'}]\n", "womm: warning: after command 1 failed"},
		"an exclusion":      {"checks: [{name: unit, files: [file, '!flie'], run: 'true'}]\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newProof(t, proofHead+row.config, nil)
			got := finish(t, p.womm(t))
			p.came(t, got, 0, "unit", "success: 1 check passed")

			if text := got.stdout + got.stderr; !strings.Contains(text, row.said) || !strings.Contains(text, "\nMarked ") {
				t.Errorf("%+v, want the mark and %q", got, row.said)
			}
		})
	}
}
