package run

import (
	"context"
	"crypto/sha256"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/copyfiles"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runenv"
)

// ChooseFetching is Choose with another way to fetch the base.
var ChooseFetching = chooseFetching

// SetupFiles is what the setup fingerprint covers of the snapshot.
var SetupFiles = (*Subject).setupFiles

// LookAtFiles is what Choose does with the lists of files.
var LookAtFiles = (*Subject).lookAtFiles

// ForgetFiles makes the next one ask git again.
func ForgetFiles(s *Subject) { s.entries = nil }

// Prepared prepares a clean copy. It returns the files with their content there, and
// the path and the SHA-256 of each copy file.
func Prepared(ctx context.Context, s *Subject, files fingerprint.Files) (fingerprint.Files, map[string][sha256.Size]byte, error) {
	made, err := s.prepare(ctx, &Outcome{})
	if err != nil {
		return nil, nil, err
	}

	files, err = withContent(files, made.written)

	sums := map[string][sha256.Size]byte{}
	for i := range made.copied {
		sums[made.copied[i].Path] = made.copied[i].sum
	}

	return files, sums, err
}

// KeepsCleaner reports whether a cleaner for what is saved may still be in memory.
func KeepsCleaner(s *Subject) bool { return s.output != nil }

// MakeCleanersWith takes the place of clean.New for what is saved.
func MakeCleanersWith(s *Subject, newCleaner func(clean.Private) (*clean.Cleaner, []string)) {
	s.newCleaner = newCleaner
}

// Untouched prepares a clean copy. It returns its path and what the engine asks after the
// versions commands. After spoil, the copy files cannot be compared, also not by root,
// because no system takes such a name.
func Untouched(ctx context.Context, s *Subject) (path string, ask func(context.Context) (engine.Touched, error), spoil func(), err error) {
	made, err := s.prepare(ctx, &Outcome{})
	if err != nil {
		return "", nil, nil, err
	}

	return made.folder.Path(), made.untouched, func() { made.copied[0].Path = "a\x00b" }, nil
}

// CacheKey is the key of the setup cache for a config without versions commands and
// copy files.
func CacheKey(ctx context.Context, s *Subject) (string, error) {
	entries, err := s.Store.Tree(ctx, s.Snapshot.Commit)
	if err != nil {
		return "", err
	}

	files, err := s.setupFiles(entries)
	if err != nil {
		return "", err
	}

	made, err := s.prepare(ctx, &Outcome{})
	if err != nil {
		return "", err
	}

	if files, err = withContent(files, made.folder.Written); err != nil {
		return "", err
	}

	env, err := runenv.New(s.environ, s.Config.Env, nil, runenv.Run{ID: "rabcdefgh2345", Root: made.folder.Path()})
	if err != nil {
		return "", err
	}

	input, err := setupInput(s.Config, files, nil, env, made.copied)
	if err != nil {
		return "", err
	}

	setup, err := fingerprint.OfSetup(input)
	if err != nil {
		return "", err
	}

	return setup.CacheKey(made.folder.Path())
}

// Source is what a run makes the fingerprints of its checks from. Nothing is run for them
// here, and no git starts.
type Source struct {
	// Config is womm.yml, and Files has the hash of each file, or a digit that stands for it.
	Config string
	Files  map[string]string
	// Copied is the content of a.env, and Output the hash of what the versions command
	// printed, or a digit.
	Copied, Output string
	Environ        []string
}

func (s *Source) Fingerprints(t *testing.T) map[string]engine.CheckFingerprint {
	t.Helper()

	settings, err := config.Parse([]byte(s.Config), "v0.0.0-development")
	if err != nil {
		t.Fatal(err)
	}

	f := someFingerprinter(t)
	f.subject.Config, f.subject.Snapshot.Commit = settings, strings.Repeat("c", 40)
	f.subject.entries = nil

	for path, hash := range s.Files {
		f.subject.entries = append(f.subject.entries, git.TreeEntry{Mode: "100644", Type: git.TypeBlob, Hash: whole(hash, 40), Path: path})
	}

	slices.SortFunc(f.subject.entries, func(a, b git.TreeEntry) int { return strings.Compare(a.Path, b.Path) })

	f.made.written = func(path string) (string, string, bool) { return "file", whole(s.Files[path], 40), true }
	f.made.copied = hashed([]copyfiles.File{{Path: "a.env", Content: []byte(s.Copied)}})

	if f.env, err = runenv.New(s.Environ, settings.Env, nil, runenv.Run{ID: "rabcdefgh2345", Root: "/copy"}); err != nil {
		t.Fatal(err)
	}

	return f.ofChecks(t.Context(), settings.Checks, []engine.Result{{State: engine.Passed, Output: whole(s.Output, 64)}})
}

// whole makes a hash of a digit.
func whole(hash string, length int) string {
	if len(hash) == 1 {
		return strings.Repeat(hash, length)
	}

	return hash
}

// RemoveAfter prepares a clean copy, as far as that goes, and lets act change what is at
// its path. It returns what womm says when it is stopped before it has removed that.
func RemoveAfter(ctx context.Context, s *Subject, act func(path string) error) error {
	made, err := s.prepare(ctx, &Outcome{})
	if made == nil {
		return err
	}

	if err := act(made.folder.Path()); err != nil {
		return err
	}

	stopped, cancel := context.WithCancel(ctx)
	cancel()

	stopNow, before := make(chan struct{}), s.stopNow
	close(stopNow)

	s.stopNow = stopNow
	defer func() { s.stopNow = before }()

	return s.remove(stopped, made.folder, true)
}
