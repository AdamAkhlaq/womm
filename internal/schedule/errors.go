package schedule

import (
	"errors"
	"fmt"
)

const reportBug = "This is a bug in womm: please report it at https://github.com/AdamAkhlaq/womm/issues"

var errGoexit = errors.New("it ended its goroutine without returning")

// InputError is returned when the tasks, the limit or the function given to Run
// are invalid.
// Nothing has run. A valid womm.yml cannot cause it.
type InputError struct {
	Problem string
}

func (e *InputError) Error() string {
	return fmt.Sprintf("could not schedule the tasks: %s. %s", e.Problem, reportBug)
}

func invalid(format string, args ...any) error {
	return &InputError{Problem: fmt.Sprintf(format, args...)}
}

// PanicError is returned when the function that ran a task panicked, or ended
// its goroutine with runtime.Goexit.
type PanicError struct {
	Task  string
	Value any
	// Stack is the stack trace of the panic. It is empty after runtime.Goexit.
	Stack []byte
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("running %q stopped unexpectedly: %v. %s", e.Task, e.Value, reportBug)
}
