package cli

import (
	"bytes"
	"os"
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

	repo := gittest.New(t)
	repo.Commit("first")

	return &project{repo: repo, cache: t.TempDir()}
}

// startRun starts a run's logs as the engine will.
func (p *project) startRun(t *testing.T, folder, id string) runlog.Run {
	t.Helper()

	program, err := git.Find(t.Context(), p.repo.Environ())
	if err != nil {
		t.Fatal(err)
	}

	repository, err := program.Discover(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(p.cache, repository)
	if err != nil {
		t.Fatal(err)
	}

	logsDir, err := store.LogsDir()
	if err != nil {
		t.Fatal(err)
	}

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

	var stdout, stderr bytes.Buffer
	if process.Stdout == nil {
		process.Stdout = &stdout
	}

	process.Stderr = &stderr
	code := Main(t.Context(), args, process)

	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (r result) assertShown(t *testing.T, want string) {
	t.Helper()

	if r.code != exitOK || r.stderr != "" {
		t.Errorf("exit code %d and standard error %q, want 0 and nothing", r.code, r.stderr)
	}

	if r.stdout != want {
		t.Errorf("standard output %.200q, want %.200q", r.stdout, want)
	}
}

func (r result) assertFailed(t *testing.T, wants ...string) {
	t.Helper()

	if r.code != exitCouldNotRun {
		t.Errorf("exit code %d, want 4", r.code)
	}

	for _, want := range append(wants, "womm: could not show the logs: ") {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("standard error %q does not contain %q", r.stderr, want)
		}
	}
}
