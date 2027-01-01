package e2e

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

func passesDir(t *testing.T, repo *gittest.Repo) string {
	t.Helper()

	repository := &git.Repository{Root: repo.Dir(), CommonDir: filepath.Join(repo.Dir(), ".git")}

	store, err := storage.Open(cacheDir(t, repo.Environ()), repository)
	if err != nil {
		t.Fatal(err)
	}

	folder, err := store.PassesDir()
	if err != nil {
		t.Fatal(err)
	}

	return folder
}

// passesOf returns what a later womm would find of the project.
func passesOf(t *testing.T, repo *gittest.Repo) []*passes.Record {
	t.Helper()

	folder := passesDir(t, repo)

	store := passes.New(folder)
	defer store.Close()

	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}

	var all []*passes.Record

	for _, entry := range entries {
		of, err := fingerprint.Parse(entry.Name())
		if err != nil {
			t.Fatal(err)
		}

		found, _, err := store.Find(of, time.Now(), 24*time.Hour)
		if err != nil {
			t.Error(err)
		}

		if found != nil {
			all = append(all, found)
		}
	}

	return all
}

func assertPasses(t *testing.T, repo *gittest.Repo, want string) {
	t.Helper()

	names := []string{}
	for _, record := range passesOf(t, repo) {
		names = append(names, record.Name)
	}

	slices.Sort(names)

	if got := strings.Join(names, " "); got != want {
		t.Errorf("there are passes of %q, want %q", got, want)
	}
}

// project has files outside the repository by which its commands go, so that a check can
// pass and fail with one fingerprint.
type project struct {
	*gittest.Repo

	outside string
}

func newProject(t *testing.T, config string) *project {
	t.Helper()

	p := &project{gittest.New(t), gittest.TempDir(t)}
	p.Write("file", "committed\n")
	p.Write("womm.yml", "version: 1\nbase: none\nparallel: 1\nenv: {set: {OUT: '"+p.outside+"'}}\n"+config)
	p.Commit("checks")

	return p
}

// tell makes a file that a command looks for. The returned function removes it.
func (p *project) tell(t *testing.T, name string) (remove func()) {
	t.Helper()

	path := filepath.Join(p.outside, name)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	return func() {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
	}
}

func (p *project) run(t *testing.T, code int, args ...string) result {
	t.Helper()

	got := finish(t, womm(t, p.Repo, append(args, "--no-mark")...))
	if got.code != code {
		t.Errorf("exit code %d, want %d: %+v", got.code, code, got)
	}

	return got
}

func TestPasses(t *testing.T) {
	t.Parallel()

	p := newProject(t, `setup: {run: test ! -e "$OUT/setup"}
before: [test ! -e "$OUT/before"]
after: ['test ! -e "$OUT/after" || { echo >> file; exit 1; }']
checks:
  - {name: one, run: test ! -e "$OUT/one"}
  - {name: two, run: 'test ! -e "$OUT/change" || echo >> file; test ! -e "$OUT/two"'}
  - {name: three, run: "true", needs: [two]}
  - {name: review, run: exit 3, advisory: true}
  - {name: advice, run: test ! -e "$OUT/two", advisory: true}
`)
	head, tree := strings.TrimSpace(p.Git("rev-parse", "HEAD")), strings.TrimSpace(p.Git("rev-parse", "HEAD^{tree}"))
	version := strings.TrimSpace(strings.TrimPrefix(finish(t, womm(t, p.Repo, "--version")).stdout, "womm "))

	const all = "advice one three two"

	began := time.Now()

	p.run(t, 0)
	assertPasses(t, p.Repo, all)

	for _, record := range passesOf(t, p.Repo) {
		if record.Commit != head || record.Base != "" || record.Tree != tree || record.Womm != version ||
			record.Started.Before(began) || record.Took <= 0 || record.Started.Add(record.Took).After(time.Now()) {
			t.Errorf("the pass is %+v", record)
		}
	}

	for _, tt := range []struct {
		told string
		code int
		left string
	}{
		{"one", 1, "advice three two"},
		{"two", 1, "one"},
		{"setup", 1, ""},
		{"before", 1, ""},
		// The check that ended before that was compared then.
		{"change", 1, "one"},
		// The checks were over.
		{"after", 0, all},
	} {
		t.Log(tt.told)

		remove := p.tell(t, tt.told)
		p.run(t, tt.code)
		assertPasses(t, p.Repo, tt.left)
		remove()

		p.run(t, 0)
		assertPasses(t, p.Repo, all)
	}

	// It needs two. The others are not touched.
	p.run(t, 0, "--only", "three")
	assertPasses(t, p.Repo, all)
	p.tell(t, "two")
	p.run(t, 1, "--only", "three")
	assertPasses(t, p.Repo, "advice one")
}

const (
	// two goes on for as long as the test wants, once there are pipes. It opens the one that it
	// waits on first, because after a kill the test may be gone before it reads.
	two = `  - {name: two, run: 'test ! -e "$OUT/two" || exit 1; test -e "$OUT/events" || exit 0; exec 3< "$OUT/release"; echo "started $WOMM_ROOT" > "$OUT/events"; read -r line <&3; test "$line" = pass'}` + "\n"
	// With the same command, one and three would share a pass.
	three = "checks:\n  - {name: one, run: 'true'}\n" + two + "  - {name: three, run: 'exit 0'}\n"
)

func (p *project) pipes(t *testing.T) (events string, gate *os.File) {
	t.Helper()

	events, release := filepath.Join(p.outside, "events"), filepath.Join(p.outside, "release")
	if err := errors.Join(syscall.Mkfifo(events, 0o600), syscall.Mkfifo(release, 0o600)); err != nil {
		t.Fatal(err)
	}

	return events, openPipe(t, release)
}

func release(t *testing.T, gate *os.File, answer string) {
	t.Helper()

	if _, err := gate.WriteString(answer + "\n"); err != nil {
		t.Error(err)
	}
}

// Whatever ends a run, a check that had finished keeps its pass, and those that the others
// had from before are gone.
func TestPassesOfARunThatIsEnded(t *testing.T) {
	t.Parallel()

	p := newProject(t, three)
	p.run(t, 0)
	assertPasses(t, p.Repo, "one three two")

	events, gate := p.pipes(t)

	for _, sent := range []syscall.Signal{syscall.SIGINT, syscall.SIGKILL} {
		h := hold(t, womm(t, p.Repo, "--no-mark"), events)
		assertPasses(t, p.Repo, "one")
		h.signal(t, sent)
		h.next(t, "womm ended")

		if err := <-h.exited; err == nil {
			t.Error("womm ended as if the checks had passed")
		}

		assertPasses(t, p.Repo, "one")
	}

	// The check of the womm that was killed still waits for this.
	release(t, gate, "pass")
}

// The other run is in another working folder, and fails while this one goes on.
func TestPassThatAnotherRunTakes(t *testing.T) {
	t.Parallel()

	p := newProject(t, three)
	events, gate := p.pipes(t)

	other := filepath.Join(gittest.TempDir(t), "other")
	p.Git("worktree", "add", "--quiet", "--detach", other)

	h := hold(t, womm(t, p.Repo, "--no-mark"), events)

	p.tell(t, "two")

	second := womm(t, p.Repo, "--no-mark")
	second.Dir = other

	if got := finish(t, second); got.code != 1 || got.stderr != "" {
		t.Errorf("the other run: %+v", got)
	}

	release(t, gate, "pass")

	if got := h.finish(t); got.code != 0 || got.stderr != "" {
		t.Errorf("this run: %+v", got)
	}

	assertPasses(t, p.Repo, "one three")
}

func TestPassesOfWhatWommMade(t *testing.T) {
	t.Parallel()

	origin := gittest.New(t)
	origin.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: 'true'}]\n")
	origin.Commit("start")

	repo := origin.Clone()
	repo.Checkout("feature")
	repo.Write("file", "one\n")
	head := repo.Commit("feature")

	origin.Write("other", "one\n")
	base := origin.Commit("behind")

	finish(t, womm(t, repo, "--no-mark"))

	found := passesOf(t, repo)
	if len(found) != 1 || found[0].Base != base || found[0].Commit == head || found[0].Commit == base || found[0].Tree == strings.TrimSpace(repo.Git("rev-parse", "HEAD^{tree}")) {
		t.Fatalf("the passes are %+v, want one of the merge of %s and %s", found, head, base)
	}

	merged := found[0].Commit

	repo.Write("file", "two\n")
	finish(t, womm(t, repo, "--wip"))

	found = slices.DeleteFunc(passesOf(t, repo), func(record *passes.Record) bool { return record.Commit == merged })

	repo.Commit("the same files")

	if len(found) != 1 || found[0].Base != "" || found[0].Commit == head || found[0].Tree != strings.TrimSpace(repo.Git("rev-parse", "HEAD^{tree}")) {
		t.Errorf("the passes are %+v, want one more of the working files", found)
	}
}

// block puts a file in the place of the only folder with a pass, and returns its path. The
// folder stays, beside the repository's own files.
func (p *project) block(t *testing.T) string {
	t.Helper()

	folders, err := os.ReadDir(passesDir(t, p.Repo))
	if err != nil || len(folders) != 1 {
		t.Fatalf("there are %d folders of passes, want one: %v", len(folders), err)
	}

	path := filepath.Join(passesDir(t, p.Repo), folders[0].Name())
	if err := errors.Join(os.Rename(path, filepath.Join(gittest.TempDir(t), "moved")), os.WriteFile(path, nil, 0o600)); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestPassesThatCannotBeKept(t *testing.T) {
	t.Parallel()

	p := newProject(t, "checks:\n"+two)
	events, gate := p.pipes(t)

	h := hold(t, womm(t, p.Repo, "--no-mark"), events)
	file := p.block(t)
	release(t, gate, "pass")

	if got := h.finish(t); got.code != 0 || !strings.HasPrefix(got.stderr, "womm: warning: womm did not save the result of the check \"two\", so it runs again next time: womm cannot read its folder ") || !strings.Contains(got.stdout, "\nLGTM  1 check passed in ") {
		t.Errorf("a pass that cannot be saved: %+v", got)
	}

	// The file is still there.
	for _, args := range [][]string{nil, {"--json"}} {
		got := p.run(t, 4, args...)
		if text := got.stdout + got.stderr; !strings.Contains(text, "could not make sure that no old pass of it is left") || strings.Contains(text, "two started") ||
			!strings.Contains(text, "\nNo check was started, because womm could not make sure that no old result is left\n") {
			t.Errorf("%q: a pass that cannot be deleted at first: %+v", args, got)
		}
	}

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}

	h = hold(t, womm(t, p.Repo, "--no-mark"), events)
	p.block(t)
	release(t, gate, "fail")

	if got := h.finish(t); got.code != 1 || !strings.HasPrefix(got.stderr, "womm: check \"two\": the check did not pass, and an old pass of it may still be there: ") {
		t.Errorf("a pass that cannot be deleted in the end: %+v", got)
	}
}

// The failure in between is one of the same check on the same inputs, but for the file that
// a versions command left.
func TestPassGoesAlsoWhenNoneCanBeSaved(t *testing.T) {
	t.Parallel()

	p := newProject(t, `versions: ['test ! -e "$OUT/left" || touch leftover; echo v1']
checks:
  - {name: unit, run: 'test ! -e "$OUT/flaky"'}
  - {name: next, run: 'true', needs: [unit]}
`)

	p.run(t, 0)
	assertPasses(t, p.Repo, "next unit")

	tidy := p.tell(t, "left")
	p.tell(t, "flaky")
	p.run(t, 1)
	assertPasses(t, p.Repo, "")

	tidy()
	assertPasses(t, p.Repo, "")
	p.run(t, 1)
	assertPasses(t, p.Repo, "")
}

func TestChecksWithoutAPass(t *testing.T) {
	t.Parallel()

	p := newProject(t, "versions: [touch left; echo v1]\nchecks: [{name: one, run: 'true'}, {name: two, run: 'true', needs: [one]}, {name: three, run: 'true'}]\n")

	const want = "womm cannot save the result of these checks for a later run, so they always run:\n" +
		`  one, two: something had made "left" in the clean copy before setup ran, and no fingerprint covers that. Let no ` + "`versions` command leave anything there: it can write outside the project, or remove the file again."

	// Of those that ran, and once.
	if got := p.run(t, 0, "--only", "two"); got.stderr != "womm: warning: "+want+"\n" {
		t.Errorf("standard error %q, want %q", got.stderr, want)
	}

	if got := p.run(t, 0, "--json", "--only", "two").object(t); !slices.Equal(got.Warnings, []string{want}) {
		t.Errorf("the warnings %q, want %q", got.Warnings, want)
	}

	assertPasses(t, p.Repo, "")
}

// Nothing here is old, but with a limit of 0 every pass is, however young.
func TestOldPassesAreRemoved(t *testing.T) {
	t.Parallel()

	const checks = "checks:\n  - {name: one, run: 'true'}\n  - {name: two, run: 'exit 0', max_age: %s}\n"

	p := newProject(t, strings.ReplaceAll(checks, "%s", "24h"))
	set := func(top, ofTwo, content string) {
		p.Write("womm.yml", "version: 1\nbase: none\nmax_age: "+top+"\n"+strings.ReplaceAll(checks, "%s", ofTwo))
		p.Write("file", content)
		p.Commit("other files")
	}
	count := func(want int) {
		t.Helper()

		if got := len(passesOf(t, p.Repo)); got != want {
			t.Errorf("there are %d passes, want %d", got, want)
		}
	}

	p.run(t, 0)

	// The longest one counts, wherever it stands and whatever runs.
	set("0", "24h", "second\n")
	p.run(t, 0, "--only", "one")
	count(3)

	set("24h", "0", "third\n")
	p.run(t, 0, "--only", "two")
	count(4)

	// Those of the run itself are in use until it is over.
	set("0", "0", "fourth\n")
	p.run(t, 0)
	assertPasses(t, p.Repo, "one two")

	set("0", "0", "fifth\n")
	p.run(t, 0, "--json", "--only", "two")
	assertPasses(t, p.Repo, "two")
}

func TestOldPassesThatCannotBeRemoved(t *testing.T) {
	t.Parallel()

	p := newProject(t, "")
	folder := passesDir(t, p.Repo)
	p.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: one, run: 'true'}]\nafter: [\"rm -r '"+folder+"' && touch '"+folder+"'\"]\n")
	p.Commit("puts a file in the place of the passes")

	const want = "womm could not remove all old results of checks, which takes nothing away from this run: "

	if got := p.run(t, 0); !strings.HasPrefix(got.stderr, "womm: warning: "+want) || strings.Count(got.stderr, "\n") != 1 || !strings.Contains(got.stdout, "\nLGTM  1 check passed in ") {
		t.Errorf("%+v, want one warning %q", got, want)
	}

	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}

	if got := p.run(t, 0, "--json").object(t); len(got.Warnings) != 1 || !strings.HasPrefix(got.Warnings[0], want) {
		t.Errorf("the warnings are %q, want one %q", got.Warnings, want)
	}
}
