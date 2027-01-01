package e2e

import (
	"strings"
	"testing"
)

func TestDoctorAfterAKilledRun(t *testing.T) {
	t.Parallel()

	k := newKillable(t)
	k.repo.Git("remote", "add", "origin", "https://github.com/octo/app.git")
	k.repo.Write("check", k.started+k.waits)
	k.repo.Write("womm.yml", "version: 1\nbase: none\nchecks: [{name: unit, run: sh check}]\n")
	k.repo.Commit("check")

	says := func(code int, line, end string) {
		t.Helper()

		got := finish(t, womm(t, k.repo, "doctor"))
		if got.code != code || !strings.Contains(got.stdout, line) || !strings.HasSuffix(got.stdout, end) || got.stderr != "" {
			t.Errorf("%+v, want exit code %d, %q and %q", got, code, line, end)
		}
	}

	const nothing, healthy = "  ok   leftovers    nothing was found that a killed run left\n", "\n\nNo problem found\n"

	says(0, nothing, healthy)

	h := hold(t, womm(t, k.repo, "--no-mark"), k.events)
	says(0, "  note leftovers    another womm is using this folder", healthy)

	h.kill(t)
	says(1, "  FAIL leftovers    an earlier womm run in this folder was killed", "\n\n1 problem\n")

	k.goOn(t)
	waitUntilFree(t, k.repo)
	says(0, nothing, healthy)
}
