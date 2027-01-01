package passes

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/AdamAkhlaq/womm/internal/clean"
)

// The comment shows no more of one check than this.
const (
	mostLines      = 200
	mostCharacters = 60_000
)

// Output is what an advisory check printed, without the secrets that its run knew of, or why
// that was not kept. Only KeepOutput, LeaveOut and the store make one.
// See docs/decisions/2027-01-01-output-of-advisory-checks.md.
type Output struct {
	// text is a function, so that nothing that prints a record shows it.
	text    func() string
	cut     bool
	leftOut Reason
}

// Reason is why an output was not kept. It is in the file as it stands here.
type Reason string

// An output is left out for one of these reasons, or for none.
const (
	// UnknownSecrets means that a `copy` file could not be read for its secrets.
	UnknownSecrets Reason = "unknown secrets"
	// TooHard means that womm gave up the search for secrets.
	TooHard Reason = "too hard to search"
	// NoLog means that the log could not be read.
	NoLog Reason = "log not read"
	// LongLine means that the last line alone is longer than what is searched.
	LongLine Reason = "last line too long"
)

// storedOutput is an output as it lies on the disk.
type storedOutput struct {
	Text    string
	Cut     bool
	LeftOut Reason
}

// KeepOutput returns the end of an output for a Record. Earlier says that there was more
// before it. The cleaner must leave the paths of the home folder as they are, or a secret
// with such a path in it, which only a later run knows of, is not found any more.
func KeepOutput(output clean.Output, earlier bool) *Output {
	whole, text := output.String(), output.Tail(mostLines, mostCharacters).String()
	cut := earlier || strings.TrimSuffix(text, "\n") != strings.TrimSuffix(whole, "\n")

	return &Output{text: func() string { return text }, cut: cut}
}

// LeaveOut says for a Record why it has no output.
func LeaveOut(why Reason) *Output {
	return &Output{text: func() string { return "" }, leftOut: why}
}

// LeftOut returns why there is no output, or nothing if there is one. That one can be empty.
func (o *Output) LeftOut() Reason { return o.leftOut }

// Cut reports whether the check printed more before this.
func (o *Output) Cut() bool { return o.cut }

// Clean is the only way to the text. The cleaner is that of the run that shows it, which can
// know of more secrets than the run that saved it. An output that was left out is an error, so
// that nobody takes it for an empty one.
func (o *Output) Clean(cleaner *clean.Cleaner) (clean.Output, error) {
	if o.leftOut != "" {
		return clean.Output{}, errors.New("womm did not keep this output: " + string(o.leftOut))
	}

	return cleaner.Clean(o.text())
}

func (o *Output) stored() *storedOutput {
	if o == nil {
		return nil
	}

	return &storedOutput{o.text(), o.cut, o.leftOut}
}

// output returns nil for a check that is not advisory. It accepts nothing that KeepOutput and
// LeaveOut do not make.
func (s *storedOutput) output() (*Output, error) {
	if s == nil {
		return nil, nil //nolint:nilnil // Most records have none.
	}

	switch s.LeftOut {
	case "":
		text := strings.TrimSuffix(s.Text, "\n")
		if strings.Count(text, "\n") >= mostLines || utf8.RuneCountInString(text) > mostCharacters {
			return nil, errDamaged
		}
	case UnknownSecrets, TooHard, NoLog, LongLine:
		if s.Text != "" || s.Cut {
			return nil, errDamaged
		}
	default:
		return nil, errDamaged
	}

	return &Output{text: func() string { return s.Text }, cut: s.Cut, leftOut: s.LeftOut}, nil
}
