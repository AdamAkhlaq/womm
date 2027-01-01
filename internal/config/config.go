// Package config reads womm.yml. It works on bytes alone and never touches the
// file system or git, because womm reads the file from a snapshot.
package config

import "time"

const (
	defaultMaxAge  = 24 * time.Hour
	defaultTimeout = 30 * time.Minute
)

// Config is the content of a womm.yml file that follows every rule that can be
// judged from the file alone.
//
// A setting whose default is a constant holds that default when the file leaves
// it out. Any other setting that was left out is nil, or empty for a string.
// Parse refuses blank text, so an empty string always means "not set". An empty
// list in the file is kept as an empty list that is not nil.
//
// Patterns are held as the file writes them. pattern.Compile accepts every list
// of them, so an error from it for a parsed Config is a fault in womm.
type Config struct {
	Version  int
	Requires string
	// RequiresUnchecked is true when the file sets requires and the running
	// womm is a development build, which has no version to compare.
	RequiresUnchecked bool
	// Base is a branch name, "none", or empty when not set.
	Base     string
	Parallel *int
	// MaxAge is zero when passes are never reused.
	MaxAge   time.Duration
	Repo     string
	Copy     []string
	Env      Env
	Versions []string
	Ports    []string
	Setup    *Setup
	Before   []string
	After    []string
	Comment  Comment
	Checks   []Check
}

// Env says which environment variables commands receive.
type Env struct {
	Set              map[string]string
	Inherit          []string
	InheritUntracked []string
}

// Setup describes how dependencies are installed.
type Setup struct {
	Run     string
	Files   []string
	Cache   []string
	Timeout time.Duration
}

// Comment controls the pull request comment.
type Comment struct {
	Enabled  bool
	Excerpts Excerpts
}

// Excerpts says when the pull request comment includes output from checks.
type Excerpts string

// The accepted values of Excerpts.
const (
	ExcerptsAuto   Excerpts = "auto"
	ExcerptsAlways Excerpts = "always"
	ExcerptsNever  Excerpts = "never"
)

// Check is one entry in the checks list. Name and Run are never blank, each name
// is used once, and Needs holds only names of other checks, with no cycles.
type Check struct {
	Name string
	Run  string
	// Files is nil when the check depends on every file, and never empty.
	Files    []string
	Needs    []string
	Timeout  time.Duration
	Advisory bool
	Dir      string
	// MaxAge is nil when the top-level value applies, and zero when this
	// check's pass is never reused.
	MaxAge  *time.Duration
	UsesGit bool
}

// MaxAgeOf returns the age from which a pass of the check is not reused any more. It is
// zero when none ever is.
func (c *Config) MaxAgeOf(check *Check) time.Duration {
	if check.MaxAge != nil {
		return *check.MaxAge
	}

	return c.MaxAge
}

// LongestMaxAge returns the longest max_age that stands anywhere in the config. No pass that
// is as old as that is reused.
func (c *Config) LongestMaxAge() time.Duration {
	longest := c.MaxAge

	for i := range c.Checks {
		if age := c.Checks[i].MaxAge; age != nil {
			longest = max(longest, *age)
		}
	}

	return longest
}
