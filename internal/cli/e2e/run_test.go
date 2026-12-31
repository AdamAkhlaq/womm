package e2e

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/terminaltest"
)

// durations matches what womm prints for the time that something took.
var durations = regexp.MustCompile(`\b(\d+m )?\d+s\b`)

const (
	notMarked = "Not marked: --no-mark was given\n"
	keptUntil = "\nThe next run in this folder removes it\n"
	// unverified is what the output has for the only check, if the copy changed.
	unverified = "  unit started\n  unit ended: 0s, " + changed + "\n\n  FAIL unit   0s, " + changed + "\n"
	changed    = "does not count, because files changed or could not be compared"
)

// result is what a user gets from womm.
type result struct {
	code           int
	stdout, stderr string
}

func finish(t *testing.T, cmd *exec.Cmd) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	return result{exitCode(t, cmd.Run()), stdout.String(), stderr.String()}
}

func exitCode(t *testing.T, err error) int {
	t.Helper()

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	} else if err != nil {
		t.Error(err)
	}

	return 0
}

// assert checks the exit code, that standard output is as given but for the
// durations, and that standard error has the text. Whole lines, or no text, have to
// be all of it.
func (r result) assert(t *testing.T, code int, stdout, stderr string) {
	t.Helper()

	if r.code != code {
		t.Errorf("exit code %d, want %d", r.code, code)
	}

	if got := durations.ReplaceAllString(r.stdout, "0s"); got != stdout {
		t.Errorf("standard output %q, want %q", got, stdout)
	}

	if whole := stderr == "" || strings.HasSuffix(stderr, "\n"); !strings.Contains(r.stderr, stderr) || whole && r.stderr != stderr {
		t.Errorf("standard error %q, want %q", r.stderr, stderr)
	}
}

func assertGone(t *testing.T, folder string) {
	t.Helper()

	if _, err := os.Lstat(folder); !filepath.IsAbs(folder) || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the clean copy %q is still there: %v", folder, err)
	}
}

func TestRun(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	moved := filepath.Join(gittest.TempDir(t), "moved")
	// Git ignores it, so that every run can copy it.
	repo.Write(".gitignore", "secret\n")
	repo.Write("secret", "hush\n")

	const (
		mismatch = "\nThe clean copy no longer matched the commit during the checks, so no check that was running counts:\n"
		advice   = "If a command moved the copy, it still holds the `copy` files where it is now, and womm does not remove it. Look for it and delete it.\n"
	)

	// All but the first are tested with --base none. The header is left out here.
	for _, tt := range []struct {
		name, config   string
		code           int
		stdout, stderr string
	}{
		{
			"pass", "parallel: 1\nchecks: [{name: unit, run: 'echo \"$WOMM_ROOT\"; cat file'}, {name: review, run: exit 3, advisory: true}]", 0,
			"  unit started\n  unit ended: 0s\n  review started\n  review ended: advisory, exit 3\n" +
				"\n  ok   unit     0s\n  note review   advisory, exit 3\n" +
				"\nLGTM  1 check passed in 0s\nAdvisory only: review did not pass\n" + notMarked, "",
		},
		{
			// The second check goes on until its time is over.
			"fail", "parallel: 1\nchecks: [{name: unit, run: 'echo first; yes | head -n 40; exit 3'}, {name: slow, run: exec sleep 40, timeout: 1s}]", 1,
			"  unit started\n  unit ended: 0s, exit 3\n  slow started\n  slow ended: 0s, timed out\n" +
				"\n  FAIL unit   0s, exit 3\n  FAIL slow   0s, timed out\n" +
				"\nunit, last 40 of 41 lines:\n" + strings.Repeat("  y\n", 40) + "  full log: womm logs unit\n\nslow printed nothing.\n" +
				"\n2 of 2 checks did not pass, after 0s: unit, slow\n" + notMarked, "",
		},
		{
			"edit", "checks: [{name: unit, run: echo >> file}]", 1,
			unverified + mismatch + "  \"file\" has other content\n" +
				"\n1 of 1 check did not pass, after 0s: unit\n" + notMarked, "",
		},
		{
			"move", "copy: [secret]\nchecks: [{name: unit, run: 'mv \"$WOMM_ROOT\" \"" + moved + "\"'}]", 1,
			unverified + mismatch + "  the clean copy itself was removed or replaced\n" +
				advice +
				"\n1 of 1 check did not pass, after 0s: unit\n" + notMarked, "",
		},
		{
			"after moves", "copy: [secret]\nafter: ['mv \"$WOMM_ROOT\" \"" + moved + " too\"']\nchecks: [{name: unit, run: 'true'}]", 0,
			"  unit started\n  unit ended: 0s\n  after command 1 started\n  after command 1 ended: 0s\n" +
				"\n  ok   unit              0s\n  ok   after command 1   0s\n\nLGTM  1 check passed in 0s\n" + notMarked,
			"womm: warning: the clean copy no longer matched the commit after the last check had passed. It changes no result, but look at what the `after` commands and anything left running do:\n" +
				"  the clean copy itself was removed or replaced\n" + advice,
		},
		{
			"versions", "versions: [echo no tool; exit 1]\nchecks: [{name: unit, run: 'true'}]", 4,
			"  versions command 1 started\n  versions command 1 ended: 0s, exit 1\n" +
				"\n  FAIL versions command 1   0s, exit 1\n  -    unit                 not started, because versions command 1 did not pass\n" +
				"\nversions command 1, its output:\n  no tool\n  full log: womm logs \"versions command 1\"\n" +
				"\nversions command 1 did not pass, so no check was started, after 0s\n" + notMarked, "",
		},
		{"missing copy file", "copy: [.env]\nchecks: [{name: unit, run: 'true'}]", 4, "", ".env"},
		{"invalid", "checks: []", 2, "", "womm cannot use womm.yml in commit "},
	} {
		repo.Write("womm.yml", "version: 1\nbase: main\n"+tt.config+"\n")
		repo.Write("file", "committed\n")
		commit := repo.Commit(tt.name)
		repo.Write("file", "not committed\n")

		args, header := []string{"--no-mark"}, "womm  main @ "+commit[:7]+"\n\n"
		if tt.name != "pass" {
			args, header = append(args, "--base", "none"), "womm  main @ "+commit[:7]+"  (the base is none)\n\n"
		}

		if tt.code == 2 {
			header = ""
		}

		gittest.AssertUnchanged(t, repo.Dir(), func() {
			t.Log(tt.name)
			finish(t, womm(t, repo, args...)).assert(t, tt.code, header+tt.stdout, tt.stderr)
		})

		switch tt.name {
		case "pass":
			folder, seen, _ := strings.Cut(finish(t, womm(t, repo, "logs", "unit")).stdout, "\n")
			assertGone(t, folder)

			if seen != "committed\n" {
				t.Errorf("the check saw %q", seen)
			}
		case "fail":
			finish(t, womm(t, repo, "logs", "unit")).assert(t, 0, "first\n"+strings.Repeat("y\n", 40), "womm: these logs are from run r")
		}
	}
}

func assertHolds(t *testing.T, folder, name, want string) {
	t.Helper()

	if content, err := os.ReadFile(filepath.Join(folder, name)); err != nil || !strings.Contains(string(content), want) { //nolint:gosec // womm named the folder.
		t.Errorf("%s in the clean copy has %q and %v, want %q", name, content, err, want)
	}
}

func TestKeep(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write(".gitignore", "secret\n")
	repo.Write("secret", "hush\n")
	repo.Write("file", "committed\n")
	repo.Write("womm.yml", "version: 1\ncopy: [secret]\nchecks: [{name: unit, run: 'echo \"$WOMM_ROOT\"; echo made > result; test -e gone'}]\n")
	repo.Commit("checks")
	repo.Write("file", "not committed\n")

	keep := func() (folder string) {
		gittest.AssertUnchanged(t, repo.Dir(), func() {
			got := finish(t, womm(t, repo, "--no-mark", "--base", "none", "--keep"))

			_, output, _ := strings.Cut(got.stdout, "unit, its output:\n  ")
			folder, _, _ = strings.Cut(output, "\n")

			if want := "\n" + notMarked + "Kept the clean copy, with the `copy` files and any secrets in them: " + folder + keptUntil; got.code != 1 || got.stderr != "" || !strings.HasSuffix(got.stdout, want) {
				t.Errorf("exit code %d, standard error %q and standard output %q, want the end %q", got.code, got.stderr, got.stdout, want)
			}
		})

		if !filepath.IsAbs(folder) {
			t.Fatalf("the check ran in %q", folder)
		}

		assertHolds(t, folder, "file", "committed\n")
		assertHolds(t, folder, "secret", "hush\n")
		assertHolds(t, folder, "result", "made\n")

		return folder
	}

	mine := filepath.Join(keep(), "mine")
	if err := os.WriteFile(mine, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	folder := keep()
	assertGone(t, mine)

	if got := finish(t, womm(t, repo, "--no-mark", "--base", "none")); got.code != 1 || strings.Contains(got.stdout, "Kept") {
		t.Errorf("exit code %d and standard output %q", got.code, got.stdout)
	}

	assertGone(t, folder)
}

// printed is the part of the object of --json that the tests look at.
type printed struct {
	Result, Error string
	Marked        bool
	NotMarked     string `json:"not_marked_reason"`
	Only          []string
	ExitCode      int    `json:"exit_code"`
	KeptCopy      string `json:"kept_copy"`
	Warnings      []string
	Tested        struct {
		Commit   string
		Base     string `json:"base_commit"`
		Unused   string `json:"base_unused_reason"`
		OwnFiles bool   `json:"own_files"`
	}
	Commands []struct{ Kind, Name, State string }
	Changes  []struct {
		Path         *string
		Bytes        *string `json:"path_base64"`
		Change, Text string
	}
	Omitted int `json:"changes_omitted"`
}

// object returns what --json printed, which has to be all of the output.
func (r result) object(t *testing.T) (object printed) {
	t.Helper()

	if err := json.Unmarshal([]byte(r.stdout), &object); err != nil || strings.Index(r.stdout, "\n") != len(r.stdout)-1 || !utf8.ValidString(r.stdout) {
		t.Fatalf("%v, and standard output %q", err, r.stdout)
	}

	if object.ExitCode != r.code {
		t.Errorf("exit code %d, and %d in the object", r.code, object.ExitCode)
	}

	return object
}

func TestJSON(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	long := strings.Repeat("n", 64)

	for _, tt := range []struct {
		name, config string
		code         int
		// states has the kind, the name and the state of each command.
		states, text string
	}{
		{
			"passed", "parallel: 1\nafter: ['true']\nchecks: [{name: " + long + ", run: 'yes | head -c 1000000'}, {name: review, run: exit 3, advisory: true}]", 0,
			"check: " + long + " passed, check: review failed, after: after command 1 passed", "\nLGTM  1 check passed in ",
		},
		{"failed", `checks: [{name: unit, run: "printf 'a\\377\\033[31m'; exit 1"}]`, 1, "check: unit failed", "\nunit, its output:\n  a\uFFFD\n"},
		{"failed", "checks: [{name: unit, run: echo >> file}]", 1, "check: unit unverified", "\"file\" has other content"},
		{"could_not_run", "versions: [exit 1]\nchecks: [{name: unit, run: 'true'}]", 4, "versions: versions command 1 failed, check: unit blocked", "so no check was started"},
		{"invalid", "checks: []", 2, "", "is empty, so there is nothing to run"},
	} {
		repo.Write("womm.yml", "version: 1\nbase: main\n"+tt.config+"\n")
		repo.Write("file", "committed\n")
		commit := repo.Commit(tt.name)

		got := finish(t, womm(t, repo, "--no-mark", "--json"))
		object := got.object(t)

		var states []string

		for _, each := range object.Commands {
			states = append(states, each.Kind+": "+each.Name+" "+each.State)
		}

		if got.code != tt.code || object.Result != tt.name || strings.Join(states, ", ") != tt.states {
			t.Errorf("exit code %d and the object %v", got.code, object)
		}

		if object.Tested.Commit != commit {
			t.Errorf("the commit %q, want %q", object.Tested.Commit, commit)
		}

		if !strings.Contains(got.stderr, tt.text) {
			t.Errorf("standard error %q, want %q", got.stderr, tt.text)
		}
	}
}

// A run of some checks never looks like one of all of them, and never marks,
// whatever else is given.
func TestOnly(t *testing.T) {
	t.Parallel()

	const reason = "Not marked: --only was given\n"

	repo := gittest.New(t)
	repo.Write("womm.yml", `version: 1
base: main
parallel: 1
checks:
  - {name: unit, run: echo tested}
  - {name: lint, run: exit 3}
  - {name: e2e, run: 'true', needs: [unit]}
  - {name: review, run: exit 4, advisory: true}
`)
	commit := repo.Commit("checks")
	header := "womm  main @ " + commit[:7] + "\n\n"

	// A full run, so that there are older logs.
	if got := finish(t, womm(t, repo, "--no-mark")); got.code != 1 || strings.Contains(got.stdout, "selected") {
		t.Errorf("a full run: %+v", got)
	}

	for _, flags := range [][]string{nil, {"--no-mark"}} {
		finish(t, womm(t, repo, append(flags, "--only", "e2e", "--only=e2e")...)).assert(t, 0,
			header+"  unit started\n  unit ended: 0s\n  e2e started\n  e2e ended: 0s\n"+
				"\n  ok   unit     0s\n  -    lint     not selected\n  ok   e2e      0s\n  -    review   not selected\n"+
				"\n2 selected checks passed in 0s, 2 not selected\n"+reason, "")
	}

	finish(t, womm(t, repo, "logs")).assert(t, 0, "==> check \"e2e\" <==\n==> check \"unit\" <==\ntested\n", "womm: these logs are from run r")
	finish(t, womm(t, repo, "logs", "lint")).assert(t, 4, "", "`--only` left it out")

	finish(t, womm(t, repo, "--only", "lint")).assert(t, 1,
		header+"  lint started\n  lint ended: 0s, exit 3\n"+
			"\n  -    unit     not selected\n  FAIL lint     0s, exit 3\n  -    e2e      not selected\n  -    review   not selected\n"+
			"\nlint printed nothing.\n\n1 of 1 selected check did not pass, after 0s: lint, 3 not selected\n"+reason, "")

	finish(t, womm(t, repo, "--only", "unit", "--only", "nope")).assert(t, 2, "", `womm.yml has no check named "nope". Its checks are: unit, lint, e2e, review.`)

	kept := finish(t, womm(t, repo, "--only", "unit", "--keep"))
	verdict, path, _ := strings.Cut(kept.stdout, reason+"Kept the clean copy: ")

	path, found := strings.CutSuffix(path, keptUntil)
	if kept.code != 0 || !found || !strings.HasSuffix(durations.ReplaceAllString(verdict, "0s"), "\n1 selected check passed in 0s, 3 not selected\n") {
		t.Errorf("with --keep: %+v", kept)
	}

	assertHolds(t, path, "womm.yml", "echo tested")

	// Naming every check does not make it a full run.
	for _, tt := range []struct {
		args, only, states string
		code               int
	}{
		{"--json --only e2e", "e2e", "passed, not_selected, passed, not_selected", 0},
		{"--json --no-mark --only review", "review", strings.Repeat("not_selected, ", 3) + "failed", 0},
		{"--json --only unit --only lint --only e2e --only review", "unit lint e2e review", "passed, failed, passed, failed", 1},
		{"--json --only nope", "nope", "", 2},
	} {
		got := finish(t, womm(t, repo, strings.Fields(tt.args)...))
		object := got.object(t)

		var states []string
		for _, each := range object.Commands {
			states = append(states, each.State)
		}

		if got.code != tt.code || object.Marked || object.NotMarked != "only" || strings.Join(object.Only, " ") != tt.only || strings.Join(states, ", ") != tt.states {
			t.Errorf("%s: %+v", tt.args, got)
		}

		if strings.Contains(got.stderr, "LGTM") {
			t.Errorf("%s: standard error %q", tt.args, got.stderr)
		}
	}
}

// assertUnchanged reports what an action changes in the project. Git may renew the
// time of an object that is there already, and nothing else.
func assertUnchanged(t *testing.T, dir string, action func()) {
	t.Helper()

	describe := func() map[string]string {
		found := gittest.Fingerprint(t, dir)

		for path, facts := range found {
			if parts := strings.SplitN(facts, " ", 3); strings.HasPrefix(path, filepath.Join(".git", "objects")) && strings.HasPrefix(facts, "-") {
				found[path] = parts[0] + " " + parts[2]
			}
		}

		return found
	}

	before := describe()

	action()

	for _, path := range gittest.Changes(before, describe()) {
		t.Errorf("%q in the project was changed, added or removed", path)
	}
}

func remove(t *testing.T, repo *gittest.Repo, name string) {
	t.Helper()

	if err := os.Remove(filepath.Join(repo.Dir(), name)); err != nil {
		t.Fatal(err)
	}
}

func TestWorkInProgress(t *testing.T) {
	t.Parallel()

	const (
		list   = "parallel: 1\nchecks: [{name: unit, run: 'git status --porcelain; git log --format=%s; grep -r . --exclude-dir=.git --exclude=womm.yml . | sort'}"
		reason = "Not marked: --wip was given\n"
	)

	repo := gittest.New(t)
	repo.Write("womm.yml", "version: 1\n"+list+"]\n")
	repo.Write(".gitignore", "ignored\n")

	for _, name := range []string{"deleted", "same", "staged", "twice", "unstaged"} {
		repo.Write(name, "committed\n")
	}

	commit := repo.Commit("first")
	header := "womm  main @ " + commit[:7]

	repo.MakeIndexStale("same")

	// There is no base, which only a run on a commit needs.
	finish(t, womm(t, repo, "--no-mark")).assert(t, 2, "", "base")
	assertUnchanged(t, repo.Dir(), func() {
		finish(t, womm(t, repo, "--wip")).assert(t, 0, header+"  (your files are those of the commit)\n\n  unit started\n  unit ended: 0s\n\n  ok   unit   0s\n"+
			"\nLGTM  1 check passed in 0s, for your files as they were\n"+reason, "")
	})

	repo.Write("staged", "staged\n")
	repo.Write("twice", "staged\n")
	repo.Git("add", "staged", "twice")
	repo.Write("twice", "edited\n")
	repo.Write("unstaged", "edited\n")
	repo.Write("folder/new", "untracked\n")
	repo.Write("ignored", "ignored\n")
	repo.Write("womm.yml", "version: 1\n"+list+", {name: lint, run: exit 3}]\n")
	remove(t, repo, "deleted")

	const seen = "./.gitignore:ignored\n./folder/new:untracked\n./same:committed\n./staged:staged\n./twice:edited\n./unstaged:edited\n"

	assertUnchanged(t, repo.Dir(), func() {
		finish(t, womm(t, repo, "--wip", "--no-mark")).assert(t, 1, header+", with your files as they are now\n\n"+
			"  unit started\n  unit ended: 0s\n  lint started\n  lint ended: 0s, exit 3\n\n  ok   unit   0s\n  FAIL lint   0s, exit 3\n"+
			"\nlint printed nothing.\n\n1 of 2 checks did not pass, after 0s: lint\n"+reason, "")
	})

	// Git finds nothing to report, and the commit of the run is on top of HEAD.
	finish(t, womm(t, repo, "logs", "unit")).assert(t, 0, "Work in progress on "+commit+"\nfirst\n"+seen, "womm: these logs are from run r")

	assertUnchanged(t, repo.Dir(), func() {
		got := finish(t, womm(t, repo, "--json", "--keep", "--only", "unit", "--wip"))

		object := got.object(t)
		if got.code != 0 || object.Marked || object.NotMarked != "wip" || strings.Join(object.Only, " ") != "unit" || object.Tested.Commit != commit || object.Tested.Unused != "wip" || object.Tested.OwnFiles {
			t.Errorf("the object %+v", object)
		}

		if want := "\n1 selected check passed in 0s, for your files as they were, 1 not selected\n" + reason + "Kept the clean copy: " + object.KeptCopy + keptUntil; !strings.HasSuffix(durations.ReplaceAllString(got.stderr, "0s"), want) {
			t.Errorf("standard error %q, want the end %q", got.stderr, want)
		}

		assertHolds(t, object.KeptCopy, "twice", "edited\n")
		assertGone(t, filepath.Join(object.KeptCopy, "ignored"))
		assertGone(t, filepath.Join(object.KeptCopy, "deleted"))
	})

	repo.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: echo >> same}]\n")
	finish(t, womm(t, repo, "--wip")).assert(t, 1, header+", with your files as they are now\n\n"+unverified+
		"\nThe clean copy no longer matched the files that womm took in during the checks, so no check that was running counts:\n  \"same\" has other content\n"+
		"\n1 of 1 check did not pass, after 0s: unit\n"+reason, "")
}

// Git reports nothing wrong with these projects, but for the last one, where some
// commands work and others crash.
func TestWorkInProgressIsRefused(t *testing.T) {
	t.Parallel()

	const lost = "an index that lost its larger part"

	for name, tt := range map[string]struct {
		change func(t *testing.T, repo *gittest.Repo)
		wants  []string
	}{
		"a repository in the folder": {
			func(t *testing.T, repo *gittest.Repo) {
				t.Helper()
				gittest.NewIn(t, filepath.Join(repo.Dir(), "other")).Commit("first")
			},
			[]string{`"other": this untracked folder is a git repository of its own`, "add it to .gitignore"},
		},
		"a worktree in the folder": {
			func(_ *testing.T, repo *gittest.Repo) { repo.Git("worktree", "add", "--quiet", "--detach", "other") },
			[]string{`"other": this untracked folder is a git repository of its own`},
		},
		"rules behind a link": {
			func(t *testing.T, repo *gittest.Repo) {
				t.Helper()

				if err := os.Symlink("file", filepath.Join(repo.Dir(), ".gitignore")); err != nil {
					t.Fatal(err)
				}
			},
			[]string{"git could not take in the working files as they are. Correct what git reports", ".gitignore"},
		},
		"a filter that may fail": {
			func(_ *testing.T, repo *gittest.Repo) {
				repo.Write(".gitattributes", "new filter=odd\n")
				repo.Git("config", "filter.odd.clean", "false")
			},
			[]string{"git could not take in the working files", "new: clean filter 'odd' failed"},
		},
		"a file for Git LFS": {
			func(_ *testing.T, repo *gittest.Repo) { repo.Write(".gitattributes", "new filter=lfs\n") },
			[]string{"a working file belongs to Git LFS", "Take `filter=lfs` off its line"},
		},
		"a pointer of Git LFS": {
			func(_ *testing.T, repo *gittest.Repo) {
				repo.Write("new", "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("1", 64)+"\nsize 5\n")
			},
			[]string{"womm cannot test your files as they are now, because git does not seem to hold", "Run `git add --renormalize .` and commit, unless you use --wip.", "Put a line of other text above that beginning and commit, unless you use --wip"},
		},
		lost: {loseIndex, []string{"has lost its larger part", "git read-tree HEAD"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			repo.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: 'true'}]\n")
			repo.Write("file", "committed\n")
			repo.Commit("checks")
			repo.Write("new", "new\n")
			tt.change(t, repo)

			if name != lost {
				repo.Git("status")
			}

			assertUnchanged(t, repo.Dir(), func() {
				got := finish(t, womm(t, repo, "--wip", "--json"))

				object := got.object(t)
				if got.code != 4 || object.Result != "could_not_run" || object.NotMarked != "wip" || object.Tested.Commit != "" || len(object.Commands) != 0 {
					t.Errorf("exit code %d and the object %+v", got.code, object)
				}

				for _, want := range tt.wants {
					if !strings.Contains(got.stderr, want) || !strings.Contains(object.Error, want) {
						t.Errorf("standard error %q and the object %+v, want %q", got.stderr, object, want)
					}
				}
			})

			finish(t, womm(t, repo, "logs")).assert(t, 4, "", "no run")
		})
	}
}

// The advice has to work: the same run passes when it is followed, without a commit.
func TestAdviceNeedsNoCommit(t *testing.T) {
	t.Parallel()

	const (
		checks = "checks: [{name: unit, run: 'test -e new'}]\n"
		inside = "version: 1\nchecks: [{name: unit, run: 'true', dir: sub}]\n"
	)

	for name, tt := range map[string]struct {
		config, want string
		follow       func(repo *gittest.Repo)
	}{
		"a copy file that is not ignored": {
			"version: 1\ncopy: [new]\n" + checks, "Remove it from `copy` in womm.yml and commit both, unless you use --wip.",
			func(repo *gittest.Repo) { repo.Write("womm.yml", "version: 1\n"+checks) },
		},
		"a copy file that git tracks": {
			"version: 1\ncopy: [tracked]\n" + checks, "run `git rm --cached` on it, add it to .gitignore and commit, unless you use --wip.",
			func(repo *gittest.Repo) {
				repo.Git("rm", "--quiet", "--cached", "tracked")
				repo.Write(".gitignore", "tracked\n")
			},
		},
		"a dir that is missing": {
			inside, "Correct dir in womm.yml or add the folder, commit that unless you use --wip,",
			func(repo *gittest.Repo) { repo.Write("sub/file", "new\n") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			repo.Write("tracked", "committed\n")
			repo.Commit("first")
			repo.Write("womm.yml", tt.config)
			repo.Write("new", "new\n")

			if got := finish(t, womm(t, repo, "--wip")); got.code == 0 || !strings.Contains(got.stdout+got.stderr, tt.want) {
				t.Errorf("%+v, want %q", got, tt.want)
			}

			tt.follow(repo)

			if got := finish(t, womm(t, repo, "--wip")); got.code != 0 {
				t.Errorf("%+v after what womm advised", got)
			}
		})
	}
}

// No disk has to hold such a path, because only git's own files have it.
func TestPathThatIsTooDeep(t *testing.T) {
	t.Parallel()

	const config = "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n"

	repo := gittest.New(t)
	repo.Commit("first")
	repo.GitInput([]byte(fmt.Sprintf("commit refs/heads/deep\ncommitter A <a@example.invalid> 1 +0000\ndata 0\nM 100644 inline womm.yml\ndata %d\n%s\nM 100644 inline %sfile\ndata 0\n\n",
		len(config), config, strings.Repeat("d/", 1024))), "fast-import", "--quiet")
	repo.Git("update-ref", "HEAD", "refs/heads/deep")

	const want = "Move it to a folder further up, commit that unless you use --wip, and try again"
	if got := finish(t, womm(t, repo, "--no-mark")); got.code != 4 || !strings.Contains(got.stderr, want) {
		t.Errorf("%+v, want %q", got, want)
	}
}

// loseIndex does what git does to a split index when index.skipHash is on. Git 2.38
// does not know that setting.
func loseIndex(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	repo.Git("update-index", "--split-index")
	shared := repo.Git("rev-parse", "--path-format=absolute", "--shared-index-path")

	name, err := hex.DecodeString(strings.TrimPrefix(filepath.Base(shared), "sharedindex."))
	if err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(filepath.Join(repo.Dir(), ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}

	repo.Write(".git/index", strings.Replace(string(content), string(name), strings.Repeat("\x00", len(name)), 1))
}

// The filter makes a file after git has listed them. womm does not try again by
// itself, or the first run would pass as the second one does.
func TestWorkInProgressWhileFilesChange(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: cat made}]\n")
	repo.Write(".gitattributes", "new filter=busy\n")
	repo.Commit("checks")
	repo.Git("config", "filter.busy.clean", "test -e made || echo made > made; cat")
	repo.Write("new", "new\n")

	finish(t, womm(t, repo, "--wip")).assert(t, 4, "", `womm: "made": this file changed, appeared or went away while womm was reading the working files, so what womm read is not what is there now. Wait until nothing writes to them`)

	if got := finish(t, womm(t, repo, "--wip")); got.code != 0 || got.stderr != "" {
		t.Errorf("once nothing changes: %+v", got)
	}
}

func TestRunOnABranch(t *testing.T) {
	t.Parallel()

	origin := gittest.New(t)
	origin.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: 'cat *.txt'}]\n")
	origin.Commit("start")

	project := origin.Clone()
	project.Checkout("feature")
	project.Write("b.txt", "from the branch\n")
	commit := project.Commit("feature")[:7]

	origin.Write("a.txt", "from the base\n")
	tip := origin.Commit("behind")[:7]

	finish(t, womm(t, project, "--no-mark")).assert(t, 0,
		"womm  feature @ "+commit+", merged with main @ "+tip+"\n\n"+"  unit started\n  unit ended: 0s\n\n  ok   unit   0s\n"+
			"\nLGTM  1 check passed in 0s, for the merge result\n"+notMarked, "")
	finish(t, womm(t, project, "logs", "unit")).assert(t, 0, "from the base\nfrom the branch\n", "womm: these logs are from run r")

	origin.Write("b.txt", "from the base\n")
	conflict := origin.Commit("conflict")

	got := finish(t, womm(t, project, "--no-mark", "--json"))
	if object := got.object(t); got.code != 4 || !strings.HasPrefix(object.Tested.Commit, commit) || object.Tested.Base != conflict || !strings.Contains(got.stderr, "the branch conflicts with its base") {
		t.Errorf("the object %+v and standard error %q", object, got.stderr)
	}

	// That run has no logs, so these are still those of the first.
	finish(t, womm(t, project, "logs", "unit")).assert(t, 0, "from the base\nfrom the branch\n", " and ended with exit code 4 before its first command, so it has no logs")
}

// held is a womm whose check has started and goes on.
type held struct {
	cmd            *exec.Cmd
	stdout, stderr bytes.Buffer
	// events has a line for each thing that the test waits for.
	events *bufio.Reader
	// folder is that of the clean copy.
	folder string
	exited chan error
}

// hold starts a womm whose check writes to a named pipe. It fails if womm ends
// before that, and does not wait for ever.
func hold(t *testing.T, cmd *exec.Cmd, path string) *held {
	t.Helper()

	pipe := openPipe(t, path)
	h := &held{cmd: cmd, events: bufio.NewReader(pipe), exited: make(chan error, 1)}

	cmd.Stderr = &h.stderr
	if cmd.Stdout == nil {
		cmd.Stdout = &h.stdout
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	go func() {
		h.exited <- cmd.Wait()

		_, _ = pipe.WriteString("womm ended\n")
	}()

	h.folder = h.next(t, "started ")

	return h
}

// openPipe opens a named pipe for both, so that neither side waits for the other
// to open it.
func openPipe(t *testing.T, path string) *os.File {
	t.Helper()

	pipe, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The path is in the test's own folder.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = pipe.Close() })

	return pipe
}

// next waits for an event and returns what its line has after the name.
func (h *held) next(t *testing.T, name string) string {
	t.Helper()

	line, err := h.events.ReadString('\n')

	rest, ok := strings.CutPrefix(line, name)
	if err != nil || !ok {
		t.Fatalf("%q and %v, want %q", line, err, name)
	}

	return strings.TrimSpace(rest)
}

func (h *held) signal(t *testing.T, sent syscall.Signal) {
	t.Helper()

	if err := h.cmd.Process.Signal(sent); err != nil {
		t.Error(err)
	}
}

func (h *held) finish(t *testing.T) result {
	t.Helper()
	h.next(t, "womm ended")

	return result{exitCode(t, <-h.exited), h.stdout.String(), h.stderr.String()}
}

// Every command here ends by itself soon after womm would be killed.
func TestStoppedRun(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	folder := gittest.TempDir(t)
	events, release := filepath.Join(folder, "events"), filepath.Join(folder, "release")

	if err := errors.Join(syscall.Mkfifo(events, 0o600), syscall.Mkfifo(release, 0o600)); err != nil {
		t.Fatal(err)
	}

	commit := func(check, after string) string {
		repo.Write("check", check)
		repo.Write("after", after)
		repo.Write("womm.yml", "version: 1\nbase: main\nenv: {set: {EVENTS: '"+events+"', RELEASE: '"+release+"'}}\n"+
			"after: [sh after]\nchecks: [{name: unit, run: exec sh check}]\n")

		return repo.Commit("checks")[:7]
	}

	const (
		started = `echo "started $WOMM_ROOT" > "$EVENTS"` + "\n"
		first   = "womm: stopping: waiting for what is running to end. Press Ctrl-C again to stop it at once.\n"
		last    = ", so no result counts. Run womm again to start over.\n"
	)

	hash := commit(started+"exec sleep 40\n", `echo cleared > "$EVENTS"`)

	t.Log("a second womm, and one signal")

	h := hold(t, womm(t, repo, "--no-mark"), events)
	second := finish(t, womm(t, repo, "--no-mark", "--json"))
	if object := second.object(t); second.code != 4 || object.Result != "could_not_run" || !strings.Contains(object.Error, "is in use, most likely by another womm run") || strings.Contains(second.stderr, "in the place of") {
		t.Errorf("exit code %d and the object %v", second.code, object)
	}

	h.signal(t, syscall.SIGINT)
	h.next(t, "cleared")
	h.finish(t).assert(t, 130, "womm  main @ "+hash+"\n\n  unit started\n  unit ended: 0s, interrupted\n"+
		"  after command 1 started\n  after command 1 ended: 0s\n"+
		"\n  FAIL unit              0s, interrupted\n  ok   after command 1   0s\n\nStopped after 0s, so no result counts\n"+notMarked, first+"womm: stopped (interrupt signal)"+last)
	assertGone(t, h.folder)

	t.Log("a run of some checks, and one signal")

	repo.Write("womm.yml", "version: 1\nbase: main\nenv: {set: {EVENTS: '"+events+"'}}\n"+
		"after: [sh after]\nchecks: [{name: other, run: 'true'}, {name: unit, run: exec sh check}]\n")
	hash = repo.Commit("two checks")[:7]

	h = hold(t, womm(t, repo, "--only", "unit"), events)
	h.signal(t, syscall.SIGINT)
	h.next(t, "cleared")
	h.finish(t).assert(t, 130, "womm  main @ "+hash+"\n\n  unit started\n  unit ended: 0s, interrupted\n"+
		"  after command 1 started\n  after command 1 ended: 0s\n"+
		"\n  -    other             not selected\n  FAIL unit              0s, interrupted\n  ok   after command 1   0s\n\n"+
		"Stopped after 0s, so no result counts\nNot marked: --only was given\n", first+"womm: stopped (interrupt signal)"+last)
	assertGone(t, h.folder)

	// Without the second signal, after would go on for longer than the test allows.
	commit(started+"exec sleep 40\n", "trap '' TERM\necho clearing > \"$EVENTS\"\nsleep 40\n")

	t.Log("two signals")

	h = hold(t, womm(t, repo, "--no-mark", "--keep", "--json"), events)
	h.signal(t, syscall.SIGTERM)
	h.next(t, "clearing")
	h.signal(t, syscall.SIGHUP)

	got := h.finish(t)
	if object := got.object(t); object.Result != "interrupted" || object.Error == "" || object.KeptCopy != h.folder {
		t.Errorf("the object %v", object)
	}

	for _, want := range []string{first, "womm: stopping at once. ", "womm: stopped (terminated signal)" + last, "\nKept the clean copy: " + h.folder + keptUntil} {
		if got.code != 130 || !strings.Contains(got.stderr, want) {
			t.Errorf("exit code %d and standard error %q, want %q", got.code, got.stderr, want)
		}
	}

	assertHolds(t, h.folder, "check", "started")

	commit(started+"read -r line < \"$RELEASE\"\n", "true\n")

	t.Log("no reader, and a signal that womm was started without")

	gate := openPipe(t, release)

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	cmd := womm(t, repo)
	cmd.Path, cmd.Args, cmd.Stdout = "/bin/sh", []string{"sh", "-c", `trap '' HUP; exec "$0" --no-mark`, program}, writer

	h = hold(t, cmd, events)
	if err = errors.Join(reader.Close(), writer.Close()); err != nil {
		t.Error(err)
	}

	h.signal(t, syscall.SIGHUP)

	if _, err = gate.WriteString("go on\n"); err != nil {
		t.Error(err)
	}

	h.finish(t).assert(t, 0, "", "")
	assertGone(t, h.folder)
}

func TestLogsSayHowTheRunEnded(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	folder := gittest.TempDir(t)
	events, release := filepath.Join(folder, "events"), filepath.Join(folder, "release")

	if err := errors.Join(syscall.Mkfifo(events, 0o600), syscall.Mkfifo(release, 0o600)); err != nil {
		t.Fatal(err)
	}

	gate := openPipe(t, release)
	says := func(code int, stdout, want string) {
		t.Helper()

		if got := finish(t, womm(t, repo, "logs")); got.code != code || got.stdout != stdout || !strings.Contains(got.stderr, want) {
			t.Errorf("%+v, want %q", got, want)
		}
	}

	repo.Write("womm.yml", "version: 1\nchecks: []\n")
	repo.Commit("nothing to run")
	finish(t, womm(t, repo, "--no-mark")).assert(t, 2, "", "womm.yml")
	says(4, "", " and ended with exit code 2 before its first command, so it has no logs. Look at what it said, then run womm again.\n")

	repo.Write("womm.yml", "version: 1\nbase: none\nenv: {set: {EVENTS: '"+events+"', RELEASE: '"+release+"'}}\n"+
		"checks: [{name: unit, run: 'exec 3< \"$RELEASE\"; echo one; echo \"started $WOMM_ROOT\" > \"$EVENTS\"; read -r line <&3; exit 1'}]\n")
	repo.Commit("a check")

	const (
		logs  = "==> check \"unit\" <==\none\n"
		going = ". It is still going or was killed, so they may not be all.\n"
	)

	h := hold(t, womm(t, repo, "--no-mark"), events)
	says(0, logs, going)

	if _, err := gate.WriteString("go on\n"); err != nil {
		t.Error(err)
	}

	if got := h.finish(t); got.code != 1 {
		t.Errorf("%+v, want exit code 1", got)
	}

	says(0, logs, " and ended with exit code 1.\n")

	h = hold(t, womm(t, repo, "--no-mark"), events)
	h.signal(t, syscall.SIGKILL)
	h.next(t, "womm ended")

	if err := <-h.exited; err == nil {
		t.Error("womm ended as if the check had passed")
	}

	says(0, logs, going)

	// The check of the womm that was killed still waits for this.
	if _, err := gate.WriteString("go on\n"); err != nil {
		t.Error(err)
	}
}

// The first run saves what setup made, and the second reuses it. The third
// cannot write all of it, and begins again.
func TestSetupCache(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	seen := gittest.TempDir(t)
	repo.Write("lock", "one\n")
	repo.Write("womm.yml", "version: 1\nbase: none\nenv: {set: {SEEN: '"+seen+"'}}\n"+
		"versions: ['true']\n"+
		"setup: {run: 'echo x >> \"$SEEN/starts\"; mkdir modules; cp lock modules; test -e \"$SEEN/small\" || "+large+"', files: [lock], cache: [modules]}\n"+
		"checks: [{name: unit, run: cmp lock modules/lock}]\n")
	repo.Commit("first")

	const (
		versions = "  versions command 1 started\n  versions command 1 ended: 0s\n"
		asks     = versions + "  setup is being restored from an earlier run\n"
		ran      = "  setup started\n  setup is being saved for later runs\n  setup ended: 0s\n"
		check    = "  unit started\n  unit ended: 0s\n\n  ok   versions command 1   0s\n"
		passed   = "\nLGTM  1 check passed in 0s\n" + notMarked
		saved    = "  ok   setup                0s\n  ok   unit                 0s\n"
	)

	for _, tt := range []struct {
		name, stdout, stderr string
		starts               int
	}{
		{"saved", asks + ran + check + saved + "\nsetup was not reused: there is no setup cache for this setup yet.\n" + passed, "", 1},
		{"reused", asks + "  setup reused\n" + check + "  ok   setup                reused\n  ok   unit                 0s\n" + passed, "", 1},
		{
			"spoiled", asks + "  setup could not be reused, so womm begins again\n" + versions + ran + check + saved +
				"\nsetup was not reused: what was saved could not be used, as a warning says.\n" + passed,
			"file too large", 2,
		},
	} {
		cmd := womm(t, repo, "--no-mark")

		if tt.name == "spoiled" {
			if err := os.WriteFile(filepath.Join(seen, "small"), nil, 0o600); err != nil {
				t.Fatal(err)
			}

			limitFiles(cmd)
		}

		got := finish(t, cmd)
		_, got.stdout, _ = strings.Cut(got.stdout, "\n\n")

		t.Log(tt.name)
		got.assert(t, 0, tt.stdout, tt.stderr)

		if starts, err := os.ReadFile(filepath.Join(seen, "starts")); err != nil || len(starts) != 2*tt.starts { //nolint:gosec // The path is in the test's own folder.
			t.Errorf("setup started %d times, want %d: %v", len(starts)/2, tt.starts, err)
		}
	}

	object := finish(t, womm(t, repo, "--no-mark", "--json")).stdout
	if want := `"setup_cache":{"restored":true,"not_restored_reason":null,"saved":null,"not_saved_reason":null}`; !strings.Contains(object, want) {
		t.Errorf("%s, want %s", object, want)
	}

	// Another setup has another cache.
	repo.Write("lock", "two\n")
	repo.Commit("second")

	object = finish(t, womm(t, repo, "--no-mark", "--json")).stdout
	if want := `"setup_cache":{"restored":false,"not_restored_reason":"there is no setup cache for this setup yet","saved":true,"not_saved_reason":null}`; !strings.Contains(object, want) {
		t.Errorf("%s, want %s", object, want)
	}
}

// large is a command that makes a file that limitFiles does not let womm restore.
const large = "head -c 2000000 /dev/zero > modules/large"

// limitFiles lets the command and all that it starts write no file of more than
// 512,000 or 1,024,000 bytes, as the shell counts. That holds for root too, unlike
// permission bits.
func limitFiles(cmd *exec.Cmd) {
	cmd.Args = append([]string{"sh", "-c", `ulimit -f 1000 && exec "$0" "$@"`, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = "/bin/sh"
}

// The last command decides what is at the path of the clean copy when womm looks.
func TestKeptIsWhatWommMade(t *testing.T) {
	t.Parallel()

	const (
		moved = `mv "$WOMM_ROOT" "$WOMM_ROOT.$WOMM_RUN_ID"`
		gone  = "No clean copy was kept: something moved or removed it. womm does not remove one that was moved\n"
	)

	repo := gittest.New(t)
	path := filepath.Join(gittest.TempDir(t), "path")

	for _, tt := range []struct{ after, what string }{
		{"true", ""},
		{moved + `; cp -R "$WOMM_ROOT.$WOMM_RUN_ID" "$WOMM_ROOT"`, "a folder"},
		{moved + `; ln -s "$WOMM_ROOT.$WOMM_RUN_ID" "$WOMM_ROOT"`, "a link"},
		{moved + `; echo > "$WOMM_ROOT"`, "a file"},
		{moved, "nothing"},
		{`rm -rf "$WOMM_ROOT"`, "nothing"},
		// It is the same folder again.
		{moved + `; mv "$WOMM_ROOT.$WOMM_RUN_ID" "$WOMM_ROOT"`, ""},
	} {
		repo.Write("after", tt.after+"\n")
		repo.Write("womm.yml", "version: 1\nbase: none\nbefore: ['echo \"$WOMM_ROOT\" > \""+path+"\"']\nchecks: [{name: unit, run: 'true'}]\nafter: [sh after]\n")
		repo.Commit("checks")

		text := finish(t, womm(t, repo, "--no-mark", "--keep"))
		object := finish(t, womm(t, repo, "--no-mark", "--keep", "--json")).object(t)

		content, err := os.ReadFile(path) //nolint:gosec // The path is the test's own.
		if err != nil {
			t.Fatal(err)
		}

		folder := strings.TrimSuffix(string(content), "\n")
		want, kept, warned := "Kept the clean copy: "+folder+keptUntil, folder, 0

		switch tt.what {
		case "":
		case "nothing":
			want, kept = gone, ""
		default:
			want = "In the place of the clean copy there is now " + tt.what + " that womm did not make: " + folder + keptUntil + "If something moved the clean copy, womm does not remove it where it is now\n"
			kept, warned = "", 1
		}

		if text.code != 0 || !strings.HasSuffix(text.stdout, "\n"+notMarked+want) {
			t.Errorf("%s: %+v, want the end %q", tt.after, text, want)
		}

		said := 0

		for _, each := range object.Warnings {
			if each+"\n" == want {
				said++
			}
		}

		if object.KeptCopy != kept || said != warned {
			t.Errorf("%s: kept_copy is %q and the warnings %q, want %q and %d warning", tt.after, object.KeptCopy, object.Warnings, kept, warned)
		}
	}
}

// Not even root removes a copy when the folder of all copies is a link.
func TestCopyThatCannotBeRemoved(t *testing.T) {
	t.Parallel()

	const (
		link    = `copies="$(dirname "$WOMM_ROOT")"; mv "$copies" "$copies.moved"; ln -s "$copies.moved" "$copies"` + "\n"
		secrets = "What is left can include the `copy` files and any secrets in them"
	)

	repo := gittest.New(t)
	path := filepath.Join(gittest.TempDir(t), "path")
	filter := filepath.Join(gittest.TempDir(t), "filter")

	if err := os.WriteFile(filter, []byte("WOMM_ROOT=\"$(pwd -P)\"; echo \"$WOMM_ROOT\" > \""+path+"\"\n"+link+"exit 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repo.Write(".gitignore", "secret\n")
	repo.Write("secret", "hush\n")
	repo.Write("file", "committed\n")
	repo.Write("womm.yml", "version: 1\nbase: none\ncopy: [secret]\nbefore: ['echo \"$WOMM_ROOT\" > \""+path+"\"']\nchecks: [{name: unit, run: 'true'}]\nafter: [sh after]\n")

	for _, tt := range []struct {
		name, after string
		code        int
		want, not   string
	}{
		{"as it was made", link, 0, secrets, "did not make"},
		{
			"another folder", `mv "$WOMM_ROOT" "$WOMM_ROOT.moved"; mkdir "$WOMM_ROOT"; ` + link, 0,
			"there is now something that womm did not make, so something moved or removed the copy. womm does not remove one that was moved, which still holds the `copy` files", secrets,
		},
		// The copy was never finished, and nobody can say more of it.
		{"a filter that fails", "true\n", 4, secrets, "mistake in womm"},
	} {
		if tt.code != 0 {
			repo.Write(".gitattributes", "file filter=odd\n")
			repo.Git("config", "filter.odd.required", "true")
			repo.Git("config", "filter.odd.clean", "cat")
			repo.Git("config", "filter.odd.smudge", "sh '"+filter+"'")
		}

		repo.Write("after", tt.after)
		repo.Commit(tt.name)

		got := finish(t, womm(t, repo, "--no-mark", "--json"))

		content, err := os.ReadFile(path) //nolint:gosec // The path is the test's own.
		if err != nil {
			t.Fatal(err)
		}

		copies := filepath.Dir(string(content))
		if err := errors.Join(os.Remove(copies), os.RemoveAll(copies+".moved")); err != nil { //nolint:gosec // As above.
			t.Fatal(err)
		}

		object := got.object(t)
		if warnings := strings.Join(object.Warnings, "\n"); got.code != tt.code || object.KeptCopy != "" || !strings.Contains(warnings, tt.want) || strings.Contains(warnings, tt.not) ||
			!strings.Contains(got.stderr, tt.want) || strings.Contains(got.stderr, "something is in the place") {
			t.Errorf("%s: %+v, want %q", tt.name, got, tt.want)
		}
	}
}

// What a filter prints is shown as such, and cannot drive a terminal. It is said also
// if the copy could not be finished.
func TestWhatFiltersPrint(t *testing.T) {
	t.Parallel()

	const (
		start = "git or one of its filters printed this while womm made the clean copy, and git reported no failure:\n  "
		shown = "odd \ufffd[31mred\ufffd token."
	)

	repo := gittest.New(t)
	repo.Write(".gitattributes", "file filter=odd\n")
	repo.Write("file", "committed\n")
	repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Commit("checks")
	repo.Git("config", "filter.odd.smudge", `printf 'odd \033[31mred\007 token.\n' >&2; cat`)

	if got := finish(t, womm(t, repo, "--no-mark")); got.code != 0 || got.stderr != "womm: warning: "+start+shown+"\n" {
		t.Errorf("%+v", got)
	}

	if object := finish(t, womm(t, repo, "--no-mark", "--json")).object(t); len(object.Warnings) != 1 || object.Warnings[0] != start+shown {
		t.Errorf("%+v", object)
	}

	// Such a filter may fail, and the file is then as it is stored.
	repo.Git("config", "filter.odd.smudge", "false")

	if got := finish(t, womm(t, repo, "--no-mark")); got.code != 0 || !strings.HasPrefix(got.stderr, "womm: warning: "+start) || !strings.Contains(got.stderr, "'false' failed") {
		t.Errorf("%+v", got)
	}

	repo.Write("womm.yml", "version: 1\nbase: none\ncopy: [none]\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Commit("copy")

	if got := finish(t, womm(t, repo, "--no-mark")); got.code != 4 || !strings.Contains(got.stderr, start) || !strings.Contains(got.stderr, "this `copy` file does not exist") {
		t.Errorf("%+v", got)
	}
}

// Between the two attempts a file that the second copy needs goes away.
func TestSecondCopyCannotBeMade(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	secret := filepath.Join(repo.Dir(), "secret")
	spoil := filepath.Join(gittest.TempDir(t), "spoil")

	repo.Write(".gitignore", "secret\n")
	repo.Write("secret", "hush\n")
	repo.Write("lock", "one\n")
	repo.Write("womm.yml", "version: 1\nbase: none\ncopy: [secret]\n"+
		"versions: ['if test -e \""+spoil+"\"; then rm \""+secret+"\"; fi']\n"+
		"setup: {run: 'mkdir modules; "+large+"', files: [lock], cache: [modules]}\n"+
		"checks: [{name: unit, run: 'true'}]\n")
	repo.Commit("first")

	if got := finish(t, womm(t, repo, "--no-mark")); got.code != 0 {
		t.Fatalf("%+v", got)
	}

	if err := os.WriteFile(spoil, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := womm(t, repo, "--no-mark", "--keep")
	limitFiles(cmd)

	got := finish(t, cmd)
	if got.code != 4 || !strings.HasSuffix(got.stdout, "  setup could not be reused, so womm begins again\n") || strings.Contains(got.stderr, "something is in the place") {
		t.Errorf("%+v", got)
	}

	for _, want := range []string{"womm: warning: womm could not use what it had saved", "this `copy` file does not exist", "\nwomm: no clean copy was kept, because the run ended before a command could run in it.\n"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("standard error %q, want %q", got.stderr, want)
		}
	}
}

// Setup uses what a versions command wrote into a file of the commit, and puts the file
// back. A check would then pass that fails for the commit, and a cache would keep that.
func TestVersionsCommandThatChangesFiles(t *testing.T) {
	t.Parallel()

	for _, cache := range []string{"", ", cache: [mod]"} {
		repo := gittest.New(t)
		flag := filepath.Join(gittest.TempDir(t), "flag")
		repo.Write("src/a", "bad\n")
		repo.Write("lock", "one\n")
		repo.Write("womm.yml", "version: 1\nbase: none\n"+
			"versions: ['if test -f \""+flag+"\"; then echo good > src/a; fi; echo v1']\n"+
			"setup: {run: 'mkdir -p mod && cp src/a mod/x && git checkout -q -- src/a', files: [lock, src/a]"+cache+"}\n"+
			"checks: [{name: unit, run: grep -q good mod/x}]\nafter: [exit 1]\n")
		hash := repo.Commit("first")[:7]

		if err := os.WriteFile(flag, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		const (
			never = "not started, because files changed or could not be compared\n"
			text  = "after the `versions` commands, the clean copy was no longer as womm had made it, so womm ran nothing else in it:\n\"src/a\" has other content\nCorrect the `versions` command that does this. It may change neither the files that are tested nor `copy` files, and nothing by which git answers in the clean copy, such as its index, tags, branches or settings."
		)

		finish(t, womm(t, repo, "--no-mark")).assert(t, 4, "womm  main @ "+hash+"  (the base is none)\n\n"+
			"  versions command 1 started\n  versions command 1 ended: 0s\n\n"+
			"  ok   versions command 1   0s\n  -    setup                "+never+"  -    unit                 "+never+"  -    after command 1      "+never+
			"\nNothing ran after the `versions` commands, because files changed or could not be compared\n"+notMarked, "womm: "+text+"\n")

		if object := finish(t, womm(t, repo, "--no-mark", "--json")).object(t); object.ExitCode != 4 || object.Result != "could_not_run" || object.Error != text {
			t.Errorf("%+v, want %q", object, text)
		}

		if err := os.Remove(flag); err != nil {
			t.Fatal(err)
		}

		// This is what the commit is worth.
		if got := finish(t, womm(t, repo, "--no-mark")); got.code != 1 {
			t.Errorf("without the change: %+v", got)
		}
	}
}

// The other check would pass. Nothing runs, so there is nothing to keep.
func TestFilesThatMatchNothing(t *testing.T) {
	t.Parallel()

	const reason = "\n`files` of the check \"lint\" does not say what it depends on:\n" +
		"pattern 2, \"scr/**\": this matches no file, so it may be misspelt. Correct it, or remove it\n"

	repo := gittest.New(t)
	ran := filepath.Join(gittest.TempDir(t), "ran")
	repo.Write("src/a", "one\n")
	repo.Write("womm.yml", "version: 1\nbase: none\nversions: ['echo > \""+ran+"\"']\n"+
		"checks: [{name: unit, run: 'true'}, {name: lint, run: 'true', files: [src, 'scr/**']}]\n")

	hash := repo.Commit("first")
	inCommit := "womm: womm cannot use womm.yml in commit " + hash + ":" + reason +
		"Only committed files count, so commit a file that you have just added\nwomm reads it from the commit and not from your working files, so commit any correction.\n"

	for _, tt := range []struct {
		arguments []string
		want      string
	}{
		{[]string{"--no-mark"}, inCommit},
		{[]string{"--only", "unit", "--no-mark"}, inCommit},
		{[]string{"--wip"}, "womm: womm cannot use womm.yml as it is in your working files:" + reason + "With `--wip` nothing has to be committed.\n"},
	} {
		finish(t, womm(t, repo, tt.arguments...)).assert(t, 2, "", tt.want)

		object := finish(t, womm(t, repo, append(tt.arguments, "--json")...)).object(t)
		if object.ExitCode != 2 || !strings.Contains(object.Error, reason) {
			t.Errorf("%q: %+v, want %q", tt.arguments, object, reason)
		}
	}

	if _, err := os.Stat(ran); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a command ran: %v", err)
	}
}

func TestVersionsCommandWithoutSetup(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)

	for command, code := range map[string]int{"echo v1": 0, "echo v1 >> file": 4} {
		repo.Write("file", "committed\n")
		repo.Write("womm.yml", "version: 1\nbase: none\nversions: ["+command+"]\nchecks: [{name: unit, run: 'true'}]\n")
		repo.Commit("checks")

		if got := finish(t, womm(t, repo, "--no-mark")); got.code != code || strings.Contains(got.stdout, "unit started") != (code == 0) {
			t.Errorf("%s: %+v, want exit code %d", command, got, code)
		}
	}
}

// Setup asks git, and git answers with what a versions command left behind. No file of
// the commit is another one then. In each case the checks would pass, and a cache would
// let every later run pass, though the commit is worth a failure.
func TestVersionsCommandThatChangesWhatGitSays(t *testing.T) {
	t.Parallel()

	const (
		added  = "was added, and git can give other answers because of it"
		staged = `"src/a" is not in git's index as it is in the commit`
	)

	for name, tt := range map[string]struct {
		change, setup, want string
		kept                []string
	}{
		"index":            {"echo good > src/a; git add src/a; git show HEAD:src/a > src/a", "git show :src/a", staged, nil},
		"tag":              {"git tag good", "git describe --tags --always", `".git/refs/tags/good" ` + added, nil},
		"a file to add":    {": > good; git add -N good; rm good", "git ls-files", `"good" is not in git's index as it is in the commit`, nil},
		"a reference":      {"git update-ref refs/good HEAD", "git for-each-ref", `".git/refs/good" ` + added, nil},
		"a setting":        {"git config some.good good", "git config some.good || :", `".git/config" has other content`, nil},
		"a mark":           {"git update-index --assume-unchanged src/a", "git ls-files -v | sed s/^h/good/", `"src/a" is marked in git's index, so that git does not look at the file`, nil},
		"an ignored file":  {"echo good >> .git/info/exclude", "cat .git/info/exclude", `".git/info/exclude" has other content`, []string{"secret"}},
		"with a copy file": {"git tag good", "git tag", `".git/refs/tags/good" ` + added, []string{"secret"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			flag := filepath.Join(gittest.TempDir(t), "flag")
			script := filepath.Join(gittest.TempDir(t), "change")

			for path, content := range map[string]string{flag: "", script: tt.change + "\n"} {
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			repo.Write(".gitignore", "secret\n")
			repo.Write("secret", "hush\n")
			repo.Write("src/a", "bad\n")
			repo.Write("setup", "mkdir mod && { "+tt.setup+"; } > mod/x\n")
			repo.Write("womm.yml", "version: 1\nbase: none\ncopy: ["+strings.Join(tt.kept, ", ")+"]\n"+
				"versions: ['if test -f \""+flag+"\"; then . \""+script+"\"; fi']\n"+
				"setup: {run: sh setup, files: [setup, src/a], cache: [mod]}\n"+
				"checks: [{name: unit, run: grep -q good mod/x}]\n")
			repo.Commit("first")

			for _, arguments := range [][]string{{"--no-mark"}, {"--wip"}} {
				got := finish(t, womm(t, repo, append(arguments, "--json")...))
				if object := got.object(t); got.code != 4 || object.Result != "could_not_run" || len(object.Changes) != 0 ||
					!strings.Contains(object.Error, "\n"+tt.want+"\nCorrect the `versions` command") || !strings.Contains(got.stderr, "\n"+tt.want+"\n") {
					t.Errorf("%q: %+v, want %q", arguments, got, tt.want)
				}
			}

			if err := os.Remove(flag); err != nil {
				t.Fatal(err)
			}

			// Nothing was saved that lets this pass.
			if got := finish(t, womm(t, repo, "--no-mark")); got.code != 1 || !strings.Contains(got.stdout, "there is no setup cache for this setup yet") {
				t.Errorf("without the change: %+v", got)
			}
		})
	}
}

// A tool may ask git what it likes, also with copy files, which womm lists for git.
func TestVersionsCommandsThatOnlyAskGit(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write(".gitignore", "secret\n")
	repo.Write("secret", "hush\n")
	repo.Write("file", "one\n")
	repo.Write("womm.yml", "version: 1\nbase: none\ncopy: [secret]\n"+
		"versions: [git status, git describe --always, git rev-parse HEAD, git log -1, git diff, git ls-files -v, git gc --quiet]\n"+
		"setup: {run: mkdir mod, files: [file], cache: [mod]}\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Commit("first")

	for _, arguments := range [][]string{{"--no-mark"}, {"--wip"}} {
		if got := finish(t, womm(t, repo, arguments...)); got.code != 0 || got.stderr != "" {
			t.Errorf("%q: %+v", arguments, got)
		}

		repo.Write("file", "two\n")
	}
}

// The commands are real, so this shows that what they changed comes through.
func TestChangesInTheCopy(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("n", 150) + "/" + strings.Repeat("m", 150)

	repo := gittest.New(t)
	odd := []string{`"\xff" is missing`, "missing", "null", "/w=="}

	for _, name := range []string{"0 missing", "1 content", "2 program", "3 plain", "4 kind", "5 \"quoted\"\n", "and 3 more", long, "\xff"} {
		path := filepath.Join(repo.Dir(), name)

		err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("x"), 0o600))
		if name == "\xff" && errors.Is(err, syscall.EILSEQ) {
			// The disks of macOS take no such name.
			odd = nil

			continue
		} else if err != nil {
			t.Fatal(err)
		}
	}

	if err := errors.Join(os.Chmod(filepath.Join(repo.Dir(), "3 plain"), 0o700), os.Symlink("x", filepath.Join(repo.Dir(), "6 link"))); err != nil { //nolint:gosec // It has to be a program.
		t.Fatal(err)
	}

	repo.Write("script", `rm "0 missing" 5* and* nnn*/*
echo >> "1 content"
chmod +x "2 program"
chmod -x "3 plain"
rm "4 kind"; mkdir "4 kind"
ln -sfn elsewhere "6 link"
echo x > .git/HEAD
rm "$(printf '\377')"
`)
	repo.Write("script-odd", `rm "$(printf '\377')"
`)

	shown := strings.Repeat("n", 100) + "..." + strings.Repeat("m", 100)
	want := [][]string{
		{`".git/HEAD" no longer names the commit that womm tests, so a git command has moved it`, "other_commit", ".git/HEAD"},
		{`"0 missing" is missing`, "missing", "0 missing"},
		{`"1 content" has other content`, "other_content", "1 content"},
		{`"2 program" is now a program`, "executable", "2 program"},
		{`"3 plain" is no longer a program`, "not_executable", "3 plain"},
		{`"4 kind" is now a folder`, "other_kind", "4 kind"},
		{`"5 \"quoted\"\n" is missing`, "missing", "5 \"quoted\"\n"},
		{`"6 link" leads somewhere else`, "other_target", "6 link"},
		{`"and 3 more" is missing`, "missing", "and 3 more"},
		{`"` + shown + `" is missing`, "missing", long},
	}

	compare := func(config string, want [][]string, more int) {
		t.Helper()

		repo.Write("womm.yml", "version: 1\nbase: none\n"+config+"\n")
		repo.Commit("checks")

		var lines, words []string

		for _, each := range want {
			lines = append(lines, "\n  "+each[0])
			words = append(words, strings.Join(append(slices.Clip(each), "null")[:4], "|"))
		}

		if more > 0 {
			lines = append(lines, fmt.Sprintf("\n  and %d more", more))
		}

		if got := finish(t, womm(t, repo, "--no-mark")); got.code != 1 || !strings.Contains(got.stdout, "counts:"+strings.Join(lines, "")+"\n\n") {
			t.Errorf("%+v, want the lines %q", got, lines)
		}

		object := finish(t, womm(t, repo, "--no-mark", "--json")).object(t)

		var got []string

		for _, each := range object.Changes {
			path, bytes := "null", "null"
			if each.Path != nil {
				path = *each.Path
			}

			if each.Bytes != nil {
				bytes = *each.Bytes
			}

			got = append(got, strings.Join([]string{each.Text, each.Change, path, bytes}, "|"))
		}

		if !slices.Equal(got, words) || object.Omitted != more {
			t.Errorf("%q and %d more, want %q and %d", got, object.Omitted, words, more)
		}
	}

	more := 0
	if odd != nil {
		more = 1
	}

	compare("checks: [{name: unit, run: sh script}]", want, more)

	if odd != nil {
		compare(`checks: [{name: unit, run: sh script-odd}]`, [][]string{odd}, 0)
	}

	compare(`checks: [{name: unit, run: 'mv "$WOMM_ROOT" "$WOMM_ROOT.moved"'}]`, [][]string{{"the clean copy itself was removed or replaced", "removed_or_replaced", "null"}}, 0)
}

// The pointer is too long for the look at the commit, and Git LFS would replace it,
// as this filter does.
func TestPointerThatGitLFSCouldReplace(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write(".gitattributes", "*.bin filter=lfs\n")
	repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Write("a.bin", "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("1", 64)+"\nsize 5\n"+strings.Repeat(" ", 5000))
	repo.Commit("start")
	repo.Git("config", "filter.lfs.smudge", "echo real content")

	got := finish(t, womm(t, repo, "--no-mark"))
	if got.code != 4 || strings.Contains(got.stdout, "unit") || !strings.Contains(got.stderr, "\nGit LFS files (1):\n  \"a.bin\"\n") {
		t.Errorf("%+v, want exit code 4 and the pointer", got)
	}
}

// The program script gives womm a real terminal, which does not know its size.
func TestRunOnATerminal(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Commit("checks")

	file := filepath.Join(t.TempDir(), "stdout")

	drawing := regexp.MustCompile(` {2}unit {3}\w+\r\n\r\x1b\[1A\x1b\[J`)

	// One after the other, because they share a working folder.
	for _, test := range []struct {
		command string
		live    bool
	}{
		{"TERM=xterm '" + program + "' --no-mark", true},
		{"TERM=dumb '" + program + "' --no-mark", false},
		{"TERM=xterm '" + program + "' --no-mark --json", false},
		// Standard error is still the terminal, but it is not what the lines would go to.
		{"TERM=xterm '" + program + "' --no-mark >'" + file + "'; code=$?; cat '" + file + "'; exit $code", false},
	} {
		output, err := onATerminal(t, repo, test.command)
		started, drawn := strings.Contains(output, "  unit started\r\n"), drawing.MatchString(output)

		if err != nil || started == test.live || drawn != test.live || strings.Contains(output, "\x1b") != test.live {
			t.Errorf("%s: %v, with the output %q", test.command, err, output)
		}
	}
}

// As after "womm --no-mark &" in a shell, which goes on printing.
func TestRunInTheBackground(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}]\n")
	repo.Commit("checks")

	// One after the other, because they share a working folder.
	for _, job := range []terminaltest.Job{terminaltest.Front, terminaltest.Background} {
		cmd := womm(t, repo, "--no-mark")
		cmd.Env = append(cmd.Env, "TERM=xterm")

		output, live := terminaltest.Run(t, cmd, job), job == terminaltest.Front
		if strings.Contains(output, "\x1b") != live || strings.Contains(output, "  unit started\r\n") == live || !strings.Contains(output, "LGTM") || cmd.ProcessState.ExitCode() != 0 {
			t.Errorf("%s: %s, with the output %q", job, cmd.ProcessState, output)
		}
	}
}

// womm itself has no colours, and what a check prints brings none in either.
func TestMarksAndColours(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}, {name: lint, run: \"printf '\\\\033[31mred\\\\n'; exit 3\"}, {name: review, run: 'false', advisory: true}]\n")
	repo.Commit("checks")

	const symbols, words = "  ✓ unit     0s\r\n  ✗ lint     0s, exit 3\r\n  ~ review   ", "  ok   unit     0s\r\n  FAIL lint     0s, exit 3\r\n  note review   "

	// A colour, unlike the sequences that move the cursor.
	colour := regexp.MustCompile(`\x1b\[[0-9;:]*m`)

	// One after the other, because they share a working folder.
	for _, test := range []struct{ environ, want string }{
		{"LC_ALL=C.UTF-8", symbols},
		{"LC_ALL=C", words},
		{"LC_ALL=C.UTF-8 NO_COLOR=1", symbols},
		{"LC_ALL=C.UTF-8 CLICOLOR_FORCE=1 COLORTERM=truecolor", symbols},
	} {
		output, err := onATerminal(t, repo, "TERM=xterm-256color "+test.environ+" '"+program+"' --no-mark")
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
			t.Errorf("%s: %v, want exit code 1", test.environ, err)
		}

		output = durations.ReplaceAllString(output, "0s")
		if !strings.Contains(output, test.want) || !strings.Contains(output, "  red\r\n") || colour.MatchString(output) {
			t.Errorf("%s: the output is %q", test.environ, output)
		}
	}
}
