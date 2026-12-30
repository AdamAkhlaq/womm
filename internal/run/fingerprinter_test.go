package run

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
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

	return &fingerprinter{env: env, subject: &Subject{Config: settings, Decision: &base.Decision{}, entries: entries}, made: &prepared{
		written: func(string) (string, string, bool) { return "file", strings.Repeat("1", 40), true },
	}}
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
		"no output":      {change: func(*fingerprinter) {}, none: "a b c", want: "womm has the output of 0"},
		"a stop":         {change: func(*fingerprinter) {}, versions: passed, stopped: true, none: "a b c", want: "womm was stopped"},
		"no list of git": {change: func(f *fingerprinter) { f.subject.entries, f.subject.Store = nil, &snapshot.Store{} }, versions: passed, none: "a b c", want: snapshot.ErrNotFullHash.Error()},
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

// A project of womm.yml alone has no file that counts, which is something to be said.
func TestFingerprintWithoutFiles(t *testing.T) {
	t.Parallel()

	f := someFingerprinter(t)
	f.subject.entries = slices.DeleteFunc(f.subject.entries, func(entry git.TreeEntry) bool { return entry.Path != configFile })
	f.subject.Config = &config.Config{Setup: &config.Setup{Run: "true"}, Checks: []config.Check{{Name: "a", Run: "true", Timeout: 1}}}

	found := f.ofChecks(t.Context(), f.subject.Config.Checks, nil)

	each := found["a"]
	if _, err := each.Get(); err != nil {
		t.Error(err)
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
