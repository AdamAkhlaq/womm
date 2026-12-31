package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/doctor"
)

func TestDoctorUsage(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}]\n")
	p.repo.Commit("checks")

	if got := execute(t, p.process(p.repo.Dir()), "doctor", "--help"); got.code != exitOK || got.stdout != doctorHelpText || got.stderr != "" {
		t.Errorf("--help gives %+v", got)
	}

	execute(t, p.process(p.repo.Dir()), "doctor", "unit").assertCode(t, exitUsage, `unexpected argument "unit"`, "`womm doctor --help`")
	execute(t, p.process(p.repo.Dir()), "doctor", "--json").assertCode(t, exitUsage, `there is no flag "--json"`)

	// Without an origin it is not known which repository this is.
	got := execute(t, p.process(p.repo.Dir()), "doctor")
	got.assertCode(t, exitProblem)

	if !strings.Contains(got.stdout, "\n  ok   base         \"main\", from womm.yml, which is the current branch\n") || !strings.HasSuffix(got.stdout, "\n\n1 problem\n") || got.stderr != "" {
		t.Errorf("womm doctor gives %+v", got)
	}

	ctx, stop := context.WithCancel(t.Context())
	stop()

	process := p.process(p.repo.Dir())
	if got := capture(process, func() int { return Main(ctx, []string{"doctor"}, process) }); got != (result{code: exitInterrupted}) {
		t.Errorf("after an interruption womm doctor gives %+v", got)
	}
}

func TestDiagnosis(t *testing.T) {
	t.Parallel()

	fine, note := doctor.Finding{Kind: doctor.Fine, Name: "git", Text: "2.47.1"}, doctor.Finding{Kind: doctor.Note, Name: "leftovers", Text: "in use"}
	problem := doctor.Finding{Kind: doctor.Problem, Name: "womm.yml", Text: "bad\x1b[31m\nCorrect it\n"}
	unknown := doctor.Finding{Kind: doctor.Unknown, Name: "files", Text: "could not look: x"}
	skipped := doctor.Finding{Kind: doctor.Skipped, Name: "repository", Text: "not checked"}

	const top = "  ✓ git          2.47.1\n  ~ leftovers    in use\n"

	for name, test := range map[string]struct {
		findings []doctor.Finding
		code     int
		want     string
	}{
		"fine":    {[]doctor.Finding{fine, note}, exitOK, top + "\nNo problem found\n"},
		"unknown": {[]doctor.Finding{fine, note, unknown}, exitProblem, top + "  ✗ files        could not look: x\n\n0 problems, and womm could not look at 1 of these\n"},
		"all": {
			[]doctor.Finding{fine, note, problem, unknown, skipped, problem},
			exitProblem,
			top + "  ✗ womm.yml     bad^[[31m\n      Correct it\n  ✗ files        could not look: x\n  - repository   not checked\n  ✗ womm.yml     bad^[[31m\n      Correct it\n\n2 problems, and womm could not look at 1 of these\n",
		},
	} {
		var stdout, stderr strings.Builder

		shown := &diagnosis{out: &output{to: &stdout}}
		for _, finding := range test.findings {
			shown.add(finding)
		}

		if code := shown.end(&stderr); code != test.code || stdout.String() != test.want || stderr.String() != "" {
			t.Errorf("%s: %d, %q and %q, want %d and %q", name, code, stdout.String(), stderr.String(), test.code, test.want)
		}
	}

	var stderr strings.Builder

	// No verdict is worth anything if nobody can read it.
	if code := (&diagnosis{out: &output{err: errors.New("disk full")}}).end(&stderr); code != exitCouldNotRun || !strings.Contains(stderr.String(), "disk full") {
		t.Errorf("exit code %d and %q", code, stderr.String())
	}
}
