package git

import "strings"

// Variable returns a variable of the environment that the repository's commands
// start with, or nothing when they do not get it. A command's own Env can still
// change it.
func (r *Repository) Variable(name string) string {
	var found string

	// The last one wins, as it does for a program that is started with two.
	for _, variable := range r.git.environment {
		if value, ok := strings.CutPrefix(variable, name+"="); ok {
			found = value
		}
	}

	return found
}
