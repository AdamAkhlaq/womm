package snapshot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// hostile prepares a run for each place where a developer can put settings: the
// global file, and variables, which git reads after every file.
func hostile(t *testing.T, settings [][2]string) map[string]*opening {
	t.Helper()

	inFile, _ := committed(t)
	inVariables, _ := committed(t)
	environ := []string{fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(settings))}

	for i, setting := range settings {
		inFile.Git("config", "--global", "--add", setting[0], setting[1])

		environ = append(environ,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, setting[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, setting[1]))
	}

	return map[string]*opening{
		"global file": prepared(t, inFile, t.TempDir()),
		"variables":   prepared(t, inVariables, t.TempDir(), environ...),
	}
}

func head(t *testing.T, run *opening) string {
	t.Helper()

	head, err := run.project.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	return head.Commit
}

func exists(path string) bool {
	_, err := os.Lstat(path)

	return err == nil
}

// assertHooks checks that the commands which run hooks run the developer's in
// an ordinary bare repository, where that is expected, and not in the store.
func assertHooks(t *testing.T, run *opening, marker string, expected bool) {
	t.Helper()

	store := run.opened(t)
	if exists(marker) {
		t.Error("a hook ran while the store was made")
	}

	for name, command := range map[string]*git.Command{
		"reference-transaction": {Args: []string{"update-ref", "refs/womm/test", head(t, run)}},
		"post-index-change": {
			Args: []string{"read-tree", head(t, run)}, Env: []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")},
		},
	} {
		if _, err := store.Run(t.Context(), command); err != nil {
			t.Errorf("%s: %v", name, err)
		}

		if exists(marker) {
			t.Errorf("the %s hook ran in the store", name)
		}

		if _, err := run.git.Bare(run.snapshots).Run(t.Context(), command); err != nil {
			t.Errorf("%s without womm's settings: %v", name, err)
		}

		if exists(marker) != expected {
			t.Errorf("the %s hook ran in an ordinary repository: %t, want %t, so this test proves nothing", name, !expected, expected)
		}

		remove(t, marker)
	}
}

func TestNoHookRunsInStore(t *testing.T) {
	t.Parallel()

	marker := filepath.Join(t.TempDir(), "marker")
	hook := script(t, "reference-transaction", "echo ran >'"+marker+"'\n")
	link(t, hook, filepath.Join(filepath.Dir(hook), "post-index-change"))

	for place, run := range hostile(t, [][2]string{{"core.hooksPath", filepath.Dir(hook)}}) {
		t.Log(place)
		assertHooks(t, run, marker, true)
	}
}

func TestNoHookFromSettingsRunsInStore(t *testing.T) {
	t.Parallel()

	marker := filepath.Join(t.TempDir(), "marker")

	for place, run := range hostile(t, [][2]string{
		{"hook.womm-test.command", "echo ran >'" + marker + "'"},
		{"hook.womm-test.event", "reference-transaction"},
		{"hook.womm-test.event", "post-index-change"},
	}) {
		var major, minor int
		if _, err := fmt.Sscanf(run.git.Version(), "%d.%d", &major, &minor); err != nil {
			t.Fatal(err)
		}

		if major == 2 && minor == 54 {
			t.Skip("git 2.54 runs hooks from settings and cannot turn them off by event, as the decision note says")
		}

		t.Log(place)
		assertHooks(t, run, marker, major > 2 || minor > 54)
	}
}

func TestNoMaintenanceStartsInStore(t *testing.T) {
	t.Parallel()

	for place, run := range hostile(t, [][2]string{{"maintenance.auto", "true"}, {"gc.auto", "1"}, {"gc.autoDetach", "false"}}) {
		// Git writes every program that it starts to this file.
		started := func(repository *git.Repository) bool {
			trace := filepath.Join(t.TempDir(), "trace")

			_, err := repository.Run(t.Context(), &git.Command{
				Args:    []string{"fetch", "--quiet", "file://" + run.project.Root, gittest.Branch},
				Env:     []string{"GIT_TRACE2_EVENT=" + trace},
				Network: true,
			})
			if err != nil {
				t.Fatal(err)
			}

			content, err := os.ReadFile(trace) //nolint:gosec // The test chose this path.
			if err != nil {
				t.Fatal(err)
			}

			return strings.Contains(string(content), `"maintenance"`)
		}

		if started(run.opened(t).repository) {
			t.Errorf("%s: maintenance started in the store", place)
		}

		if !started(run.git.Bare(run.snapshots)) {
			t.Errorf("%s: no maintenance starts in an ordinary repository, so this test proves nothing", place)
		}
	}
}

func TestStoreNeverSignsOrAsks(t *testing.T) {
	t.Parallel()

	marker := filepath.Join(t.TempDir(), "marker")
	program := script(t, "program", "echo ran >'"+marker+"'\necho secret\n")

	for place, run := range hostile(t, [][2]string{
		{"commit.gpgSign", "true"}, {"gpg.program", program}, {"user.signingKey", "test"}, {"core.askPass", program},
	}) {
		store := run.opened(t)

		_, err := store.Run(t.Context(), &git.Command{
			Args: []string{"commit-tree", "-m", "test", head(t, run) + "^{tree}"},
			Env: []string{
				"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
			},
		})
		if err != nil {
			t.Errorf("%s: %v", place, err)
		}

		_, err = store.Run(t.Context(), &git.Command{Args: []string{"credential", "fill"}, Stdin: []byte("protocol=https\nhost=host.invalid\n\n")})
		if _, ok := errors.AsType[*git.CommandError](err); !ok {
			t.Errorf("%s: error = %v, want git to fail for want of a password", place, err)
		}

		assertMissing(t, marker, place+": git signed a commit or asked for a password")
	}
}

func TestStoreIgnoresDefaultsForNewRepositories(t *testing.T) {
	t.Parallel()

	template := t.TempDir()
	write(t, filepath.Join(template, "planted"), "")

	for place, run := range hostile(t, [][2]string{
		{"init.templateDir", template},
		{"init.defaultBranch", "not..valid"},
		{"init.defaultObjectFormat", "sha256"},
		{"init.defaultRefFormat", "reftable"},
		{"core.bare", "false"},
		{"safe.bareRepository", "explicit"},
	}) {
		for range 2 {
			if _, err := run.opened(t).Exact(t.Context(), head(t, run)); err != nil {
				t.Errorf("%s: %v", place, err)
			}
		}

		if got := gitOutput(t, run.opened(t), &git.Command{Args: []string{"rev-parse", "--is-bare-repository"}}); got != "true" {
			t.Errorf("%s: git takes the store for a repository with a working tree", place)
		}

		for _, name := range []string{"planted", "reftable"} {
			assertMissing(t, filepath.Join(run.snapshots, name), place+": the store has "+name)
		}
	}
}
