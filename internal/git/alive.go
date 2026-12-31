package git

import (
	"fmt"
	"os"
	"syscall"
)

const (
	// aliveDescriptor is the number of the file from Alive in git. Scripts use low
	// numbers for files of their own, and node keeps those up to about 16 from what it
	// starts. The decision note on commands of a killed run has what was tried.
	aliveDescriptor = 83
	// firstExtra is the number that a program has for the first of exec.Cmd.ExtraFiles.
	firstExtra = 3
)

// handedOn returns the files that git gets besides its input and output. A nil among
// them means that git has nothing under that number, whatever womm has there.
func (g *Git) handedOn(command *Command) ([]*os.File, error) {
	if g.alive == nil {
		return nil, nil
	}

	files := make([]*os.File, aliveDescriptor-firstExtra+1)
	if command.Network {
		return files, nil
	}

	file := g.alive()

	// Starting git with a closed file would leave it out without a word.
	if file != nil && file.Fd() == ^uintptr(0) {
		return nil, fmt.Errorf("%w, because the one that shows whether git still runs was closed before. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", errNotHandedOn)
	}

	files[aliveDescriptor-firstExtra] = file

	return files, nil
}

// openFilesLimit says which limit was too low for a high descriptor. How low is too
// low depends on Go, which needs a few numbers above it while it starts a program.
func openFilesLimit() string {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return "too few files may be open at once"
	}

	return fmt.Sprintf("at most %d files may be open at once", limit.Cur)
}
