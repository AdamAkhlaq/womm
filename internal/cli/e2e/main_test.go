// Package e2e tests the real womm program, as a user starts it.
package e2e

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/storage"
	"github.com/AdamAkhlaq/womm/internal/terminaltest"
)

// program is the path of the womm that every test runs.
var program string

func TestMain(m *testing.M) {
	terminaltest.Lead()
	os.Exit(buildAndRun(m))
}

func buildAndRun(m *testing.M) int {
	// Every womm would inherit one that the tests were started without, as with
	// nohup, and not hear it. Once it is caught, a new program starts with it.
	for _, each := range []os.Signal{os.Interrupt, syscall.SIGHUP} {
		if signal.Ignored(each) {
			signal.Notify(make(chan os.Signal, 1), each)
		}
	}

	folder, err := os.MkdirTemp("", "womm-e2e-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		return 1
	}
	defer os.RemoveAll(folder) //nolint:errcheck // it is a temporary folder

	program = filepath.Join(folder, "womm")

	// Without the version of the commit it is never a release, which would refuse a stand-in
	// for GitHub.
	build := exec.CommandContext(context.Background(), "go", "build", "-buildvcs=false", "-o", program, "github.com/AdamAkhlaq/womm/cmd/womm") //nolint:gosec // The arguments are fixed.
	if output, buildErr := build.CombinedOutput(); buildErr != nil {
		_, _ = fmt.Fprintf(os.Stderr, "womm could not be built: %v\n%s", buildErr, output)

		return 1
	}

	// A test that forgets womm below hands on its own environment. So this one starts no gh
	// and leads to an address where nobody listens.
	if err = errors.Join(os.Setenv("WOMM_GITHUB_TOKEN", "made-up-token"), os.Setenv("WOMM_TEST_API_URL", "http://127.0.0.1:1")); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		return 1
	}

	return m.Run()
}

func TestTheEnvironmentLeadsNowhere(t *testing.T) {
	t.Parallel()

	// The value itself could be a real token.
	if os.Getenv("WOMM_GITHUB_TOKEN") != "made-up-token" || os.Getenv("WOMM_TEST_API_URL") != "http://127.0.0.1:1" {
		t.Error("a womm with the environment of the tests could reach GitHub")
	}
}

// womm returns womm ready to start in a repository's folder, with an environment
// that leads to no file of whoever runs the tests. It is killed if it hangs.
func womm(t *testing.T, repo *gittest.Repo, args ...string) *exec.Cmd {
	t.Helper()

	if err := readSource(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)

	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // The program is the one built above.
	cmd.Dir = repo.Dir()
	cmd.Env = repo.Environ()
	// For something womm left behind that holds its output open.
	cmd.WaitDelay = 5 * time.Second

	return cmd
}

// readSource looks once at everything that womm is built from. Go keeps the results
// of tests, and runs them again only after a change to something that they are
// known to depend on. Listing a folder is enough: Go then remembers the size and
// the time of everything in it. An import would not do: the linker drops what no
// test calls, and a change to that goes unnoticed.
var readSource = sync.OnceValue(func() error {
	const top = "../../../"

	_, modErr := os.Stat(top + "go.mod")
	_, sumErr := os.Stat(top + "go.sum")

	pass := func(_ string, _ fs.DirEntry, err error) error { return err }

	return errors.Join(modErr, sumErr, filepath.WalkDir(top+"cmd", pass), filepath.WalkDir(top+"internal", pass))
})

// addLog adds a run with a log of the check unit to the storage that womm finds
// from the repository's environment.
func addLog(t *testing.T, repo *gittest.Repo, content string) {
	t.Helper()

	// What git reports, worked out here to save the time to ask.
	repository := &git.Repository{Root: repo.Dir(), CommonDir: filepath.Join(repo.Dir(), ".git")}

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

	home := homeOf(t, environ)

	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Caches")
	}

	return filepath.Join(home, ".cache")
}

func homeOf(t *testing.T, environ []string) string {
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

	return home
}
