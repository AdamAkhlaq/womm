package survivors

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
)

// ErrLinkedFolder means that a link, or something else that is no folder, is where womm
// keeps the files of its runs.
var ErrLinkedFolder = errors.New("this is where womm notes which runs are going on, but it is a link or not a folder. Remove it and try again, and womm will make a real folder")

// maxNamed is how many processes the message of a StillRunningError names.
const maxNamed = 10

// StillRunningError means that something which an earlier run started is still running,
// and could write into the clean copy of a new run.
type StillRunningError struct {
	// Files are the files of those runs. Whatever has one of them open is meant.
	Files []string
	// Processes are those that womm could see, by number. Others can be running too, such
	// as those of another user. It is always empty on macOS, which gives no list.
	Processes []Process
}

// Process is a running program.
type Process struct {
	ID   int
	Name string
}

func (e *StillRunningError) Error() string {
	return e.message(runtime.GOOS)
}

func (e *StillRunningError) message(system string) string {
	var text strings.Builder

	text.WriteString("an earlier womm run in this folder was killed, or could not stop everything, and something that it started is still running")

	for i, process := range e.Processes {
		if i == maxNamed {
			fmt.Fprintf(&text, " and %d more", len(e.Processes)-maxNamed)

			break
		}

		separator := ", "
		if i == 0 {
			separator = ": "
		}

		fmt.Fprintf(&text, "%sprocess %d (%q)", separator, process.ID, process.Name)
	}

	var files strings.Builder
	for _, file := range e.Files {
		files.WriteString(" '" + strings.ReplaceAll(file, "'", `'\''`) + "'")
	}

	text.WriteString(". It could write into a new clean copy, so womm runs nothing here until it has ended. Stop it or wait for it, then run womm again. To see all that is running, run: lsof" + files.String())

	if system == "linux" {
		text.WriteString("\nor, if lsof is not installed: fuser -v" + files.String())
	}

	text.WriteString("\nIf that shows nothing, it may belong to another user. Then run the same with sudo.")

	return text.String()
}
