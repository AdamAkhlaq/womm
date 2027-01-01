package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/AdamAkhlaq/womm/internal/doctor"
	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	exitProblem = 1

	// mostFindings is more than there are, so that a reader that takes nothing cannot
	// keep womm from hearing a signal.
	mostFindings = 100

	doctorHelpText = `womm doctor - check what a run depends on

Usage:
  womm doctor        check it, and say how to fix each problem

It looks at git, the project, womm's own folder, what a killed run may have
left running, womm.yml and the files of the last commit, the base branch, and
which GitHub repository this is. Then it asks GitHub about your login and the
repository, for 20 seconds at most. It posts nothing, and does not ask origin.

It exits with 0 if it finds no problem, and with 1 if there is one or if it
could not look at something.

It changes nothing in the project. Like every command it can make folders and a
lock file in womm's own folder.

The output names paths, branches, the repository, your account and programs
that are still running. It can also quote a setting that is wrong, from
womm.yml, WOMM_REPO or git's configuration. So look for anything secret before
you share it.
`
)

func examine(ctx context.Context, args []string, process *Process) int {
	names, err := parse(flag.NewFlagSet("womm doctor", flag.ContinueOnError), args)

	switch {
	case errors.Is(err, flag.ErrHelp):
		return printResult(process.Stdout, process.Stderr, doctorHelpText)
	case err != nil:
		return usageError(process.Stderr, "womm doctor", err.Error())
	case len(names) > 0:
		return usageError(process.Stderr, "womm doctor", fmt.Sprintf("unexpected argument %q", names[0]))
	}

	shown := &diagnosis{out: &output{to: process.Stdout}, inWords: needsWords(process.Environ)}
	findings := make(chan doctor.Finding, mostFindings)

	var printing sync.WaitGroup

	printing.Go(func() {
		for finding := range findings {
			shown.add(finding)
		}
	})

	ctx, stopNow, end := process.Stops(ctx)

	err = doctor.Look(ctx, &doctor.Options{
		Dir: process.Dir, Environ: process.Environ, CacheDir: process.CacheDir, Version: currentVersion(), StopNow: stopNow,
	}, func(finding doctor.Finding) { findings <- finding })

	// From here on a signal ends womm, also while it waits for a slow reader.
	end()
	close(findings)
	printing.Wait()

	if ctx.Err() != nil || err != nil {
		// The interruption itself needs no message.
		if errors.Is(err, git.ErrStillRunning) {
			report(process.Stderr, "%v.\n", err)
		}

		return exitInterrupted
	}

	return shown.end(process.Stderr)
}

// diagnosis prints what was found.
type diagnosis struct {
	out     *output
	inWords bool

	problems, unknown int
}

func (d *diagnosis) print(format string, args ...any) {
	_, _ = io.WriteString(d.out, visible(fmt.Sprintf(format, args...)))
}

func (d *diagnosis) add(finding doctor.Finding) {
	kind := markPassed

	switch finding.Kind {
	case doctor.Fine:
	case doctor.Problem:
		kind = markFailed
		d.problems++
	case doctor.Unknown:
		kind = markFailed
		d.unknown++
	case doctor.Note:
		kind = markNote
	case doctor.Skipped:
		kind = markNone
	}

	d.print("  %s %-10s   %s\n", kind.text(d.inWords), finding.Name, strings.ReplaceAll(strings.TrimRight(finding.Text, "\n"), "\n", "\n      "))
}

// end prints how many things are wrong, and returns the exit code.
func (d *diagnosis) end(stderr io.Writer) int {
	code, verdict := exitProblem, count(d.problems, "problem")

	switch {
	case d.unknown > 0:
		verdict += fmt.Sprintf(", and womm could not look at %d of these", d.unknown)
	case d.problems == 0:
		code, verdict = exitOK, "No problem found"
	}

	d.print("\n%s\n", verdict)

	if d.out.err != nil {
		return outputError(stderr, d.out.err)
	}

	return code
}
