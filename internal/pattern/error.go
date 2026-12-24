package pattern

import (
	"fmt"
	"strings"
)

// Problem is one malformed pattern.
type Problem struct {
	// Index is the pattern's position in the list, counted from 0.
	Index   int
	Pattern string
	// Message says what is wrong and what to do, without naming the pattern.
	Message string
}

// String names the pattern by its position counted from 1.
func (p Problem) String() string {
	return fmt.Sprintf("pattern %d, %q: %s", p.Index+1, p.Pattern, p.Message)
}

// CompileError holds every malformed pattern of a list, in list order. There is
// always at least one.
type CompileError struct {
	Problems []Problem
}

// Error returns one line for each problem.
func (e *CompileError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, problem := range e.Problems {
		lines[i] = problem.String()
	}

	return strings.Join(lines, "\n")
}
