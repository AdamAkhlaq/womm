package terminaltest

import (
	"os/exec"
	"strings"
	"testing"
)

// womm itself must not have any of the code that is for tests.
func TestOnlyTestsUseThis(t *testing.T) {
	t.Parallel()

	output, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "github.com/AdamAkhlaq/womm/cmd/womm").Output()
	if err != nil {
		t.Fatal(err)
	}

	packages := strings.Fields(string(output))
	if len(packages) < 20 {
		t.Errorf("womm is made of %q, which cannot be all", packages)
	}

	for _, each := range packages {
		if each == "testing" || strings.HasPrefix(each, "github.com/AdamAkhlaq/womm/") && strings.HasSuffix(each, "test") {
			t.Errorf("womm is made of %s too, which is for tests", each)
		}
	}
}
