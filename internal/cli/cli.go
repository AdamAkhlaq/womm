// Package cli is the womm command line.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"syscall"
)

const (
	exitOK          = 0
	exitUsage       = 2
	exitNotMarked   = 3
	exitCouldNotRun = 4
	exitInterrupted = 130
	// exitReaderGone is what a shell reports for a program that SIGPIPE ended.
	exitReaderGone = 128 + int(syscall.SIGPIPE)

	// longestMessage is in bytes, and more than any ordinary message has.
	longestMessage = 8 * 1024
)

const helpText = `womm - Works On My Machine

Run your checks locally. Mark the commit on GitHub only if they pass.

This is an early build that does not write a comment on a pull request yet.

Usage:
  womm               run the checks of the last commit, and mark it on GitHub
  womm --no-mark     run the checks of the last commit, and mark nothing
  womm --only <check>
                     run one check and what it needs, and mark nothing
  womm --wip         run the checks on your files as they are now, committed or
                     not, and mark nothing
  womm logs [name]   show the output of the last run in this folder
  womm doctor        check what a run depends on
  womm --version     print the version
  womm --help        print this help

Flags of a run:
  --base <branch>    test the commit as merged into this branch of origin
  --base none        test the commit exactly as it is
                     (--base does not go with --wip)
  --only <check>     give it once for each check that is to run
  --keep             keep the clean copy until the next run in this folder
  --json             print the result as one JSON object, and the rest on standard error
`

// Main runs womm with the given arguments, without the program name, and
// returns the exit code.
func Main(ctx context.Context, args []string, process *Process) int {
	stdout, stderr := process.Stdout, process.Stderr

	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "logs":
			return logs(ctx, args[1:], process)
		case "doctor":
			return examine(ctx, args[1:], process)
		default:
			return usageError(stderr, "womm", fmt.Sprintf("unknown command %q", args[0]))
		}
	}

	flags := flag.NewFlagSet("womm", flag.ContinueOnError)
	showVersion := flags.Bool("version", false, "")

	var chosen runFlags

	chosen.addTo(flags)

	names, err := parse(flags, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return printResult(stdout, stderr, helpText)
	case err != nil:
		return usageError(stderr, "womm", err.Error())
	case len(names) > 0:
		return usageError(stderr, "womm", fmt.Sprintf("unexpected argument %q", names[0]))
	case *showVersion:
		return printResult(stdout, stderr, "womm "+currentVersion()+"\n")
	case chosen.wip && chosen.base != nil:
		return usageError(stderr, "womm", "--wip and --base do not go together, because --wip tests your files as they are and merges them into no branch. Leave one of them out.")
	default:
		return runChecks(ctx, &chosen, process)
	}
}

// parse returns the arguments that are not flags. Unlike the flag package alone,
// it also accepts flags after them, up to an argument "--" that is not the value
// of a flag.
func parse(flags *flag.FlagSet, args []string) (names []string, err error) {
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]

		if arg == "--" {
			return append(names, args...), nil
		}

		if !strings.HasPrefix(arg, "-") || arg == "-" {
			names = append(names, arg)

			continue
		}

		name, value, given := strings.Cut(strings.TrimPrefix(arg[1:], "-"), "=")
		found := flags.Lookup(name)

		switch {
		case name == "help" || name == "h":
			return nil, flag.ErrHelp
		case found == nil:
			return nil, fmt.Errorf("there is no flag %q", arg)
		case isOnOff(found) && given:
			return nil, fmt.Errorf("--%s takes no value. Give it as --%[1]s alone", name)
		case isOnOff(found):
			value = "true"
		case !given && len(args) == 0:
			return nil, fmt.Errorf("--%s has no value: %s", name, found.Usage)
		case !given:
			value, args = args[0], args[1:]
		}

		if err := found.Value.Set(value); err != nil {
			return nil, fmt.Errorf("--%s: %w", name, err)
		}
	}

	return names, nil
}

func isOnOff(found *flag.Flag) bool {
	value, ok := found.Value.(interface{ IsBoolFlag() bool })

	return ok && value.IsBoolFlag()
}

func printResult(stdout, stderr io.Writer, text string) int {
	if _, err := io.WriteString(stdout, text); err != nil {
		return outputError(stderr, err)
	}

	return exitOK
}

// outputError says nothing about a reader that went away, such as head once it
// has enough. Normally SIGPIPE has ended womm by then, unless it is ignored.
func outputError(stderr io.Writer, err error) int {
	if errors.Is(err, syscall.EPIPE) {
		return exitReaderGone
	}

	report(stderr, "could not write the output: %v\nCheck where the output is being sent, then try again.\n", err)

	return exitCouldNotRun
}

func usageError(stderr io.Writer, command, problem string) int {
	report(stderr, "%s\nRun `%s --help` to see what %[2]s accepts.\n", problem, command)

	return exitUsage
}

// report prints a message on standard error. Every message goes through it,
// because one can hold what git printed, a path or an argument, and none of them
// may drive a terminal or flood it. The end of a long message is kept, because it
// says what to do.
func report(stderr io.Writer, format string, args ...any) {
	text := "womm: " + fmt.Sprintf(format, args...)
	if len(text) > longestMessage {
		text = text[:longestMessage/2] + "\n[...]\n" + text[len(text)-longestMessage/2:]
	}

	_, _ = io.WriteString(stderr, visible(text))
}
