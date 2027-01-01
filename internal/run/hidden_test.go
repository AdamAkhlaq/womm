package run_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/run"
)

// TestCleaner has a folder of the user's and womm's own cache folder both known by a link too.
func TestCleaner(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write(".gitignore", "*.env\n")
	repo.Write("one.env", "PASSWORD=in-a-copy-file\n")
	repo.Write("two.env", "not such lines: in-the-other-file\n")
	repo.Write("womm.yml", `version: 1
base: none
copy: [one.env, two.env]
env:
  set: {SET: value-of-the-project}
  inherit: [TRACKED, MISSING]
  inherit_untracked: [UNTRACKED]
checks:
  - name: unit
    run: |
      cat one.env two.env
      printf '%s\n' "$SET" "$TRACKED" "$UNTRACKED" "made-up-login" "$WOMM_ROOT/a" "$LINKED/womm/${WOMM_ROOT#*/womm/}/b" "$HOME/c"
      cd "$HOME" && echo "$(pwd -P)/d"
`)
	repo.Commit("womm")

	top := gittest.TempDir(t)
	home, cache := filepath.Join(top, "home"), filepath.Join(top, "cache")

	for _, folder := range []string{home, cache} {
		if err := os.Mkdir(folder+" itself", 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink(folder+" itself", folder); err != nil {
			t.Fatal(err)
		}
	}

	subject, err := run.Choose(t.Context(), &run.Options{
		Dir: repo.Dir(), CacheDir: cache, Version: development,
		Environ: append(repo.Environ(), "HOME="+home, "TRACKED=from-the-shell", "UNTRACKED=not-part-of-a-pass"),
	})
	if err != nil {
		t.Fatal(err)
	}

	assertNone := func(when string) {
		t.Helper()

		if cleaner, unreadable, problem := subject.Cleaner("made-up-login"); cleaner != nil || unreadable != nil || problem == nil {
			t.Errorf("%s, Cleaner returned %v, %q and the error %v", when, cleaner, unreadable, problem)
		}
	}

	assertNone("before Test")

	// The check cannot know this path, because no variable leads to it.
	subject.Config.Env.Set["LINKED"] = cache

	outcome := subject.Test(t.Context(), &run.TestOptions{})
	if outcome.ExitCode() != 0 {
		t.Fatalf("exit code %d: %v", outcome.ExitCode(), outcome.Err)
	}

	output, err := os.ReadFile(outcome.Record.Checks[0].Log)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct{ token, shown string }{{"made-up-login", "[GitHub token]"}, {"", "made-up-login"}} {
		cleaner, unreadable, err := subject.Cleaner(test.token)
		if err != nil || !slices.Equal(unreadable, []string{"two.env"}) {
			t.Fatalf("Cleaner returned %q and the error %v", unreadable, err)
		}

		cleaned, err := cleaner.Clean(string(output))
		if err != nil {
			t.Fatal(err)
		}

		want := "PASSWORD=[PASSWORD]\n[two.env]\nvalue-of-the-project\n[TRACKED]\n[UNTRACKED]\n" + test.shown + "\n./a\n./b\n~/c\n~/d\n"
		if cleaned.String() != want {
			t.Errorf("with the token %q the output is\n%s\nwant\n%s", test.token, cleaned, want)
		}
	}

	// A Test that comes to no commands has nothing to post, also not that of the last one.
	if err := os.Remove(filepath.Join(repo.Dir(), "one.env")); err != nil {
		t.Fatal(err)
	}

	if outcome := subject.Test(t.Context(), &run.TestOptions{}); outcome.Record != nil {
		t.Errorf("the run without a copy file has the record %v", outcome.Record)
	}

	assertNone("after a Test without commands")
	repo.Write("one.env", "PASSWORD=in-a-copy-file\n")

	if outcome := subject.Test(t.Context(), &run.TestOptions{}); outcome.ExitCode() != 0 {
		t.Fatalf("exit code %d: %v", outcome.ExitCode(), outcome.Err)
	}

	if _, _, err := subject.Cleaner(""); err != nil {
		t.Error(err)
	}

	if err := subject.Release(); err != nil {
		t.Error(err)
	}

	assertNone("after Release")
}

// TestCleanerAfterASecondCopy has a `copy` file that changes before womm makes that copy.
func TestCleanerAfterASecondCopy(t *testing.T) {
	t.Parallel()

	c := newCached(t)
	c.mustRun(t, "first", true)
	c.put(t, "versions-hook", `echo TOKEN=second-content > "`+filepath.Join(c.repo.Dir(), "config", "secret.env")+`"`)

	ctx := c.spoiling(t, t.Context())

	subject := c.choose(t)
	defer func() { _ = subject.Release() }()

	outcome := subject.Test(ctx, &run.TestOptions{})
	if outcome.ExitCode() != 0 {
		t.Fatalf("exit code %d: %v", outcome.ExitCode(), outcome.Err)
	}

	assertWarnings(t, outcome, engine.ErrRestoreChanged)

	cleaner, _, err := subject.Cleaner("")
	if err != nil {
		t.Fatal(err)
	}

	if cleaned, err := cleaner.Clean("it has second-content"); err != nil || cleaned.String() != "it has [TOKEN]" {
		t.Errorf("the output is %q, %v", cleaned, err)
	}
}

// TestCleanerKnowsEveryValue has more than one of everything, also with --keep.
func TestCleanerKnowsEveryValue(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write(".gitignore", "*.env\n")
	repo.Write("a/one.env", "FIRST=the-first-value\n")
	repo.Write("b/one.env", "SECOND=the-second-value\n")
	repo.Write("c.env", "THIRD=the-third-value\n")
	repo.Write("womm.yml", `version: 1
base: none
copy: [a/one.env, b/one.env, c.env]
env: {inherit: [PADDED]}
checks: [{name: unit, run: 'cat a/one.env b/one.env c.env && printf "<%s>\n" "$PADDED"'}]
`)
	repo.Commit("womm")

	subject, err := run.Choose(t.Context(), &run.Options{
		Dir: repo.Dir(), CacheDir: gittest.TempDir(t), Version: development, Environ: append(repo.Environ(), "PADDED=  between blanks  "),
	})
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = subject.Release() }()

	outcome := subject.Test(t.Context(), &run.TestOptions{Keep: true})
	if outcome.ExitCode() != 0 {
		t.Fatalf("exit code %d: %v", outcome.ExitCode(), outcome.Err)
	}

	output, err := os.ReadFile(outcome.Record.Checks[0].Log)
	if err != nil {
		t.Fatal(err)
	}

	cleaner, unreadable, err := subject.Cleaner("")
	if err != nil || len(unreadable) > 0 {
		t.Fatalf("Cleaner returned %q and the error %v", unreadable, err)
	}

	if cleaned, err := cleaner.Clean(string(output)); err != nil || cleaned.String() != "FIRST=[FIRST]\nSECOND=[SECOND]\nTHIRD=[THIRD]\n<[PADDED]>\n" {
		t.Errorf("the output is %q, %v", cleaned, err)
	}
}
