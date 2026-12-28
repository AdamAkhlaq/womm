package git

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestWithSettings(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)

	for _, name := range []string{"file", "setting", "environment", "bare"} {
		repo.Git("config", "womm."+name, "file")
	}

	environ := append(repo.Environ(),
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=womm.environment", "GIT_CONFIG_VALUE_0=environment",
		"GIT_CONFIG_KEY_1=womm.bare", "GIT_CONFIG_VALUE_1=environment",
	)

	plain := find(t, environ).Bare(filepath.Join(repo.Dir(), ".git"), "womm.bare=bare")
	settings := []Setting{
		{Name: "womm.setting", Value: "s3cret=a\nb"}, {Name: "womm.environment", Value: "setting"}, {Name: "womm.bare", Value: "setting"},
	}
	configured := plain.WithSettings(settings[:1]).WithSettings(settings[1:])

	for name, want := range map[string]string{
		"file": "file", "setting": "s3cret=a\nb", "environment": "environment", "bare": "bare",
	} {
		got, err := configured.Run(t.Context(), &Command{Args: []string{"config", "--get", "womm." + name}})
		if err != nil || string(got) != want+"\n" {
			t.Errorf("womm.%s = %q, %v, want %q", name, got, err, want)
		}
	}

	if got, err := plain.Run(t.Context(), &Command{Args: []string{"config", "--get", "womm.setting"}}); err != nil || string(got) != "file\n" {
		t.Errorf("the repository that the settings were added to now has %q, %v", got, err)
	}

	_, err := configured.Run(t.Context(), &Command{Args: []string{"rev-parse", "--verify", "missing"}})
	if failure, ok := errors.AsType[*CommandError](err); !ok || strings.Contains(failure.Error(), "s3cret") {
		t.Errorf("error = %v, want one from git that does not show the settings", err)
	}
}
