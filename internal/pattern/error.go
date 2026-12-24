package pattern

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	faultUnmatched = `this matches no file, so it may be misspelt. Correct it, or remove it`
	faultNoPattern = `there is no pattern, so no file is selected. Add "**" to select every file`
	faultOnlyNots  = `every pattern starts with "!", so no file is selected. Start the list with "**" to select every file that they do not exclude`
	faultCancelled = `the "!" patterns exclude every file that the others match, so no file is selected. Remove or narrow the ones that exclude too much`
)

// Problem is one pattern that is malformed or matches no file.
type Problem struct {
	// Index is the pattern's position in the list, counted from 0.
	Index   int
	Pattern string
	// Message says what is wrong and what to do, without saying where.
	Message string
}

// String names the pattern by its position counted from 1.
func (p Problem) String() string {
	return fmt.Sprintf("pattern %d, %s: %s", p.Index+1, quote(p.Pattern), p.Message)
}

// CompileError holds every malformed pattern of a list, in list order. There is
// always at least one.
type CompileError struct {
	Problems []Problem
}

// Error returns one line for each problem.
func (e *CompileError) Error() string {
	return strings.Join(describe(e.Problems), "\n")
}

// SelectError says why a selection cannot be relied on. At least one of its
// exported fields is set, and both are when both faults are present.
type SelectError struct {
	// Unmatched holds every including pattern that matches no file, in list
	// order. A pattern whose matches are all excluded by later patterns is not
	// in it.
	Unmatched []Problem
	// Nothing is set when the whole list selects no file.
	Nothing bool
	// nothing explains Nothing. It is empty when no including pattern matches a
	// file, because correcting those patterns is then the only advice that helps.
	nothing string
}

// Error returns one line for each unmatched pattern, and one if the list
// selects no file for a reason that those lines do not cover.
func (e *SelectError) Error() string {
	lines := describe(e.Unmatched)
	if e.nothing != "" {
		lines = append(lines, e.nothing)
	}

	return strings.Join(lines, "\n")
}

func describe(problems []Problem) []string {
	lines := make([]string, len(problems))
	for i, problem := range problems {
		lines[i] = problem.String()
	}

	return lines
}

func matchesOnly(name string) string {
	return fmt.Sprintf(`this matches only the file %[1]s, which is left out unless a pattern is exactly its name. Write %[1]s instead to select that file, or remove this pattern`,
		quote(name))
}

// quote shows a pattern as it was written, because an escaped backslash would
// contradict advice about a single one. Only text that could disturb a terminal
// is escaped.
func quote(text string) string {
	unprintable := func(char rune) bool { return !unicode.IsPrint(char) }
	if !utf8.ValidString(text) || strings.ContainsFunc(text, unprintable) {
		return strconv.Quote(text)
	}

	return `"` + text + `"`
}
