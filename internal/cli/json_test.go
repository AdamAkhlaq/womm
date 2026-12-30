package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

func TestObject(t *testing.T) {
	t.Parallel()

	const (
		noError  = `"error":null,"marked":false,"not_marked_reason":"no_mark",`
		times    = `"started":"1970-01-01T00:00:01.500Z","duration_ms":61500,`
		noRecord = `"run_id":null,"started":null,"duration_ms":null,"tested":null,"commands":[],"changes":[],"setup_cache":{"not_restored_reason":null,"not_saved_reason":null},`
		nothing  = `"changes":[],"setup_cache":{"not_restored_reason":null,"not_saved_reason":null},"warnings":[],"kept_copy":null}`
		exact    = `"tested":{"commit":"` + headHash + `","branch":"main","tree":"t","own_files":true,"exact_reason":"on_base","base":"main","base_commit":null,"base_stale":false},`
		// The rest of a command that ran for 1.5 seconds.
		ran = `"started":"1970-01-01T00:00:01.000Z","duration_ms":1500,"has_log":true}`
	)

	folder := t.TempDir()

	file := filepath.Join(folder, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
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
			`{"version":1,"result":"passed","exit_code":0,` + noError + `"run_id":"r1",` + times + exact + `"commands":[` +
				`{"name":"setup","kind":"setup","advisory":false,"state":"restored","exit_code":null,"signal":null,"blocked_by":null,"error":null,"started":"1970-01-01T00:00:01.000Z","duration_ms":1500,"has_log":false},` +
				`{"name":"unit","kind":"check","advisory":false,"state":"passed","exit_code":0,"signal":null,"blocked_by":null,"error":null,` + ran + `,` +
				`{"name":"review","kind":"check","advisory":true,"state":"failed","exit_code":3,"signal":null,"blocked_by":null,"error":null,` + ran + `],` + nothing,
		},
		"failed": {
			finished{subject: merged, code: 1, outcome: &run.Outcome{
				RunID: "r1", KeptCopy: folder, Warnings: []error{merged.StaleBase}, Record: &engine.Record{
					Versions: []engine.Result{result(runlog.Versions(1), engine.Passed, 0)}, Before: []engine.Result{result(runlog.Before(2), engine.TimedOut, -1)},
					Checks: []engine.Result{killed, {Command: runlog.Check("lint"), State: engine.Blocked, By: runlog.Before(2)}}, After: []engine.Result{result(runlog.After(1), engine.Passed, 0)},
					Changed: []string{"x", "y"}, ChangedAtEnd: []string{"z"}, Cache: engine.CacheRecord{NotRestored: "none fits", NotSaved: "it is empty"}, Started: at, Duration: 61500 * time.Millisecond,
				},
			}},
			`{"version":1,"result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times +
				`"tested":{"commit":"` + headHash + `","branch":"main","tree":"t","own_files":false,"exact_reason":null,"base":"main","base_commit":"` + baseHash + `","base_stale":true},"commands":[` +
				`{"name":"versions command 1","kind":"versions","advisory":false,"state":"passed","exit_code":0,"signal":null,"blocked_by":null,"error":null,` + ran + `,` +
				`{"name":"before command 2","kind":"before","advisory":false,"state":"timed_out","exit_code":null,"signal":null,"blocked_by":null,"error":null,` + ran + `,` +
				`{"name":"e2e","kind":"check","advisory":false,"state":"failed","exit_code":null,"signal":9,"blocked_by":null,"error":"something still runs.",` + ran + `,` +
				`{"name":"lint","kind":"check","advisory":false,"state":"blocked","exit_code":null,"signal":null,"blocked_by":"before command 2","error":null,"started":null,"duration_ms":null,"has_log":false},` +
				`{"name":"after command 1","kind":"after","advisory":false,"state":"passed","exit_code":0,"signal":null,"blocked_by":null,"error":null,` + ran + `],` +
				`"changes":[{"when":"during_checks","what":"x"},{"when":"during_checks","what":"y"},{"when":"after_checks","what":"z"}],` +
				`"setup_cache":{"not_restored_reason":"none fits","not_saved_reason":"it is empty"},"warnings":[` +
				`"womm.yml asks for a version of womm with ` + "`requires`" + `, which this development build cannot check. Use a released womm if something in the file is not understood.",` +
				`"the base \"main\" could not be fetched, so womm used what the project last fetched of it: no network.",` +
				`"the clean copy no longer matched the commit after the last check had passed. It changes no result, but look at what the ` + "`after`" + ` commands and anything left running do:\n  z"],` +
				`"kept_copy":"` + folder + `"}`,
		},
		"changed before": {
			// A file is no clean copy.
			finished{subject: onBase, code: 1, outcome: &run.Outcome{RunID: "r1", KeptCopy: file, Record: &engine.Record{
				Checks: []engine.Result{{Command: runlog.Check("unit"), State: engine.Unverified}}, Changed: []string{"x"}, ChangedBefore: true, Started: at, Duration: 61500 * time.Millisecond,
			}}},
			`{"version":1,"result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times + exact +
				`"commands":[{"name":"unit","kind":"check","advisory":false,"state":"unverified","exit_code":null,"signal":null,"blocked_by":null,"error":null,"started":null,"duration_ms":null,"has_log":false}],` +
				strings.NewReplacer(`"changes":[]`, `"changes":[{"when":"before_checks","what":"x"}]`, `"warnings":[]`, `"warnings":["Kept what is now in the place of the clean copy, a file: `+file+`"]`).Replace(nothing),
		},
		"copy replaced": {
			finished{subject: onBase, code: 1, outcome: &run.Outcome{RunID: "r1", KeptCopy: folder, Record: &engine.Record{Changed: []string{lostCopy}, Started: at, Duration: 61500 * time.Millisecond}}},
			`{"version":1,"result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times + exact + `"commands":[],` + strings.NewReplacer(`"changes":[]`, `"changes":[{"when":"during_checks","what":"`+lostCopy+`"}]`, `"warnings":[]`, `"warnings":["Kept what is now in the place of the clean copy, a folder: `+folder+`"]`).Replace(nothing),
		},
		"copy moved": {
			finished{subject: onBase, code: 1, outcome: &run.Outcome{RunID: "r1", KeptCopy: folder + "/gone", Record: &engine.Record{Started: at, Duration: 61500 * time.Millisecond}}},
			`{"version":1,"result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times + exact + `"commands":[],` + nothing,
		},
		"cannot look at the copy": {
			finished{subject: onBase, code: 1, outcome: &run.Outcome{RunID: "r1", KeptCopy: file + "/x", Record: &engine.Record{Started: at, Duration: 61500 * time.Millisecond}}},
			`{"version":1,"result":"failed","exit_code":1,` + noError + `"run_id":"r1",` + times + exact + `"commands":[],` +
				strings.Replace(nothing, `"warnings":[]`, `"warnings":["Kept what is now in the place of the clean copy, which womm cannot look at: `+file+`/x"]`, 1),
		},
		"could not run": {
			finished{subject: onBase, code: 4, outcome: &run.Outcome{RunID: "r1", Record: &engine.Record{
				Checks: []engine.Result{{Command: runlog.Check("unit"), State: engine.NotStarted}}, Err: errors.New("disk full"), Started: at, Duration: 61500 * time.Millisecond,
			}}},
			`{"version":1,"result":"could_not_run","exit_code":4,"error":"disk full.","marked":false,"not_marked_reason":"no_mark","run_id":"r1",` + times + exact +
				`"commands":[{"name":"unit","kind":"check","advisory":false,"state":"not_started","exit_code":null,"signal":null,"blocked_by":null,"error":null,"started":null,"duration_ms":null,"has_log":false}],` + nothing,
		},
		"stopped at the end": {
			finished{code: 130, cause: errors.New("test signal"), outcome: &run.Outcome{}},
			`{"version":1,"result":"interrupted","exit_code":130,"error":"womm was stopped (test signal).","marked":false,"not_marked_reason":"no_mark",` + noRecord + `"warnings":[],"kept_copy":null}`,
		},
		"stopped after an error": {
			finished{code: 130, cause: errors.New("test signal"), outcome: &run.Outcome{Err: errors.New("disk full")}},
			`{"version":1,"result":"interrupted","exit_code":130,"error":"disk full.","marked":false,"not_marked_reason":"no_mark",` + noRecord + `"warnings":[],"kept_copy":null}`,
		},
		"stopped while git ran": {
			finished{code: 130, cause: errors.New("test signal"), outcome: &run.Outcome{Err: git.ErrStopped}},
			`{"version":1,"result":"interrupted","exit_code":130,"error":"womm was stopped (test signal).","marked":false,"not_marked_reason":"no_mark",` + noRecord + `"warnings":[],"kept_copy":null}`,
		},
		"invalid": {
			finished{code: 2, outcome: &run.Outcome{Err: errors.New("no womm.yml"), Warnings: []error{errors.New("odd \x1b\u009b\u202e\U000e0001<é\xff")}}},
			`{"version":1,"result":"invalid","exit_code":2,"error":"no womm.yml.","marked":false,"not_marked_reason":"no_mark",` + noRecord + `"warnings":["odd \u001b\u009b\u202e\udb40\udc01<é�."],"kept_copy":null}`,
		},
	} {
		var out strings.Builder
		if err := tt.finished.object().print(&out); err != nil || out.String() != tt.want+"\n" {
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
