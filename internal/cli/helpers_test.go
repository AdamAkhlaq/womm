package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// project is a repository with a cache folder of its own.
type project struct {
	repo  *gittest.Repo
	cache string
}

func newProject(t *testing.T) *project {
	t.Helper()

	return &project{repo: gittest.New(t), cache: t.TempDir()}
}

// startRun starts a run's logs in a worktree of the project, as the engine will.
// It works out by itself what git reports, which also saves the time to ask.
func (p *project) startRun(t *testing.T, worktree, id string) runlog.Run {
	t.Helper()

	store, err := storage.Open(p.cache, &git.Repository{Root: worktree, CommonDir: filepath.Join(p.repo.Dir(), ".git")})
	if err != nil {
		t.Fatal(err)
	}

	logsDir, err := store.LogsDir()
	if err != nil {
		t.Fatal(err)
	}

	return startIn(t, logsDir, id)
}

// newRun starts a run's logs without a project, for tests that need no git.
func newRun(t *testing.T) runlog.Run {
	t.Helper()

	return startIn(t, t.TempDir(), firstID)
}

func startIn(t *testing.T, logsDir, id string) runlog.Run {
	t.Helper()

	run, err := runlog.Start(logsDir, id)
	if err != nil {
		t.Fatal(err)
	}

	return run
}

func logPath(t *testing.T, run runlog.Run, command runlog.Command) string {
	t.Helper()

	path, err := run.LogPath(command)
	if err != nil {
		t.Fatal(err)
	}

	return path
}

func writeLog(t *testing.T, run runlog.Run, command runlog.Command, content string) {
	t.Helper()

	if err := os.WriteFile(logPath(t, run, command), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// which is the line that names the run whose logs are shown.
var which = regexp.MustCompile(`^womm: these logs are from run r[a-z2-7]{12}\. Its log folder last changed at \d{4}-\d\d-\d\d \d\d:\d\d:\d\d [+-]\d{4}\. If a later run ended before its first command, it left no logs\.\n`)

// durations matches what womm prints for the time that something took.
var durations = regexp.MustCompile(`\b(\d+m )?\d+s\b`)

// result is what a user gets from womm.
type result struct {
	code   int
	stdout string
	stderr string
}

// process returns the surroundings of a womm that is started in a folder.
func (p *project) process(folder string) *Process {
	return &Process{
		Dir:      folder,
		Environ:  p.repo.Environ(),
		CacheDir: func() (string, error) { return p.cache, nil },
	}
}

func execute(t *testing.T, process *Process, args ...string) result {
	t.Helper()

	return capture(process, func() int { return Main(t.Context(), args, process) })
}

// show shows the logs of a run as womm does once it has found it.
func show(process *Process, run runlog.Run, names ...string) result {
	return capture(process, func() int { return showLogs(process, run, nil, names, false) })
}

func capture(process *Process, action func() int) result {
	var stdout, stderr bytes.Buffer
	if process.Stdout == nil {
		process.Stdout = &stdout
	}

	process.Stderr = &stderr
	code := action()

	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (r result) assertShown(t *testing.T, want string) {
	t.Helper()

	if r.code != exitOK || which.ReplaceAllString(r.stderr, "") != "" || r.stderr == "" {
		t.Errorf("exit code %d and standard error %q, want 0 and which run it is", r.code, r.stderr)
	}

	if r.stdout != want {
		t.Errorf("standard output %.200q, want %.200q", r.stdout, want)
	}
}

func (r result) assertFailed(t *testing.T, wants ...string) {
	t.Helper()
	r.assertCode(t, exitCouldNotRun, append(wants, "womm: could not show the logs: ")...)
}

func (r result) assertCode(t *testing.T, code int, wants ...string) {
	t.Helper()

	if r.code != code {
		t.Errorf("exit code %d, want %d", r.code, code)
	}

	for _, want := range wants {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("standard error %q does not contain %q", r.stderr, want)
		}
	}
}
