package git

import (
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestVariable(t *testing.T) {
	t.Parallel()

	environ := append(gittest.Environ(t), "GIT_SSH_COMMAND=first", "GIT_SSH_COMMAND=ssh -v a=b", "GIT_DIR=elsewhere")
	repository := find(t, environ).Bare(t.TempDir())

	for name, want := range map[string]string{
		"GIT_SSH_COMMAND": "ssh -v a=b", "GIT_SSH": "", "GIT_DIR": "", "GIT_TERMINAL_PROMPT": "0",
	} {
		if got := repository.Variable(name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
}
