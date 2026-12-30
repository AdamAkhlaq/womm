package engine

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

const (
	runID  = "rabz27a7aaaac"
	commit = "0123456789012345678901234567890123456789"

	// waits tells the test its process id and then runs until it is stopped or the
	// test binary, which alone holds the lifeline open for writing, is gone.
	waits = `echo $$ 1<>"$WOMM_ROOT/ready"; exec 3<>"$LIFELINE" 4<"$LIFELINE" 3>&-; read -r _ <&4`
)

var lifeline string

func TestMain(m *testing.M) {
	code, err := runTests(m)
	if err != nil {
		fmt.Println(err)

		code = 1
	}

	os.Exit(code)
}

func runTests(m *testing.M) (int, error) {
	dir, err := os.MkdirTemp("", "womm-engine-test")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir) //nolint:errcheck // only a pipe is left if it fails

	lifeline = filepath.Join(dir, "lifeline")
	err = syscall.Mkfifo(lifeline, 0o600)
	if err != nil {
		return 0, err
	}

	writer, err := os.OpenFile(lifeline, os.O_RDWR, 0) //nolint:gosec // the path was just made
	if err != nil {
		return 0, err
	}
	defer writer.Close() //nolint:errcheck // nothing is written to it

	return m.Run(), nil
}

// fixture is a run in a throwaway folder, with real commands.
type fixture struct {
	Input

	stop func()
	// execute stands between the engine and internal/command.
	execute func(context.Context, command.Command) command.Result
	ready   *bufio.Reader
	tb      testing.TB
	// looks counts the calls of Verify.
	looks int
}

func setUp(t *testing.T, c *config.Config) *fixture {
	t.Helper()

	logs, home := t.TempDir(), t.TempDir()

	// The path of a clean copy has no link in it either.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	c.Env.Set = map[string]string{"LIFELINE": lifeline}

	env, err := runenv.New([]string{"PATH=/usr/bin:/bin", "HOME=" + home}, c.Env, nil, runenv.Run{ID: runID, Root: root})
	if err != nil {
		t.Fatal(err)
	}

	log, err := runlog.Start(filepath.Clean(logs), runID)
	if err != nil {
		t.Fatal(err)
	}

	ready := filepath.Join(root, "ready")
	if err = syscall.Mkfifo(ready, 0o600); err != nil {
		t.Fatal(err)
	}

	pipe, err := os.OpenFile(ready, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = pipe.Close() })

	stopNow, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)

	f := &fixture{
		Config: c, Root: root, Env: env, Logs: log, StopNow: stopNow.Done(),
		Commit: commit, Verify: func(context.Context) ([]cleancopy.Change, error) { return nil, nil },
		tb:    t,
		stop:  stop,
		ready: bufio.NewReader(pipe),
	}

	// A command without the channel would never end in some tests.
	f.execute = func(ctx context.Context, c command.Command) command.Result {
		if c.StopNow != f.StopNow {
			t.Errorf("%q was not given the channel that stops it at once", c.Text)

			c.StopNow = f.StopNow
		}

		return command.Run(ctx, c)
	}

	return f
}

func (f *fixture) run(ctx context.Context) *Record {
	in := f.Input

	var busy atomic.Bool

	if f.Verify != nil {
		in.Verify = func(ctx context.Context) ([]cleancopy.Change, error) {
			if !busy.CompareAndSwap(false, true) {
				f.tb.Error("two verifications overlap")
			}
			defer busy.Store(false)

			f.looks++

			return f.Verify(ctx)
		}
	}

	return newRun(&in, f.execute).run(ctx)
}

// missing has a change for each path.
func missing(paths ...string) []cleancopy.Change {
	changes := make([]cleancopy.Change, len(paths))
	for i, path := range paths {
		changes[i] = cleancopy.Change{Path: path, Kind: cleancopy.Missing}
	}

	return changes
}

// changedOnce makes Verify report a change once the file x is there.
func (f *fixture) changedOnce() {
	f.Verify = func(context.Context) ([]cleancopy.Change, error) {
		if _, err := os.Stat(filepath.Join(f.Root, "x")); err == nil {
			return missing("x"), nil
		}

		return nil, nil
	}
}

// receive waits for a signal. The limit only ends a broken test.
func receive[T any](tb testing.TB, signals <-chan T) T {
	tb.Helper()

	select {
	case signal := <-signals:
		return signal
	case <-time.After(20 * time.Second):
		tb.Error("the signal did not come")

		return *new(T)
	}
}

// waiting returns the process id of the command that runs waits. The limit only
// ends a broken test.
func (f *fixture) waiting(t *testing.T) int {
	t.Helper()

	pids := make(chan int, 1)

	go func() {
		var pid int
		if _, err := fmt.Fscanln(f.ready, &pid); err == nil {
			pids <- pid
		}
	}()

	select {
	case pid := <-pids:
		return pid
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not start")

		return 0
	}
}

func all(r *Record) []*Result {
	var list []*Result

	for _, results := range [][]Result{r.Versions, r.Setup, r.Before, r.Checks, r.After} {
		for i := range results {
			list = append(list, &results[i])
		}
	}

	return list
}

// states describes every command of a record, such as "setup passed".
func states(r *Record) string {
	var list []string

	for _, result := range all(r) {
		text := result.Command.String() + " " + string(result.State)
		if result.State == Blocked {
			text += " by " + result.By.String()
		}

		list = append(list, strings.ReplaceAll(strings.ReplaceAll(text, `"`, ""), " command ", " "))
	}

	return strings.Join(list, ", ")
}

func expect(t *testing.T, r *Record, verdict Verdict, want string) {
	t.Helper()

	if got := states(r); got != want {
		t.Errorf("states are\n%s, want\n%s", got, want)
	}

	if got := r.Verdict(); got != verdict {
		t.Errorf("verdict = %q, want %q", got, verdict)
	}

	for _, result := range all(r) {
		if result.Started.IsZero() != (result.Log == "") {
			t.Errorf("%s started at %v and has the log %q", result.Command, result.Started, result.Log)
		}

		// A command that never ran made no log.
		if _, err := os.Stat(result.Log); result.Log != "" && err != nil && result.Err == nil {
			t.Errorf("%s is said to have started: %v", result.Command, err)
		}

		if result.State == NotStarted && result.Log != "" {
			t.Errorf("%s is not started but has the log %q", result.Command, result.Log)
		}

		if result.Started.IsZero() && slices.Contains([]State{Passed, Failed, TimedOut}, result.State) && result.Err == nil {
			t.Errorf("%s is %s but has no start", result.Command, result.State)
		}
	}
}
