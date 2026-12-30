package fingerprint

import "crypto/sha256"

// SetupInput is everything that the setup fingerprint covers. All text counts byte
// by byte, so names that differ only in capitals or in Unicode form are different.
type SetupInput struct {
	Definition SetupDefinition
	// Files has every file of the tested snapshot that Definition.Files selects, in
	// any order.
	Files Files
	// Versions has the versions commands in the order of the config.
	Versions    Versions
	Machine     Machine
	Environment Environment
	// Copied has every copy file, in any order.
	Copied CopiedFiles
}

// SetupDefinition is the setup of womm.yml, with its lists as they are written. The
// timeout is not part of it, because it cannot change what a setup that passed has
// made.
type SetupDefinition struct {
	Run   string
	Files []string
	Cache []string
}

type (
	// Files is a list in which each path is given once.
	Files []File
	// Versions is a list in which the order counts.
	Versions []Version
	// CopiedFiles is a list in which each path is given once.
	CopiedFiles []CopiedFile
)

// File is a file of the commit, and what the clean copy has in its place. Path, Mode
// and Hash are those of git.TreeEntry.
type File struct {
	Path string
	// Mode is six octal digits, for a file, an executable, a symbolic link or a
	// submodule. It says what the commit has, and Kind what the clean copy has.
	Mode string
	// Hash is the full object id. Its length says whether it is SHA-1 or SHA-256.
	Hash string
	// Kind is what the commands find at the path: "file", "executable" or "link". A
	// setting or a disk can make another one of it than Mode says. A submodule has none.
	Kind string
	// Written is git's hash of what the commands find at the path, which a line ending
	// setting or a filter can make another one than Hash. For a symbolic link it is the
	// hash of the text it leads to. A submodule has none.
	Written string
}

// Version is what a versions command said about a tool.
type Version struct {
	Command string
	// Output is the SHA-256 of all that the command printed, as engine.Result has it.
	Output string
}

// Machine has the values of runtime.GOOS and runtime.GOARCH.
type Machine struct {
	OS   string
	Arch string
}

// Environment has the variables that count, in any order. It has no place for those
// of env.inherit_untracked.
type Environment struct {
	Set       []Variable
	Inherited []Variable
}

// Variable is an environment variable. Its value can be a secret.
type Variable struct {
	Name  string
	Value Value
}

// Value is that of a variable, or that it is not set. The zero value is neither and
// is refused, so that a value that was forgotten does not count as one.
type Value struct {
	// A pointer to a string is never followed by fmt, so no message that prints an
	// input shows a value.
	text  *string
	known bool
}

// SetTo is the value of a variable that is set, also to the empty text.
func SetTo(text string) Value { return Value{text: &text, known: true} }

// NotSet is for a variable of env.inherit that the shell does not have.
func NotSet() Value { return Value{known: true} }

// CopiedFile is one of the copy files. Its content is usually a secret.
type CopiedFile struct {
	Path       string
	Content    Content
	Executable bool
}

// Content stands for what a copy file holds. The zero value is refused, so that a
// file that could not be read has no fingerprint.
type Content struct {
	// The bytes of the SHA-256, behind a pointer for the same reason as in Value. fmt
	// follows one to an array.
	sum *string
}

// ContentOf keeps only a hash of the content.
func ContentOf(content []byte) Content {
	hash := sha256.Sum256(content)
	sum := string(hash[:])

	return Content{sum: &sum}
}
