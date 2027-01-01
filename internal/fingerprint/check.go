package fingerprint

import (
	"slices"
	"strings"
	"time"
)

// CheckInput is everything that the fingerprint of a check covers. As in SetupInput,
// all text counts byte by byte.
type CheckInput struct {
	Definition CheckDefinition
	// Files has every file of the tested snapshot that the check depends on, in any
	// order. A list that is nil is refused, because it may never have been gathered.
	// An empty one that is not nil says that there is no such file.
	Files Files
	Setup CheckSetup
	// The rest is as in SetupInput.
	Versions    Versions
	Machine     Machine
	Environment Environment
	Copied      CopiedFiles
}

// CheckDefinition is what womm.yml says about a check and about what runs around it.
// The check's name and advisory have no place in it, and neither have its patterns,
// because the files that they select are in CheckInput.
type CheckDefinition struct {
	Run string
	// Dir is empty when the check has none.
	Dir     string
	Timeout time.Duration

	UsesGit bool
	// Commit is the full hash of the one that the clean copy is at. It is for a check
	// that uses git, and refused for any other.
	Commit string
	// History is for the same checks as Commit.
	History History

	// Needs has every check that this one needs, in any order.
	Needs []Need
	// Before and After have the commands in the order of the config.
	Before []string
	After  []string
	// Ports has the names of the ports, in any order.
	Ports []string
}

// History says how much of the history of its commit a repository shows. The zero value
// says nothing, so that one that was forgotten does not count as the whole.
type History struct {
	known, shallow bool
	// ends has the lines of the shallow file in the order of their bytes.
	ends []string
}

// WholeHistory is for a repository without a shallow file.
func WholeHistory() History { return History{known: true} }

// ShallowHistory takes the shallow file, which names the commits where the history ends.
// The order of its lines has no meaning to git. With an empty one all of the history is
// there, and git calls the repository shallow all the same.
func ShallowHistory(file []byte) History {
	lines := strings.SplitSeq(strings.TrimSuffix(string(file), "\n"), "\n")

	return History{known: true, shallow: true, ends: slices.Sorted(lines)}
}

// Need is a check that another one needs. Its fingerprint is that of Check, and not
// that of a part.
type Need struct {
	Name        string
	Fingerprint Fingerprint
}

// CheckSetup says what setup a check runs after. The zero value is refused, so that
// a setup that was forgotten does not count as none.
type CheckSetup struct {
	made Fingerprint
	none bool
}

// WithSetup is for a project with a setup, which comes from OfSetup and is never nil.
func WithSetup(setup *Setup) CheckSetup { return CheckSetup{made: setup.Fingerprint} }

// NoSetup is for a project whose womm.yml has no setup.
func NoSetup() CheckSetup { return CheckSetup{none: true} }

// Check is the fingerprint of a check and of each part of it, which tell what
// changed.
type Check struct {
	Fingerprint Fingerprint

	Definition Fingerprint
	Files      Fingerprint
	// Setup covers the fingerprint of the setup, or that there is none, and is never
	// equal to the former.
	Setup       Fingerprint
	Versions    Fingerprint
	Machine     Fingerprint
	Environment Fingerprint
	Copied      Fingerprint
}

// OfCheck makes the fingerprint of a check. Two checks have the same one only if
// everything in the input is equal. The input is not changed. Every error is an
// *InputError.
func OfCheck(input *CheckInput) (Check, error) {
	if input.Files == nil {
		return Check{}, refuse("nobody said which files the check depends on")
	}

	var check Check

	whole, err := join("check", []part{
		{"definition", &check.Definition, input.Definition.encode},
		{"files", &check.Files, input.Files.encode},
		{"setup", &check.Setup, input.Setup.encode},
		{"versions", &check.Versions, input.Versions.encode},
		{"machine", &check.Machine, input.Machine.encode},
		{"environment", &check.Environment, input.Environment.encode},
		{"copied files", &check.Copied, input.Copied.encode},
	})
	if err != nil {
		return Check{}, err
	}

	check.Fingerprint = whole

	return check, nil
}

func (d *CheckDefinition) encode() (encoding, error) {
	format := objectFormat(d.Commit)

	switch {
	case d.Run == "":
		return nil, refuse("the check has no command")
	case d.Timeout <= 0:
		return nil, refuse("the check has the timeout %s, which is not above zero", d.Timeout)
	case !d.UsesGit && d.Commit != "":
		return nil, refuse("the check does not use git, but there is a commit for it")
	case d.UsesGit && (format == "" || strings.Trim(d.Commit, "0") == ""):
		return nil, refuse("the check uses git, and %q is not the full hash of a commit", d.Commit)
	case !d.UsesGit && d.History.known:
		return nil, refuse("the check does not use git, but something is said about the history for it")
	case d.UsesGit && !d.History.known:
		return nil, refuse("the check uses git, and nobody said how much of the history there is")
	case slices.Contains(d.Before, "") || slices.Contains(d.After, ""):
		return nil, refuse("a before or after command has no text")
	}

	needs, err := sorted("needed check", d.Needs, func(need Need) string { return need.Name })
	if err != nil {
		return nil, err
	}

	ports, err := sorted("port", d.Ports, func(port string) string { return port })
	if err != nil {
		return nil, err
	}

	e := newEncoding("check definition")
	e.text(d.Run)
	e.text(d.Dir)
	e.number(uint64(d.Timeout))
	e.flag(d.UsesGit)

	if d.UsesGit {
		e.text(format)
		e.text(d.Commit)
		e.flag(d.History.shallow)
		e.texts(d.History.ends)
	}

	e.count(len(needs))

	for _, need := range needs {
		if need.Fingerprint.IsZero() {
			return nil, refuse("the needed check %q has no fingerprint", need.Name)
		}

		e.text(need.Name)
		e.text(string(need.Fingerprint.sum[:]))
	}

	e.texts(d.Before)
	e.texts(d.After)
	e.texts(ports)

	return e, nil
}

func (s CheckSetup) encode() (encoding, error) {
	if !s.none && s.made.IsZero() {
		return nil, refuse("the fingerprint of the setup is missing, and nobody said that the project has none")
	}

	e := newEncoding("check setup")
	e.flag(!s.none)

	if !s.none {
		e.text(string(s.made.sum[:]))
	}

	return e, nil
}
