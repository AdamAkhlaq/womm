package run

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/copyfiles"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/setupcache"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// anyCache returns a cache that is there, and its path. Nothing could restore it.
func anyCache(t *testing.T) (cache *setupcache.Cache, path string) {
	t.Helper()

	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	key := strings.Repeat("0a", 32)
	path = filepath.Join(top, "caches", key)

	if err = errors.Join(os.MkdirAll(filepath.Join(path, "content", "modules"), 0o700), os.Mkdir(filepath.Join(top, "copy"), 0o700)); err != nil {
		t.Fatal(err)
	}

	cache, err = setupcache.New(&setupcache.Options{Folder: filepath.Dir(path), Key: key, Copy: filepath.Join(top, "copy"), Entries: []string{"modules"}})
	if err != nil {
		t.Fatal(err)
	}

	return cache, path
}

func TestStartsAfresh(t *testing.T) {
	t.Parallel()

	unknown, other := errors.New("nobody could look"), errors.New("something else")
	changed, half := fmt.Errorf("%w: a", engine.ErrRestoreChanged), fmt.Errorf("%w: b", setupcache.ErrHalfRestored)

	for name, test := range map[string]struct {
		cause                    error
		usable, stopped, keyless bool
		again, stays             bool
	}{
		"usable":                       {usable: true, stays: true},
		"usable, stopped":              {usable: true, stopped: true, stays: true},
		"files changed":                {cause: changed, again: true},
		"files changed, stopped":       {cause: changed, stopped: true},
		"not verified":                 {cause: unknown, again: true},
		"not verified, stopped":        {cause: unknown, stopped: true},
		"half":                         {cause: half, again: true},
		"half, stopped":                {cause: half, stopped: true},
		"a panic before there was any": {cause: unknown, keyless: true, again: true, stays: true},
	} {
		cache, path := anyCache(t)
		c := &setupCache{cache: cache}

		if test.keyless {
			c.cache = nil
		}

		ctx, cancel := context.WithCancel(t.Context())
		if test.stopped {
			cancel()
		}

		record := &engine.Record{
			Versions:    []engine.Result{{Command: runlog.Versions(1), Err: other}, {Command: runlog.Versions(2)}},
			Setup:       []engine.Result{{Command: runlog.Setup(), Err: test.cause}},
			Cache:       engine.CacheRecord{Unusable: !test.usable, Warnings: []error{unknown}},
			Interrupted: test.stopped,
		}
		outcome := &Outcome{Record: record}

		if again := c.startsAfresh(ctx, outcome); again != test.again || (outcome.Record == nil) != test.again {
			t.Errorf("%s: begins again: %t, with the record %v", name, again, outcome.Record)
		}

		cancel()

		if stays := isThere(path); stays != test.stays {
			t.Errorf("%s: the cache is there: %t", name, stays)
		}

		if !test.again {
			if len(outcome.Warnings) > 0 {
				t.Errorf("%s: warnings = %v, want none beside the record", name, outcome.Warnings)
			}

			continue
		}

		// The cause, the first versions command and the cache.
		if len(outcome.Warnings) != 3 || !errors.Is(outcome.Warnings[0], test.cause) || !errors.Is(outcome.Warnings[1], other) ||
			!strings.Contains(outcome.Warnings[1].Error(), runlog.Versions(1).String()) || !errors.Is(outcome.Warnings[2], unknown) {
			t.Errorf("%s: warnings = %v", name, outcome.Warnings)
		}
	}
}

// What cannot be removed has to be told also after a stop.
func TestCacheThatCannotBeRemoved(t *testing.T) {
	t.Parallel()

	cache, path := anyCache(t)
	if err := os.Remove(cache.Copy); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	for range 2 {
		if err := (&setupCache{cache: cache}).remove(ctx); !errors.Is(err, setupcache.ErrNotRemoved) || !strings.Contains(err.Error(), path) {
			t.Errorf("error = %v, want ErrNotRemoved with the path", err)
		}

		cancel()
	}

	record := &engine.Record{Setup: []engine.Result{{Err: engine.ErrRestoreChanged}}, Cache: engine.CacheRecord{Unusable: true}}
	outcome := &Outcome{Record: record}

	if !(&setupCache{cache: cache}).startsAfresh(t.Context(), outcome) || !errors.Is(errors.Join(outcome.Warnings...), setupcache.ErrNotRemoved) {
		t.Errorf("warnings = %v, want ErrNotRemoved too", outcome.Warnings)
	}
}

func TestSome(t *testing.T) {
	t.Parallel()

	five := []string{"a", "b", "c", "d", "e"}
	if got, want := some(five), `["a" "b" "c" "d" "e"]`; got != want {
		t.Errorf("some = %s, want %s", got, want)
	}

	if got, want := some(append(five, "f", "g")), `["a" "b" "c" "d" "e"] and 2 more`; got != want {
		t.Errorf("some = %s, want %s", got, want)
	}
}

func TestCopiedFileIsIn(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change     func(top string) error
		executable bool
		want       bool
	}{
		"as copied":        {change: func(string) error { return nil }, want: true},
		"a program":        {change: func(top string) error { return os.Chmod(top+"/a/b/file", 0o700) }, executable: true, want: true}, //nolint:gosec // It has to be executable.
		"no program":       {change: func(string) error { return nil }, executable: true},
		"now a program":    {change: func(top string) error { return os.Chmod(top+"/a/b/file", 0o700) }},             //nolint:gosec // It has to be executable.
		"for the group":    {change: func(top string) error { return os.Chmod(top+"/a/b/file", 0o610) }, want: true}, //nolint:gosec // It has to be so.
		"longer":           {change: func(top string) error { return os.WriteFile(top+"/a/b/file", []byte("one more"), 0o600) }},
		"empty":            {change: func(top string) error { return os.WriteFile(top+"/a/b/file", nil, 0o600) }},
		"of the same size": {change: func(top string) error { return os.WriteFile(top+"/a/b/file", []byte("two"), 0o600) }},
		"no folder":        {change: func(top string) error { return os.RemoveAll(top + "/a") }},
		"a pipe": {change: func(top string) error {
			return errors.Join(os.Remove(top+"/a/b/file"), syscall.Mkfifo(top+"/a/b/file", 0o600))
		}},
		"a file for a folder": {change: func(top string) error {
			return errors.Join(os.RemoveAll(top+"/a"), os.WriteFile(top+"/a", nil, 0o600))
		}},
		"a link for the top folder": {change: func(top string) error {
			return errors.Join(os.Rename(top+"/a", top+"/moved"), os.Symlink("moved", top+"/a"))
		}},
		"a link for a folder": {change: func(top string) error {
			return errors.Join(os.Rename(top+"/a/b", top+"/moved"), os.Symlink("../moved", top+"/a/b"))
		}},
	} {
		folder := t.TempDir()
		if err := errors.Join(os.MkdirAll(folder+"/a/b", 0o700), os.WriteFile(folder+"/a/b/file", []byte("one"), 0o600), test.change(folder)); err != nil {
			t.Fatal(err)
		}

		top, err := os.OpenRoot(folder)
		if err != nil {
			t.Fatal(err)
		}

		file := copiedFile{Path: "a/b/file", Executable: test.executable, sum: sha256.Sum256([]byte("one"))}

		got, err := file.isIn(top)
		if got != test.want || err != nil {
			t.Errorf("%s: isIn = %t, %v, want %t", name, got, err, test.want)
		}

		// What cannot be looked at is an error and not a change.
		if err = top.Close(); err != nil {
			t.Fatal(err)
		}

		if got, err = file.isIn(top); got || err == nil {
			t.Errorf("%s: isIn = %t, %v for a closed folder", name, got, err)
		}
	}
}

// Without a cache in the config there is none, and so none in the record.
func TestNoCaching(t *testing.T) {
	t.Parallel()

	for _, setup := range []*config.Setup{nil, {Run: "true"}} {
		s := &Subject{Config: &config.Config{Setup: setup}}
		if err := s.lookAtSetup(t.Context()); err != nil || s.caching != nil {
			t.Errorf("lookAtSetup = %v with %v", err, s.caching)
		}
	}
}

// adapter returns a cache for a clean copy with two copy files, and the folder of all
// caches.
func adapter(t *testing.T) (c *setupCache, folder string) {
	t.Helper()

	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	place, err := storage.Open(t.TempDir(), &git.Repository{Root: project, CommonDir: filepath.Join(project, ".git")})
	if err != nil {
		t.Fatal(err)
	}

	settings := &config.Config{Setup: &config.Setup{Run: "true", Files: []string{"lock"}, Cache: []string{"modules"}}, Copy: []string{"a.env", "b.env"}}
	written := func(path string) (string, string, bool) { return "file", strings.Repeat("1", 40), path == "lock" }
	c = &setupCache{made: &prepared{written: written}, subject: &Subject{
		Storage: place, Config: settings,
		caching: &caching{files: fingerprint.Files{{Path: "lock", Mode: "100644", Hash: strings.Repeat("1", 40)}}},
	}}

	if c.made.folder, err = cleancopy.Claim(t.Context(), place); err != nil {
		t.Fatal(err)
	}

	top := c.made.folder.Path()
	for _, name := range []string{"a.env", "b.env"} {
		if err = os.WriteFile(filepath.Join(top, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	c.made.copied = hashed([]copyfiles.File{{Path: "a.env", Content: []byte("a.env")}, {Path: "b.env", Content: []byte("b.env")}})

	if c.env, err = runenv.New(nil, settings.Env, nil, runenv.Run{ID: "rabcdefgh2345", Root: top}); err != nil {
		t.Fatal(err)
	}

	if folder, err = place.SetupCachesDir(); err != nil {
		t.Fatal(err)
	}

	return c, folder
}

// restore asks for the cache, and fails the test if the copy could not be used then.
func (c *setupCache) restore(t *testing.T, ctx context.Context) engine.Restored { //nolint:revive // The test comes first here as in the other helpers.
	t.Helper()

	restored, err := c.Restore(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	return restored
}

// setUp makes what is saved.
func (c *setupCache) setUp(t *testing.T) {
	t.Helper()

	folder := filepath.Join(c.made.folder.Path(), "modules")
	if err := errors.Join(os.Mkdir(folder, 0o700), os.WriteFile(filepath.Join(folder, "made"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
}

func (c *setupCache) mustSave(t *testing.T) {
	t.Helper()

	c.restore(t, t.Context())
	c.setUp(t)

	if saved, reason, err := c.Save(t.Context()); !saved || reason != "" || err != nil {
		t.Fatalf("Save = %t, %q, %v", saved, reason, err)
	}
}

// Setup can write the path of the clean copy into its files.
func TestKeyHasThePath(t *testing.T) {
	t.Parallel()

	one, _ := adapter(t)
	other, _ := adapter(t)

	one.restore(t, t.Context())
	other.restore(t, t.Context())

	if one.cache.Key == other.cache.Key {
		t.Error("two clean copies at different paths have the same key")
	}
}

// Whether something was saved does not depend on the copy files.
func TestAdapterSavesNothing(t *testing.T) {
	t.Parallel()

	c, _ := adapter(t)

	if err := errors.Join(os.Remove(filepath.Join(c.made.folder.Path(), "a.env")), os.Remove(filepath.Join(c.made.folder.Path(), "b.env"))); err != nil {
		t.Fatal(err)
	}

	c.made.copied = nil
	c.restore(t, t.Context())

	if saved, reason, err := c.Save(t.Context()); saved || reason == "" || err != nil {
		t.Errorf("Save = %t, %q, %v, want a reason", saved, reason, err)
	}

	if err := os.RemoveAll(c.made.folder.Path()); err != nil {
		t.Fatal(err)
	}

	if saved, reason, err := c.Save(t.Context()); saved || reason != "" || err == nil {
		t.Errorf("Save = %t, %q, %v, want an error", saved, reason, err)
	}
}

func TestAdapterAfterAStop(t *testing.T) {
	t.Parallel()

	c, _ := adapter(t)
	c.mustSave(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := os.RemoveAll(filepath.Join(c.made.folder.Path(), "modules")); err != nil {
		t.Fatal(err)
	}

	if got := c.restore(t, ctx); got != (engine.Restored{}) {
		t.Errorf("Restore = %+v, want nothing about the stop", got)
	}

	if saved, reason, err := c.Save(ctx); saved || reason != "" || err != nil {
		t.Errorf("Save = %t, %q, %v, want nothing about the stop", saved, reason, err)
	}
}

func TestAdapterWarns(t *testing.T) {
	t.Parallel()

	c, _ := adapter(t)
	c.subject.Config.Versions = []string{"true"}

	if got := c.restore(t, t.Context()); got.Done || !strings.Contains(fmt.Sprint(got.Warning), "output of 0") {
		t.Errorf("Restore = %+v, want a warning about the versions commands", got)
	}

	c.subject.Config.Versions = nil

	written := c.made.written
	c.made.written = func(string) (string, string, bool) { return "", "", false }

	if got := c.restore(t, t.Context()); got.Done || c.cache != nil || !strings.Contains(fmt.Sprint(got.Warning), `clean copy holds at "lock"`) {
		t.Errorf("Restore = %+v, want a warning about the content", got)
	}

	c.made.written = written
	c.mustSave(t)

	if err := os.WriteFile(filepath.Join(c.made.folder.Path(), "b.env"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if saved, reason, err := c.Save(t.Context()); saved || !strings.Contains(reason, `"b.env"`) || err != nil {
		t.Errorf("Save = %t, %q, %v, want that b.env has changed", saved, reason, err)
	}

	if err := os.RemoveAll(c.made.folder.Path()); err != nil {
		t.Fatal(err)
	}

	if saved, reason, err := c.Save(t.Context()); saved || reason != "" || err == nil || !strings.Contains(err.Error(), "whether the `copy` files") {
		t.Errorf("Save = %t, %q, %v, want an error about the copy files", saved, reason, err)
	}

	if got := c.restore(t, t.Context()); got.Done || got.Warning != nil || !strings.Contains(got.Reason, "whether the clean copy") || !strings.Contains(got.Reason, "`versions`") {
		t.Errorf("Restore = %+v, want a reason about the copy", got)
	}

	c.made.copied = nil
	if got := c.restore(t, t.Context()); got.Done || !strings.Contains(got.Reason, "whether the clean copy") {
		t.Errorf("Restore = %+v, want a reason about the copy", got)
	}
}

// The key does not cover any of these.
func TestCopyThatIsNotAsMade(t *testing.T) {
	t.Parallel()

	write := func(name string) func(top string) error {
		return func(top string) error { return os.WriteFile(filepath.Join(top, name), nil, 0o600) }
	}

	for name, test := range map[string]struct {
		change func(top string) error
		// want is empty if a cache can be restored.
		want string
	}{
		"as made":         {change: func(string) error { return nil }},
		"in .git":         {change: write(".git/file")},
		"a file for .git": {change: func(top string) error { return errors.Join(os.RemoveAll(top+"/.git"), write(".git")(top)) }},
		"a copy file":     {change: write("b.env"), want: `"b.env"`},
		"a file":          {change: write("zz"), want: `"zz"`},
		"after such a .git": {change: func(top string) error {
			return errors.Join(os.RemoveAll(top+"/.git"), write(".git")(top), write("zz")(top))
		}, want: `"zz"`},
		"next to a file":  {change: write("deep/er/new"), want: `"deep/er/new"`},
		"an empty folder": {change: func(top string) error { return os.Mkdir(top+"/empty", 0o700) }, want: `"empty"`},
		"a link":          {change: func(top string) error { return os.Symlink("nowhere", top+"/link") }, want: `"link"`},
	} {
		c, _ := adapter(t)
		c.subject.caching.tracked = []string{"deep/er/file", "lock"}
		top := c.made.folder.Path()

		reset := func() {
			t.Helper()

			err := errors.Join(os.RemoveAll(top+"/modules"), os.MkdirAll(top+"/.git", 0o700), os.MkdirAll(top+"/deep/er", 0o700), write("deep/er/file")(top), write("lock")(top))
			if err != nil {
				t.Fatal(err)
			}
		}

		reset()
		c.mustSave(t)
		reset()

		if err := test.change(top); err != nil {
			t.Fatal(err)
		}

		got := c.restore(t, t.Context())
		if got.Done != (test.want == "") || !strings.Contains(got.Reason, test.want) || got.Warning != nil {
			t.Errorf("%s: Restore = %+v, want a reason with %q", name, got, test.want)
		}

		if test.want == "" {
			continue
		}

		// Setup can have put it back.
		c.setUp(t)

		if err := os.WriteFile(filepath.Join(top, "b.env"), []byte("b.env"), 0o600); err != nil {
			t.Fatal(err)
		}

		if saved, reason, err := c.Save(t.Context()); saved || !strings.Contains(reason, test.want) || err != nil {
			t.Errorf("%s: Save = %t, %q, %v, want a reason with %q", name, saved, reason, err, test.want)
		}

		// The second time restores nothing anyway, and must not save either.
		c.afresh, c.spoiled = true, ""

		if err := errors.Join(os.RemoveAll(top+"/modules"), test.change(top)); err != nil && !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}

		c.restore(t, t.Context())

		if c.spoiled == "" {
			t.Errorf("%s: the second time does not notice it", name)
		}
	}
}

// Whatever stops the look at the copy, it does not count as made by womm.
func TestCopyThatCannotBeCompared(t *testing.T) {
	t.Parallel()

	c, _ := adapter(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if found, err := c.made.foreign(ctx, nil); found != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("foreign = %q, %v, want that it was stopped", found, err)
	}

	// No system can look for this name, not even for root.
	c.made.copied = append(c.made.copied, copiedFile{Path: strings.Repeat("x", 5000), Content: fingerprint.ContentOf(nil)})

	if got := c.restore(t, t.Context()); got.Done || got.Warning != nil || !strings.Contains(got.Reason, "whether the clean copy") {
		t.Errorf("Restore = %+v, want a reason about the copy", got)
	}
}

func canRead(t *testing.T, path string) bool {
	t.Helper()

	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}

	_, err := os.ReadFile(path) //nolint:gosec // The test made it.

	return err == nil
}

// Root may read and remove everything.
func TestAdapterWithoutPermissions(t *testing.T) {
	t.Parallel()

	c, folder := adapter(t)
	c.mustSave(t)

	secret := filepath.Join(c.made.folder.Path(), "a.env")
	if canRead(t, secret) {
		t.Skip("this needs a user whom permission bits stop")
	}

	if saved, reason, err := c.Save(t.Context()); saved || reason != "" || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Save = %t, %q, %v, want that a file could not be read", saved, reason, err)
	}

	stuck := filepath.Join(folder, "unfinished-old", "content", "closed")
	if err := errors.Join(os.Chmod(secret, 0o600), os.MkdirAll(filepath.Join(stuck, "x"), 0o700), os.Chmod(stuck, 0)); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		left, _ := filepath.Glob(filepath.Join(folder, "*", "content", "closed"))
		for _, path := range left {
			_ = os.Chmod(path, 0o700) //nolint:gosec // The test's own folder can now be removed.
		}
	})

	if saved, _, err := c.Save(t.Context()); !saved || err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("Save = %t, %v, want a cache and what could not be removed", saved, err)
	}

	if err := os.RemoveAll(filepath.Join(c.made.folder.Path(), "modules")); err != nil {
		t.Fatal(err)
	}

	if got := c.restore(t, t.Context()); !got.Done || got.Warning == nil || !strings.Contains(got.Warning.Error(), "closed") {
		t.Errorf("Restore = %+v, want what could not be removed", got)
	}
}

// An empty file and a pipe that nobody writes to read the same.
func TestPipeIsNoCopiedFile(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(folder, "file"), 0o600); err != nil {
		t.Fatal(err)
	}

	top, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = top.Close() }()

	file := copiedFile{Path: "file", sum: sha256.Sum256(nil)}
	if got, err := file.isIn(top); got || err != nil {
		t.Errorf("isIn = %t, %v for a pipe", got, err)
	}
}
