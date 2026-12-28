package runenv

import "fmt"

// InputError means that no environment was built, because an argument breaks a
// rule that the rest of womm should have guaranteed. Nobody can cause one by
// what they write in womm.yml or set in their shell.
type InputError struct {
	// Problem says what is wrong. It never holds the value of a variable.
	Problem string
}

func (e *InputError) Error() string {
	return "womm could not build the environment for the project's commands: " + e.Problem +
		". This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues"
}

func refuse(format string, args ...any) error {
	return &InputError{Problem: fmt.Sprintf(format, args...)}
}
