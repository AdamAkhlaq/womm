package run_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/lastseen"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// assertSeen compares what was noted with the parts that the engine got, and counts the
// notes. The caller holds the lock, so everything has to be there by then.
func assertSeen(t *testing.T, place *storage.Storage, parts map[string]fingerprint.Check, since time.Time) *lastseen.Store {
	t.Helper()

	store, err := lastseen.New(place)
	if err != nil {
		t.Fatal(err)
	}

	for name := range parts {
		of := parts[name]
		if found := store.Compare(name, &of, nil); found.Unknown != "" || len(found.Parts) > 0 || found.Womm != development || found.At.Before(since) || found.At.After(time.Now()) {
			t.Errorf("%s: noted was %+v", name, found)
		}
	}

	notes, err := os.ReadDir(ask(t, place.LastSeenDir))
	if err != nil || len(notes) != len(parts) {
		t.Errorf("there are %d notes, %v, want %d", len(notes), err, len(parts))
	}

	return store
}

// partsOf returns the parts of the checks that have a fingerprint.
func partsOf(outcome *run.Outcome) map[string]fingerprint.Check {
	parts := map[string]fingerprint.Check{}

	for name := range outcome.Record.Fingerprints {
		each := outcome.Record.Fingerprints[name]
		if made, err := each.Get(); err == nil {
			parts[name] = made
		}
	}

	return parts
}

func TestChecksAreNoted(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedProject.copy(t))
	p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen)
	p.options.Only = []string{"last"}
	since := time.Now()

	subject := p.choose(t)
	parts := partsOf(p.test(t, t.Context(), subject, &run.TestOptions{}, 0))
	assertSeen(t, subject.Storage, parts, since)

	if len(parts) != 2 {
		t.Errorf("the checks have the parts %v, want those of last and lint", parts)
	}

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	p.options.Only = nil
	since = time.Now()

	subject = p.choose(t)
	parts = partsOf(p.test(t, t.Context(), subject, &run.TestOptions{}, 0))
	store := assertSeen(t, subject.Storage, parts, since)

	// With another hash for the files womm compares the lists. A file of its own in one
	// of them would be counted.
	for check, folder := range map[string]string{"lint": "src/a", "free": "docs/a"} {
		hash := strings.TrimSpace(p.repo.Git("rev-parse", "HEAD:"+folder))
		list := fingerprint.Files{{Path: folder, Mode: "100644", Hash: hash, Kind: "file", Written: hash}}

		of := parts[check]
		of.Files = of.Setup

		found := store.Compare(check, &of, list)
		if files := found.Files; files == nil || files.Added.Count+files.Removed.Count+files.Changed.Count > 0 {
			t.Errorf("%s: %+v differs in %+v, want the list %v", check, found, files, list)
		}
	}
}

// The list of files that a check had before goes, whichever of the checks it is.
func TestListsOfAnEarlierRunGo(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedProject.copy(t))
	p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen)

	for i, name := range []string{"", "src/a", "docs/a"} {
		if name != "" {
			p.repo.Write(name, "two\n")
			p.repo.Commit("two")
		}

		subject := p.choose(t)
		parts := partsOf(p.test(t, t.Context(), subject, &run.TestOptions{}, 0))

		want := map[string]bool{}
		for check := range parts {
			want[parts[check].Files.String()] = true
		}

		lists, err := os.ReadDir(ask(t, subject.Storage.LastSeenDir) + "-files")
		if err != nil || len(lists) != len(want) || len(want) < 3 {
			t.Errorf("run %d: there are %d lists, %v, want the %d that the checks name now", i, len(lists), err, len(want))
		}

		for _, list := range lists {
			if !want[list.Name()] {
				t.Errorf("run %d: there is the list %s, which no check names", i, list.Name())
			}
		}

		if err := subject.Release(); err != nil {
			t.Fatal(err)
		}
	}
}

// Whatever becomes of the checks, and also if no pass of them could count.
func TestChecksThatDoNotPassAreNoted(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedProject.copy(t))
	// Choose takes a setup without files, and TestFingerprintsWithoutSetupFiles has the rest.
	config := func(versions string) {
		p.repo.Write("womm.yml", "version: 1\nversions: ['"+versions+"']\nsetup: {run: 'true'}\nchecks: [{name: a, run: exit 1}, {name: b, run: exit 1, needs: [a]}]\n")
		p.repo.Commit("checks")
	}
	p.options.Environ = p.repo.Environ()

	config("true")

	subject := p.choose(t)
	first := p.test(t, t.Context(), subject, &run.TestOptions{}, 1)
	parts := partsOf(first)
	assertSeen(t, subject.Storage, parts, time.Time{})

	if len(parts) != 2 || first.Record.Checks[1].State != engine.Blocked {
		t.Errorf("the parts are %v and the checks %+v", parts, first.Record.Checks)
	}

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	config("echo > left")

	subject = p.choose(t)
	if got := partsOf(p.test(t, t.Context(), subject, &run.TestOptions{}, 1)); len(got) != 0 {
		t.Errorf("%v are covered, want none", got)
	}

	store, err := lastseen.New(subject.Storage)
	if err != nil {
		t.Fatal(err)
	}

	of := parts["a"]
	if found := store.Compare("a", &of, nil); len(found.Parts) == 0 {
		t.Errorf("noted was %+v, want what the second run saw", found)
	}
}

// The run comes to nothing if the old pass of one check cannot be deleted.
func TestNothingIsNotedOfARunThatIsRefused(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedProject.copy(t))
	p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen)

	subject := p.choose(t)
	parts := partsOf(p.test(t, t.Context(), subject, &run.TestOptions{}, 0))

	if err := subject.Release(); err != nil {
		t.Fatal(err)
	}

	// The check is the last one to begin.
	pass := filepath.Join(ask(t, subject.Storage.PassesDir), parts["free"].Fingerprint.String())
	p.spoil(t, pass)

	if err := os.RemoveAll(ask(t, subject.Storage.LastSeenDir)); err != nil {
		t.Fatal(err)
	}

	subject = p.choose(t)

	outcome := p.test(t, t.Context(), subject, &run.TestOptions{}, 4)
	if !errors.Is(outcome.Record.Err, engine.ErrNotBegun) || !strings.Contains(outcome.Record.Err.Error(), `"free"`) {
		t.Errorf("Err = %v, want that free could not begin", outcome.Record.Err)
	}

	assertSeen(t, subject.Storage, nil, time.Time{})
}

func TestWhatCannotBeNotedIsAWarning(t *testing.T) {
	t.Parallel()

	p := newPrinted(t, printedProject.copy(t))
	p.options.Environ = append(p.repo.Environ(), "SEEN="+p.seen)

	subject := p.choose(t)
	folder := ask(t, subject.Storage.LastSeenDir)
	p.spoil(t, folder)

	outcome := p.test(t, t.Context(), subject, &run.TestOptions{}, 0)
	if len(outcome.Warnings) != 1 || !strings.Contains(outcome.Warnings[0].Error(), "It changes no result: ") || !strings.Contains(outcome.Warnings[0].Error(), folder) {
		t.Errorf("warnings = %v, want one with %q", outcome.Warnings, folder)
	}
}
