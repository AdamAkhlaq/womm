// Package cli is the womm command line.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

const (
	exitOK          = 0
	exitUsage       = 2
	exitCouldNotRun = 4
)

const helpText = `womm - Works On My Machine

Run your checks locally. Mark the commit on GitHub only if they pass.

This is an early build that cannot run checks yet.

Usage:
  womm --version   print the version
  womm --help      print this help
`

// Main runs womm with the given arguments, without the program name, and
// returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("womm", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	showVersion := flags.Bool("version", false, "")

	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return printResult(stdout, stderr, helpText)
	case err != nil:
		return usageError(stderr, err.Error())
	case flags.NArg() > 0:
		return usageError(stderr, fmt.Sprintf("unexpected argument %q", flags.Arg(0)))
	case *showVersion:
		return printResult(stdout, stderr, "womm "+currentVersion()+"\n")
	default:
		return usageError(stderr, "this build cannot run checks yet")
	}
}

func printResult(stdout, stderr io.Writer, text string) int {
	if _, err := io.WriteString(stdout, text); err != nil {
		_, _ = fmt.Fprintf(stderr, "womm: could not write the output: %v\nCheck where the output is being sent, then try again.\n", err)

		return exitCouldNotRun
	}

	return exitOK
}

func usageError(stderr io.Writer, problem string) int {
	_, _ = fmt.Fprintf(stderr, "womm: %s\nRun `womm --help` to see what womm accepts.\n", problem)

	return exitUsage
}
