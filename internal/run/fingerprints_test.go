package run_test

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/run"
)

// In printedConfig only tip uses git, so another commit alone changes no other check.
// The checks stand before those that they need. Each setting that counts has a value, and
// not that of another.
const printedConfig = `version: 1
copy: [a.env]
ports: [web]
env:
  set: {MODE: fast}
  inherit: [SEEN, REGION]
  inherit_untracked: [OTHER]
versions: [cat "$SEEN/version"]
setup:
  run: "true"
  files: [lock]
before: ["true"]
after: [":"]
checks:
  - {name: last, run: "true", files: [docs, src], needs: [lint]}
  - {name: lint, run: "true", files: [src], dir: src}
  - {name: whole, run: "true"}
  - {name: tip, run: "true", files: [docs], uses_git: true}
  - {name: free, run: "true", files: [docs], timeout: 5m, advisory: true}
`

const everyCheck = "free last lint tip whole"

// printed is a project whose checks do nothing.
type printed struct {
	*commands
	// region is a variable that counts, and other one that does not.
	region, other string
}

func newPrinted(t *testing.T, repo *gittest.Repo) *printed {
	t.Helper()

	repo.Write("a.env", secret)

	seen := gittest.TempDir(t)
	if err := os.WriteFile(filepath.Join(seen, "version"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}

	return &printed{region: "eu", other: "1", commands: &commands{seen: seen, project: &project{repo: repo, options: run.Options{
		Dir: repo.Dir(), CacheDir: gittest.TempDir(t), Version: development, Base: new("none"),
	}}}}
}

var printedProject = template{name: "printed", files: map[string]string{
	".gitignore": "a.env\n", "womm.yml": printedConfig, "lock": "one\n", "src/a": "one\n", "docs/a": "one\n", "other": "one\n",
}}

func (p *printed) edit(t *testing.T, old, replacement string) {
	t.Helper()

	path := filepath.Join(p.repo.Dir(), "womm.yml")

	content, err := os.ReadFile(path) //nolint:gosec // The path is in the test's own folder.
	if err != nil || !strings.Contains(string(content), old) {
		t.Fatalf("womm.yml does not have %q: %v", old, err)
	}

	p.repo.Write("womm.yml", strings.Replace(string(content), old, replacement, 1))
}

// mustPrint runs the project, and returns the fingerprint of each check. The run passes
// and warns of nothing.
func (p *printed) mustPrint(t *testing.T) map[string]fingerprint.Check {
	t.Helper()

	p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen, "REGION="+p.region, "OTHER="+p.other)

	subject := p.choose(t)
	defer func() { _ = subject.Release() }()

	outcome := p.test(t, t.Context(), subject, &run.TestOptions{}, 0)
	assertWarnings(t, outcome)

	return mustGet(t, outcome.Record.Fingerprints)
}

func mustGet(t *testing.T, found map[string]engine.CheckFingerprint) map[string]fingerprint.Check {
	t.Helper()

	made := map[string]fingerprint.Check{}

	for name := range found {
		each := found[name]

		check, err := each.Get()
		if err != nil {
			t.Errorf("%s has no fingerprint: %v", name, err)
		}

		made[name] = check
	}

	if len(made) == 0 {
		t.Fatal("no check has a fingerprint")
	}

	return made
}

// changed has the names of the checks whose fingerprints differ.
func changed(before, after map[string]fingerprint.Check) string {
	names := []string{}

	for _, name := range slices.Sorted(maps.Keys(before)) {
		if before[name].Fingerprint != after[name].Fingerprint {
			names = append(names, name)
		}
	}

	return strings.Join(names, " ")
}

// Each thing is changed alone, and goes through a whole run. The settings of womm.yml all go
// the same way from there, and are in TestFingerprintsOfTheSettings.
func TestFingerprintsOfChecks(t *testing.T) { //nolint:tparallel // The last change is for after the others.
	t.Parallel()

	put := func(path string) func(*testing.T, *printed) {
		return func(_ *testing.T, p *printed) { p.repo.Write(path, "two\n") }
	}

	// A copy elsewhere has the same fingerprints, as TestFingerprintsOfEachSnapshot shows.
	// The folder that SEEN names counts, so they share it.
	first := newPrinted(t, printedProject.copy(t))
	before := first.mustPrint(t)

	// The tests that change one setting without a run show nothing about a run unless this holds.
	if got := changed(before, mustGet(t, first.source(t).Fingerprints(t))); got != "tip" {
		t.Errorf("a run makes other fingerprints of %q, want of tip alone, because its commit is another", got)
	}

	t.Run("changed", func(t *testing.T) {
		for name, test := range map[string]struct {
			change func(*testing.T, *printed)
			// want has the checks whose fingerprints change, besides tip if there is a commit.
			want   string
			commit bool
		}{
			"nothing that counts": {change: func(_ *testing.T, p *printed) { p.other = "2" }},
			"another commit": {commit: true, change: func(t *testing.T, p *printed) {
				t.Helper()
				p.edit(t, "version: 1\n", "version: 1 # one\n")
			}},
			"a file in files":    {change: put("src/a"), want: "last lint whole", commit: true},
			"another file there": {change: put("docs/b"), want: "free last tip whole", commit: true},
			"a file outside":     {change: put("other"), want: "whole", commit: true},
			"another womm.yml":   {change: put("docs/womm.yml"), want: "free last tip whole", commit: true},
			"setup.files":        {change: put("lock"), want: everyCheck, commit: true},
			"a setting": {want: "last lint", commit: true, change: func(t *testing.T, p *printed) {
				t.Helper()
				p.edit(t, `lint, run: "true"`, `lint, run: ":"`)
			}},
			"env.inherit": {change: func(_ *testing.T, p *printed) { p.region = "us" }, want: everyCheck},
			"a copy file": {change: put("a.env"), want: everyCheck},
			// The commit is the same, and what the disk holds for it is not.
			"other line endings": {want: "last lint whole", change: func(_ *testing.T, p *printed) {
				p.repo.Write(".git/info/attributes", "src/a text eol=crlf\n")
			}},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				p := newPrinted(t, printedProject.copy(t))
				p.seen = first.seen
				test.change(t, p)

				want := test.want
				if test.commit {
					p.repo.Commit(name)

					if !strings.Contains(want, "tip") {
						want = strings.TrimSpace(strings.Join(slices.Sorted(strings.FieldsSeq(want+" tip")), " "))
					}
				}

				if got := changed(before, p.mustPrint(t)); got != want {
					t.Errorf("%q have other fingerprints, want %q", got, want)
				}
			})
		}
	})

	// The others have all read this file by now.
	if err := os.WriteFile(filepath.Join(first.seen, "version"), []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := changed(before, first.mustPrint(t)); got != everyCheck {
		t.Errorf("with another versions output %q have other fingerprints, want all", got)
	}
}

const (
	setupLines = "setup:\n  run: \"true\"\n  files: [lock]\n"
	anySetup   = "setup:\n  run: \"true\"\n"
	everySetup = "setup:\n  run: \"true\"\n  files: [\"**\"]\n"
)

// source is the project with one change to womm.yml, or none for two empty texts.
func source(t *testing.T, old, replacement string) *run.Source {
	t.Helper()

	if !strings.Contains(printedConfig, old) {
		t.Fatalf("womm.yml does not have %q", old)
	}

	return &run.Source{
		Config: strings.Replace(printedConfig, old, replacement, 1), Files: map[string]string{"womm.yml": "0", "lock": "1", "src/a": "1", "docs/a": "1", "other": "1"},
		Copied: "1", Output: "1", Environ: []string{"SEEN=/seen", "REGION=eu"},
	}
}

// source is what a run of the project has, but for the commit.
func (p *printed) source(t *testing.T) *run.Source {
	t.Helper()

	made := source(t, "", "")
	made.Copied, made.Output = secret, fmt.Sprintf("%x", sha256.Sum256([]byte("1")))
	made.Environ = []string{"SEEN=" + p.seen, "REGION=" + p.region}

	for line := range strings.Lines(p.repo.Git("ls-tree", "-r", "--format=%(objectname) %(path)", "HEAD")) {
		hash, path, _ := strings.Cut(strings.TrimSpace(line), " ")
		made.Files[path] = hash
	}

	return made
}

// Each setting is changed alone, with the same commit and the same files. That a run makes the
// same of them is in TestFingerprintsOfChecks.
func TestFingerprintsOfTheSettings(t *testing.T) {
	t.Parallel()

	before := mustGet(t, source(t, "", "").Fingerprints(t))

	for name, test := range map[string]struct{ old, replacement, want string }{
		"run":             {`lint, run: "true"`, `lint, run: ":"`, "last lint"},
		"dir":             {"dir: src", "dir: docs", "last lint"},
		"timeout":         {"timeout: 5m", "timeout: 6m", "free"},
		"files":           {"[docs], timeout", "[docs, src], timeout", "free"},
		"a need":          {"[docs], timeout", "[docs], needs: [whole], timeout", "free"},
		"uses_git":        {"[docs], timeout", "[docs], uses_git: true, timeout", "free"},
		"setup.run":       {"setup:\n  run: \"true\"", "setup:\n  run: \":\"", everyCheck},
		"before":          {`before: ["true"]`, `before: ["true", "true"]`, everyCheck},
		"after":           {`after: [":"]`, `after: ["true"]`, everyCheck},
		"an exclusion":    {"files: [src]", `files: [src, "!scr"]`, ""},
		"a port":          {"ports: [web]", "ports: [api]", everyCheck},
		"env.set":         {"MODE: fast", "MODE: slow", everyCheck},
		"no setup.files":  {setupLines, anySetup, everyCheck},
		"advisory":        {", advisory: true", "", ""},
		"a comment":       {"version: 1\n", "version: 1 # one\n", ""},
		"max_age":         {"timeout: 5m", "timeout: 5m, max_age: 1h", ""},
		"untracked names": {"[OTHER]", "[OTHER, MORE]", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := changed(before, mustGet(t, source(t, test.old, test.replacement).Fingerprints(t))); got != test.want {
				t.Errorf("%q have other fingerprints, want %q", got, test.want)
			}
		})
	}
}

// Every check that is needed counts, wherever it stands in the list.
func TestFingerprintOfTwoNeeds(t *testing.T) {
	t.Parallel()

	for _, needs := range []string{"[lint, whole]", "[whole, lint]"} {
		before := source(t, "[docs], timeout", "[docs], needs: "+needs+", timeout")
		after := *before
		after.Config = strings.Replace(before.Config, `lint, run: "true"`, `lint, run: ":"`, 1)

		if got := changed(mustGet(t, before.Fingerprints(t)), mustGet(t, after.Fingerprints(t))); got != "free last lint" {
			t.Errorf("with the needs %s %q have other fingerprints", needs, got)
		}
	}
}

// The name of a check is for people.
func TestFingerprintOfARenamedCheck(t *testing.T) {
	t.Parallel()

	before := mustGet(t, source(t, "", "").Fingerprints(t))

	after := mustGet(t, source(t, "name: free", "name: liberty").Fingerprints(t))
	if after["liberty"] != before["free"] || after["liberty"] == before["lint"] {
		t.Errorf("the fingerprint is %v, want %v", after["liberty"], before["free"])
	}
}

// The same content has the same fingerprints wherever it is, and tip those of the
// commit that WOMM_COMMIT names.
func TestFingerprintsOfEachSnapshot(t *testing.T) {
	t.Parallel()

	repo := printedProject.copy(t)
	p := newPrinted(t, repo)
	first := p.mustPrint(t)

	worktree := *p
	worktree.commands = newPrinted(t, repo.AddWorktree("other")).commands
	worktree.seen = p.seen

	if got := changed(first, worktree.mustPrint(t)); got != "" {
		t.Errorf("in another worktree %q have other fingerprints", got)
	}

	// The working files, and then a commit of them.
	repo.Write("src/a", "two\n")

	p.options.WorkInProgress, p.options.Base = true, nil
	edited := p.mustPrint(t)
	p.options.WorkInProgress, p.options.Base = false, new("none")

	repo.Commit("the working files")

	committed := p.mustPrint(t)
	if got := changed(first, edited); got != "last lint tip whole" {
		t.Errorf("with --wip %q have other fingerprints", got)
	}

	if got := changed(edited, committed); got != "tip" {
		t.Errorf("after the commit %q have other fingerprints than with --wip", got)
	}

	// The base has one more file, which only its merge brings here.
	origin := repo.Clone()
	origin.Write("docs/b", "one\n")
	origin.Commit("on the base")
	repo.Git("remote", "add", "origin", "file://"+origin.Dir())
	repo.Git("checkout", "--quiet", "-b", "feature")
	repo.Write("other", "two\n")
	repo.Commit("on the branch")

	alone := p.mustPrint(t)
	p.options.Base = new("main")

	if got := changed(alone, p.mustPrint(t)); got != "free last tip whole" {
		t.Errorf("after the merge %q have other fingerprints", got)
	}
}

// The commit is the same each time, and only tip can look at its history.
func TestFingerprintsInAShallowClone(t *testing.T) {
	t.Parallel()

	origin := printedProject.copy(t)
	origin.Write("womm.yml", strings.Replace(printedConfig, `tip, run: "true"`, `tip, run: 'git rev-list --count HEAD > "$SEEN/count"'`, 1))
	origin.Commit("second")
	origin.Git("commit", "--quiet", "--allow-empty", "--message=third")

	p := newPrinted(t, origin.Clone("--depth=1"))
	seen := map[string]map[string]fingerprint.Check{}

	for _, step := range []struct {
		fetch []string
		// commits is how many tip sees.
		commits string
	}{
		{commits: "1"},
		{[]string{"--deepen=1"}, "2"},
		{[]string{"--unshallow"}, "3"},
		{[]string{"--depth=1"}, "1"},
	} {
		if step.fetch != nil {
			p.repo.Git(append([]string{"fetch", "--quiet"}, step.fetch...)...)
		}

		now := p.mustPrint(t)

		count, err := os.ReadFile(filepath.Join(p.seen, "count"))
		if err != nil || strings.TrimSpace(string(count)) != step.commits {
			t.Fatalf("after fetch %q tip sees %q commits, want %s: %v", step.fetch, count, step.commits, err)
		}

		for commits, before := range seen {
			want := "tip"
			if commits == step.commits {
				want = ""
			}

			if got := changed(before, now); got != want {
				t.Errorf("with %s commits and not %s %q have other fingerprints, want %q", step.commits, commits, got, want)
			}
		}

		seen[step.commits] = now
	}

	// An empty list hides nothing, and git still says that the clone is shallow.
	p.repo.Write(".git/shallow", "")

	if got := changed(seen["3"], p.mustPrint(t)); got != "tip" {
		t.Errorf("with an empty list %q have other fingerprints, want tip", got)
	}
}

// Without setup.files, setup counts as if it read every file.
func TestFingerprintsWithoutSetupFiles(t *testing.T) {
	t.Parallel()

	before := mustGet(t, source(t, setupLines, anySetup).Fingerprints(t))

	other := source(t, setupLines, anySetup)
	other.Files["other"] = "2"

	if got := changed(before, mustGet(t, other.Fingerprints(t))); got != everyCheck {
		t.Errorf("%q have other fingerprints, want all", got)
	}

	every := mustGet(t, source(t, setupLines, everySetup).Fingerprints(t))

	// Its hash is that of no setup, which is not that of one without files.
	if got := changed(every, mustGet(t, source(t, setupLines, "").Fingerprints(t))); got != everyCheck {
		t.Errorf("%q have other fingerprints without a setup, want all", got)
	}
}

// A list that does not fit what is tested is found out before anything runs, whichever
// checks are to run.
func TestFilesThatMatchNothing(t *testing.T) {
	t.Parallel()

	const (
		typo      = "pattern 2, \"scr\": this matches no file, so it may be misspelt. Correct it, or remove it\n"
		lint      = "`files` of the check \"lint\" does not say what it depends on:\n" + typo
		free      = "`files` of the check \"free\" does not say what it depends on:\n" + typo
		committed = "Only committed files count, so commit a file that you have just added\n"
	)

	misspell := func(t *testing.T, p *printed) { t.Helper(); p.edit(t, "files: [src]", "files: [src, scr]") }

	for name, test := range map[string]struct {
		change func(*testing.T, *printed)
		only   []string
		// want is in the error, with and without a commit. Without it Choose takes the file.
		want string
	}{
		"a typo":                       {change: misspell, want: lint},
		"a check that is not selected": {change: misspell, only: []string{"free"}, want: lint},
		"two checks": {want: lint + free, change: func(t *testing.T, p *printed) {
			t.Helper()
			misspell(t, p)
			p.edit(t, "[docs], timeout", "[docs, scr], timeout")
		}},
		"everything is excluded": {want: "of the check \"lint\" does not say what it depends on:\nthe \"!\" patterns exclude every file", change: func(t *testing.T, p *printed) {
			t.Helper()
			p.edit(t, "files: [src]", `files: [src, "!src/a"]`)
		}},
		"setup.files": {want: "`setup.files` does not say what setup depends on:\n" + typo, change: func(t *testing.T, p *printed) {
			t.Helper()
			p.edit(t, "files: [lock]", "files: [lock, scr]")
		}},
		"an exclusion that matches nothing": {change: func(t *testing.T, p *printed) {
			t.Helper()
			p.edit(t, "files: [src]", `files: [src, "!scr"]`)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newPrinted(t, printedProject.copy(t))
			p.options.Only = test.only
			test.change(t, p)

			for _, wip := range []bool{true, false} {
				want := test.want
				p.options.WorkInProgress, p.options.Base = wip, nil

				if !wip {
					p.options.Base = new("none")
					p.repo.Commit(name)

					want += committed
				}

				p.options.Environ = p.repo.Environ()

				if test.want == "" {
					if err := p.choose(t).Release(); err != nil {
						t.Error(err)
					}

					continue
				}

				_, err := run.Choose(t.Context(), &p.options)
				if !isA[*run.ConfigError](err) || run.ExitCode(err) != 2 || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), committed) == wip {
					t.Errorf("Choose = %v, with --wip: %t, want %q", err, wip, want)
				}

				p.assertLockFree(t)
			}
		})
	}
}

// What counts is what the run tests, which is the merge.
func TestFilesThatOnlyOneSideHas(t *testing.T) {
	t.Parallel()

	repo := printedProject.copy(t)
	p := newPrinted(t, repo)

	origin := repo.Clone()
	origin.Write("scr/b", "one\n")
	origin.Git("rm", "--quiet", "-r", "docs")
	origin.Commit("on the base")

	repo.Git("remote", "add", "origin", "file://"+origin.Dir())
	repo.Git("checkout", "--quiet", "-b", "feature")
	p.edit(t, "files: [src]", "files: [src, scr]")
	repo.Commit("on the branch")

	p.options.Environ = repo.Environ()

	for base, want := range map[string][]string{"none": {`"scr"`}, "main": {`"docs"`, "after merging"}} {
		p.options.Base = &base

		_, err := run.Choose(t.Context(), &p.options)
		for _, text := range want {
			if run.ExitCode(err) != 2 || !strings.Contains(err.Error(), text) {
				t.Errorf("with the base %s: %v, want %q", base, err, text)
			}
		}

		if both := []string{`"scr"`, `"docs"`}; strings.Contains(err.Error(), both[0]) == strings.Contains(err.Error(), both[1]) {
			t.Errorf("with the base %s: %v, want one of %q", base, err, both)
		}
	}
}

// With a setup, its fingerprint covers all of these for the checks too.
func TestFingerprintsWithoutASetup(t *testing.T) {
	t.Parallel()

	before := mustGet(t, source(t, setupLines, "").Fingerprints(t))

	for name, change := range map[string]func(*run.Source){
		"a copy file":       func(s *run.Source) { s.Copied = "2" },
		"env.inherit":       func(s *run.Source) { s.Environ[1] = "REGION=us" },
		"env.set":           func(s *run.Source) { s.Config = strings.Replace(s.Config, "MODE: fast", "MODE: slow", 1) },
		"a versions output": func(s *run.Source) { s.Output = "2" },
	} {
		after := source(t, setupLines, "")
		change(after)

		if got := changed(before, mustGet(t, after.Fingerprints(t))); got != everyCheck {
			t.Errorf("%s: %q have other fingerprints, want all", name, got)
		}
	}
}

// The check goes by a file that no fingerprint covers.
func TestVersionsCommandThatLeavesAFile(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		versions, left string
	}{
		"a file":             {`cp "$SEEN/version" tool.cfg; echo v1`, `"tool.cfg"`},
		"a file git ignores": {`cp "$SEEN/version" ignored; echo v1`, `"ignored"`},
		"nothing":            {`cp "$SEEN/version" tool.cfg; rm tool.cfg; echo v1`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file := strings.Trim(test.left, `"`)

			p := newPrinted(t, printedProject.copy(t))
			p.repo.Write(".gitignore", "a.env\nignored\n")
			p.repo.Write("womm.yml", "version: 1\nenv: {inherit: [SEEN]}\nversions: ['"+test.versions+"']\n"+
				"checks: [{name: a, files: [src], run: 'test ! -e \""+file+"\" || grep -q 1 \""+file+"\"'}]\n")
			p.repo.Commit(name)
			p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen)

			codes := map[string]int{"1": 0, "2": 1}
			if test.left == "" {
				codes = map[string]int{"2": 0}
			}

			for content, code := range codes {
				if err := os.WriteFile(filepath.Join(p.seen, "version"), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}

				subject := p.choose(t)
				outcome := p.test(t, t.Context(), subject, &run.TestOptions{}, code)

				if err := subject.Release(); err != nil {
					t.Error(err)
				}

				each := outcome.Record.Fingerprints["a"]
				if _, err := each.Get(); (err == nil) != (test.left == "") || !strings.Contains(fmt.Sprint(err), test.left) {
					t.Errorf("with %s: the fingerprint has the error %v, want one with %q", content, err, test.left)
				}
			}
		})
	}
}
