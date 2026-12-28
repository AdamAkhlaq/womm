package runlog

import (
	"fmt"
	"regexp"
	"strconv"
)

const suffix = ".log"

// checkName is looser than the rule for womm.yml, but still allows nothing that
// a file system could read as a path, or as the same name as another. The limit
// leaves room for the rest of a file name of at most 255 bytes.
var checkName = regexp.MustCompile(`^[a-z0-9-]{1,200}$`)

type kind int

const (
	versions kind = iota
	setup
	before
	check
	after
)

var kindNames = [...]string{versions: "versions", setup: "setup", before: "before", check: "check", after: "after"}

// Command names one command of a run. Two of them are equal if they name the
// same command. The zero value names none.
type Command struct {
	kind   kind
	number int
	check  string
}

// Setup is the command that installs dependencies.
func Setup() Command { return Command{kind: setup} }

// Versions is the n-th of the versions commands, counted from 1.
func Versions(n int) Command { return Command{kind: versions, number: n} }

// Before is the n-th of the before commands, counted from 1.
func Before(n int) Command { return Command{kind: before, number: n} }

// After is the n-th of the after commands, counted from 1.
func After(n int) Command { return Command{kind: after, number: n} }

// Check is the check with a name.
func Check(name string) Command { return Command{kind: check, check: name} }

// String describes the command for a message. It is safe to print, whatever the
// name of a check holds.
func (c Command) String() string {
	switch c.kind {
	case setup:
		return "setup"
	case check:
		return fmt.Sprintf("check %q", c.check)
	default:
		return fmt.Sprintf("%s command %d", kindNames[c.kind], c.number)
	}
}

func (c Command) valid() bool {
	switch c.kind {
	case setup:
		return true
	case check:
		return checkName.MatchString(c.check)
	default:
		return c.number >= 1
	}
}

func (c Command) fileName() string {
	switch c.kind {
	case setup:
		return kindNames[setup] + suffix
	case check:
		return kindNames[check] + "-" + c.check + suffix
	default:
		return kindNames[c.kind] + "-" + strconv.Itoa(c.number) + suffix
	}
}
