package config

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Problem is one fault in womm.yml. Line and Column count from 1, and Column
// counts characters rather than bytes.
type Problem struct {
	Line    int
	Column  int
	Message string
}

func (p Problem) String() string {
	return fmt.Sprintf("womm.yml:%d:%d: %s", p.Line, p.Column, p.Message)
}

// maxProblems is the most problems reported at once. More would only bury the
// first ones.
const maxProblems = 50

// ParseError holds the first problems found in womm.yml, in file order. There
// is always at least one.
type ParseError struct {
	Problems []Problem
	// Omitted is how many more problems were found.
	Omitted int
	// RequiresUnchecked is the same as in Config. The file may be right for the
	// newer womm it asks for, so whoever prints the error must say so.
	RequiresUnchecked bool
}

func newParseError(problems []Problem) *ParseError {
	slices.SortStableFunc(problems, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})

	shown := min(len(problems), maxProblems)

	return &ParseError{Problems: problems[:shown], Omitted: len(problems) - shown}
}

// Error returns one line for each problem, and one for any that were omitted.
func (e *ParseError) Error() string {
	lines := make([]string, 0, len(e.Problems)+1)
	for _, problem := range e.Problems {
		lines = append(lines, problem.String())
	}

	if e.Omitted > 0 {
		lines = append(lines, fmt.Sprintf("womm.yml: more problems were found and are not shown: %d. Correct the ones above and try again", e.Omitted))
	}

	return strings.Join(lines, "\n")
}
