package githubtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// MadeUp is what stands in for a token.
const MadeUp = "made-up-token-7Qx"

// Alone returns the environment with nothing in it that could lead womm to the real
// GitHub, to a real token or to the gh of this machine. Its PATH has only git and a gh.
// That gh is the shell script given, and womm then has no token from a variable. Without
// a script womm has one, and the test fails if womm starts gh.
func (s *Server) Alone(tb testing.TB, environ []string, gh string) []string {
	tb.Helper()

	git, err := exec.LookPath("git")
	if err != nil {
		tb.Fatal(err)
	}

	folder, token := tb.TempDir(), ""

	if gh == "" {
		started := filepath.Join(folder, "started")
		gh, token = ": > '"+started+"'; exit 1", MadeUp

		tb.Cleanup(func() {
			if _, err := os.Stat(started); err == nil {
				tb.Error("womm started gh")
			}
		})
	}

	for name, script := range map[string]string{"git": "exec '" + git + `' "$@"`, "gh": gh} {
		// Another process writes it. If this one did, a program that another test starts
		// meanwhile could still have it open, and Linux would not run it.
		cmd := exec.CommandContext(tb.Context(), "/bin/sh", "-c", `cat > "$1" && chmod 700 "$1"`, "sh", filepath.Join(folder, name)) //nolint:gosec // The test chose the path.
		cmd.Stdin = strings.NewReader("#!/bin/sh\n" + script + "\n")

		if err := cmd.Run(); err != nil {
			tb.Fatal(err)
		}
	}

	return append(slices.Clone(environ),
		"PATH="+folder, "WOMM_GITHUB_TOKEN="+token, "GH_TOKEN=", "GITHUB_TOKEN=", "WOMM_TEST_API_URL="+s.Address)
}
