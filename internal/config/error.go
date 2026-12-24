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

// ParseError holds every problem found in womm.yml, in file order. There is
// always at least one.
type ParseError struct {
	Problems []Problem
}

func newParseError(problems []Problem) *ParseError {
	slices.SortStableFunc(problems, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})

	return &ParseError{Problems: problems}
}

// Error returns one line for each problem.
func (e *ParseError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, problem := range e.Problems {
		lines[i] = problem.String()
	}

	return strings.Join(lines, "\n")
}
