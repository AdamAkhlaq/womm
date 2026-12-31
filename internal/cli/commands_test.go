package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	headHash = "3f9c2ab000000000000000000000000000000000"
	baseHash = "77aa01e000000000000000000000000000000000"
)

// lostCopy is what a comparison finds when the whole clean copy is gone.
var lostCopy = []cleancopy.Change{{Kind: cleancopy.RemovedOrReplaced}}

func TestHeader(t *testing.T) {
	t.Parallel()

	for want, subject := range map[string]*run.Subject{
		"feature @ 3f9c2ab  (contains main @ 77aa01e)": {
			Decision: &base.Decision{Head: git.Head{Commit: headHash, Branch: "feature"}, Base: "main"}, Snapshot: snapshot.Snapshot{Base: baseHash, OwnFiles: true},
		},
		"feature<U+202E> @ 3f9c2ab, merged with main @ 77aa01e": {
			Decision: &base.Decision{Head: git.Head{Commit: headHash, Branch: "feature\u202e"}, Base: "main"}, Snapshot: snapshot.Snapshot{Base: baseHash},
		},
		"main @ 3f9c2ab": {
			Decision: &base.Decision{Head: git.Head{Commit: headHash, Branch: "main"}, Base: "main", Reason: base.ReasonOnBase}, Snapshot: snapshot.Snapshot{OwnFiles: true},
		},
		"feature @ 3f9c2ab  (the base is none)": {
			Decision: &base.Decision{Head: git.Head{Commit: headHash, Branch: "feature"}, Reason: base.ReasonNoBase}, Snapshot: snapshot.Snapshot{OwnFiles: true},
		},
		"3f9c2ab  (HEAD is detached)": {
			Decision: &base.Decision{Head: git.Head{Commit: headHash}, Reason: base.ReasonDetached}, Snapshot: snapshot.Snapshot{OwnFiles: true},
		},
		"feature @ 3f9c2ab, with your files as they are now": {
			Decision: &base.Decision{Head: git.Head{Commit: headHash, Branch: "feature"}}, Snapshot: snapshot.Snapshot{Kind: snapshot.WorkInProgress},
		},
		"3f9c2ab  (your files are those of the commit)": {
			Decision: &base.Decision{Head: git.Head{Commit: headHash}}, Snapshot: snapshot.Snapshot{Kind: snapshot.WorkInProgress, OwnFiles: true},
		},
	} {
		var shown strings.Builder

		(&summary{out: &output{to: &shown}, subject: subject}).header()

		if shown.String() != "womm  "+want+"\n\n" {
			t.Errorf("the header %q, want %q", shown.String(), want)
		}
	}
}

func TestDescribe(t *testing.T) {
	t.Parallel()

	started := time.Unix(1, 0)
	now := started.Add(100 * 24 * time.Hour)

	for want, result := range map[string]engine.Result{
		"✓ 8m 31s":                         {State: engine.Passed, Started: started, Duration: 8*time.Minute + 31*time.Second + 900*time.Millisecond},
		"✗ 1h 0m 7s, exit 1":               {State: engine.Failed, ExitCode: 1, Started: started, Duration: time.Hour + 7*time.Second},
		"✗ 4s, ended by signal 9 (killed)": {State: engine.Failed, ExitCode: -1, Signal: 9, Started: started, Duration: 4 * time.Second},
		"✗ 4s, timed out":                  {State: engine.TimedOut, Started: started, Duration: 4 * time.Second},
		"✗ 4s, interrupted":                {State: engine.Interrupted, Started: started, Duration: 4 * time.Second},
		"✗ 4s, does not count, because files changed or could not be compared": {State: engine.Unverified, Started: started, Duration: 4 * time.Second},
		"✓ reused, same files as 2 hours ago":                                  reusedCheck("unit", now.Add(-2*time.Hour)),
		"~ advisory, reused, same files as 2 hours ago":                        {State: engine.Reused, Advisory: true, Reused: &passes.Record{Started: now.Add(-2 * time.Hour)}},
		"- not selected":             {State: engine.NotSelected, Advisory: true},
		"~ advisory, exit 0":         {State: engine.Passed, Advisory: true, Started: started},
		"~ advisory, timed out":      {State: engine.TimedOut, Advisory: true, Started: started},
		"✗ failed before it started": {State: engine.Failed},
		"- could not be started":     {State: engine.NotStarted},
		"- not started, interrupted": {State: engine.Interrupted},
		"- not started, because files changed or could not be compared": {State: engine.Unverified},
		"- not started, because before command 2 did not pass":          {State: engine.Blocked, By: runlog.Before(2)},
	} {
		if got := markOf(&result, false).text(false) + " " + describe(&result, now); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestAgo(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		age  time.Duration
		want string
	}{
		// The clock was set back.
		{-time.Hour, "less than a minute ago"},
		{59 * time.Second, "less than a minute ago"},
		{time.Minute, "1 minute ago"},
		{time.Hour - 1, "59 minutes ago"},
		{time.Hour, "1 hour ago"},
		{3*time.Hour - 1, "2 hours ago"},
		{26 * time.Hour, "26 hours ago"},
		{48*time.Hour - 1, "47 hours ago"},
		{48 * time.Hour, "2 days ago"},
		{400 * 24 * time.Hour, "400 days ago"},
	} {
		if got := ago(tt.age); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.age, got, tt.want)
		}
	}
}

func TestProgress(t *testing.T) {
	t.Parallel()

	var out strings.Builder

	now := time.Unix(100_000, 0)
	shown := &summary{out: &output{to: &out}, now: now}

	for _, state := range []engine.State{engine.Restoring, engine.SetupRestored, engine.Running, engine.Saving, engine.Passed} {
		result := ended(runlog.Setup(), state)
		shown.progress(&result)
	}

	for _, state := range []engine.State{engine.Failed, engine.Interrupted} {
		shown.progress(&engine.Result{Command: runlog.After(1), State: state})
	}

	for _, state := range []engine.State{engine.NotStarted, engine.Restoring, engine.NotStarted, engine.Restoring, engine.Running} {
		shown.progress(&engine.Result{Command: runlog.Setup(), State: state})
	}

	unit := reusedCheck("unit", now.Add(-time.Hour))
	shown.progress(&unit)

	want := "  setup is being restored from an earlier run\n  setup reused\n  setup started\n  setup is being saved for later runs\n  setup ended: 0s\n" +
		"  after command 1: failed before it started\n  after command 1: not started, interrupted\n" +
		"  setup: could not be started\n  setup is being restored from an earlier run\n  setup could not be reused, so womm begins again\n  setup started\n" +
		"  unit: reused, same files as 1 hour ago\n"
	if out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
}

func TestCommands(t *testing.T) {
	t.Parallel()

	p := newProject(t)

	place, err := storage.Open(p.cache, &git.Repository{Root: p.repo.Dir(), CommonDir: p.repo.Dir() + "/.git"})
	if err != nil {
		t.Fatal(err)
	}

	started := p.startRun(t, p.repo.Dir(), firstID)
	writeLog(t, started, runlog.Before(2), "\x1b[31mone\n")
	writeLog(t, started, runlog.Check("unit"), strings.Repeat("early\n", 5)+strings.Repeat("late\n", 40))
	writeLog(t, started, runlog.Check("quiet"), "")
	// The last run is another one by now.
	writeLog(t, p.startRun(t, p.repo.Dir(), secondID), runlog.Check("unit"), "wrong\n")

	advisory := ended(runlog.Check("review"), engine.Failed)
	advisory.Advisory = true
	unit := ended(runlog.Check("unit"), engine.Failed)
	now := time.Unix(100_000, 0)
	noFolder := engine.Result{Command: runlog.Check("nodir"), State: engine.Failed, Err: errors.New("no folder")}

	for name, tt := range map[string]struct {
		runID  string
		record engine.Record
		want   string
	}{
		"every kind": {
			firstID,
			engine.Record{
				Versions: []engine.Result{ended(runlog.Versions(1), engine.Passed)}, Setup: []engine.Result{ended(runlog.Setup(), engine.Passed)},
				Before: []engine.Result{ended(runlog.Before(1), engine.Passed)},
				Checks: []engine.Result{ended(runlog.Check("lint"), engine.Passed), advisory, noFolder}, After: []engine.Result{ended(runlog.After(1), engine.Passed)},
			},
			"\n  ✓ versions command 1   0s\n  ✓ setup                0s\n  ✓ before command 1     0s\n  ✓ lint                 0s\n" +
				"  ~ review               advisory, exit 1\n  ✗ nodir                failed before it started\n  ✓ after command 1      0s\n\n",
		},
		"failed": {
			firstID,
			engine.Record{
				Checks: []engine.Result{unit, ended(runlog.Check("quiet"), engine.TimedOut)}, After: []engine.Result{ended(runlog.After(1), engine.Failed)},
				Changed: []cleancopy.Change{{Path: "a", Kind: cleancopy.Missing}, {Path: "b", Kind: cleancopy.OtherKind, Detail: "a link"}},
			},
			"\n  ✗ unit              0s, exit 1\n  ✗ quiet             0s, timed out\n  ~ after command 1   0s, exit 1\n" +
				"\nThe clean copy no longer matched the commit during the checks, so no check that was running counts:\n  \"a\" is missing\n  \"b\" is now a link\n" +
				"\nunit, last 40 of 45 lines:\n" + strings.Repeat("  late\n", 40) + "  full log: womm logs unit\n" +
				"\nquiet printed nothing.\n\nafter command 1: its output could not be shown: ",
		},
		"before failed": {
			firstID,
			engine.Record{
				Before: []engine.Result{ended(runlog.Before(2), engine.Failed)}, Checks: []engine.Result{{Command: runlog.Check("lint"), State: engine.Blocked, By: runlog.Before(2)}},
			},
			"\n  ✗ before command 2   0s, exit 1\n  - lint               not started, because before command 2 did not pass\n" +
				"\nbefore command 2, its output:\n  one\n  full log: womm logs \"before command 2\"\n\n",
		},
		"before changed files": {
			firstID,
			engine.Record{Checks: []engine.Result{{Command: runlog.Check("lint"), State: engine.Unverified}}, Changed: []cleancopy.Change{{Path: "x", Kind: cleancopy.Missing}}, ChangedBefore: true},
			"\n  - lint   not started, because files changed or could not be compared\n" +
				"\nThe clean copy no longer matched the commit before the first check, so none was started:\n  \"x\" is missing\n\n",
		},
		"copy moved": {
			firstID,
			engine.Record{Checks: []engine.Result{{Command: runlog.Check("lint"), State: engine.Unverified}}, Changed: lostCopy, ChangedBefore: true},
			"\n  - lint   not started, because files changed or could not be compared\n" +
				"\nThe clean copy no longer matched the commit before the first check, so none was started:\n  the clean copy itself was removed or replaced\n" +
				"If a command moved the copy, it still holds the `copy` files where it is now, and womm does not remove it. Look for it and delete it.\n\n",
		},
		"setup reused": {
			firstID,
			engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.SetupRestored)}},
			"\n  ✓ setup   reused\n\n",
		},
		"checks reused": {
			firstID,
			engine.Record{
				Setup:  []engine.Result{ended(runlog.Setup(), engine.SetupRestored)},
				Checks: []engine.Result{ended(runlog.Check("lint"), engine.Passed), reusedCheck("unit", now.Add(-2*time.Hour))},
			},
			"\n  ✓ setup   reused\n  ✓ lint    0s\n  ✓ unit    reused, same files as 2 hours ago\n\n",
		},
		"setup not kept": {
			firstID,
			engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Passed)}, Cache: engine.CacheRecord{NotRestored: "none fits", NotSaved: "it is empty"}},
			"\n  ✓ setup   0s\n\nsetup was not reused: none fits.\n\nsetup was not saved for later runs: it is empty.\n\n",
		},
		"logs removed": {"rcccccccccccc", engine.Record{Checks: []engine.Result{unit}}, "\n  ✗ unit   0s, exit 1\n\nunit: its output could not be shown: the logs of the last run were removed "},
	} {
		var out strings.Builder

		(&summary{out: &output{to: &out}, now: now, subject: &run.Subject{Storage: place, Config: &config.Config{Copy: []string{".env"}}}}).commands(&run.Outcome{RunID: tt.runID, Record: &tt.record})

		cut := strings.HasSuffix(tt.want, "shown: ") || strings.HasSuffix(tt.want, "removed ")
		if got := out.String(); !strings.HasPrefix(got, tt.want) || !cut && got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func TestAdviceOnLoss(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		changed []cleancopy.Change
		copied  []string
		want    bool
	}{
		{lostCopy, []string{".env"}, true},
		{lostCopy, nil, false},
		// The copy is where it was, and womm removes it.
		{[]cleancopy.Change{{Kind: cleancopy.Unreadable, Detail: "permission denied"}}, []string{".env"}, false},
		// A file can have any name.
		{[]cleancopy.Change{{Path: lostCopy[0].String(), Kind: cleancopy.Missing}}, []string{".env"}, false},
	} {
		if got := adviceOnLoss(tt.changed, &config.Config{Copy: tt.copied}); (got != "") != tt.want {
			t.Errorf("%+v, with the `copy` files %q: the advice %q", tt.changed, tt.copied, got)
		}
	}
}
