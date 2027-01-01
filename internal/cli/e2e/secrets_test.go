package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// TestSecretsStayInMemory looks for the values that womm keeps for a comment in all that it
// prints and leaves, when no command prints them itself.
func TestSecretsStayInMemory(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	values := []string{"in-a-copy-file", "from-the-shell", "not-part-of-a-pass"}

	repo.Write(".gitignore", "one.env\n")
	repo.Write("one.env", "PASSWORD="+values[0]+"\n")
	// The lengths show that the commands have the values.
	repo.Write("womm.yml", `version: 1
base: none
copy: [one.env]
env: {inherit: [TRACKED], inherit_untracked: [UNTRACKED]}
setup: {run: mkdir modules && echo made > modules/a, files: [womm.yml], cache: [modules]}
checks:
  - {name: unit, run: 'echo "lengths $(wc -c < one.env) ${#TRACKED} ${#UNTRACKED}" | tr -s " "'}
  - {name: fails, run: 'echo it failed; exit 1'}
`)
	repo.Commit("womm")

	for _, args := range [][]string{{"--no-mark"}, {"--no-mark", "--json"}, {"logs"}, {"logs", "unit"}} {
		cmd := womm(t, repo, args...)
		cmd.Env = append(cmd.Env, "TRACKED="+values[1], "UNTRACKED="+values[2])

		got := finish(t, cmd)
		if want := map[bool]int{true: 1, false: 0}[args[0] == "--no-mark"]; got.code != want {
			t.Errorf("%q: exit code %d, want %d: %s", args, got.code, want, got.stderr)
		}

		for _, value := range values {
			if strings.Contains(got.stdout+got.stderr, value) {
				t.Errorf("%q prints %q: %s%s", args, value, got.stdout, got.stderr)
			}
		}
	}

	var all strings.Builder

	if err := filepath.WalkDir(cacheDir(t, repo.Environ()), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}

		content, err := os.ReadFile(path) //nolint:gosec // The path is in the test's own folder.
		all.WriteString(path + "\n" + string(content) + "\n")

		return err
	}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(all.String(), "lengths 24 14 18\n") {
		t.Error("the log of the check is not there, or the check had other values")
	}

	for _, value := range values {
		if strings.Contains(all.String(), value) {
			t.Errorf("womm wrote %q to its folder", value)
		}
	}
}
