// Package e2e tests the real womm program, as a user starts it.
package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	// Go keeps the results of tests, and does not know that these depend on womm.
	_ "github.com/AdamAkhlaq/womm/internal/cli"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// program is the path of the womm that every test runs.
var program string

func TestMain(m *testing.M) {
	os.Exit(buildAndRun(m))
}

func buildAndRun(m *testing.M) int {
	folder, err := os.MkdirTemp("", "womm-e2e-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		return 1
	}
	defer os.RemoveAll(folder) //nolint:errcheck // it is a temporary folder

	program = filepath.Join(folder, "womm")

	build := exec.CommandContext(context.Background(), "go", "build", "-o", program, "github.com/AdamAkhlaq/womm/cmd/womm") //nolint:gosec // The arguments are fixed.
	if output, err := build.CombinedOutput(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "womm could not be built: %v\n%s", err, output)

		return 1
	}

	return m.Run()
}

// womm returns womm ready to start in a repository's folder, with an environment
// that leads to no file of whoever runs the tests. It is killed if it hangs.
func womm(t *testing.T, repo *gittest.Repo, args ...string) *exec.Cmd {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)

	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // The program is the one built above.
	cmd.Dir = repo.Dir()
	cmd.Env = repo.Environ()

	return cmd
}

// addLog adds a run with a log of the check unit to the storage that womm finds
// from the repository's environment.
func addLog(t *testing.T, repo *gittest.Repo, content string) {
	t.Helper()

	found, err := git.Find(t.Context(), repo.Environ())
	if err != nil {
		t.Fatal(err)
	}

	repository, err := found.Discover(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(cacheDir(t, repo.Environ()), repository)
	if err != nil {
		t.Fatal(err)
	}

	folder, err := store.LogsDir()
	if err != nil {
		t.Fatal(err)
	}

	run, err := runlog.Start(folder, "raaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}

	path, err := run.LogPath(runlog.Check("unit"))
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// cacheDir is what womm takes for the user's cache folder. The test's own
// environment names another, so os.UserCacheDir is no help.
func cacheDir(t *testing.T, environ []string) string {
	t.Helper()

	var home string

	for _, variable := range environ {
		if value, ok := strings.CutPrefix(variable, "HOME="); ok {
			home = value
		}
	}

	if home == "" {
		t.Fatal("the environment has no HOME")
	}

	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Caches")
	}

	return filepath.Join(home, ".cache")
}
