package run_test

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/pattern"
	"github.com/AdamAkhlaq/womm/internal/run"
)

// In printedConfig only tip uses git, so another commit alone changes no other check.
// The checks stand before those that they need.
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
after: ["true"]
checks:
  - {name: last, run: "true", files: [docs], needs: [lint]}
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

func printedRepo(t *testing.T) *gittest.Repo {
	t.Helper()

	repo := gittest.New(t)
	repo.Write(".gitignore", "a.env\n")
	repo.Write("womm.yml", printedConfig)

	for _, name := range []string{"lock", "src/a", "docs/a", "other"} {
		repo.Write(name, "one\n")
	}

	repo.Commit("first")

	return repo
}

func (p *printed) edit(t *testing.T, old, replacement string) {
	t.Helper()

	path := filepath.Join(p.repo.Dir(), "womm.yml")

	content, err := os.ReadFile(path) //nolint:gosec // The path is in the test's own folder.
	if err != nil || !strings.Contains(string(content), old) {
		t.Fatalf("womm.yml does not have %q: %v", old, err)
	}

	p.repo.Write("womm.yml", strings.Replace(string(content), old, replacement, 1))
}

// prints runs the project, and returns the fingerprint of each check and why the others
// have none. The run passes in any case and warns of nothing.
func (p *printed) prints(t *testing.T) (made map[string]fingerprint.Check, none map[string]error) {
	t.Helper()

	p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen, "REGION="+p.region, "OTHER="+p.other)

	subject := p.choose(t)
	defer func() { _ = subject.Release() }()

	outcome := p.test(t, t.Context(), subject, &run.TestOptions{}, 0)
	assertWarnings(t, outcome)

	made, none = map[string]fingerprint.Check{}, map[string]error{}

	for name := range outcome.Record.Fingerprints {
		each := outcome.Record.Fingerprints[name]
		if check, err := each.Get(); err != nil {
			none[name] = err
		} else {
			made[name] = check
		}
	}

	return made, none
}

func (p *printed) mustPrint(t *testing.T) map[string]fingerprint.Check {
	t.Helper()

	made, none := p.prints(t)
	if len(none) > 0 || len(made) == 0 {
		t.Fatalf("%d fingerprints, and none for %v", len(made), none)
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

// Each thing is changed alone.
func TestFingerprintsOfChecks(t *testing.T) {
	t.Parallel()

	put := func(path string) func(*testing.T, *printed) {
		return func(_ *testing.T, p *printed) { p.repo.Write(path, "two\n") }
	}
	edit := func(old, replacement string) func(*testing.T, *printed) {
		return func(t *testing.T, p *printed) { t.Helper(); p.edit(t, old, replacement) }
	}

	for name, test := range map[string]struct {
		change func(*testing.T, *printed)
		// want has the checks whose fingerprints change, besides tip if there is a commit.
		want   string
		commit bool
	}{
		"nothing":            {change: func(*testing.T, *printed) {}},
		"another commit":     {change: func(*testing.T, *printed) {}, commit: true},
		"a file in files":    {change: put("src/a"), want: "last lint whole", commit: true},
		"another file there": {change: put("docs/b"), want: "free last tip whole", commit: true},
		"a file outside":     {change: put("other"), want: "whole", commit: true},
		"another womm.yml":   {change: put("docs/womm.yml"), want: "free last tip whole", commit: true},
		"setup.files":        {change: put("lock"), want: everyCheck, commit: true},
		"run":                {change: edit(`lint, run: "true"`, `lint, run: ":"`), want: "last lint", commit: true},
		"dir":                {change: edit("dir: src", "dir: docs"), want: "last lint", commit: true},
		"timeout":            {change: edit("timeout: 5m", "timeout: 6m"), want: "free", commit: true},
		"files":              {change: edit("[docs], timeout", "[docs, src], timeout"), want: "free", commit: true},
		"a need":             {change: edit("[docs], timeout", "[docs], needs: [whole], timeout"), want: "free", commit: true},
		"uses_git":           {change: edit("[docs], timeout", "[docs], uses_git: true, timeout"), want: "free", commit: true},
		"setup.run":          {change: edit(`run: "true"`, `run: ":"`), want: everyCheck, commit: true},
		"before":             {change: edit(`before: ["true"]`, `before: ["true", "true"]`), want: everyCheck, commit: true},
		"after":              {change: edit(`after: ["true"]`, `after: [":"]`), want: everyCheck, commit: true},
		"a port":             {change: edit("ports: [web]", "ports: [api]"), want: everyCheck, commit: true},
		"env.set":            {change: edit("MODE: fast", "MODE: slow"), want: everyCheck, commit: true},
		"env.inherit":        {change: func(_ *testing.T, p *printed) { p.region = "us" }, want: everyCheck},
		"a copy file":        {change: put("a.env"), want: everyCheck},
		"a versions output": {want: everyCheck, change: func(t *testing.T, p *printed) {
			t.Helper()

			if err := os.WriteFile(filepath.Join(p.seen, "version"), []byte("2"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		// The commit is the same, and what the disk holds for it is not.
		"other line endings": {want: "last lint whole", change: func(_ *testing.T, p *printed) {
			p.repo.Write(".git/info/attributes", "src/a text eol=crlf\n")
		}},

		"advisory":              {change: edit(", advisory: true", ""), commit: true},
		"a comment":             {change: edit("version: 1\n", "version: 1 # one\n"), commit: true},
		"max_age":               {change: edit("timeout: 5m", "timeout: 5m, max_age: 1h"), commit: true},
		"env.inherit_untracked": {change: func(_ *testing.T, p *printed) { p.other = "2" }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newPrinted(t, printedRepo(t))
			before := p.mustPrint(t)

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
}

// The name of a check is for people.
func TestFingerprintOfARenamedCheck(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedRepo(t))
	before := p.mustPrint(t)

	p.edit(t, "name: free", "name: liberty")
	p.repo.Commit("rename")

	if after := p.mustPrint(t); after["liberty"] != before["free"] || after["liberty"] == before["lint"] {
		t.Errorf("the fingerprint is %v, want %v", after["liberty"], before["free"])
	}
}

// The same content has the same fingerprints wherever it is, and tip those of the
// commit that WOMM_COMMIT names.
func TestFingerprintsOfEachSnapshot(t *testing.T) {
	t.Parallel()

	repo := printedRepo(t)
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

// Without setup.files, setup counts as if it read every file.
func TestFingerprintsWithoutSetupFiles(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedRepo(t))
	p.edit(t, "  files: [lock]\n", "")
	p.repo.Commit("no files")

	before := p.mustPrint(t)

	p.repo.Write("other", "two\n")
	p.repo.Commit("a file that no check lists")

	if got := changed(before, p.mustPrint(t)); got != everyCheck {
		t.Errorf("%q have other fingerprints, want all", got)
	}

	p.edit(t, "  run: \"true\"\n", "  run: \"true\"\n  files: [\"**\"]\n")
	p.repo.Commit("every file")

	every := p.mustPrint(t)

	p.edit(t, "setup:\n  run: \"true\"\n  files: [\"**\"]\n", "")
	p.repo.Commit("no setup")

	// Its hash is that of no setup, which is not that of one without files.
	if got := changed(every, p.mustPrint(t)); got != everyCheck {
		t.Errorf("%q have other fingerprints without a setup, want all", got)
	}
}

// The run is as without fingerprints.
func TestChecksWithoutFingerprints(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		old, replacement string
		// none has the checks without one, and texts what each reason says.
		none  string
		texts map[string]string
	}{
		"setup.files only excludes": {
			"files: [lock]", `files: ["!lock"]`, everyCheck, map[string]string{"free": "`setup.files` does not say what setup depends on"},
		},
		"files with a typo": {
			"files: [src]", "files: [src, scr]", "last lint",
			map[string]string{"lint": "`files` of the check \"lint\" does not say what it depends on", "last": `the check "lint", which it needs, has no fingerprint: `},
		},
	} {
		p := newPrinted(t, printedRepo(t))
		p.edit(t, test.old, test.replacement)
		p.repo.Commit(name)

		made, none := p.prints(t)
		if got := strings.Join(slices.Sorted(maps.Keys(none)), " "); got != test.none || len(made)+len(none) != 5 {
			t.Errorf("%s: %q have no fingerprint, want %q", name, got, test.none)
		}

		for check, text := range test.texts {
			err := none[check]
			if _, chosen := errors.AsType[*pattern.SelectError](err); !chosen || !strings.Contains(err.Error(), text) {
				t.Errorf("%s: %s has none because %v, want %q", name, check, err, text)
			}
		}
	}
}

// With a setup, its fingerprint covers all of these for the checks too.
func TestFingerprintsWithoutASetup(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedRepo(t))
	p.edit(t, "setup:\n  run: \"true\"\n  files: [lock]\n", "")
	p.repo.Commit("no setup")

	before := p.mustPrint(t)

	for _, change := range []struct {
		name string
		make func() error
	}{
		{"a copy file", func() error { p.repo.Write("a.env", "two\n"); return nil }},
		{"env.inherit", func() error { p.region = "us"; return nil }},
		{"env.set", func() error { p.edit(t, "MODE: fast", "MODE: slow"); p.repo.Commit("env.set"); return nil }},
		{"a versions output", func() error { return os.WriteFile(filepath.Join(p.seen, "version"), []byte("2"), 0o600) }},
	} {
		if err := change.make(); err != nil {
			t.Fatal(err)
		}

		after := p.mustPrint(t)
		if got := changed(before, after); got != everyCheck {
			t.Errorf("%s: %q have other fingerprints, want all", change.name, got)
		}

		before = after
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

			p := newPrinted(t, printedRepo(t))
			p.repo.Write(".gitignore", "a.env\nignored\n")
			p.repo.Write("womm.yml", "version: 1\nenv: {inherit: [SEEN]}\nversions: ['"+test.versions+"']\n"+
				"checks: [{name: a, files: [src], run: 'test ! -e \""+file+"\" || grep -q 1 \""+file+"\"'}]\n")
			p.repo.Commit(name)
			p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen)

			for content, code := range map[string]int{"1": 0, "2": 1} {
				if test.left == "" {
					code = 0
				}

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
