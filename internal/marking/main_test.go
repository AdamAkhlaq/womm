package marking

import (
	"fmt"
	"os"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

func TestMain(m *testing.M) {
	if err := githubtest.LeadNowhere(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	os.Exit(m.Run())
}

func TestTheEnvironmentLeadsNowhere(t *testing.T) {
	t.Parallel()
	githubtest.AssertNowhere(t)
}
