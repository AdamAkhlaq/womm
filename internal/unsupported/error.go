package unsupported

import (
	"errors"
	"fmt"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// maxListed is how many paths of each kind an error names.
const maxListed = 10

// ContentError means that a commit holds something womm cannot test. At least
// one of its lists is not empty.
type ContentError struct {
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

	fmt.Fprintf(&message, "womm cannot test commit %s, because git does not hold the content of everything in it. Checks would run without these files, and could pass wrongly", e.Commit)

	e.Submodules.describe(&message, "Submodules", "Replace each submodule with the files themselves, for example with `git subtree`, and commit the change")
	e.LFSFiles.describe(&message, "Git LFS files", "Store the files in git itself. With their real content in your working folder, run `git lfs untrack` for each pattern in .gitattributes that covers them, then `git add --renormalize .`, and commit the change")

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

// errMissing means that git listed a file whose content the repository lacks.
var errMissing = errors.New("the repository lacks the content of some files")

// searchError explains why the search for Git LFS files did not finish. Some
// versions of git fail when a partial clone lacks a file and others report it as
// missing, so both get the same advice.
func searchError(commit string, err error) error {
	_, gitFailed := errors.AsType[*git.CommandError](err)
	isMissing := errors.Is(err, errMissing)

	err = fmt.Errorf("womm could not look for Git LFS files in commit %s: %w", commit, err)
	if gitFailed || isMissing {
		err = fmt.Errorf("%w. If the project is a partial clone, run `git fetch --refetch --no-filter` in it to get every file, then try again", err)
	}

	return err
}

func unexpectedOutput(output []byte) error {
	return fmt.Errorf("git cat-file printed something womm does not understand: %.200q. Check that the git on PATH is an ordinary git, then try again", output)
}
