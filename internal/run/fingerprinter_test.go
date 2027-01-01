package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// someFingerprinter has two checks. The first needs the second, which alone depends on
// a.lock.
func someFingerprinter(t *testing.T) *fingerprinter {
	t.Helper()

	settings := &config.Config{Versions: []string{"node --version"}, Checks: []config.Check{
		{Name: "a", Run: "true", Files: []string{"bin"}, Needs: []string{"b"}, Timeout: 1},
		{Name: "b", Run: "true", Files: []string{"a.lock"}, Timeout: 1},
		{Name: "c", Run: "true", Files: []string{"bin"}, Timeout: 1},
	}}

	env, err := runenv.New(nil, settings.Env, nil, runenv.Run{ID: "rabcdefgh2345", Root: "/copy"})
	if err != nil {
		t.Fatal(err)
	}

	entries := slices.DeleteFunc(tree(), func(entry git.TreeEntry) bool { return entry.Type == git.TypeCommit || entry.Mode == "120000" })

	project := t.TempDir()
	if err = os.Mkdir(filepath.Join(project, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	place, err := storage.Open(t.TempDir(), &git.Repository{Root: project, CommonDir: filepath.Join(project, ".git")})
	if err != nil {
		t.Fatal(err)
	}

	folder, err := cleancopy.Claim(t.Context(), place)
	if err != nil {
		t.Fatal(err)
	}

	return &fingerprinter{env: env, subject: &Subject{Config: settings, Decision: &base.Decision{}, entries: entries}, made: &prepared{
		folder:  folder,
		written: func(string) (string, string, bool) { return "file", strings.Repeat("1", 40), true },
		history: fingerprint.WholeHistory(),
	}}
}

// leave makes a file in the clean copy.
func (f *fingerprinter) leave(t *testing.T, name string) {
	t.Helper()

	path := filepath.Join(f.made.folder.Path(), name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
}

// Two runs cannot show this, because a mistake would be in both.
func TestDefinitionOfACheck(t *testing.T) {
	t.Parallel()

	f := someFingerprinter(t)
	f.subject.Config.Before, f.subject.Config.After, f.subject.Config.Ports = []string{"before"}, []string{"after"}, []string{"web"}
	f.subject.Snapshot.Commit = "commit"
	f.made.history = fingerprint.ShallowHistory([]byte("end\n"))

	check := &config.Check{Name: "a", Run: "run", Dir: "dir", Timeout: 3, UsesGit: true, Needs: []string{"b"}, Advisory: true}
	want := fingerprint.CheckDefinition{Run: "run", Dir: "dir", Timeout: 3, UsesGit: true, Commit: "commit", History: f.made.history, Before: []string{"before"}, After: []string{"after"}, Ports: []string{"web"}}

	if got := f.definition(check); !reflect.DeepEqual(got, want) {
		t.Errorf("definition = %+v, want %+v", got, want)
	}
}

// Each fault costs the fingerprints that it concerns, and no others.
func TestFingerprinter(t *testing.T) {
	t.Parallel()

	passed := []engine.Result{{State: engine.Passed, Output: strings.Repeat("a", 64)}}

	for name, test := range map[string]struct {
		change   func(f *fingerprinter)
		versions []engine.Result
		stopped  bool
		// none has the checks without a fingerprint, and want is in each reason.
		none, want string
	}{
		"nothing wrong": {change: func(*fingerprinter) {}, versions: passed},
		"a file that the copy does not know": {versions: passed, none: "a b", want: `at "a.lock"`, change: func(f *fingerprinter) {
			f.made.written = func(path string) (string, string, bool) { return "file", strings.Repeat("1", 40), path != "a.lock" }
		}},
		"a file without its content": {versions: passed, none: "a b", want: `"a.lock" has no full hash`, change: func(f *fingerprinter) {
			f.made.written = func(path string) (string, string, bool) {
				return "file", map[bool]string{true: strings.Repeat("1", 40)}[path != "a.lock"], true
			}
		}},
		"a setup that is refused": {versions: passed, none: "a b c", want: "setup has no command", change: func(f *fingerprinter) {
			f.subject.Config.Setup = &config.Setup{Files: []string{"a.lock"}}
		}},
		"a file of setup that the copy does not know": {versions: passed, none: "a b c", want: `at "womm.yml"`, change: func(f *fingerprinter) {
			f.subject.Config.Setup = &config.Setup{Run: "true", Files: []string{"womm.yml"}}
			f.made.written = func(path string) (string, string, bool) { return "file", strings.Repeat("1", 40), path != configFile }
		}},
		"no output": {change: func(*fingerprinter) {}, none: "a b c", want: "womm has the output of 0"},
		"something else in the copy": {versions: passed, none: "a b c", want: `something had made "bin/new" in the clean copy`, change: func(f *fingerprinter) {
			f.leave(t, "bin/new")
		}},
		"its own files": {versions: passed, change: func(f *fingerprinter) {
			f.leave(t, "bin/install")
			f.leave(t, "a.env")
			f.subject.Config.Copy = []string{"a.env"}
			f.made.copied = []copiedFile{{Path: "a.env", Content: fingerprint.ContentOf(nil)}}
		}},
		"no way to tell": {versions: passed, none: "a b c", want: "womm could not find out whether anything else was", change: func(f *fingerprinter) {
			if err := os.RemoveAll(f.made.folder.Path()); err != nil {
				t.Fatal(err)
			}
		}},
		"a missing copy file": {versions: passed, none: "a b c", want: "the content of 0 `copy` files, and womm.yml has 1", change: func(f *fingerprinter) {
			f.subject.Config.Copy = []string{"a.env"}
		}},
		"a copy file too many": {versions: passed, none: "a b c", want: "the content of 1 `copy` files, and womm.yml has 0", change: func(f *fingerprinter) {
			f.made.copied = make([]copiedFile, 1)
		}},
		"a missing value": {versions: passed, none: "a b c", want: "the values of 0 variables of `env.set`, and womm.yml has 1", change: func(f *fingerprinter) {
			f.subject.Config.Env.Set = map[string]string{"CI": "1"}
		}},
		"a missing variable": {versions: passed, none: "a b c", want: "the values of 0 variables of `env.inherit`, and womm.yml has 1", change: func(f *fingerprinter) {
			f.subject.Config.Env.Inherit = []string{"REGION"}
		}},
		"a commit of another kind": {versions: passed, none: "a b", want: "hashes of two kinds", change: func(f *fingerprinter) {
			f.subject.Config.Checks[1].UsesGit = true
			f.subject.Snapshot.Commit = strings.Repeat("1", 64)
		}},
		"a commit of the same kind": {versions: passed, change: func(f *fingerprinter) {
			f.subject.Config.Checks[1].UsesGit = true
			f.subject.Snapshot.Commit = strings.Repeat("1", 40)
		}},
		"a history of which nothing is known": {versions: passed, none: "a b", want: "nobody said how much of the history", change: func(f *fingerprinter) {
			f.subject.Config.Checks[1].UsesGit = true
			f.subject.Snapshot.Commit = strings.Repeat("1", 40)
			f.made.history = fingerprint.History{}
		}},
		"a stop":         {change: func(*fingerprinter) {}, versions: passed, stopped: true, none: "a b c", want: "womm was stopped"},
		"no list of git": {change: func(f *fingerprinter) { f.subject.entries, f.subject.Store = nil, &snapshot.Store{} }, versions: passed, none: "a b c", want: snapshot.ErrNotFullHash.Error()},
		// Choose refuses these two. Nobody else may take them for something to rely on.
		"files that match nothing": {versions: passed, none: "a b", want: `"a.lokc": this matches no file`, change: func(f *fingerprinter) {
			f.subject.Config.Checks[1].Files = []string{"a.lock", "a.lokc"}
		}},
		"a setup.files that only excludes": {versions: passed, none: "a b c", want: "`setup.files` does not say what setup depends on", change: func(f *fingerprinter) {
			f.subject.Config.Setup = &config.Setup{Run: "true", Files: []string{"!a.lock"}}
		}},
		"a need that is not there": {versions: passed, none: "a", want: "womm made no fingerprint", change: func(f *fingerprinter) {
			f.subject.Config.Checks[0].Needs = []string{"d"}
		}},
	} {
		f := someFingerprinter(t)
		f.subject.Snapshot.Commit = "x"
		test.change(f)

		ctx, cancel := context.WithCancel(t.Context())
		if test.stopped {
			cancel()
		}

		found := f.ofChecks(ctx, f.subject.Config.Checks, test.versions)

		cancel()

		none := []string{}

		for _, check := range []string{"a", "b", "c"} {
			each := found[check]
			if _, err := each.Get(); err != nil {
				none = append(none, check)

				if !strings.Contains(err.Error(), test.want) {
					t.Errorf("%s: %s has none because %v, want %q", name, check, err, test.want)
				}
			}
		}

		if got := strings.Join(none, " "); got != test.none {
			t.Errorf("%s: %q have no fingerprint, want %q", name, got, test.none)
		}
	}
}

// What a versions command left has no part in the fingerprint, which is therefore the one
// under which an earlier run saved a pass.
func TestFingerprintWithALeftover(t *testing.T) {
	t.Parallel()

	f := someFingerprinter(t)
	f.subject.Config.Versions = nil
	before := f.ofChecks(t.Context(), f.subject.Config.Checks, nil)

	f.leave(t, "new")

	after := f.ofChecks(t.Context(), f.subject.Config.Checks, nil)

	for _, name := range []string{"a", "b", "c"} {
		old, now := before[name], after[name]

		made, err := old.Get()
		if err != nil {
			t.Fatal(err)
		}

		if _, err = now.Get(); err == nil || now != engine.Uncovered(&made, err) {
			t.Errorf("%s was %+v and is %+v", name, old, now)
		}
	}

	// If womm cannot tell what is there, it makes none.
	if err := os.RemoveAll(f.made.folder.Path()); err != nil {
		t.Fatal(err)
	}

	f.uncovered = nil

	unknown := f.ofChecks(t.Context(), f.subject.Config.Checks, nil)["b"]
	if _, err := unknown.Get(); err == nil || unknown != engine.NotFingerprinted(err) {
		t.Errorf("without the copy, b is %+v", unknown)
	}
}

// A project of womm.yml alone has no file that counts, which is something to be said.
func TestFingerprintWithoutFiles(t *testing.T) {
	t.Parallel()

	f := someFingerprinter(t)
	f.subject.entries = slices.DeleteFunc(f.subject.entries, func(entry git.TreeEntry) bool { return entry.Path != configFile })
	f.subject.Config = &config.Config{Setup: &config.Setup{Run: "true"}, Checks: []config.Check{{Name: "a", Run: "true", Timeout: 1}, {Name: "b", Run: "true", Timeout: 1, UsesGit: true}}}
	f.subject.Snapshot.Commit = strings.Repeat("1", 40)

	found := f.ofChecks(t.Context(), f.subject.Config.Checks, nil)

	for _, name := range []string{"a", "b"} {
		each := found[name]
		if _, err := each.Get(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The patterns of the config are not changed for the checks.
func TestSetupWithoutFilesIsLikeEveryFile(t *testing.T) {
	t.Parallel()

	prints := make([]fingerprint.Check, 2)

	for i, files := range [][]string{nil, {"**"}} {
		f := someFingerprinter(t)
		f.subject.Config.Versions = nil
		f.subject.Config.Setup = &config.Setup{Run: "true", Files: files}

		each := f.ofChecks(t.Context(), f.subject.Config.Checks, nil)["b"]

		var err error
		if prints[i], err = each.Get(); err != nil {
			t.Fatal(err)
		}

		if got := f.subject.Config.Setup.Files; len(got) != len(files) {
			t.Errorf("the config has %q now", got)
		}
	}

	if prints[0] != prints[1] {
		t.Errorf("the fingerprints are %v", prints)
	}
}
