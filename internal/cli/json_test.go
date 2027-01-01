package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/marking"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

func TestObject(t *testing.T) {
	t.Parallel()

	const (
		noError  = `"error":null,"marked":false,"not_marked_reason":"no_mark","status":null,"account":null,"repository":null,"pull_requests":null,"only":null,`
		times    = `"started":"1970-01-01T00:00:01.500Z","duration_ms":61500,`
		noRecord = `"run_id":null,"started":null,"duration_ms":null,"tested":null,"commands":[],"changes":[],"changes_omitted":0,"setup_cache":{"restored":null,"not_restored_reason":null,"saved":null,"not_saved_reason":null},`
		nothing  = `"changes":[],"changes_omitted":0,"setup_cache":{"restored":null,"not_restored_reason":null,"saved":null,"not_saved_reason":null},"warnings":[],"kept_copy":null}`
		exact    = `"tested":{"commit":"` + headHash + `","branch":"main","tree":"t","own_files":true,"base":"main","base_commit":null,"base_stale":false,"base_unused_reason":"on_base"},`
		// The rest of a command that ran for 1.5 seconds.
		ran = `"started":"1970-01-01T00:00:01.000Z","duration_ms":1500,"has_log":true,"reused":null}`
	)

	const later = `\nThe next run in this folder removes it`

	folder := t.TempDir()

	file := filepath.Join(folder, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	broken := folder + "/a\nb"
	if err := os.Mkdir(broken, 0o700); err != nil {
		t.Fatal(err)
	}

	at := time.UnixMilli(1500).In(time.FixedZone("elsewhere", 3600))
	head := git.Head{Commit: headHash, Branch: "main"}
	onBase := &run.Subject{
		Config: &config.Config{}, Decision: &base.Decision{Head: head, Base: "main", Reason: base.ReasonOnBase}, Snapshot: snapshot.Snapshot{Tree: "t", OwnFiles: true},
	}
	merged := &run.Subject{
		Config: &config.Config{RequiresUnchecked: true}, Decision: &base.Decision{Head: head, Base: "main"},
		Snapshot: snapshot.Snapshot{Tree: "t", Base: baseHash}, StaleBase: errors.New("no network"),
	}
	inProgress := &run.Subject{
		Config: &config.Config{}, Decision: &base.Decision{Head: head}, Snapshot: snapshot.Snapshot{Kind: snapshot.WorkInProgress, Tree: "t"},
	}

	result := func(command runlog.Command, state engine.State, code int) engine.Result {
		made := ended(command, state)
		made.ExitCode, made.Duration = code, 1500*time.Millisecond

		return made
	}

	restored := result(runlog.Setup(), engine.SetupRestored, 0)
	restored.Log = ""
	advisory := result(runlog.Check("review"), engine.Failed, 3)
	advisory.Advisory = true
	killed := result(runlog.Check("e2e"), engine.Failed, -1)
	killed.Signal, killed.Err = 9, errors.New("something still runs")

	for name, tt := range map[string]struct {
		finished finished
		want     string
	}{
		"passed": {
			finished{subject: onBase, outcome: &run.Outcome{RunID: "r1", Record: &engine.Record{
				Setup: []engine.Result{restored}, Checks: []engine.Result{result(runlog.Check("unit"), engine.Passed, 0), advisory}, Started: at, Duration: 61500 * time.Millisecond,
			}}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"passed","exit_code":0,` + noError + `"run_id":"r1",` + times + exact + `"commands":[` +
				`{"name":"setup","kind":"setup","advisory":false,"state":"restored","exit_code":null,"signal":null,"signal_name":null,"blocked_by":null,"error":null,"started":"1970-01-01T00:00:01.000Z","duration_ms":1500,"has_log":false,"reused":null},` +
				`{"name":"unit","kind":"check","advisory":false,"state":"passed","exit_code":0,"signal":null,"signal_name":null,"blocked_by":null,"error":null,` + ran + `,` +
				`{"name":"review","kind":"check","advisory":true,"state":"failed","exit_code":3,"signal":null,"signal_name":null,"blocked_by":null,"error":null,` + ran + `],` + strings.Replace(nothing, `"restored":null`, `"restored":true`, 1),
		},
		"failed": {
			finished{subject: merged, code: 1, outcome: &run.Outcome{
				RunID: "r1", Kept: &run.Kept{Path: folder, Is: cleancopy.Same}, Warnings: []error{merged.StaleBase}, Record: &engine.Record{
					Versions: []engine.Result{result(runlog.Versions(1), engine.Passed, 0)}, Before: []engine.Result{result(runlog.Before(2), engine.TimedOut, -1)},
					Checks: []engine.Result{killed, {Command: runlog.Check("lint"), State: engine.Blocked, By: runlog.Before(2)}}, After: []engine.Result{result(runlog.After(1), engine.Passed, 0)},
					Changed: []cleancopy.Change{{Path: "x\n", Kind: cleancopy.Missing}}, ChangedAtEnd: []cleancopy.Change{{Path: "z", Kind: cleancopy.OtherContent}}, Cache: engine.CacheRecord{AskedToRestore: true, NotRestored: "none fits", AskedToSave: true, NotSaved: "it is empty"}, Started: at, Duration: 61500 * time.Millisecond,
				},
			}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times +
				`"tested":{"commit":"` + headHash + `","branch":"main","tree":"t","own_files":false,"base":"main","base_commit":"` + baseHash + `","base_stale":true,"base_unused_reason":null},"commands":[` +
				`{"name":"versions command 1","kind":"versions","advisory":false,"state":"passed","exit_code":0,"signal":null,"signal_name":null,"blocked_by":null,"error":null,` + ran + `,` +
				`{"name":"before command 2","kind":"before","advisory":false,"state":"timed_out","exit_code":null,"signal":null,"signal_name":null,"blocked_by":null,"error":null,` + ran + `,` +
				`{"name":"e2e","kind":"check","advisory":false,"state":"failed","exit_code":null,"signal":9,"signal_name":"SIGKILL","blocked_by":null,"error":"something still runs.",` + ran + `,` +
				`{"name":"lint","kind":"check","advisory":false,"state":"blocked","exit_code":null,"signal":null,"signal_name":null,"blocked_by":"before command 2","error":null,"started":null,"duration_ms":null,"has_log":false,"reused":null},` +
				`{"name":"after command 1","kind":"after","advisory":false,"state":"passed","exit_code":0,"signal":null,"signal_name":null,"blocked_by":null,"error":null,` + ran + `],` +
				`"changes":[{"path":"x\n","path_base64":null,"change":"missing","when":"during_checks","text":"\"x\\n\" is missing"},{"path":"z","path_base64":null,"change":"other_content","when":"after_checks","text":"\"z\" has other content"}],"changes_omitted":0,` +
				`"setup_cache":{"restored":false,"not_restored_reason":"none fits","saved":false,"not_saved_reason":"it is empty"},"warnings":[` +
				`"womm.yml asks for a version of womm with ` + "`requires`" + `, which this development build cannot check. Use a released womm if something in the file is not understood.",` +
				`"the base \"main\" could not be fetched, so womm used what the project last fetched of it: no network.",` +
				`"the clean copy no longer matched the commit after the last check had passed. It changes no result, but look at what the ` + "`after`" + ` commands and anything left running do:\n  \"z\" has other content"],` +
				`"kept_copy":"` + folder + `"}`,
		},
		"changed before": {
			// A file is no clean copy.
			finished{subject: onBase, code: 1, outcome: &run.Outcome{RunID: "r1", Kept: &run.Kept{Path: file, Is: cleancopy.Other}, Record: &engine.Record{
				Checks: []engine.Result{{Command: runlog.Check("unit"), State: engine.Unverified}}, Changed: []cleancopy.Change{{Path: "x", Kind: cleancopy.OtherTarget}}, ChangedBefore: true, Started: at, Duration: 61500 * time.Millisecond,
			}}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times + exact +
				`"commands":[{"name":"unit","kind":"check","advisory":false,"state":"unverified","exit_code":null,"signal":null,"signal_name":null,"blocked_by":null,"error":null,"started":null,"duration_ms":null,"has_log":false,"reused":null}],` +
				strings.NewReplacer(`"changes":[]`, `"changes":[{"path":"x","path_base64":null,"change":"other_target","when":"before_checks","text":"\"x\" leads somewhere else"}]`, `"warnings":[]`, `"warnings":["In the place of the clean copy there is now a file that womm did not make: `+file+later+`\nIf something moved the clean copy, womm does not remove it where it is now"]`).Replace(nothing),
		},
		"copy replaced": {
			finished{subject: onBase, code: 1, outcome: &run.Outcome{RunID: "r1", Kept: &run.Kept{Path: folder, Is: cleancopy.Other}, Record: &engine.Record{Changed: lostCopy, Started: at, Duration: 61500 * time.Millisecond}}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times + exact + `"commands":[],` + strings.NewReplacer(`"changes":[]`, `"changes":[{"path":null,"path_base64":null,"change":"removed_or_replaced","when":"during_checks","text":"`+lostCopy[0].String()+`"}]`, `"warnings":[]`, `"warnings":["In the place of the clean copy there is now a folder that womm did not make: `+folder+later+`\nIf something moved the clean copy, womm does not remove it where it is now"]`).Replace(nothing),
		},
		"copy moved": {
			finished{subject: onBase, code: 1, outcome: &run.Outcome{RunID: "r1", Kept: &run.Kept{Path: folder, Is: cleancopy.Gone}, Record: &engine.Record{Started: at, Duration: 61500 * time.Millisecond}}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times + exact + `"commands":[],` + nothing,
		},
		"cannot look at the copy": {
			finished{subject: onBase, code: 1, outcome: &run.Outcome{RunID: "r1", Kept: &run.Kept{Path: folder, Err: errors.New("nobody knows whose it is")}, Record: &engine.Record{Started: at, Duration: 61500 * time.Millisecond}}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times + exact + `"commands":[],` +
				strings.Replace(nothing, `"warnings":[]`, `"warnings":["nobody knows whose it is."]`, 1),
		},
		"could not run": {
			finished{subject: onBase, code: 4, outcome: &run.Outcome{RunID: "r1", Record: &engine.Record{
				Checks: []engine.Result{{Command: runlog.Check("unit"), State: engine.NotStarted}}, Err: errors.New("disk full"), Started: at, Duration: 61500 * time.Millisecond,
			}}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"could_not_run","exit_code":4,"error":"disk full.","marked":false,"not_marked_reason":"no_mark","status":null,"account":null,"repository":null,"pull_requests":null,"only":null,"run_id":"r1",` + times + exact +
				`"commands":[{"name":"unit","kind":"check","advisory":false,"state":"not_started","exit_code":null,"signal":null,"signal_name":null,"blocked_by":null,"error":null,"started":null,"duration_ms":null,"has_log":false,"reused":null}],` + nothing,
		},
		"partial": {
			finished{subject: onBase, only: []string{"unit"}, outcome: &run.Outcome{RunID: "r1", Record: &engine.Record{
				Only: []string{"unit"}, Checks: []engine.Result{result(runlog.Check("unit"), engine.Passed, 0), {Command: runlog.Check("e2e"), State: engine.NotSelected}}, Started: at, Duration: 61500 * time.Millisecond,
			}}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"passed","exit_code":0,"error":null,"marked":false,"not_marked_reason":"only","status":null,"account":null,"repository":null,"pull_requests":null,"only":["unit"],"run_id":"r1",` + times + exact +
				`"commands":[{"name":"unit","kind":"check","advisory":false,"state":"passed","exit_code":0,"signal":null,"signal_name":null,"blocked_by":null,"error":null,` + ran + `,` +
				`{"name":"e2e","kind":"check","advisory":false,"state":"not_selected","exit_code":null,"signal":null,"signal_name":null,"blocked_by":null,"error":null,"started":null,"duration_ms":null,"has_log":false,"reused":null}],` + nothing,
		},
		"reused": {
			finished{subject: onBase, outcome: &run.Outcome{RunID: "r1", Record: &engine.Record{
				Checks: []engine.Result{reusedCheck("unit", at)}, Started: at, Duration: 61500 * time.Millisecond,
			}}},
			`"commands":[{"name":"unit","kind":"check","advisory":false,"state":"reused","exit_code":null,"signal":null,"signal_name":null,"blocked_by":null,"error":null,"started":null,"duration_ms":null,"has_log":false,` +
				`"reused":{"started":"1970-01-01T00:00:01.500Z","duration_ms":7000,"commit":"` + baseHash + `"}}],`,
		},
		"more pull requests than womm looks through": {
			finished{subject: onBase, outcome: &run.Outcome{}, marker: &marker{result: &marking.Result{Mark: marking.Behind}, comments: &marking.Comments{
				PullRequests: []marking.PullRequest{}, Incomplete: true, Account: "octo-cat", Repository: github.KnownRepository{Owner: "octo", Name: "app", ID: 7},
			}}},
			`"not_marked_reason":"behind_base","status":null,"account":"octo-cat","repository":"octo/app","pull_requests":null,`,
		},
		"working files": {
			finished{subject: inProgress, wip: true, outcome: &run.Outcome{}},
			`"marked":false,"not_marked_reason":"wip","status":null,"account":null,"repository":null,"pull_requests":null,"only":null,"run_id":null,"started":null,"duration_ms":null,"tested":{"commit":"` + headHash +
				`","branch":"main","tree":"t","own_files":false,"base":null,"base_commit":null,"base_stale":false,"base_unused_reason":"wip"},`,
		},
		"some checks of the working files": {
			finished{subject: inProgress, wip: true, only: []string{"unit"}, outcome: &run.Outcome{}},
			`"not_marked_reason":"wip","status":null,"account":null,"repository":null,"pull_requests":null,"only":["unit"],`,
		},
		"working files not taken in": {
			finished{code: 4, wip: true, outcome: &run.Outcome{Err: snapshot.ErrFilesChanged}},
			`"not_marked_reason":"wip","status":null,"account":null,"repository":null,"pull_requests":null,"only":null,` + noRecord,
		},
		"invalid working files": {
			finished{code: 2, wip: true, outcome: &run.Outcome{Err: &run.ConfigError{Head: headHash, Snapshot: inProgress.Snapshot, Err: errors.New("odd")}}},
			`"tested":{"commit":"` + headHash + `","branch":null,"tree":"t","own_files":false,"base":null,"base_commit":null,"base_stale":null,"base_unused_reason":"wip"},`,
		},
		"unknown check": {
			finished{code: 2, only: []string{"a", "b"}, outcome: &run.Outcome{Err: errors.New("no a")}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"invalid","exit_code":2,"error":"no a.","marked":false,"not_marked_reason":"only","status":null,"account":null,"repository":null,"pull_requests":null,"only":["a","b"],` + noRecord + `"warnings":[],"kept_copy":null}`,
		},
		"stopped at the end": {
			finished{code: 130, cause: errors.New("test signal"), outcome: &run.Outcome{}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"interrupted","exit_code":130,"error":"womm was stopped (test signal).","marked":false,"not_marked_reason":"no_mark","status":null,"account":null,"repository":null,"pull_requests":null,"only":null,` + noRecord + `"warnings":[],"kept_copy":null}`,
		},
		"stopped after an error": {
			finished{code: 130, cause: errors.New("test signal"), outcome: &run.Outcome{Err: errors.New("disk full")}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"interrupted","exit_code":130,"error":"disk full.","marked":false,"not_marked_reason":"no_mark","status":null,"account":null,"repository":null,"pull_requests":null,"only":null,` + noRecord + `"warnings":[],"kept_copy":null}`,
		},
		"stopped while git ran": {
			finished{code: 130, cause: errors.New("test signal"), outcome: &run.Outcome{Err: git.ErrStopped}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"interrupted","exit_code":130,"error":"womm was stopped (test signal).","marked":false,"not_marked_reason":"no_mark","status":null,"account":null,"repository":null,"pull_requests":null,"only":null,` + noRecord + `"warnings":[],"kept_copy":null}`,
		},
		"stopped after an error of the record": {
			finished{code: 130, cause: errors.New("test signal"), outcome: &run.Outcome{Err: git.ErrStopped, Record: &engine.Record{Err: errors.New("no files left")}}},
			`"exit_code":130,"error":"no files left.",`,
		},
		"two errors": {
			finished{code: 4, outcome: &run.Outcome{Err: errors.New("one"), Record: &engine.Record{Err: errors.New("two")}}},
			`"exit_code":4,"error":"one\ntwo.",`,
		},
		"invalid merge result": {
			finished{code: 2, outcome: &run.Outcome{Err: &run.ConfigError{Head: headHash, Snapshot: snapshot.Snapshot{Tree: "t", Base: baseHash}, Err: errors.New("odd")}}},
			`"tested":{"commit":"` + headHash + `","branch":null,"tree":"t","own_files":false,"base":null,"base_commit":"` + baseHash + `","base_stale":null,"base_unused_reason":null},`,
		},
		"HEAD is detached": {
			finished{outcome: &run.Outcome{}, subject: &run.Subject{Config: &config.Config{}, Decision: &base.Decision{Reason: base.ReasonDetached}}},
			`"base_unused_reason":"detached"}`,
		},
		"no base": {
			finished{outcome: &run.Outcome{}, subject: &run.Subject{Config: &config.Config{}, Decision: &base.Decision{Reason: base.ReasonNoBase}}},
			`"base_unused_reason":"no_base"}`,
		},
		"left by an earlier run": {
			finished{code: 2, outcome: &run.Outcome{Err: errors.New("odd")}, left: leftBefore(folder)},
			`"warnings":["something is in the place of the clean copy, a folder: ` + folder + `\nIt can hold ` + "`copy`" + ` files and any secrets`,
		},
		"filter that printed": {
			finished{outcome: &run.Outcome{Warnings: []error{&run.PrintedError{Text: "odd: token\nfailed"}}}},
			`"warnings":["git or one of its filters printed this while womm made the clean copy, and git reported no failure:\n  odd: token\n  failed"]`,
		},
		"cache unusable": {
			finished{subject: onBase, code: 4, outcome: &run.Outcome{Record: &engine.Record{Cache: engine.CacheRecord{AskedToRestore: true, Unusable: true}}}},
			`"setup_cache":{"restored":false,"not_restored_reason":null,"saved":null,`,
		},
		"cache without a key": {
			finished{subject: onBase, outcome: &run.Outcome{Record: &engine.Record{Cache: engine.CacheRecord{AskedToRestore: true, Warnings: []error{errors.New("no key")}, AskedToSave: true, NotSaved: "no key"}}}},
			`"setup_cache":{"restored":false,"not_restored_reason":null,"saved":false,"not_saved_reason":"no key"},"warnings":["no key."]`,
		},
		"cache not saved": {
			finished{subject: onBase, outcome: &run.Outcome{Record: &engine.Record{Cache: engine.CacheRecord{AskedToRestore: true, NotRestored: "none yet", Warnings: []error{errors.New("disk full")}, AskedToSave: true}}}},
			`"setup_cache":{"restored":false,"not_restored_reason":"none yet","saved":false,"not_saved_reason":null},"warnings":["disk full."]`,
		},
		"cache saved": {
			finished{subject: onBase, outcome: &run.Outcome{Record: &engine.Record{Cache: engine.CacheRecord{AskedToRestore: true, NotRestored: "none yet", AskedToSave: true, Saved: true}}}},
			`"setup_cache":{"restored":false,"not_restored_reason":"none yet","saved":true,"not_saved_reason":null}`,
		},
		"copy at a path with a line break": {
			finished{subject: onBase, outcome: &run.Outcome{Kept: &run.Kept{Path: broken, Is: cleancopy.Same}, Record: &engine.Record{}}},
			`"kept_copy":"` + strings.ReplaceAll(broken, "\n", `\n`) + `"}`,
		},
		"invalid": {
			finished{code: 2, outcome: &run.Outcome{Err: errors.New("no womm.yml"), Warnings: []error{errors.New("odd \x1b\u009b\u202e\U000e0001<é\xff")}}},
			`{"version":1,"womm_version":"` + currentVersion() + `","result":"invalid","exit_code":2,"error":"no womm.yml.","marked":false,"not_marked_reason":"no_mark","status":null,"account":null,"repository":null,"pull_requests":null,"only":null,` + noRecord + `"warnings":["odd \u001b\u009b\u202e\udb40\udc01<é�."],"kept_copy":null}`,
		},
	} {
		if tt.finished.left == nil {
			tt.finished.left = leftOf(tt.finished.outcome.Kept)
		}

		// Some look at one field only.
		whole := strings.HasPrefix(tt.want, "{")

		var out strings.Builder
		if err := tt.finished.object().print(&out); err != nil || whole && out.String() != tt.want+"\n" || !strings.Contains(out.String(), tt.want) {
			t.Errorf("%s: %v and\n%swant\n%s", name, err, out.String(), tt.want)
		}

		if !json.Valid([]byte(out.String())) {
			t.Errorf("%s: not valid", name)
		}
	}
}

func TestRunForScript(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: 'echo hush; exit 1'}]\n")
	p.repo.Commit("checks")

	args := []string{"--no-mark", "--base", "none"}
	// One after the other, because they share a working folder.
	start := func(process *Process, args ...string) (got result, printed object) {
		process.Dir, process.Environ = p.repo.Dir(), p.repo.Environ()
		if process.CacheDir == nil {
			process.CacheDir = func() (string, error) { return p.cache, nil }
		}

		if process.Stops == nil {
			process.Stops = stops(false, false, false)
		}

		got = execute(t, process, args...)
		_ = json.Unmarshal([]byte(got.stdout), &printed)

		return got, printed
	}

	plain, _ := start(&Process{}, args...)
	args = append(args, "--json")

	got, printed := start(&Process{}, args...)
	got.assertCode(t, run.ExitFailed)

	// The duration can differ.
	if cut := strings.Index(plain.stdout, "started\n"); got.stderr[:cut] != plain.stdout[:cut] || !strings.HasSuffix(got.stderr, notMarked) || !strings.Contains(got.stderr, "\n  hush\n") {
		t.Errorf("standard error %q, want %q", got.stderr, plain.stdout)
	}

	if printed.Result != "failed" || strings.Contains(got.stdout, "hush") || strings.Count(got.stdout, "\n") != 1 {
		t.Errorf("standard output %q", got.stdout)
	}

	for _, tt := range []struct {
		process *Process
		result  string
		err     string
		tested  bool
	}{
		{&Process{CacheDir: func() (string, error) { return "", errors.New("no home") }}, "could_not_run", "no home.", false},
		{&Process{Stops: stops(false, true, false)}, "interrupted", "womm was stopped (test signal).", true},
		{&Process{Stops: stops(true, false, false)}, "interrupted", "womm was stopped (test signal).", false},
	} {
		got, printed := start(tt.process, args...)
		if printed.Result != tt.result || printed.ExitCode != got.code || (printed.Tested != nil) != tt.tested || printed.Error == nil || *printed.Error != tt.err {
			t.Errorf("exit code %d and standard output %q", got.code, got.stdout)
		}
	}

	for failure, want := range map[error]string{errors.New("disk full"): "womm: could not write the JSON object: disk full. ", syscall.EPIPE: ""} {
		got, _ := start(&Process{Stdout: failingWriter{failure}}, args...)
		got.assertCode(t, run.ExitFailed, want)

		// Nobody is told that a reader went away.
		if strings.Contains(got.stderr, "could not write") != (want != "") {
			t.Errorf("standard error %q", got.stderr)
		}
	}
}

// The message about the stop is written while the summary's first line about the
// check still is, which the race detector notices if the two do not take turns.
func TestScriptIsStopped(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: exec sleep 40}]\n")
	p.repo.Commit("checks")

	var stdout strings.Builder

	stderr := &stoppingWriter{at: "unit started"}
	process := p.process(p.repo.Dir())
	process.Stdout, process.Stderr = &stdout, stderr
	process.Stops = func(ctx context.Context) (context.Context, <-chan struct{}, func()) {
		ctx, cancel := context.WithCancelCause(ctx)
		stderr.stop = func() { cancel(errors.New("test signal")) }

		return ctx, nil, func() {}
	}

	code := Main(t.Context(), []string{"--no-mark", "--base", "none", "--json"}, process)

	var printed object
	if err := json.Unmarshal([]byte(stdout.String()), &printed); err != nil || code != exitInterrupted || printed.Result != "interrupted" {
		t.Errorf("%v, exit code %d and standard output %q", err, code, stdout.String())
	}

	if !strings.Contains(stderr.String(), "womm: stopping: ") {
		t.Errorf("standard error %q", stderr.String())
	}
}

// This asks for the answers of a real comparison.
func TestChanges(t *testing.T) {
	t.Parallel()

	p := newProject(t)

	const script = `rm missing; echo >> content; chmod +x program; chmod -x plain; rm kind; mkdir kind
ln -sfn elsewhere link; echo x > .git/HEAD; for i in 1 2 3 4 5; do rm "z$i"; done`

	for _, name := range []string{"missing", "content", "program", "plain", "kind", "a \"b\"\n", "z1", "z2", "z3", "z4", "z5"} {
		p.repo.Write(name, "x")
	}

	if err := errors.Join(os.Chmod(filepath.Join(p.repo.Dir(), "plain"), 0o755), os.Symlink("content", filepath.Join(p.repo.Dir(), "link"))); err != nil { //nolint:gosec // It has to be a program.
		t.Fatal(err)
	}

	p.repo.Write("script", script+"\nrm a*\n")
	p.repo.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: sh script}]\n")
	p.repo.Commit("checks")

	process := p.process(p.repo.Dir())
	process.Stops = stops(false, false, false)

	var printed object
	if err := json.Unmarshal([]byte(execute(t, process, "--no-mark", "--base", "none", "--json").stdout), &printed); err != nil {
		t.Fatal(err)
	}

	var got []string

	for _, each := range printed.Changes {
		if each.Path == nil || each.When != "during_checks" || each.Text == "" {
			t.Fatalf("%+v", each)
		}

		got = append(got, *each.Path+": "+each.Change)
	}

	want := []string{
		".git/HEAD: other_commit", "a \"b\"\n: missing", "content: other_content", "kind: other_kind", "link: other_target",
		"missing: missing", "plain: not_executable", "program: executable", "z1: missing", "z2: missing",
	}
	if !slices.Equal(got, want) || printed.ChangesOmitted != 3 {
		t.Errorf("%q and %d more, want %q and 3", got, printed.ChangesOmitted, want)
	}
}

// The summary and the object have to say the same, and both are read by people or
// scripts that know these words.
func TestChangesOfEachKind(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("d/", 2499) + "ab"

	for _, tt := range []struct {
		change cleancopy.Change
		// path and bytes are what the object has, and empty for null.
		path, bytes, text string
	}{
		{cleancopy.Change{Path: "x", Kind: cleancopy.Missing}, "x", "", `"x" is missing`},
		{cleancopy.Change{Path: "x", Kind: cleancopy.OtherContent}, "x", "", `"x" has other content`},
		{cleancopy.Change{Path: "x", Kind: cleancopy.NowExecutable}, "x", "", `"x" is now a program`},
		{cleancopy.Change{Path: "x", Kind: cleancopy.NotExecutable}, "x", "", `"x" is no longer a program`},
		{cleancopy.Change{Path: "x", Kind: cleancopy.OtherKind, Detail: "a program"}, "x", "", `"x" is now a program`},
		{cleancopy.Change{Path: "x", Kind: cleancopy.OtherTarget}, "x", "", `"x" leads somewhere else`},
		{cleancopy.Change{Path: "x", Kind: cleancopy.Changing}, "x", "", `"x" changed while womm read it`},
		{cleancopy.Change{Path: "x", Kind: cleancopy.Unreadable, Detail: "permission denied"}, "x", "", `"x" can no longer be read: permission denied`},
		{cleancopy.Change{Path: ".git/HEAD", Kind: cleancopy.OtherCommit}, ".git/HEAD", "", `".git/HEAD" no longer names the commit that womm tests, so a git command has moved it`},
		{cleancopy.Change{Kind: cleancopy.RemovedOrReplaced}, "", "", "the clean copy itself was removed or replaced"},
		{cleancopy.Change{Kind: cleancopy.Unreadable, Detail: "permission denied"}, "", "", "the clean copy itself can no longer be opened: permission denied"},
		{cleancopy.Change{Path: "a \"b\"\n\u2028\x1b", Kind: cleancopy.Missing}, "a \"b\"\n\u2028\x1b", "", `"a \"b\"\n\u2028\x1b" is missing`},
		{cleancopy.Change{Path: "and 3 more", Kind: cleancopy.Missing}, "and 3 more", "", `"and 3 more" is missing`},
		{cleancopy.Change{Path: long, Kind: cleancopy.Missing}, long, "", `"` + long[:100] + "..." + long[len(long)-100:] + `" is missing`},
		{cleancopy.Change{Path: "\xff>\xfe", Kind: cleancopy.Missing}, "", "/z7+", `"\xff>\xfe" is missing`},
		// Somebody can name a file with the very character that JSON would put there.
		{cleancopy.Change{Path: "\ufffd", Kind: cleancopy.Missing}, "\ufffd", "", "\"\ufffd\" is missing"},
	} {
		var (
			made, read object
			out        strings.Builder
		)

		made.addChanges("w", []cleancopy.Change{tt.change})

		if err := errors.Join(made.print(&out), json.Unmarshal([]byte(out.String()), &read)); err != nil {
			t.Fatal(err)
		}

		want := change{Path: orNull(tt.path), PathBase64: orNull(tt.bytes), Change: string(tt.change.Kind), When: "w", Text: tt.text}
		if !reflect.DeepEqual(read.Changes, []change{want}) || read.ChangesOmitted != 0 {
			t.Errorf("%+v: %s", tt.change, out.String())
		}

		if got := indented([]cleancopy.Change{tt.change}); got != tt.text {
			t.Errorf("the summary has %q, want %q", got, tt.text)
		}
	}
}

func TestManyChanges(t *testing.T) {
	t.Parallel()

	var changes []cleancopy.Change

	for count := range 13 {
		var made object

		// Both comparisons of a run are counted together.
		made.addChanges("during_checks", changes)
		made.addChanges("after_checks", changes)

		if omitted := 2 * max(0, count-10); made.ChangesOmitted != omitted || len(made.Changes) != 2*count-omitted {
			t.Errorf("%d changes: %d in the object and %d omitted", count, len(made.Changes), made.ChangesOmitted)
		}

		if got := indented(changes); strings.HasSuffix(got, fmt.Sprintf("\n  and %d more", count-10)) != (count > 10) {
			t.Errorf("%d changes: %q", count, got)
		}

		changes = append(changes, cleancopy.Change{Path: strconv.Itoa(count), Kind: cleancopy.Missing})
	}
}

func TestSharedWriter(t *testing.T) {
	t.Parallel()

	var out strings.Builder

	shared := &sharedWriter{to: &out}
	first, done := context.WithCancel(t.Context())

	// The race detector notices if they can write at once.
	go func() {
		defer done()

		_, _ = shared.Write([]byte("a"))
	}()

	_, _ = shared.Write([]byte("a"))

	<-first.Done()

	if out.String() != "aa" {
		t.Errorf("%q", out.String())
	}
}
