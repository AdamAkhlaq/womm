package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestCheckVersion(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		output, version, tooOld string
	}{
		{output: "git version 2.38.0\n", version: "2.38.0"},
		{output: "git version 2.38\n", version: "2.38"},
		{output: "git version 2.39.3 (Apple Git-145)\n", version: "2.39.3 (Apple Git-145)"},
		{output: "git version 2.45.1.windows.1\n", version: "2.45.1.windows.1"},
		{output: "git version 2.50.0-rc1\n", version: "2.50.0-rc1"},
		{output: "git version 2.40.GIT\n", version: "2.40.GIT"},
		{output: "git version 2.47.0.377.g1234abc\n", version: "2.47.0.377.g1234abc"},
		{output: "git version 2.100.0\n", version: "2.100.0"},
		{output: "git version 3.0.0\n", version: "3.0.0"},
		{output: "git version 2.37.7\n", tooOld: "2.37.7"},
		{output: "git version 2.9.5 (Apple Git-80)\n", tooOld: "2.9.5 (Apple Git-80)"},
		{output: "git version 1.99.0\n", tooOld: "1.99.0"},
		{output: ""},
		{output: "2.40.0\n"},
		{output: "git version two\n"},
		{output: "git version 2\n"},
		{output: "git version 99999999999999999999.1\n"},
	} {
		t.Run(test.output, func(t *testing.T) {
			t.Parallel()

			version, err := checkVersion(test.output)
			if version != test.version {
				t.Errorf("version = %q, want %q", version, test.version)
			}

			old, isOld := errors.AsType[*TooOldError](err)

			switch {
			case (err == nil) != (test.version != ""):
				t.Errorf("error = %v", err)
			case isOld != (test.tooOld != ""):
				t.Errorf("error = %v, want a TooOldError only for an old version", err)
			case isOld && (old.Found != test.tooOld || !strings.Contains(err.Error(), test.tooOld) || !strings.Contains(err.Error(), "2.38")):
				t.Errorf("error = %q, want it to name %s and 2.38", err, test.tooOld)
			}
		})
	}
}

func TestFind(t *testing.T) {
	t.Parallel()

	git := find(t, gittest.Environ(t))
	if git.Version() == "" {
		t.Error("the version is empty")
	}
}

func TestFindRefusesOldGit(t *testing.T) {
	t.Parallel()

	old := script(t, "git", "echo git version 2.37.1\n")

	_, err := Find(t.Context(), []string{"PATH=" + filepath.Dir(old) + ":/usr/bin:/bin"})
	if tooOld, ok := errors.AsType[*TooOldError](err); !ok || tooOld.Found != "2.37.1" {
		t.Errorf("error = %v, want a TooOldError for 2.37.1", err)
	}
}

func TestFindWithoutGit(t *testing.T) {
	t.Parallel()

	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	relative, err := filepath.Rel(here, filepath.Dir(script(t, "git", "echo git version 2.50.0\n")))
	if err != nil {
		t.Fatal(err)
	}

	for name, environ := range map[string][]string{
		"no PATH":              nil,
		"no git on PATH":       {"PATH=" + t.TempDir()},
		"only a relative path": {"PATH=" + relative + "::."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := Find(t.Context(), environ); !errors.Is(err, ErrNotInstalled) {
				t.Errorf("error = %v, want ErrNotInstalled", err)
			}
		})
	}
}
