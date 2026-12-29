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
	exitCouldNotRun = 4
	exitInterrupted = 130
	// exitReaderGone is what a shell reports for a program that SIGPIPE ended.
	exitReaderGone = 128 + int(syscall.SIGPIPE)
)

const helpText = `womm - Works On My Machine

Run your checks locally. Mark the commit on GitHub only if they pass.

This is an early build that cannot run checks yet.

Usage:
  womm logs [name]   show the output of the last run in this folder
  womm --version     print the version
  womm --help        print this help
`

// Main runs womm with the given arguments, without the program name, and
// returns the exit code.
func Main(ctx context.Context, args []string, process *Process) int {
	stdout, stderr := process.Stdout, process.Stderr

	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "logs":
			return logs(ctx, args[1:], process)
		default:
			return usageError(stderr, "womm", fmt.Sprintf("unknown command %q", args[0]))
		}
	}

	flags := flag.NewFlagSet("womm", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	showVersion := flags.Bool("version", false, "")

	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return printResult(stdout, stderr, helpText)
	case err != nil:
		return usageError(stderr, "womm", err.Error())
	case flags.NArg() > 0:
		return usageError(stderr, "womm", fmt.Sprintf("unexpected argument %q", flags.Arg(0)))
	case *showVersion:
		return printResult(stdout, stderr, "womm "+currentVersion()+"\n")
	default:
		return usageError(stderr, "womm", "this build cannot run checks yet")
	}
}

// parse returns the arguments that are not flags. Unlike the flag package alone,
// it also accepts flags after them.
func parse(flags *flag.FlagSet, args []string) (names []string, err error) {
	flags.SetOutput(io.Discard)

	for err = flags.Parse(args); err == nil && flags.NArg() > 0; err = flags.Parse(flags.Args()[1:]) {
		names = append(names, flags.Arg(0))
	}

	return names, err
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

	_, _ = fmt.Fprintf(stderr, "womm: could not write the output: %v\nCheck where the output is being sent, then try again.\n", err)

	return exitCouldNotRun
}

func usageError(stderr io.Writer, command, problem string) int {
	_, _ = fmt.Fprintf(stderr, "womm: %s\nRun `%s --help` to see what %[2]s accepts.\n", problem, command)

	return exitUsage
}
