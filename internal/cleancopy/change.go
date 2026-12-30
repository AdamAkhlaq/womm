package cleancopy

import "fmt"

// Change is one thing that is not as Create left it.
type Change struct {
	// Path is that of the commit, whole and with whatever bytes it has, or one in .git.
	// It is empty for the copy itself.
	Path string
	Kind ChangeKind
	// Detail is what is there now for OtherKind, such as "a folder", and the
	// system's reason for Unreadable. It is empty for every other kind.
	Detail string
}

// ChangeKind says what is different. Its text is fixed and has no spaces.
type ChangeKind string

const (
	// Missing means that nothing is at the path.
	Missing ChangeKind = "missing"
	// OtherContent means that a file holds other bytes.
	OtherContent ChangeKind = "other_content"
	// NowExecutable means that a file became a program. Its content may be different
	// too.
	NowExecutable ChangeKind = "executable"
	// NotExecutable means that a file was a program. Its content may be different too.
	NotExecutable ChangeKind = "not_executable"
	// OtherKind means that something else is there, such as a folder instead of a
	// file.
	OtherKind ChangeKind = "other_kind"
	// OtherTarget means that a link leads somewhere else.
	OtherTarget ChangeKind = "other_target"
	// Changing means that the path was replaced while womm read it.
	Changing ChangeKind = "changing"
	// Unreadable means that a file or a folder, or the copy itself, can no longer be
	// opened or read.
	Unreadable ChangeKind = "unreadable"
	// OtherCommit is for .git/HEAD alone, which a git command moved.
	OtherCommit ChangeKind = "other_commit"
	// RemovedOrReplaced is for the copy itself alone, and is then the only change.
	RemovedOrReplaced ChangeKind = "removed_or_replaced"
	// Added is for a path in .git alone, such as that of a new tag.
	Added ChangeKind = "added"
	// OtherIndexEntry means that git's index does not have the path as the commit does:
	// with other content or another mode, not at all, or although the commit lacks it.
	OtherIndexEntry ChangeKind = "other_index_entry"
	// IndexMark means that the index tells git to take no notice of the file on the
	// disk, as `git update-index --assume-unchanged` and `--skip-worktree` do.
	IndexMark ChangeKind = "index_mark"
)

// String is the line that Verify has for the change. The path is quoted there, and
// one of more than 200 bytes is shortened in the middle.
func (c Change) String() string {
	if c.Path == "" {
		return "the clean copy itself " + c.words()
	}

	return fmt.Sprintf("%q %s", shorten(c.Path), c.words())
}

func (c Change) words() string {
	switch c.Kind {
	case Missing:
		return "is missing"
	case OtherContent:
		return "has other content"
	case NowExecutable:
		return "is now a program"
	case NotExecutable:
		return "is no longer a program"
	case OtherKind:
		return "is now " + c.Detail
	case OtherTarget:
		return "leads somewhere else"
	case Changing:
		return "changed while womm read it"
	case Unreadable:
		if c.Path == "" {
			return "can no longer be opened: " + c.Detail
		}

		return "can no longer be read: " + c.Detail
	case OtherCommit:
		return "no longer names the commit that womm tests, so a git command has moved it"
	case RemovedOrReplaced:
		return "was removed or replaced"
	case Added:
		return "was added, and git can give other answers because of it"
	case OtherIndexEntry:
		return "is not in git's index as it is in the commit"
	case IndexMark:
		return "is marked in git's index, so that git does not look at the file"
	default:
		return "is different: " + string(c.Kind)
	}
}

// Lines returns the text that Verify has for these changes: a line for each of the
// first ten, and then how many more there are.
func Lines(changes []Change) []string {
	var lines []string

	for _, change := range changes {
		lines = append(lines, change.String())
	}

	return bounded(lines)
}
