package unsupported

import (
	"errors"
	"fmt"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	// maxListed is how many paths of each kind an error names.
	maxListed = 10

	// The decision note says how each piece of advice was tried.
	adviceOnSubmodules = "To store their files in the repository itself, remove each submodule with `git rm` and commit that first. Then add the files, for example with `git subtree add --prefix=<path> <address> <branch>`"
	adviceOnLFSFiles   = "To store the files in git itself, get their real content with `git lfs pull` and check that the files hold it. Then remove `filter=lfs diff=lfs merge=lfs` from every .gitattributes file, and from .git/info/attributes, but keep the rest of each line, such as `-text`, which protects line endings. Run `git add --renormalize .` and commit, unless you use --wip. A file that is still listed after that still holds a pointer: replace it with the real file or remove it.\nwomm goes by how a file begins. So a file whose own text only begins like a pointer is listed too, because womm cannot tell the two apart. Put a line of other text above that beginning and commit, unless you use --wip"
)

// ContentError means that a commit holds something womm cannot test. At least
// one of its lists is not empty.
type ContentError struct {
	// Commit is empty if the message is to name the working files instead, because
	// their commit is known only to womm.
	Commit     string
	Submodules Paths
	// LFSFiles are the files whose content is a Git LFS pointer.
	LFSFiles Paths
}

// Paths is a list that keeps only its first few paths.
type Paths struct {
	// Listed holds the first paths in git's order, as the bytes git stores.
	Listed []string
	// Total counts every path, including those not listed.
	Total int
}

func (p *Paths) add(path string) {
	p.Total++

	if len(p.Listed) < maxListed {
		p.Listed = append(p.Listed, path)
	}
}

// Error lists what was found, with advice for each kind.
func (e *ContentError) Error() string {
	var message strings.Builder

	// A file can begin like a pointer and still be whole.
	holds := "does not hold"
	if e.Submodules.Total == 0 {
		holds = "does not seem to hold"
	}

	tested := "commit " + e.Commit
	if e.Commit == "" {
		tested = "your files as they are now"
	}

	fmt.Fprintf(&message, "womm cannot test %s, because git %s the content of everything in it. Checks would run without these files, and could pass wrongly", tested, holds)

	e.Submodules.describe(&message, "Submodules", adviceOnSubmodules)
	e.LFSFiles.describe(&message, "Git LFS files", adviceOnLFSFiles)

	message.WriteString("\nIf the repository needs them as they are, run its checks in cloud CI instead")

	return message.String()
}

func (p *Paths) describe(message *strings.Builder, kind, advice string) {
	if p.Total == 0 {
		return
	}

	fmt.Fprintf(message, "\n%s (%d):", kind, p.Total)

	for _, path := range p.Listed {
		// Quoted, because a path can hold a line break or a terminal's control
		// characters.
		fmt.Fprintf(message, "\n  %q", path)
	}

	if rest := p.Total - len(p.Listed); rest > 0 {
		fmt.Fprintf(message, "\n  and %d more", rest)
	}

	fmt.Fprintf(message, "\n%s", advice)
}

// readError explains why womm could not find out what a commit holds. Git fails
// when a partial clone lacks something, and only its wording tells this from
// other failures.
func readError(commit string, err error) error {
	_, gitFailed := errors.AsType[*git.CommandError](err)

	err = fmt.Errorf("womm could not look for submodules and Git LFS files in commit %s: %w", commit, err)
	if gitFailed {
		err = fmt.Errorf("%w. If the project is a partial clone, run `git fetch --refetch --no-filter` in it to get every file, then try again", err)
	}

	return err
}

func unexpectedOutput(output []byte) error {
	return fmt.Errorf("git cat-file printed something womm does not understand: %.200q. Check that the git on PATH is an ordinary git, then try again", output)
}
