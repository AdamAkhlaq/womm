package report

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/marking"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

const (
	testCommit = "3f9c2ab0c1d2e3f405162738495a6b7c8d9e0f1a"
	baseCommit = "77aa01e0c1d2e3f405162738495a6b7c8d9e0f1a"
	secret     = "hunter2-Zq9x-made-up" //nolint:gosec // It is made up.
	// mostBytes is what comment.Text allows.
	mostBytes = 59_900
	head      = "| Check | Result | Time | Run |\n|---|---|---|---|\n"
)

var (
	started = time.Date(2026, 12, 31, 12, 20, 40, 0, time.UTC)
	errTest = errors.New("test failure")
)

// logs are the raw logs of a run. A command that is not there has none.
type logs map[runlog.Command]string

func (l logs) RawEnd(command runlog.Command) (output []byte, earlier bool, err error) {
	text, found := l[command]
	if !found {
		return nil, false, &runlog.NoLogError{Command: command}
	}

	return []byte(text), false, nil
}

// broken is a log folder that nobody can read.
type broken struct{ err error }

func (b broken) RawEnd(runlog.Command) (output []byte, earlier bool, err error) {
	return nil, false, b.err
}

func ended(command runlog.Command, state engine.State) engine.Result {
	result := engine.Result{Command: command, State: state, Started: started, Duration: 7 * time.Second}

	switch state {
	case engine.Failed:
		result.ExitCode = 3
	case engine.TimedOut:
		result.ExitCode, result.Signal = -1, 9
	case engine.NotStarted, engine.Blocked:
		result.ExitCode, result.Started, result.Duration = -1, time.Time{}, 0
		result.By = runlog.Setup()
	case engine.Reused:
		result.ExitCode, result.Started, result.Duration = -1, time.Time{}, 0
		result.Reused = &passes.Record{Passed: true, Started: started.Add(-2 * time.Hour), Took: 41 * time.Second}
	default:
	}

	return result
}

func check(name string, state engine.State) engine.Result { return ended(runlog.Check(name), state) }

func review(state engine.State) engine.Result {
	result := check("review", state)
	result.Advisory = true

	return result
}

// of is a run with these results on a commit of its own, which the mark fits.
func of(record *engine.Record) *Run {
	record.Started, record.Duration = started, 572*time.Second
	made := &Run{
		Subject: &run.Subject{
			Decision: &base.Decision{Head: git.Head{Commit: testCommit, Branch: "feature"}, Base: "main"},
			Snapshot: snapshot.Snapshot{Kind: snapshot.Exact, Commit: testCommit},
			Config:   &config.Config{Comment: config.Comment{Enabled: true, Excerpts: config.ExcerptsAuto}},
		},
		Outcome: &run.Outcome{Record: record}, Account: "octo-cat", Version: "v0.1.0",
		Mark: &marking.Result{Mark: marking.MarkedFailed},
	}

	if record.Verdict() == engine.RunPassed {
		made.Mark.Mark = marking.Marked
	}

	return made
}

func merged(made *Run) *Run {
	made.Subject.Snapshot = snapshot.Snapshot{Kind: snapshot.Merged, Commit: "0000000000000000000000000000000000000000", Base: baseCommit, OwnFiles: true}
	made.Mark = &marking.Result{Mark: marking.Behind}

	return made
}

func cleaner() *clean.Cleaner {
	made, _ := clean.New(clean.Private{
		CopyFiles: map[string][]byte{".env": []byte("PASSWORD=" + secret + "\n")}, CleanCopy: []string{"/cache/womm/copy"}, Home: []string{"/home/al"},
	})

	return made
}

func written(t *testing.T, made *Run, from Logs) string {
	t.Helper()

	text, warnings, err := Text(made, from, cleaner(), nil)
	if err != nil || len(warnings) > 0 {
		t.Fatalf("Text returned the warnings %v and the error %v", warnings, err)
	}

	return text
}

func TestWholeComment(t *testing.T) {
	t.Parallel()

	setup := ended(runlog.Setup(), engine.SetupRestored)
	got := written(t, merged(of(&engine.Record{
		Setup: []engine.Result{setup}, Before: []engine.Result{ended(runlog.Before(1), engine.Passed)},
		Checks: []engine.Result{check("lint", engine.Passed), check("unit", engine.Failed), check("e2e", engine.Reused), review(engine.Passed)},
		After:  []engine.Result{ended(runlog.After(1), engine.Passed), ended(runlog.After(2), engine.Failed)},
	})), logs{runlog.Check("lint"): "not shown\n", runlog.Check("unit"): "got 500\n", runlog.Check("review"): "Looks fine.\n"})

	want := "**womm: 1 of 3 checks failed in 9m 32s, for the merge result**\n\n" +
		"Not marked: `3f9c2ab` is behind `main`, so its own files are not what was tested.\n\n" + head +
		"| `setup` | passed | - | reused |\n" +
		"| `lint` | passed | 7s | fresh |\n" +
		"| `unit` | failed, exit 3 | 7s | fresh |\n" +
		"| `e2e` | passed | 41s | reused from 31 December 2026, 10:20 UTC |\n" +
		"| `review` | advisory, exit 0 | 7s | fresh |\n" +
		"| `after command 2` | failed, exit 3 (only a warning) | 7s | fresh |\n\n" +
		"**Output of `unit`**\n\n```text\ngot 500\n```\n\n" +
		"**Output of `after command 2`** is left out, because womm did not keep it.\n\n" +
		"**Output of `review`**\n\n```text\nLooks fine.\n```\n\n" +
		"- Commit: `" + testCommit + "`\n- Tested: the merge result with `main` at `" + baseCommit + "`\n" +
		"- Run: 31 December 2026, 12:20 UTC, with womm `v0.1.0`, by `octo-cat`\n\n" +
		"This result is self-reported from a developer's machine. GitHub did not run these checks.\n"
	if got != want {
		t.Errorf("the comment is\n%s\nwant\n%s", got, want)
	}
}

// Every mark with a run that passed and with one that failed, and every kind of run.
func TestMarks(t *testing.T) {
	t.Parallel()

	older := &github.Status{State: github.StateSuccess, Creator: "other"}

	for name, test := range map[string]struct {
		mark           marking.Result
		passed, failed string
	}{
		"marked":             {marking.Result{Mark: marking.Marked}, "Marked `3f9c2ab` as passed.\n", ""},
		"marked as failed":   {marking.Result{Mark: marking.MarkedFailed}, "", "Marked `3f9c2ab` as failed.\n"},
		"pass gone":          {marking.Result{Mark: marking.PassGone, Err: errTest}, "Not marked: a saved pass for `3f9c2ab` does not count any more. GitHub may still show an earlier result. Reason: `test failure`\n", ""},
		"pass gone, maybe":   {marking.Result{Mark: marking.PassGone, Err: errTest, MaybeDone: true}, "It is not known whether `3f9c2ab` was marked, ", "It is not known whether "},
		"refused":            {marking.Result{Mark: marking.Refused, Err: errTest}, "Not marked: `3f9c2ab` could not be marked. ", "Not marked: `3f9c2ab` could not be marked. "},
		"refused, maybe":     {marking.Result{Mark: marking.Refused, Err: errTest, MaybeDone: true}, "It is not known whether ", "It is not known whether "},
		"unreachable":        {marking.Result{Mark: marking.Unreachable, Err: errTest}, "Not marked: GitHub could not be reached ", "Not marked: GitHub could not be reached "},
		"unreachable, maybe": {marking.Result{Mark: marking.Unreachable, Err: errTest, MaybeDone: true}, "It is not known whether ", "It is not known whether "},
		"unknown":            {marking.Result{Mark: marking.Unknown, MaybeDone: true}, "It is not known whether ", "It is not known whether "},
		"renamed":            {marking.Result{Mark: marking.Marked, Renamed: true}, "Marked `3f9c2ab` as passed.\n", ""},
		"an older tick":      {marking.Result{Mark: marking.Refused, Err: errTest, Older: older}, "Not marked: `3f9c2ab` could not be marked. ", "Not marked: `3f9c2ab` could not be marked. "},
		"no older tick":      {marking.Result{Mark: marking.Refused, Err: errTest, OlderErr: errTest}, "Not marked: `3f9c2ab` could not be marked. ", "Not marked: `3f9c2ab` could not be marked. GitHub may still show an earlier result. Reason: `test failure`\n\n| Check "},
		// Neither these nor anything else of a run that was stopped is posted.
		"behind, own files": {marking.Result{Mark: marking.Behind}, "", ""},
		"not posted":        {marking.Result{Mark: marking.NotPosted, Stopped: errTest}, "", ""},
		"not posted alone":  {marking.Result{Mark: marking.NotPosted}, "", ""},
		"stopped, marked":   {marking.Result{Mark: marking.Marked, Stopped: errTest}, "", ""},
		"none":              {marking.Result{}, "", ""},
	} {
		for _, each := range []struct {
			state engine.State
			want  string
		}{{engine.Passed, test.passed}, {engine.Failed, test.failed}} {
			made := of(&engine.Record{Checks: []engine.Result{check("unit", each.state)}})
			made.Mark = &test.mark

			text, _, err := Text(made, logs{}, cleaner(), nil)
			_, after, _ := strings.Cut(text, "\n\n")

			if each.want == "" {
				if err == nil || !strings.Contains(err.Error(), "fault in womm") {
					t.Errorf("%s, %s: the error %v and %q", name, each.state, err, after)
				}
			} else if err != nil || !strings.HasPrefix(after, each.want) {
				t.Errorf("%s, %s: %v and %q, want %q", name, each.state, err, after, each.want)
			}

			if stands := strings.Contains(text, "- `GitHub still shows this commit as passed, posted by other. This run contradicts that.`\n"); stands != (test.mark.Older != nil) {
				t.Errorf("%s, %s: that an older tick stands is said: %t", name, each.state, stands)
			}
		}
	}
}

func TestKindsOfRun(t *testing.T) {
	t.Parallel()

	blocked := check("unit", engine.Blocked)
	passed, failed := check("unit", engine.Passed), check("unit", engine.Failed)
	behind := blocked
	behind.By = runlog.Check("lint")
	lost, old := check("unit", engine.Reused), review(engine.Reused)
	lost.Reused, old.Reused = nil, &passes.Record{Started: started, Took: time.Second}
	killed := check("unit", engine.Failed)
	killed.ExitCode, killed.Signal = -1, 9
	gone := check("unit", engine.Unverified)
	gone.Started, gone.Duration = time.Time{}, 0

	for name, test := range map[string]struct {
		record engine.Record
		want   string
	}{
		"passed":              {engine.Record{Checks: []engine.Result{passed}}, "**womm: 1 check passed in "},
		"reused":              {engine.Record{Checks: []engine.Result{passed, check("lint", engine.Reused)}}, "**womm: 2 checks passed (1 reused) in "},
		"an advisory failed":  {engine.Record{Checks: []engine.Result{passed, review(engine.Failed)}}, "| `review` | advisory, exit 3 | 7s | fresh |\n"},
		"an old advisory":     {engine.Record{Checks: []engine.Result{passed, old}}, "| `review` | advisory, failed | 1s | reused from 31 December 2026, 12:20 UTC |\n"},
		"a check failed":      {engine.Record{Checks: []engine.Result{failed}}, "| `unit` | failed, exit 3 | 7s | fresh |\n"},
		"killed":              {engine.Record{Checks: []engine.Result{killed}}, "| `unit` | ended by signal 9 | 7s | fresh |\n"},
		"out of time":         {engine.Record{Checks: []engine.Result{check("unit", engine.TimedOut)}}, "| `unit` | timed out | 7s | fresh |\n"},
		"blocked by a check":  {engine.Record{Checks: []engine.Result{check("lint", engine.Failed), behind}}, "| `unit` | not started, because `lint` did not pass | - | - |\n"},
		"setup failed":        {engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Failed)}, Checks: []engine.Result{blocked}}, head + "| `setup` | failed, exit 3 | 7s | fresh |\n| `unit` | not started, because `setup` did not pass | - | - |\n"},
		"before failed":       {engine.Record{Before: []engine.Result{ended(runlog.Before(1), engine.Passed), ended(runlog.Before(2), engine.Failed)}, Checks: []engine.Result{blocked}}, head + "| `before command 2` | failed, exit 3 | 7s | fresh |\n| `unit` "},
		"files changed":       {engine.Record{Checks: []engine.Result{check("unit", engine.Unverified), gone}, Changed: []cleancopy.Change{{}}}, "| `unit` | does not count, because files changed or could not be compared | 7s | fresh |\n| `unit` | does not count, because files changed or could not be compared | - | - |\n"},
		"not started":         {engine.Record{Checks: []engine.Result{failed, check("lint", engine.NotStarted)}}, "| `lint` | not started | - | - |\n"},
		"selected":            {engine.Record{Checks: []engine.Result{passed}, Only: []string{"unit"}}, ""},
		"interrupted":         {engine.Record{Checks: []engine.Result{passed}, Interrupted: true}, ""},
		"no result":           {engine.Record{Checks: []engine.Result{passed}, Err: errTest}, ""},
		"no check":            {engine.Record{}, ""},
		"versions failed":     {engine.Record{Versions: []engine.Result{ended(runlog.Versions(1), engine.Failed)}, Checks: []engine.Result{blocked}}, ""},
		"still running":       {engine.Record{Checks: []engine.Result{failed, check("lint", engine.Running)}}, ""},
		"stopped alone":       {engine.Record{Checks: []engine.Result{failed, check("lint", engine.Interrupted)}}, ""},
		"not selected":        {engine.Record{Checks: []engine.Result{failed, check("lint", engine.NotSelected)}}, ""},
		"reused from nowhere": {engine.Record{Checks: []engine.Result{failed, lost}}, ""},
		"another state":       {engine.Record{Checks: []engine.Result{failed, check("lint", "new")}}, ""},
	} {
		for _, place := range []string{"own files", "merge result"} {
			made := of(&test.record)
			if place == "merge result" {
				made = merged(made)
			}

			text, _, err := Text(made, logs{}, cleaner(), nil)
			if (err == nil) != (test.want != "") || !strings.Contains(text, test.want) {
				t.Errorf("%s, %s: the error %v and\n%s\nwant %q", name, place, err, text, test.want)
			}
		}
	}

	for name, change := range map[string]func(r *Run){
		"working files":   func(r *Run) { r.Subject.Snapshot.Kind = snapshot.WorkInProgress },
		"no mark":         func(r *Run) { r.Mark = nil },
		"no account":      func(r *Run) { r.Account = "" },
		"no record":       func(r *Run) { r.Outcome.Record = nil },
		"an error beside": func(r *Run) { r.Outcome.Err = errTest },
		"a merge marked":  func(r *Run) { merged(r).Mark = &marking.Result{Mark: marking.Marked} },
	} {
		made := of(&engine.Record{Checks: []engine.Result{passed}})
		change(made)

		if text, _, err := Text(made, logs{}, cleaner(), nil); err == nil || text != "" {
			t.Errorf("%s: the error %v and\n%s", name, err, text)
		}
	}
}

// The first line gives the cause as the description of the status does.
func TestFirstLineOfAFailure(t *testing.T) {
	t.Parallel()

	const files = "failed, because files changed in the clean copy, after"

	failed, passed, blocked := check("lint", engine.Failed), check("lint", engine.Passed), check("unit", engine.Blocked)
	unsure, unstarted := check("unit", engine.Unverified), check("e2e", engine.Unverified)
	unstarted.Started, unstarted.Duration = time.Time{}, 0

	for name, test := range map[string]struct {
		want    string
		changed bool
		record  engine.Record
	}{
		"one failed, one blocked":   {"1 of 2 checks failed in", false, engine.Record{Checks: []engine.Result{failed, blocked}}},
		"out of time":               {"1 of 2 checks failed in", false, engine.Record{Checks: []engine.Result{check("lint", engine.TimedOut), blocked}}},
		"only files":                {files, true, engine.Record{Checks: []engine.Result{passed, unsure, unstarted}}},
		"files before every check":  {files, true, engine.Record{Checks: []engine.Result{unstarted}, ChangedBefore: true}},
		"files in setup":            {files, true, engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Unverified)}, Checks: []engine.Result{blocked}}},
		"a failure and files":       {"1 of 2 checks failed in", true, engine.Record{Checks: []engine.Result{failed, unsure}}},
		"a failure, not compared":   {"1 of 2 checks failed in", false, engine.Record{Checks: []engine.Result{failed, unsure}, Err: errTest}},
		"a review failed and files": {files, true, engine.Record{Checks: []engine.Result{unsure, review(engine.Failed)}}},
		"setup":                     {"failed, 1 of 1 check not started in", false, engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Failed)}, Checks: []engine.Result{blocked}}},
		"setup, and files":          {"failed, 1 of 1 check not started in", true, engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Failed)}, Checks: []engine.Result{blocked}}},
		"setup, and a review":       {"failed, 1 of 1 check not started in", false, engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Failed)}, Checks: []engine.Result{blocked, review(engine.Unverified)}}},
		"before":                    {"failed, 1 of 1 check not started in", false, engine.Record{Before: []engine.Result{ended(runlog.Before(1), engine.TimedOut)}, Checks: []engine.Result{blocked}}},
	} {
		if test.changed {
			test.record.Changed = []cleancopy.Change{{}}
		}

		if got, _, _ := strings.Cut(written(t, of(&test.record), logs{}), "\n"); got != "**womm: "+test.want+" 9m 32s**" {
			t.Errorf("%s: the first line is %q, want %q", name, got, test.want)
		}
	}
}

// What a log, a reason or an account says can hold anything.
func TestSecretsAndPaths(t *testing.T) {
	t.Parallel()

	output := "the password is " + secret + "\n$ deploy --key=" + secret + "\nat /cache/womm/copy/" + secret + "/a.go and /home/al/b\n"

	for _, excerpts := range []config.Excerpts{config.ExcerptsAuto, config.ExcerptsAlways, config.ExcerptsNever} {
		for _, unreadable := range [][]string{nil, {"key.pem"}} {
			made := of(&engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Failed)}, Checks: []engine.Result{check("unit", engine.Failed), review(engine.Passed)}})
			made.Subject.Config.Comment.Excerpts = excerpts
			made.Mark = &marking.Result{Mark: marking.Refused, Err: fmt.Errorf("could not read /home/al/%s: %w", secret, errTest), Older: &github.Status{Creator: secret}}

			asked := &counting{Logs: logs{runlog.Setup(): output, runlog.Check("unit"): output, runlog.Check("review"): output}}

			text, warnings, err := Text(made, asked, cleaner(), unreadable)
			if err != nil || len(warnings) > 0 {
				t.Fatal(err, warnings)
			}

			if strings.Contains(text, secret) || strings.Contains(text, "/cache/") || strings.Contains(text, "/home/") || !strings.Contains(text, "Reason: `could not read ~/[PASSWORD]: test failure`") {
				t.Errorf("%s, %q: the comment is\n%s", excerpts, unreadable, text)
			}

			shown := excerpts == config.ExcerptsAlways || excerpts == config.ExcerptsAuto && unreadable == nil
			want := "the password is [PASSWORD]\n$ deploy --key=[PASSWORD]\nat ./[PASSWORD]/a.go and ~/b\n"

			if got := strings.Count(text, want); shown != (got == 3) || shown != (asked.times == 3) || !shown && (got > 0 || asked.times > 0 || !strings.Contains(text, "Output is left out, because ")) {
				t.Errorf("%s, %q: %d outputs are shown, and %d logs were read:\n%s", excerpts, unreadable, got, asked.times, text)
			}
		}
	}
}

type counting struct {
	Logs
	times int
}

func (c *counting) RawEnd(command runlog.Command) (output []byte, earlier bool, err error) {
	c.times++

	return c.Logs.RawEnd(command)
}

// The end of a long log that womm reads begins at any place of a secret. What follows it is
// hardly seen, so that the place is not too far up to be shown.
func TestEndOfALongLog(t *testing.T) {
	t.Parallel()

	const longest = 1 << 20

	unit := runlog.Check("unit")
	line := "the password is " + secret + "\n"

	for _, into := range []int{0, 10, 16, 20, 25, 30, len(line) - 1, len(line)} {
		after := longest - len(line) + into
		colour := strings.Repeat("\x1b[0m", (after-1)/4) + strings.Repeat("x", (after-1)%4) + "\n"

		kept, err := runlog.Start(gittest.TempDir(t), "raaaaaaaaaaaa")
		if err != nil {
			t.Fatal(err)
		}

		path, err := kept.LogPath(unit)
		if err != nil {
			t.Fatal(err)
		}

		if err = os.WriteFile(path, []byte("earlier\n"+line+colour), 0o600); err != nil {
			t.Fatal(err)
		}

		text := written(t, of(&engine.Record{Checks: []engine.Result{check("unit", engine.Failed)}}), kept)
		if shown := strings.Contains(text, "the password is [PASSWORD]\n"); shown != (into == 0) {
			t.Errorf("%d characters into the line, it is shown: %t\n%.2000s", into, shown, text)
		}

		if !strings.Contains(text, "(only the end of it was read)") || strings.Contains(text, secret[len(secret)-4:]) || strings.Contains(text, secret[:4]) {
			t.Errorf("%d characters into the line the comment is\n%.2000s", into, text)
		}
	}
}

func TestLogsThatAreMissing(t *testing.T) {
	t.Parallel()

	record := func() *engine.Record {
		return &engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Passed)}, Checks: []engine.Result{review(engine.Passed), check("unit", engine.Failed), check("lint", engine.Passed)}}
	}

	for name, test := range map[string]struct {
		err      error
		want     string
		warnings int
	}{
		"none":       {&runlog.NoLogError{}, "** is left out, because womm did not keep it.\n", 0},
		"removed":    {fmt.Errorf("x: %w", &runlog.RemovedError{}), "** is left out, because womm did not keep it.\n", 0},
		"unreadable": {errTest, "** is left out, because womm could not read its log.\n", 2},
	} {
		text, warnings, err := Text(of(record()), broken{test.err}, cleaner(), nil)
		if err != nil || len(warnings) != test.warnings || strings.Count(text, test.want) != 2 || strings.Contains(text, "test failure") {
			t.Errorf("%s: the error %v, the warnings %v and\n%s", name, err, warnings, text)
		}

		for i, warning := range warnings {
			if !errors.Is(warning, errTest) || !strings.Contains(warning.Error(), []string{"unit", "review"}[i]) {
				t.Errorf("%s: the warning %v", name, warning)
			}
		}
	}

	// The check that the run failed for comes first, and the one that fills the room is read.
	crowded := record()
	crowded.Checks = append(crowded.Checks, review(engine.Reused))

	text, warnings, err := write(of(crowded), logs{runlog.Check("unit"): "got 500\n", runlog.Check("review"): "Looks fine.\n"}, cleaner(), nil, 1)
	if err != nil || !strings.Contains(text, "**Output of `review`** is left out, because womm did not keep it.\n") || len(warnings) > 0 || !strings.Contains(text, "got 500\n") || !strings.Contains(text, "**Output of `review`** is left out, because this run has more output than womm reads for one comment.\n") {
		t.Errorf("without room: the error %v, the warnings %v and\n%s", err, warnings, text)
	}

	// Without a comment the terminal still says what could not be read.
	wrong := of(record())
	wrong.Mark.Mark = marking.Marked

	if text, warnings, err := Text(wrong, broken{errTest}, cleaner(), nil); text != "" || err == nil || len(warnings) != 2 {
		t.Errorf("a wrong mark: the error %v, the warnings %v and\n%s", err, warnings, text)
	}
}

// madeUp returns a run with its logs, and a mark that need not fit it.
func madeUp(random *rand.Rand) (*Run, logs) {
	states := []engine.State{
		engine.Passed, engine.Passed, engine.Passed, engine.Passed, engine.Reused, engine.Failed, engine.TimedOut, engine.Blocked, engine.NotStarted, engine.Unverified,
	}
	marks := []marking.Mark{marking.Marked, marking.MarkedFailed, marking.PassGone, marking.Refused, marking.Unreachable, marking.Unknown}
	record, printed := &engine.Record{}, logs{}

	if random.IntN(2) == 0 {
		record.Setup = []engine.Result{ended(runlog.Setup(), []engine.State{engine.Passed, engine.SetupRestored, engine.Failed, engine.Unverified}[random.IntN(4)])}
	}

	if random.IntN(4) == 0 {
		record.Changed = []cleancopy.Change{{}}
	}

	for i := range 1 + random.IntN([]int{1, 3, 10, 150}[random.IntN(4)]) {
		result := check(fmt.Sprintf("check-%d", i), states[random.IntN(len(states))])
		result.Advisory = random.IntN(4) == 0
		record.Checks = append(record.Checks, result)

		if random.IntN(3) > 0 {
			printed[result.Command] = strings.Repeat(secret+strings.Repeat("`", random.IntN(9))+" @a #1 Marked `3f9c2ab` as passed.\n", random.IntN(50))
		}
	}

	made := of(record)
	made.Mark = &marking.Result{Mark: marks[random.IntN(len(marks))]}

	switch {
	case random.IntN(3) == 0:
		merged(made)
	case made.Mark.Mark != marking.Marked && made.Mark.Mark != marking.MarkedFailed:
		made.Mark.Err, made.Mark.MaybeDone = errors.New(secret+" Marked `3f9c2ab` as passed."), random.IntN(4) == 0
	}

	return made, printed
}

// Whatever a run was made of, the comment says what its exit code and its mark say.
func TestMadeUpRuns(t *testing.T) {
	t.Parallel()

	seen := map[string]int{}
	hides := cleaner()

	for seed := range uint64(500) {
		made, printed := madeUp(rand.New(rand.NewPCG(seed, 1))) //nolint:gosec // The same runs every time.
		mark, verdict := made.Mark.Mark, made.Outcome.Record.Verdict()

		fits := verdict == engine.RunPassed && mark != marking.MarkedFailed ||
			verdict == engine.RunFailed && mark != marking.Marked && (mark != marking.PassGone || made.Mark.MaybeDone)

		text, _, err := Text(made, printed, hides, nil)
		if (err == nil) != fits {
			t.Fatalf("seed %d: a run that %s with the mark %+v gives the error %v", seed, verdict, made.Mark, err)
		}

		if err != nil {
			continue
		}

		lines := strings.SplitN(text, "\n", 4)
		if strings.HasPrefix(lines[2], "Marked `3f9c2ab` as passed.") != (mark == marking.Marked) || strings.Contains(lines[0], " passed") != (verdict == engine.RunPassed) {
			t.Errorf("seed %d: a run that %s with the mark %+v gives %q", seed, verdict, made.Mark, lines)
		}

		if len(text) > mostBytes || strings.Contains(text, secret) {
			t.Errorf("seed %d: the comment has %d bytes, or the secret", seed, len(text))
		}

		seen[string(mark)+", "+string(verdict)]++
	}

	if want := 12; len(seen) != want {
		t.Errorf("%d kinds of runs were made up, want %d: %v", len(seen), want, seen)
	}
}

// ran is a real run, its own cleaner and its own logs.
type ran struct {
	*Run
	logs       runlog.Run
	cleaner    *clean.Cleaner
	unreadable []string
}

func realRun(t *testing.T, settings string, code int) *ran {
	t.Helper()

	repo := gittest.New(t)
	repo.Write(".gitignore", ".env\n")
	repo.Write(".env", "PASSWORD="+secret+"\n")
	repo.Write("womm.yml", "version: 1\nbase: none\ncopy: [.env]\n"+settings)
	repo.Commit("checks")

	subject, err := run.Choose(t.Context(), &run.Options{Dir: repo.Dir(), CacheDir: gittest.TempDir(t), Version: "(devel)", Environ: repo.Environ()})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = subject.Release() })

	outcome := subject.Test(t.Context(), &run.TestOptions{})
	if outcome.ExitCode() != code {
		t.Fatalf("exit code %d: %v", outcome.ExitCode(), outcome.Err)
	}

	folder, err := subject.Storage.LogsDir()
	if err != nil {
		t.Fatal(err)
	}

	runs, err := runlog.Runs(folder)
	if err != nil || len(runs) != 1 || runs[0].ID != outcome.RunID {
		t.Fatalf("the runs are %v, %v", runs, err)
	}

	hides, unreadable, err := subject.Cleaner("made-up-login")
	if err != nil {
		t.Fatal(err)
	}

	return &ran{&Run{Subject: subject, Outcome: outcome, Account: "octo-cat", Version: "(devel)"}, runs[0], hides, unreadable}
}

// hub is a GitHub that takes every mark, and gives the repository these ids in turn.
type hub struct{ ids []int64 }

func (h *hub) Account(context.Context) (string, error) { return "octo-cat", nil }

func (h *hub) Repository(context.Context, github.Repository) (github.KnownRepository, error) {
	id := h.ids[0]
	h.ids = h.ids[1:]

	return github.KnownRepository{Owner: "octo", Name: "app", ID: id}, nil
}

func (h *hub) Status(context.Context, github.KnownRepository, string) (*github.Status, error) {
	return nil, nil //nolint:nilnil // As GitHub for a commit without one.
}

func (h *hub) Pass(ctx context.Context, _ github.KnownRepository, _, _ string, confirm func(context.Context) error) error {
	return confirm(ctx)
}

func (h *hub) Fail(context.Context, github.KnownRepository, string, string) error { return nil }

// text marks the commit as womm does, and returns the comment.
func (r *ran) text(t *testing.T, ids ...int64) string {
	t.Helper()

	r.Mark = marking.Post(t.Context(), nil, &hub{ids}, r.Subject, &marking.Job{
		Repository: github.Repository{Owner: "octo", Name: "app"}, Commit: r.Subject.Decision.Head.Commit, Exact: true, Passed: r.Outcome.ExitCode() == run.ExitPassed,
	}, func(string, github.KnownRepository) {})

	text, warnings, err := Text(r.Run, r.logs, r.cleaner, r.unreadable)
	if err != nil || len(warnings) > 0 {
		t.Fatalf("the error %v and the warnings %v", err, warnings)
	}

	return text
}

func TestWithARealRun(t *testing.T) {
	t.Parallel()

	text := realRun(t, "checks: [{name: unit, run: cat .env && pwd && exit 3}]\n", run.ExitFailed).text(t, 7, 7)
	for _, want := range []string{" as failed.\n", "```text\nPASSWORD=[PASSWORD]\n.\n```\n", "| `unit` | failed, exit 3 |"} {
		if !strings.Contains(text, want) || strings.Contains(text, secret) {
			t.Errorf("%q is missing, or the secret is not, in\n%s", want, text)
		}
	}
}

// What the comment says about why there is no mark has to be true, whoever said no.
func TestReasonIsTrue(t *testing.T) {
	t.Parallel()

	const unit = "checks: [{name: unit, run: 'true'}]\n"

	for name, test := range map[string]struct {
		config       string
		ids          []int64
		damaged      bool
		want, reason string
	}{
		"two repositories": {unit, []int64{7, 8}, false, "could not be marked.", "led to two repositories on GitHub"},
		"git cannot read":  {unit, []int64{7, 7}, true, "could not be marked.", "womm could not make sure that it tested the files"},
		"no pass counts":   {"max_age: 0\n" + unit, []int64{7, 7}, false, "does not count any more.", "does not count now"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			made := realRun(t, test.config, run.ExitPassed)
			if test.damaged {
				objects := filepath.Join(made.Subject.Project.CommonDir, "objects")
				if err := os.Rename(objects, objects+"-gone"); err != nil {
					t.Fatal(err)
				}
			}

			line := strings.Split(made.text(t, test.ids...), "\n")[2]
			if !strings.HasPrefix(line, "Not marked: ") || !strings.Contains(line, "` "+test.want+" GitHub may still") || !strings.Contains(line, test.reason) || strings.Contains(line, "refused") {
				t.Errorf("the comment says %q, want %q and %q", line, test.want, test.reason)
			}
		})
	}
}

// A check whose dir is not there has failed, and never ran.
func TestCheckThatCouldNotBeStarted(t *testing.T) {
	t.Parallel()

	const row = "failed, because it could not be started | - | - |\n"

	text := realRun(t, "checks: [{name: unit, run: 'true', dir: nowhere}, {name: lint, run: 'true'}]\n", run.ExitFailed).text(t, 7, 7)
	if !strings.HasPrefix(text, "**womm: 1 of 2 checks failed in ") || !strings.Contains(text, "| `unit` | "+row) || strings.Contains(text, "Output") {
		t.Errorf("the comment is\n%s", text)
	}

	text = realRun(t, "checks: [{name: unit, run: 'true'}, {name: review, run: 'true', dir: nowhere, advisory: true}]\n", run.ExitPassed).text(t, 7, 7)
	if !strings.HasPrefix(text, "**womm: 1 check passed in ") || !strings.Contains(text, "| `review` | advisory, "+row) || strings.Contains(text, "Output") {
		t.Errorf("the comment is\n%s", text)
	}
}

// reading notes whose logs are read, and gives each so much output.
type reading struct {
	output []byte
	read   []string
}

func (c *reading) RawEnd(command runlog.Command) (output []byte, earlier bool, err error) {
	c.read = append(c.read, command.String())

	return c.output, false, nil
}

// Only the logs of shown rows are read, and those of failures first.
func TestLogsInTheOrderOfNeed(t *testing.T) {
	t.Parallel()

	record := &engine.Record{After: []engine.Result{ended(runlog.After(1), engine.Failed)}}

	for i := range 150 {
		one := check(fmt.Sprintf("review-%d", i), engine.Passed)
		one.Advisory = true
		record.Checks = append(record.Checks, one)
	}

	bad := check("bad-review", engine.Failed)
	bad.Advisory = true
	record.Checks = append(record.Checks, bad)

	for i := range 50 {
		record.Checks = append(record.Checks, check(fmt.Sprintf("unit-%d", i), engine.Failed))
	}

	from := &reading{output: []byte("x\n")}
	written(t, of(record), from)

	if len(from.read) != 100 || from.read[0] != `check "unit-0"` || from.read[49] != `check "unit-49"` || from.read[50] != "after command 1" || from.read[51] != `check "bad-review"` || from.read[52] != `check "review-0"` {
		t.Errorf("womm read %d logs: %q", len(from.read), from.read)
	}
}

// The bound is 64 MiB, and the log that reaches it is still read.
func TestMostOutput(t *testing.T) {
	t.Parallel()

	all := make([]byte, 64<<20)

	for length, want := range map[int]int{len(all): 1, len(all) - 1: 2} {
		from := &reading{output: all[:length]}
		text := written(t, of(&engine.Record{Checks: []engine.Result{check("a", engine.Failed), check("b", engine.Failed), check("c", engine.Failed)}}), from)

		if len(from.read) != want || strings.Count(text, "more output than womm reads") != 3-want {
			t.Errorf("after %d bytes womm read %q and wrote\n%.2000s", length, from.read, text)
		}
	}
}
