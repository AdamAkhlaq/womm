package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

func TestParse(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ args, names, base string }{
		{"--base main", "", "main"},
		{"-base=main one", "one", "main"},
		{"-base main one", "one", "main"},
		{"one --base main - two", "one - two", "main"},
		{"one -- --base main", "one --base main", ""},
	} {
		var chosen runFlags

		flags := flag.NewFlagSet("test", flag.ContinueOnError)
		chosen.addTo(flags)

		names, err := parse(flags, strings.Fields(tt.args))
		if chosen.base == nil {
			chosen.base = new(string)
		}

		if err != nil || strings.Join(names, " ") != tt.names || *chosen.base != tt.base {
			t.Errorf("%s: the names %q, the base %q and the error %v", tt.args, names, *chosen.base, err)
		}
	}

	var chosen runFlags

	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	chosen.addTo(flags)

	if _, err := parse(flags, strings.Fields("--only b --only=a -only b --only a,c")); err != nil || strings.Join(chosen.only, " ") != "b a a,c" {
		t.Errorf("--only gives %q and the error %v", chosen.only, err)
	}

	flags = flag.NewFlagSet("test", flag.ContinueOnError)
	value := flags.String("name", "", "")

	if names, err := parse(flags, []string{"--name", "--", "x"}); err != nil || *value != "--" || len(names) != 1 {
		t.Errorf("a value of dashes gives %q, the names %q and the error %v", *value, names, err)
	}
}

// stops returns a Stops that ends the context and closes the channel, each if asked
// to, either before the run or only after it.
func stops(early, late, atOnce bool) Stops {
	return func(ctx context.Context) (context.Context, <-chan struct{}, func()) {
		ctx, cancel := context.WithCancelCause(ctx)
		channel := make(chan struct{})

		stop := func(now bool) {
			if now {
				cancel(errors.New("test signal"))
			}
		}

		stop(early)

		if atOnce {
			close(channel)
		}

		return ctx, channel, func() { stop(late) }
	}
}

func TestStoppedRun(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nrequires: \">=1.0.0\"\nbase: main\nchecks: [{name: unit, run: 'true'}]\n")
	p.repo.Commit("checks")

	const stopped = "womm: stopped (test signal), so no result counts. Run womm again to start over.\n"

	for name, tt := range map[string]struct {
		stops          Stops
		stdout, stderr string
	}{
		"before":  {stops(true, false, false), "", "womm: stopping: waiting for what is running to end. Press Ctrl-C again to stop it at once.\n" + stopped},
		"at once": {stops(true, false, true), "", "again to stop it at once.\nwomm: stopping at once. If womm does not end, end it with `kill -9` and its process id. Whatever the checks started may then go on until you stop it. The next run in this folder removes the clean copy once that has ended.\n"},
		"at the last moment": {
			stops(false, true, false), "\n  ok   unit   0s\n\nStopped after 0s, so no result counts\nNot marked: --no-mark was given\n",
			"with `requires`, which this development build cannot check. Use a released womm if something in the file is not understood.\n" + stopped,
		},
	} {
		// One after the other, because they share a working folder.
		process := p.process(p.repo.Dir())
		process.Stops = tt.stops

		got := execute(t, process, "--no-mark")
		got.assertCode(t, exitInterrupted, tt.stderr)

		if stdout := durations.ReplaceAllString(got.stdout, "0s"); !strings.HasSuffix(stdout, tt.stdout) || tt.stdout == "" && stdout != "" {
			t.Errorf("%s: standard output %q, want the end %q", name, stdout, tt.stdout)
		}
	}
}

// stoppingWriter stops the run when a certain text is written.
type stoppingWriter struct {
	strings.Builder

	at   string
	stop func()
}

func (w *stoppingWriter) Write(block []byte) (int, error) {
	if strings.Contains(string(block), w.at) {
		w.stop()
	}

	return w.Builder.Write(block)
}

func TestKeep(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write(".env", "secret")
	p.repo.Write(".gitignore", ".env\n")

	place, err := storage.Open(p.cache, &git.Repository{Root: p.repo.Dir(), CommonDir: filepath.Join(p.repo.Dir(), ".git")})
	if err != nil {
		t.Fatal(err)
	}

	path, err := place.CopyPath()
	if err != nil {
		t.Fatal(err)
	}

	const (
		until = "The next run in this folder removes it\n"
		later = "If something moved the clean copy, womm does not remove it where it is now\n"
		moved = `'mv "$WOMM_ROOT" "$WOMM_ROOT.moved`
	)

	for _, tt := range []struct {
		name, config   string
		code           int
		stdout, stderr string
		there          bool
	}{
		{"passed", "checks: [{name: unit, run: 'true'}]", exitOK, "Kept the clean copy: " + path + "\n" + until, "", true},
		{
			"versions failed", "copy: [.env]\nversions: ['false']\nchecks: [{name: unit, run: 'true'}]", exitCouldNotRun,
			"Kept the clean copy, with the `copy` files and any secrets in them: " + path + "\n" + until, "", true,
		},
		{"stopped", "checks: [{name: slow, run: exec sleep 40}]", exitInterrupted, "Kept the clean copy: " + path + "\n" + until, "womm: stopped (test signal)", true},
		{
			"moved", "checks: [{name: unit, run: " + moved + "1\"'}]", run.ExitFailed,
			"No clean copy was kept: something moved or removed it. womm does not remove one that was moved\n", "", false,
		},
		{
			"replaced", "copy: [.env]\nchecks: [{name: unit, run: " + moved + "2\"; mkdir \"$WOMM_ROOT\"'}]", run.ExitFailed,
			"In the place of the clean copy there is now a folder that womm did not make: " + path + "\n" + until + later, "", true,
		},
		{
			"moved before the checks", "before: [" + moved + "4\"; exit 1']\nchecks: [{name: unit, run: 'true'}]", run.ExitFailed,
			"No clean copy was kept: something moved or removed it. womm does not remove one that was moved\n", "", false,
		},
		{
			// No comparison sees these two.
			"another folder before the checks", "before: [" + moved + "6\"; mkdir \"$WOMM_ROOT\"; exit 1']\nchecks: [{name: unit, run: 'true'}]", run.ExitFailed,
			"In the place of the clean copy there is now a folder that womm did not make: " + path + "\n" + until + later, "", true,
		},
		{
			"replaced before the checks", "copy: [.env]\nbefore: [" + moved + "5\"; ln -s / \"$WOMM_ROOT\"; exit 1']\nchecks: [{name: unit, run: 'true'}]", run.ExitFailed,
			"In the place of the clean copy there is now a link that womm did not make: " + path + "\n" + until + later, "", true,
		},
		{
			"replaced at the end", "copy: [.env]\nafter: [" + moved + "3\"; mkdir \"$WOMM_ROOT\"']\nchecks: [{name: unit, run: 'true'}]", exitOK,
			"In the place of the clean copy there is now a folder that womm did not make: " + path + "\n" + until + later, "womm: warning: the clean copy no longer matched", true,
		},
		{
			"invalid after a kept copy", "checks: []", exitUsage, "",
			"womm: something is in the place of the clean copy, a folder: " + path + "\nIt can hold `copy` files and any secrets in them. The next run that gets as far as making its own copy removes it.\n", true,
		},
		{
			"missing copy file", "copy: [.missing]\nchecks: [{name: unit, run: 'true'}]", exitCouldNotRun,
			"", ".missing", false,
		},
		{"invalid", "checks: []", exitUsage, "", "womm cannot use womm.yml", false},
	} {
		p.repo.Write("womm.yml", "version: 1\n"+tt.config+"\n")
		p.repo.Commit(tt.name)

		stdout := &stoppingWriter{at: "slow started"}
		// One after the other, because they share a working folder.
		process := p.process(p.repo.Dir())
		process.Stdout = stdout
		process.Stops = func(ctx context.Context) (context.Context, <-chan struct{}, func()) {
			ctx, cancel := context.WithCancelCause(ctx)
			stdout.stop = func() { cancel(errors.New("test signal")) }

			return ctx, nil, func() {}
		}

		t.Log(tt.name)

		got := execute(t, process, "--no-mark", "--base", "none", "--keep")
		got.assertCode(t, tt.code, tt.stderr)

		if _, end, _ := strings.Cut(stdout.String(), notMarked); end != tt.stdout {
			t.Errorf("%q after the verdict, want %q", end, tt.stdout)
		}

		const nothing = "womm: no clean copy was kept, because the run ended before a command could run in it.\n"
		if strings.Contains(got.stderr, nothing) != (tt.name == "missing copy file") || !tt.there && strings.Contains(got.stderr, "in the place of") {
			t.Errorf("standard error %q", got.stderr)
		}

		if _, err := os.Lstat(path); (err == nil) != tt.there {
			t.Errorf("the clean copy: %v", err)
		}
	}
}

func TestLookAtCopy(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	process := p.process(p.repo.Dir())

	place, err := openStorage(t.Context(), process)
	if err != nil {
		t.Fatal(err)
	}

	path, err := place.CopyPath()
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	stopped, cancel := context.WithCancel(t.Context())
	cancel()

	for name, tt := range map[string]struct {
		ctx     context.Context //nolint:containedctx // Each case has its own.
		dir     string
		subject *run.Subject
		err     error
		told    bool
		found   bool
	}{
		"early error":           {t.Context(), p.repo.Dir(), nil, errors.New("odd"), false, true},
		"stopped":               {stopped, p.repo.Dir(), nil, git.ErrStopped, false, false},
		"stopped later":         {stopped, p.repo.Dir(), &run.Subject{Storage: place}, git.ErrStopped, false, true},
		"error names it":        {t.Context(), p.repo.Dir(), &run.Subject{Storage: place}, fmt.Errorf("odd: %q", path), false, true},
		"another run has it":    {t.Context(), p.repo.Dir(), nil, fmt.Errorf("odd: %w", &lock.HeldError{}), false, false},
		"not in the repository": {t.Context(), t.TempDir(), nil, errors.New("odd"), false, false},
		"told already":          {t.Context(), p.repo.Dir(), &run.Subject{Storage: place}, errors.New("odd"), true, false},
	} {
		process.Dir = tt.dir

		if left := lookAtCopy(tt.ctx, process, tt.subject, &run.Outcome{Err: tt.err, ToldOfLeft: tt.told}); (left.what != "") != tt.found || !left.early || left.is != "" || tt.found && left.path != path || left.told != tt.told {
			t.Errorf("%s: %+v", name, left)
		}
	}
}

func TestKeptPath(t *testing.T) {
	t.Parallel()

	folder := t.TempDir() + "/a\n\tb"
	shown := strings.NewReplacer("\n", "^J", "\t", "^I").Replace(folder)

	if err := errors.Join(os.Mkdir(folder, 0o700), os.WriteFile(folder+"/file", nil, 0o600), syscall.Mkfifo(folder+"/pipe", 0o600)); err != nil {
		t.Fatal(err)
	}

	const (
		later = "\nThe next run in this folder removes it\n"
		other = "In the place of the clean copy there is now "
		moved = later + "If something moved the clean copy, womm does not remove it where it is now\n"
		gone  = "No clean copy was kept: something moved or removed it. womm does not remove one that was moved\n"
	)

	for _, tt := range []struct {
		left   *left
		want   string
		copied []string
	}{
		{leftOf(&run.Kept{Path: folder, Is: cleancopy.Same}), "Kept the clean copy: " + shown + later, nil},
		{leftOf(&run.Kept{Path: folder, Is: cleancopy.Same}), "Kept the clean copy, with the `copy` files and any secrets in them: " + shown + later, []string{".env"}},
		{leftOf(&run.Kept{Path: folder, Is: cleancopy.Other}), other + "a folder that womm did not make: " + shown + moved, nil},
		{leftOf(&run.Kept{Path: folder + "/file", Is: cleancopy.Other}), other + "a file that womm did not make: " + shown + "/file" + moved, nil},
		{leftOf(&run.Kept{Path: folder + "/pipe", Is: cleancopy.Other}), other + "a special file that womm did not make: " + shown + "/pipe" + moved, nil},
		{leftOf(&run.Kept{Path: folder, Is: cleancopy.Gone}), gone, nil},
		// It went away after the run had looked.
		{leftOf(&run.Kept{Path: folder + "/gone", Is: cleancopy.Other}), gone, nil},
		{leftOf(&run.Kept{Path: folder, Err: errors.New("odd")}), "odd.\n", nil},
		{leftBefore(folder + "/file/x"), "womm: womm could not look at the place of the clean copy, " + shown + "/file/x: not a directory\n", nil},
		{leftBefore(folder + "/gone"), "womm: no clean copy was kept, because the run ended before a command could run in it.\n", nil},
	} {
		var out strings.Builder

		(&summary{out: &output{to: &out}, subject: &run.Subject{Config: &config.Config{Copy: tt.copied}}}).kept(&out, true, tt.left)

		if out.String() != tt.want {
			t.Errorf("%q, want %q", out.String(), tt.want)
		}
	}

	// Without --keep, nothing says that no copy was kept.
	for _, left := range []*left{leftBefore(folder + "/gone"), leftOf(nil), leftOf(&run.Kept{Path: folder, Is: cleancopy.Gone})} {
		var out strings.Builder

		(&summary{out: &output{to: &out}, subject: &run.Subject{Config: &config.Config{}}}).kept(&out, false, left)

		if out.Len() > 0 {
			t.Errorf("%q", out.String())
		}
	}
}

// Without --keep, a run that ends early still says once what it leaves.
func TestEarlyEnd(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nchecks: []\n")
	p.repo.Commit("invalid")

	place, err := openStorage(t.Context(), p.process(p.repo.Dir()))
	if err != nil {
		t.Fatal(err)
	}

	path, err := place.CopyPath()
	if err != nil {
		t.Fatal(err)
	}

	if err = os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	start := func(stops Stops, code int, args ...string) (got result, warned int) {
		process := p.process(p.repo.Dir())
		process.Stops = stops
		got = execute(t, process, append(args, "--no-mark", "--base", "none", "--json")...)
		got.assertCode(t, code)

		var printed object
		if json.Unmarshal([]byte(got.stdout), &printed) != nil {
			t.Fatalf("standard output %q", got.stdout)
		}

		for _, each := range printed.Warnings {
			if strings.Contains(each, path) {
				warned++
			}
		}

		return got, warned
	}

	if got, warned := start(stops(false, false, false), exitUsage); warned != 1 || !strings.Contains(got.stderr, "womm: something is in the place of the clean copy, a folder: "+path+"\n") {
		t.Errorf("%d warnings and standard error %q", warned, got.stderr)
	}

	// No git starts after a stop, so the path is not known.
	if got, warned := start(stops(true, false, false), exitInterrupted); warned != 0 || strings.Contains(got.stderr, path) {
		t.Errorf("%d warnings and standard error %q", warned, got.stderr)
	}

	p.repo.Write(".gitignore", ".a\n.b\n")
	p.repo.Write("womm.yml", "version: 1\ncopy: [.a, .b]\nchecks: [{name: unit, run: 'true'}]\n")
	p.repo.Commit("valid")
	p.repo.Write(".a", "secret")
	p.repo.Write(".b", "secret")

	twice := func(ctx context.Context) (context.Context, <-chan struct{}, func()) {
		ctx, cancel := context.WithCancelCause(ctx)
		atOnce := make(chan struct{})

		return &stoppingContext{ctx, filepath.Join(path, ".a"), sync.OnceFunc(func() {
			close(atOnce)
			cancel(errors.New("test signal"))
		})}, atOnce, func() {}
	}

	for _, args := range [][]string{nil, {"--keep"}} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}

		got, warned := start(twice, exitInterrupted, args...)
		if warned != 1 || strings.Count(got.stderr, path) != 1 || !strings.Contains(got.stderr, "What is left can include the `copy` files") || strings.Contains(got.stderr, "no clean copy was kept") {
			t.Errorf("%q: %d warnings and standard error %q", args, warned, got.stderr)
		}
	}
}

// stoppingContext calls stop when somebody asks for its error and a file is there.
type stoppingContext struct {
	context.Context //nolint:containedctx // It is one.

	file string
	stop func()
}

func (c *stoppingContext) Err() error {
	if _, err := os.Lstat(c.file); err == nil {
		c.stop()
	}

	return c.Context.Err()
}

func TestStoppedAfterAFailure(t *testing.T) {
	t.Parallel()

	process := (&project{repo: gittest.New(t), cache: t.TempDir()}).process(t.TempDir())
	process.Stops = stops(false, true, false)

	got := execute(t, process, "--no-mark")
	got.assertCode(t, exitInterrupted, "this folder is not in a git repository. ", "womm: stopped (test signal), so no result counts.")
}

func TestBaseThatIsNoBranch(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Commit("empty")

	process := p.process(p.repo.Dir())
	process.Stops = stops(false, false, false)

	got := execute(t, process, "--no-mark", "--base", "origin/main")
	got.assertCode(t, exitUsage)

	if !strings.HasSuffix(got.stderr, "Did you mean \"main\"?\n") {
		t.Errorf("standard error %q", got.stderr)
	}
}

//nolint:paralleltest // It changes the version of womm, which other tests read.
func TestReleaseEnforcesRequires(t *testing.T) {
	releaseVersion = "v1.2.3"

	t.Cleanup(func() { releaseVersion = "" })

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nrequires: \">=9.0.0\"\nbase: main\nchecks: [{name: unit, run: 'true'}]\n")
	p.repo.Commit("checks")

	process := p.process(p.repo.Dir())
	process.Stops = stops(false, false, false)

	got := execute(t, process, "--no-mark")
	got.assertCode(t, exitUsage, "9.0.0", "1.2.3")
}

//nolint:paralleltest // The signals would reach the other tests that catch them.
func TestStopsOnSignals(t *testing.T) {
	own := make(chan os.Signal, 2)

	signal.Notify(own, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(own)

	for range 50 {
		ctx, stopNow, end := stopsOnSignals(t.Context())

		// A signal has reached every channel once end has asked for no more.
		for _, each := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM} {
			if err := syscall.Kill(os.Getpid(), each); err != nil {
				t.Fatal(err)
			}

			<-own
		}

		end()

		select {
		case <-stopNow:
		default:
			t.Fatalf("after two signals the context ended with %v, and nothing was stopped at once", context.Cause(ctx))
		}
	}
}

func TestRunWithoutCacheFolder(t *testing.T) {
	t.Parallel()

	process := &Process{CacheDir: func() (string, error) { return "", fmt.Errorf("no home%s", ".\n") }}

	got := execute(t, process, "--no-mark")
	got.assertCode(t, exitCouldNotRun)

	if got.stderr != "womm: no home.\n" {
		t.Errorf("standard error %q", got.stderr)
	}
}

func TestSummaryCannotBeWritten(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nchecks: [{name: unit, run: 'true'}]\n")
	p.repo.Commit("checks")

	for failure, want := range map[error]string{errors.New("disk full"): "womm: could not write all of the summary: disk full. ", syscall.EPIPE: ""} {
		process := p.process(p.repo.Dir())
		process.Stops, process.Stdout = stops(false, false, false), failingWriter{failure}

		got := execute(t, process, "--no-mark", "--base", "none")
		got.assertCode(t, exitOK, want)

		if want == "" && got.stderr != "" {
			t.Errorf("standard error %q", got.stderr)
		}
	}
}

// waitingWriter takes nothing until the channel is closed.
type waitingWriter struct {
	strings.Builder

	open chan struct{}
}

func (w *waitingWriter) Write(block []byte) (int, error) {
	<-w.open

	return w.Builder.Write(block)
}

func TestNoLineIsLostWhenNobodyReads(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	// Two of each kind, or the room for a setup cache could make up for one.
	text := `version: 1
base: main
versions: ['true', 'true']
setup: {run: mkdir modules && echo made > modules/made, files: [womm.yml]%s}
before: ['true', 'true']
after: ['true', 'true']
checks: [{name: a, run: 'true'}, {name: b, run: 'true'}]
`

	start := func(ctx context.Context, want int) {
		stdout := &waitingWriter{open: make(chan struct{})}
		process := p.process(p.repo.Dir())
		process.Stdout = stdout
		process.Stops = func(context.Context) (context.Context, <-chan struct{}, func()) {
			return ctx, nil, func() { close(stdout.open) }
		}

		execute(t, process, "--no-mark").assertCode(t, exitOK) //nolint:contextcheck // Stops gives it the context.

		if started, over := strings.Count(stdout.String(), " started\n"), strings.Count(stdout.String(), " ended: "); started != want || over != want {
			t.Errorf("%d commands started and %d ended, want %d each, in %q", started, over, want, stdout.String())
		}
	}

	p.repo.Write("womm.yml", fmt.Sprintf(text, ""))
	p.repo.Commit("checks")
	start(t.Context(), 9)

	p.repo.Write("womm.yml", fmt.Sprintf(text, ", cache: [modules]"))
	p.repo.Commit("cache")
	start(t.Context(), 9)

	// The cache cannot be used, so the versions commands run twice.
	copies, err := filepath.Glob(filepath.Join(p.cache, "womm", "copies"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("the folders of clean copies are %q, %v", copies, err)
	}

	start(&spoilsRestore{Context: t.Context(), copies: copies[0]}, 11)
}

// spoilsRestore changes womm.yml in the clean copy once, as soon as something was
// restored next to it.
type spoilsRestore struct {
	context.Context //nolint:containedctx // It is one.

	copies string
	done   atomic.Bool
}

func (c *spoilsRestore) Err() error {
	restored, _ := filepath.Glob(filepath.Join(c.copies, "*", "modules", "made"))
	if len(restored) == 1 && c.done.CompareAndSwap(false, true) {
		_ = os.WriteFile(filepath.Join(filepath.Dir(restored[0]), "..", "womm.yml"), nil, 0o600)
	}

	return c.Context.Err()
}

func TestReportEnd(t *testing.T) {
	t.Parallel()

	cause := errors.New("test signal")

	const stopped = "womm: stopped (test signal), so no result counts. Run womm again to start over.\n"

	for _, tt := range []struct {
		err, cause error
		want       string
	}{
		{nil, nil, ""},
		{errors.New("disk full"), nil, "womm: disk full.\n"},
		{git.ErrStopped, cause, stopped},
		{errors.New("disk full"), cause, "womm: disk full.\n" + stopped},
		{errors.Join(git.ErrStopped, git.ErrStillRunning), cause, "womm: " + git.ErrStopped.Error() + "\n" + git.ErrStillRunning.Error() + ".\n" + stopped},
	} {
		var out strings.Builder

		reportEnd(&out, tt.err, tt.cause, false)

		if out.String() != tt.want {
			t.Errorf("%v and %v: %q, want %q", tt.err, tt.cause, out.String(), tt.want)
		}
	}
}

type stuckLock struct{}

func (stuckLock) Release() error { return errors.New("stuck") }

func TestFailedReleaseIsAWarning(t *testing.T) {
	t.Parallel()

	outcome := &run.Outcome{}
	release(stuckLock{}, outcome)
	release(stuckLock{}, nil)

	if len(outcome.Warnings) != 1 || outcome.Warnings[0].Error() != "stuck" {
		t.Errorf("the warnings %v, want one", outcome.Warnings)
	}
}

func TestHear(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		signals []os.Signal
		cause   string
		atOnce  bool
	}{
		{nil, "", false},
		{[]os.Signal{syscall.SIGTERM}, "terminated signal", false},
		{[]os.Signal{syscall.SIGHUP, syscall.SIGHUP}, "hangup signal", false},
		{[]os.Signal{syscall.SIGHUP, syscall.SIGHUP, os.Interrupt}, "hangup signal", true},
		{[]os.Signal{os.Interrupt, syscall.SIGHUP}, "interrupt signal", true},
		{[]os.Signal{os.Interrupt, os.Interrupt, os.Interrupt}, "interrupt signal", true},
	} {
		signals := make(chan os.Signal, len(tt.signals))
		for _, each := range tt.signals {
			signals <- each
		}

		close(signals)

		ctx, cancel := context.WithCancelCause(t.Context())
		atOnce := make(chan struct{})

		hear(signals, cancel, atOnce)

		cause := ""
		if ctx.Err() != nil {
			cause = context.Cause(ctx).Error()
		}

		if over := make(chan struct{}); cause != tt.cause || comes(atOnce, closed(over)) != tt.atOnce {
			t.Errorf("%v: the cause %q, want %q, and at once %t", tt.signals, cause, tt.cause, tt.atOnce)
		}
	}
}

func closed(channel chan struct{}) <-chan struct{} {
	close(channel)

	return channel
}

const notMarked = "Not marked: --no-mark was given\n"

func ended(command runlog.Command, state engine.State) engine.Result {
	result := engine.Result{Command: command, State: state, Started: time.Unix(1, 0), Log: "a log"}
	if state == engine.Failed {
		result.ExitCode = 1
	}

	return result
}

// reusedCheck is a check that counts because it passed for another commit.
func reusedCheck(name string, started time.Time) engine.Result {
	return engine.Result{
		Command: runlog.Check(name), State: engine.Reused, ExitCode: -1,
		Reused: &passes.Record{Passed: true, Commit: baseHash, Started: started, Took: 7 * time.Second},
	}
}

func TestSummaryCannotDriveATerminal(t *testing.T) {
	t.Parallel()

	var out strings.Builder

	(&summary{out: &output{to: &out}}).print("%s\n", "a\x1b[31mb")

	if out.String() != "a^[[31mb\n" {
		t.Errorf("%q", out.String())
	}
}

func TestVerdict(t *testing.T) {
	t.Parallel()

	advisory := ended(runlog.Check("review"), engine.Failed)
	advisory.Advisory = true
	lint, unit := ended(runlog.Check("lint"), engine.Passed), ended(runlog.Check("unit"), engine.Failed)
	reused, reusedAdvisory := reusedCheck("build", time.Unix(1, 0)), reusedCheck("notes", time.Unix(1, 0))
	reusedAdvisory.Advisory = true

	for _, tt := range []struct {
		record   engine.Record
		code     int
		ownFiles bool
		want     string
	}{
		{
			engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.SetupRestored)}, Checks: []engine.Result{lint, advisory}, Duration: 90 * time.Second},
			0, true,
			"LGTM  1 check passed in 1m 30s\nAdvisory only: review did not pass\n",
		},
		{engine.Record{Checks: []engine.Result{lint, lint}}, 0, false, "LGTM  2 checks passed in 0s, for the merge result\n"},
		{engine.Record{Checks: []engine.Result{lint, reused, lint, reusedAdvisory}}, 0, true, "LGTM  3 checks passed (1 reused) in 0s\n"},
		{engine.Record{Checks: []engine.Result{reused, reused}}, 0, false, "LGTM  2 checks passed (2 reused) in 0s, for the merge result\n"},
		{engine.Record{Checks: []engine.Result{reused, unit}}, 1, true, "1 of 2 checks did not pass, after 0s: unit\n"},
		{
			engine.Record{Checks: []engine.Result{lint, unit, {Command: runlog.Check("e2e"), State: engine.Blocked}, advisory}, After: []engine.Result{unit}},
			1, true,
			"2 of 3 checks did not pass, after 0s: unit, e2e\nAdvisory only: review did not pass\n",
		},
		{
			engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.Unverified)}, Before: []engine.Result{unit}, Checks: []engine.Result{unit}},
			1, true,
			"setup did not pass, so no check was started, after 0s\n",
		},
		{
			engine.Record{Setup: []engine.Result{lint}, Before: []engine.Result{ended(runlog.Before(1), engine.Failed)}},
			1, true,
			"before command 1 did not pass, so no check was started, after 0s\n",
		},
		{
			engine.Record{Versions: []engine.Result{ended(runlog.Versions(1), engine.Passed), ended(runlog.Versions(2), engine.Failed)}, Checks: []engine.Result{lint}},
			4, true,
			"versions command 2 did not pass, so no check was started, after 0s\n",
		},
		{
			engine.Record{Setup: []engine.Result{ended(runlog.Setup(), engine.SetupRestored)}, Checks: []engine.Result{unit}},
			1, true,
			"1 of 1 check did not pass, after 0s: unit\n",
		},
		{engine.Record{Checks: []engine.Result{lint}}, 4, true, "womm could not find out whether the checks pass\n"},
		{
			engine.Record{Versions: []engine.Result{lint}, Setup: []engine.Result{ended(runlog.Setup(), engine.Unverified)}, Err: fmt.Errorf("%w: x", engine.ErrTouched)},
			4, true,
			"Nothing ran after the `versions` commands, because files changed or could not be compared\n",
		},
		{
			engine.Record{Versions: []engine.Result{lint}, Setup: []engine.Result{ended(runlog.Setup(), engine.NotStarted)}, Err: fmt.Errorf("%w: x", engine.ErrNotBegun)},
			4, true,
			"No check was started, because womm could not make sure that no old result is left\n",
		},
		{engine.Record{Versions: []engine.Result{lint}, Checks: []engine.Result{lint}, Err: errors.New("disk full")}, 4, true, "womm could not find out whether the checks pass\n"},
		{engine.Record{Versions: []engine.Result{lint}, Err: engine.ErrTouched}, 130, true, "Stopped after 0s, so no result counts\n"},
		{engine.Record{Versions: []engine.Result{unit}, Checks: []engine.Result{lint, advisory}}, 130, true, "Stopped after 0s, so no result counts\n"},
	} {
		var out strings.Builder

		subject := &run.Subject{Snapshot: snapshot.Snapshot{OwnFiles: tt.ownFiles}}
		(&summary{out: &output{to: &out}, subject: subject}).verdict(&tt.record, tt.code)

		if out.String() != tt.want+notMarked {
			t.Errorf("%q, want %q", out.String(), tt.want+notMarked)
		}
	}
}

func TestVerdictOfAPartialRun(t *testing.T) {
	t.Parallel()

	const reason = "Not marked: --only was given\n"

	lint, unit := ended(runlog.Check("lint"), engine.Passed), ended(runlog.Check("unit"), engine.Failed)
	reused, reusedAdvisory := reusedCheck("build", time.Unix(1, 0)), reusedCheck("notes", time.Unix(1, 0))
	reusedAdvisory.Advisory = true
	review := ended(runlog.Check("review"), engine.Failed)
	review.Advisory = true
	left := engine.Result{Command: runlog.Check("left"), State: engine.NotSelected}
	alsoLeft := engine.Result{Command: runlog.Check("also left"), State: engine.NotSelected, Advisory: true}

	for _, tt := range []struct {
		checks   []engine.Result
		code     int
		ownFiles bool
		want     string
	}{
		{[]engine.Result{lint, left, alsoLeft}, 0, true, "1 selected check passed in 0s, 2 not selected\n"},
		{[]engine.Result{lint, lint, review}, 0, false, "2 selected checks passed in 0s, for the merge result, 0 not selected\nAdvisory only: review did not pass\n"},
		{[]engine.Result{lint, reused, left}, 0, true, "2 selected checks passed (1 reused) in 0s, 1 not selected\n"},
		{[]engine.Result{reusedAdvisory, left}, 0, true, "Only advisory checks were selected (1 reused), in 0s, 1 not selected\n"},
		{[]engine.Result{lint, unit, left}, 1, true, "1 of 2 selected checks did not pass, after 0s: unit, 1 not selected\n"},
		{[]engine.Result{review, left}, 0, true, "Only advisory checks ran, in 0s, 1 not selected\nAdvisory only: review did not pass\n"},
		{[]engine.Result{review, left}, 1, true, "Files changed in the clean copy, so the selected checks do not count, after 0s, 1 not selected\nAdvisory only: review did not pass\n"},
		{[]engine.Result{lint, left}, 4, true, "womm could not find out whether the checks pass\n"},
		{[]engine.Result{lint, left}, 130, true, "Stopped after 0s, so no result counts\n"},
	} {
		var out strings.Builder

		subject := &run.Subject{Snapshot: snapshot.Snapshot{OwnFiles: tt.ownFiles}}
		(&summary{out: &output{to: &out}, subject: subject}).verdict(&engine.Record{Only: []string{"named"}, Checks: tt.checks}, tt.code)

		if out.String() != tt.want+reason {
			t.Errorf("%q, want %q", out.String(), tt.want+reason)
		}
	}
}

func TestWarnings(t *testing.T) {
	t.Parallel()

	stale := errors.New("no network")
	lost := ended(runlog.Check("gone"), engine.Passed)
	lost.Err = fmt.Errorf("something still runs%s", ".")
	setup := ended(runlog.Setup(), engine.Passed)
	setup.Err = errors.New("so does this")

	subject := &run.Subject{Config: &config.Config{RequiresUnchecked: true}, Decision: &base.Decision{Base: "main"}, StaleBase: stale}

	var out strings.Builder

	show := func(subject *run.Subject, outcome *run.Outcome) {
		for _, each := range notices(subject, outcome) {
			each.report(&out)
		}
	}

	show(subject, &run.Outcome{
		Warnings: []error{stale, errors.New("other")},
		Record: &engine.Record{
			Setup: []engine.Result{setup}, Checks: []engine.Result{lost}, After: []engine.Result{ended(runlog.After(2), engine.Failed)},
			Cache: engine.CacheRecord{Warnings: []error{errors.New("old cache")}}, Err: errors.New("broken"), Warning: errors.New("odd"), ChangedAtEnd: []cleancopy.Change{{Path: "x", Kind: cleancopy.Missing}, {Path: "y", Kind: cleancopy.Missing}},
		},
	})

	want := "womm: womm.yml asks for a version of womm with `requires`, which this development build cannot check. Use a released womm if something in the file is not understood.\n" +
		"womm: warning: the base \"main\" could not be fetched, so womm used what the project last fetched of it: no network.\n" +
		"womm: warning: other.\nwomm: setup: so does this.\nwomm: gone: something still runs.\n" +
		"womm: warning: after command 2 failed, so something may be left to clear up by hand. It changes no result.\n" +
		"womm: warning: old cache.\nwomm: broken.\nwomm: warning: odd.\nwomm: warning: the clean copy no longer matched the commit after the last check had passed. " +
		"It changes no result, but look at what the `after` commands and anything left running do:\n  \"x\" is missing\n  \"y\" is missing\n"
	if out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}

	out.Reset()
	show(nil, &run.Outcome{Err: &config.ParseError{RequiresUnchecked: true}})

	if !strings.HasPrefix(want, out.String()) || out.Len() == 0 {
		t.Errorf("%q after an error in womm.yml", out.String())
	}
}

// Whatever became of the working files, nobody may take it for a result of the commit.
func TestVerdictOnWorkInProgress(t *testing.T) {
	t.Parallel()

	const reason = "Not marked: --wip was given\n"

	lint, unit := ended(runlog.Check("lint"), engine.Passed), ended(runlog.Check("unit"), engine.Failed)

	for _, ownFiles := range []bool{false, true} {
		for _, tt := range []struct {
			record engine.Record
			code   int
			want   string
		}{
			{engine.Record{Checks: []engine.Result{lint}}, 0, "LGTM  1 check passed in 0s, for your files as they were\n"},
			{engine.Record{Checks: []engine.Result{lint, reusedCheck("unit", time.Unix(1, 0))}}, 0, "LGTM  2 checks passed (1 reused) in 0s, for your files as they were\n"},
			{engine.Record{Only: []string{"lint"}, Checks: []engine.Result{lint}}, 0, "1 selected check passed in 0s, for your files as they were, 0 not selected\n"},
			{engine.Record{Checks: []engine.Result{lint, unit}}, 1, "1 of 2 checks did not pass, after 0s: unit\n"},
			{engine.Record{Checks: []engine.Result{lint}}, 130, "Stopped after 0s, so no result counts\n"},
		} {
			var out strings.Builder

			subject := &run.Subject{Snapshot: snapshot.Snapshot{Kind: snapshot.WorkInProgress, OwnFiles: ownFiles}}
			(&summary{out: &output{to: &out}, subject: subject}).verdict(&tt.record, tt.code)

			if out.String() != tt.want+reason {
				t.Errorf("%q, want %q", out.String(), tt.want+reason)
			}
		}
	}

	subject := &run.Subject{Config: &config.Config{}, Snapshot: snapshot.Snapshot{Kind: snapshot.WorkInProgress}}

	found := notices(subject, &run.Outcome{Record: &engine.Record{ChangedAtEnd: []cleancopy.Change{{Path: "x", Kind: cleancopy.Missing}}}})
	if len(found) != 1 || !strings.HasPrefix(found[0].text, "the clean copy no longer matched the files that womm took in after the last check") {
		t.Errorf("the notices %+v", found)
	}
}

// A copy that a versions command moved still holds the `copy` files.
func TestAdviceAfterVersions(t *testing.T) {
	t.Parallel()

	const (
		moved  = "the clean copy itself was removed or replaced\ncorrect it"
		advice = "\nIf a command moved the copy, it still holds the `copy` files where it is now, and womm does not remove it. Look for it and delete it."
	)

	for _, tt := range []struct {
		changed []cleancopy.Change
		copied  []string
		want    string
	}{
		{lostCopy, []string{".env"}, moved + "." + advice},
		{lostCopy, nil, moved + "."},
		// The text is not looked at.
		{[]cleancopy.Change{{Path: "x", Kind: cleancopy.Missing}}, []string{".env"}, moved + "."},
		{nil, []string{".env"}, moved + "."},
	} {
		subject := &run.Subject{Config: &config.Config{Copy: tt.copied}, Decision: &base.Decision{}}
		outcome := &run.Outcome{Record: &engine.Record{Err: fmt.Errorf("%w:\n%s", engine.ErrTouched, moved), Touched: engine.Touched{Changes: tt.changed}}}

		found, object := notices(subject, outcome), (&finished{subject: subject, outcome: outcome, left: &left{}}).object()
		if len(found) != 1 || !strings.HasSuffix(found[0].text, tt.want) || !strings.HasSuffix(*object.Error, tt.want) {
			t.Errorf("%+v and %q, want %q at the end of both", found, *object.Error, tt.want)
		}
	}
}

func TestWithoutPass(t *testing.T) {
	t.Parallel()

	made, err := fingerprint.OfCheck(&fingerprint.CheckInput{
		Definition: fingerprint.CheckDefinition{Run: "true", Timeout: 1}, Files: fingerprint.Files{}, Setup: fingerprint.NoSetup(),
		Machine: fingerprint.Machine{OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		t.Fatal(err)
	}

	odd := engine.NotFingerprinted(errors.New("odd"))
	left := ended(runlog.Check("left"), engine.NotSelected)
	record := engine.Record{
		Only:   []string{"a"},
		Checks: []engine.Result{ended(runlog.Check("a"), engine.Passed), ended(runlog.Check("b"), engine.Failed), left, ended(runlog.Check("c"), engine.Passed), ended(runlog.Check("d"), engine.Passed)},
		Fingerprints: map[string]engine.CheckFingerprint{
			"a": odd, "b": engine.Fingerprinted(&made), "c": engine.NotFingerprinted(errors.New("strange")), "d": odd,
		},
	}

	const want = "womm cannot save the result of these checks for a later run, so they always run:\n  a, d: odd.\n  c: strange."

	found := notices(nil, &run.Outcome{Record: &record})
	if len(found) != 1 || found[0] != (notice{warning, want}) {
		t.Errorf("%+v, want %q", found, want)
	}

	stopped, never := record, record
	stopped.Interrupted, never.Fingerprints = true, nil

	// Then the error says it, and nothing ran.
	closed := record
	closed.Err = fmt.Errorf("%w: odd", engine.ErrNotBegun)

	if found := notices(nil, &run.Outcome{Record: &closed}); len(found) != 1 || found[0] != (notice{problem, "womm started no check: odd."}) {
		t.Errorf("%+v, want only the error", found)
	}

	for _, record := range []*engine.Record{&stopped, &never} {
		if found := notices(nil, &run.Outcome{Record: record}); len(found) > 0 {
			t.Errorf("%+v, want nothing", found)
		}
	}
}

// table is only in the results. How a mark looks depends on the environment.
const table = " unit   0s"

// waitingProcess is a womm whose end of the signals the test sees and can hold up.
func (p *project) waitingProcess(end func()) *Process {
	p.repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}]\n")
	p.repo.Commit("checks")

	process := p.process(p.repo.Dir())
	process.Stops = func(ctx context.Context) (context.Context, <-chan struct{}, func()) { return ctx, nil, end }

	return process
}

// heldContext calls hold when womm asks it while it removes old passes, which is the last
// thing that a run does before it gives up the lock.
type heldContext struct {
	context.Context //nolint:containedctx // It stands in for the context of the signals.

	hold func()
}

func (c *heldContext) Err() error {
	if bytes.Contains(debug.Stack(), []byte(").RemoveExpired(")) {
		c.hold()
	}

	return c.Context.Err()
}

// The results are there while the lock is still held, also after a stop, and are one piece.
func TestResultsComeBeforeTheEnd(t *testing.T) {
	t.Parallel()

	for name, code := range map[string]int{"passed": exitOK, "stopped": exitInterrupted} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newProject(t)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			printed, held := make(chan struct{}), false
			process := p.waitingProcess(func() {})
			process.Stops = func(context.Context) (context.Context, <-chan struct{}, func()) {
				return &heldContext{ctx, func() {
					held = true

					select {
					case <-printed:
					case <-time.After(time.Minute):
						t.Error("no results are printed before womm gives up the lock")
					}

					if _, err := p.lock(t); err == nil {
						t.Error("the lock is free")
					}
				}}, nil, func() {}
			}
			process.Stderr = io.Discard
			process.Stdout = callingWriter(func(text string) {
				switch {
				case strings.HasPrefix(text, "  unit started") && code == exitInterrupted:
					stop()
				case strings.HasPrefix(text, "\n  "):
					if !strings.HasSuffix(text, "\n\n") {
						t.Errorf("the results come in pieces, of which one is %q", text)
					}

					close(printed)
				}
			})

			if got := Main(t.Context(), []string{"--no-mark"}, process); got != code {
				t.Errorf("exit code %d, want %d", got, code)
			}

			if !held {
				t.Error("womm did not ask the context before it gave up the lock")
			}
		})
	}
}

// writerTo stands in for a stream that leads to a file.
type writerTo struct {
	callingWriter

	path string
}

func (w writerTo) Stat() (os.FileInfo, error) { return os.Stat(w.path) }

// If both streams lead to one place, all that womm prints until the run has ended goes
// through one lock. So no message about a stop is ever written to the second one.
func TestOneLockForOnePlace(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	stopNow := make(chan struct{})
	process := p.waitingProcess(nil)
	process.Stops = func(context.Context) (context.Context, <-chan struct{}, func()) { return ctx, stopNow, func() {} }

	// Without the lock, the race detector would find this too.
	var printed strings.Builder

	process.Stdout = writerTo{func(text string) {
		printed.WriteString(text)

		switch {
		case strings.HasPrefix(text, "  unit started"):
			stop()
		case strings.HasPrefix(text, "womm: stopping: waiting"):
			close(stopNow)
		}
	}, p.cache}
	process.Stderr = writerTo{func(text string) {
		if strings.HasPrefix(text, "womm: stopping") {
			t.Errorf("without the lock comes %q", text)
		}
	}, p.cache}

	if code := Main(t.Context(), []string{"--no-mark"}, process); code != exitInterrupted {
		t.Errorf("exit code %d", code)
	}

	first, results := strings.Index(printed.String(), "womm: stopping: waiting"), strings.LastIndex(printed.String(), " unit ")
	if first < 0 || results < first {
		t.Errorf("womm printed %q, want that it is stopping, and then the results", printed.String())
	}
}

// Both streams lead to one pipe. It is full while womm prints the results, and only then
// womm is told to stop, twice.
func TestMessagesDoNotCutTheResults(t *testing.T) {
	t.Parallel()

	reader, stdout, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	// As in a shell with 2>&1. For one os.File, Go itself would keep the writes apart.
	second, err := syscall.Dup(int(stdout.Fd()))
	if err != nil {
		t.Fatal(err)
	}

	stderr := os.NewFile(uintptr(second), "stderr")

	p := newProject(t)
	process := p.waitingProcess(nil)
	// The other checks fail with more output than a pipe holds.
	loud := `line=$(printf %0900d 0); i=0; while [ $i -lt 40 ]; do echo $line; i=$((i+1)); done; exit 1`
	p.repo.Write("womm.yml", "version: 1\nbase: main\nchecks:\n  - {name: unit, run: 'true'}\n"+
		"  - {name: a, run: '"+loud+"'}\n  - {name: b, run: '"+loud+"'}\n  - {name: c, run: '"+loud+"'}\n")
	p.repo.Commit("loud checks")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	begun, stopped, stopNow := make(chan struct{}), make(chan struct{}), make(chan struct{})
	stop := sync.OnceFunc(func() {
		<-begun
		cancel()
		close(stopNow)
		close(stopped)
	})
	process.Stops = func(context.Context) (context.Context, <-chan struct{}, func()) {
		return &heldContext{ctx, stop}, stopNow, func() {}
	}
	process.Stdout, process.Stderr = stdout, stderr

	var reading sync.WaitGroup

	var text strings.Builder

	reading.Go(func() {
		wait := sync.OnceFunc(func() {
			close(begun)
			<-stopped
		})
		// Each block makes room for whoever comes first.
		block := make([]byte, 4096)

		for {
			n, err := reader.Read(block)
			text.Write(block[:n])

			if strings.Contains(text.String(), " its output:\n") {
				wait()
			}

			if err != nil {
				return
			}
		}
	})

	code := Main(t.Context(), []string{"--no-mark"}, process)

	if err := errors.Join(stdout.Close(), stderr.Close()); err != nil {
		t.Error(err)
	}

	reading.Wait()

	if err := reader.Close(); err != nil {
		t.Error(err)
	}

	_, results, _ := strings.Cut(text.String(), "\n\n  ")
	_, results, _ = strings.Cut(results, "\n\n  ")
	end := strings.LastIndex(results, "  full log: womm logs")

	if code != exitInterrupted || strings.Count(results, "full log:") != 3 || strings.Contains(results[:max(end, 0)], "womm: ") {
		t.Errorf("exit code %d, and a message is in the results: %s", code, strings.ReplaceAll(results, strings.Repeat("0", 100), ""))
	}

	for _, message := range []string{"\nwomm: stopping: waiting", "\nwomm: stopping at once. "} {
		if strings.Count(text.String(), message) != 1 {
			t.Errorf("womm did not say %q once on a line of its own", message)
		}
	}
}

// Two places stay two, so that one that takes nothing cannot hold up the other.
func TestAsOne(t *testing.T) {
	t.Parallel()

	open := func(name string) *os.File {
		file, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // The path is in the test's own folder.
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = file.Close() })

		return file
	}

	folder := t.TempDir()
	a, again, b := open(filepath.Join(folder, "a")), open(filepath.Join(folder, "a")), open(filepath.Join(folder, "b"))

	if out, err := asOne(a, again); out != err {
		t.Error("one file is not one stream")
	}

	for _, stderr := range []io.Writer{b, &bytes.Buffer{}} {
		if out, err := asOne(a, stderr); out != a || err != stderr {
			t.Errorf("asOne returned %v and %v for two places", out, err)
		}
	}
}

// If nobody takes the results, womm still gives up the lock and hears no signal any more.
func TestResultsHoldNothingUp(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	ended, seen := make(chan struct{}), false
	process := p.waitingProcess(func() {
		held, err := p.lock(t)
		if err != nil {
			t.Errorf("the lock is not free: %v", err)
		} else if err := held.Release(); err != nil {
			t.Error(err)
		}

		close(ended)
	})
	process.Stdout = callingWriter(func(text string) {
		if strings.Contains(durations.ReplaceAllString(text, "0s"), table) {
			seen = true

			select {
			case <-ended:
			case <-time.After(time.Minute):
				t.Error("womm waits for whoever takes the results")
			}
		}
	})

	if code := Main(t.Context(), []string{"--no-mark"}, process); code != exitOK {
		t.Errorf("exit code %d", code)
	}

	if !seen {
		t.Error("womm printed no results")
	}
}

// Whoever stops a run reads that womm is stopping before the results.
func TestStoppingIsSaidBeforeTheResults(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		stop()

		var printed bytes.Buffer

		said := make(chan struct{})
		summary := &summary{out: &output{to: &printed}}

		go summary.results(ctx, &run.Outcome{Record: &engine.Record{}}, said)
		synctest.Wait()

		if printed.Len() > 0 {
			t.Errorf("womm printed %q before it said that it is stopping", &printed)
		}

		close(said)
		synctest.Wait()

		if printed.Len() == 0 {
			t.Error("womm printed no results")
		}
	})
}

// What the results wait for comes right after the first message, neither sooner nor with a
// later one. If there is none, it comes with the end.
func TestSaidComesAfterTheFirstMessage(t *testing.T) {
	t.Parallel()

	is := func(closed <-chan struct{}) bool {
		select {
		case <-closed:
			return true
		default:
			return false
		}
	}

	ctx, stop := context.WithCancel(t.Context())
	stopNow, ended, said, first := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})

	var saying sync.WaitGroup

	saying.Go(func() {
		sayStopping(ctx, stopNow, ended, said, callingWriter(func(text string) {
			switch {
			case strings.HasPrefix(text, "womm: stopping: waiting"):
				if is(said) {
					t.Error("the results need not wait for the message")
				}

				close(first)
			case strings.HasPrefix(text, "womm: stopping at once") && !is(said):
				t.Error("the results wait for the second message")
			}
		}))
	})

	stop()
	<-first
	<-said
	close(stopNow)
	saying.Wait()

	close(ended)

	said = make(chan struct{})
	sayStopping(t.Context(), nil, ended, said, io.Discard)

	if !is(said) {
		t.Error("the results of a run that nobody stops wait for ever")
	}
}

// The results are known while no other run can begin.
func TestTestedIsCalledUnderTheLock(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: 'true'}]\n")
	p.repo.Commit("checks")

	subject, err := run.Choose(t.Context(), &run.Options{Dir: p.repo.Dir(), Environ: p.repo.Environ(), CacheDir: p.cache})
	if err != nil {
		t.Fatal(err)
	}

	calls := 0

	test(t.Context(), subject, &run.TestOptions{}, func(outcome *run.Outcome) {
		calls++

		if outcome.ExitCode() != exitOK {
			t.Errorf("the outcome is %+v", outcome)
		}

		if _, err := p.lock(t); err == nil {
			t.Error("the lock is free")
		}
	})

	if calls != 1 {
		t.Errorf("tested was called %d times", calls)
	}
}

// lock takes the lock of the project.
func (p *project) lock(t *testing.T) (*lock.Lock, error) {
	t.Helper()

	place, err := storage.Open(p.cache, &git.Repository{Root: p.repo.Dir(), CommonDir: filepath.Join(p.repo.Dir(), ".git")})
	if err != nil {
		t.Error(err)

		return nil, err
	}

	path, err := place.LockPath()
	if err != nil {
		t.Error(err)

		return nil, err
	}

	return lock.Acquire(path)
}
