// Package pattern matches repository paths against a list of patterns written
// in the style of .gitignore. It never touches the file system or git.
//
// The exact rules, and where they differ from git, are in
// docs/decisions/2026-12-24-files-patterns.md.
package pattern

import (
	"slices"
	"strings"
)

// List is a compiled list of patterns. It is safe for concurrent use.
type List struct {
	patterns []pattern
}

// pattern selects a path when its segments match the path's first segments, so
// that naming a folder selects every file beneath it.
type pattern struct {
	text    string
	exclude bool
	// beneath requires the path to go on past the segments. Both "src/" and
	// "src/**" compile to it.
	beneath  bool
	segments []segment
}

// Compile reads a list of patterns. If any of them is malformed, the error is a
// *CompileError that holds every problem. An empty list is accepted and selects
// nothing.
func Compile(patterns []string) (*List, error) {
	list := &List{patterns: make([]pattern, 0, len(patterns))}

	var problems []Problem

	for i, text := range patterns {
		compiled, fault := parse(text)
		if fault != "" {
			problems = append(problems, Problem{Index: i, Pattern: text, Message: fault})

			continue
		}

		list.patterns = append(list.patterns, compiled)
	}

	if len(problems) > 0 {
		return nil, &CompileError{Problems: problems}
	}

	return list, nil
}

// Match reports whether the list selects a file, given its path from the
// repository root as git stores it. The last pattern that matches decides, and
// a path that no pattern matches is not selected. Match applies neither Options
// nor the errors of Select, so use Select to decide which files a check depends
// on.
func (l *List) Match(path string) bool {
	segments := strings.Split(path, "/")

	for i := range slices.Backward(l.patterns) {
		if l.patterns[i].match(segments) {
			return !l.patterns[i].exclude
		}
	}

	return false
}

// Options changes how Select treats a list.
type Options struct {
	// OnlyByName is the path of a file that is left out, as if the repository
	// did not have it, unless an including pattern is exactly this text.
	// Empty means there is no such file.
	OnlyByName string
}

// Select returns the files that the list selects, in the order they were given.
// The paths are those of all files in a repository, written as git stores them.
//
// If an including pattern matches no file, or the list as a whole selects none,
// it returns no paths and a *SelectError, because a pass must never rest on a
// misspelt pattern or on no files. An empty list selects nothing, so a caller
// for which it means something else must not call Select with one.
func (l *List) Select(paths []string, options Options) ([]string, error) {
	var selected, segments []string

	hidden := options.OnlyByName
	if l.names(hidden) {
		hidden = ""
	}

	matched := make([]bool, len(l.patterns))

	for _, path := range paths {
		if hidden != "" && path == hidden {
			continue
		}

		segments = segments[:0]
		for segment := range strings.SplitSeq(path, "/") {
			segments = append(segments, segment)
		}

		if l.decide(segments, matched) {
			selected = append(selected, path)
		}
	}

	var unmatched []Problem

	for i := range l.patterns {
		if !l.patterns[i].exclude && !matched[i] {
			unmatched = append(unmatched, Problem{Index: i, Pattern: l.patterns[i].text, Message: faultUnmatched})
		}
	}

	if len(unmatched) > 0 || len(selected) == 0 {
		return nil, &SelectError{Unmatched: unmatched, Nothing: len(selected) == 0}
	}

	return selected, nil
}

// decide reports whether the path is selected, and marks in matched every
// including pattern that matches it. Once the path is decided, only including
// patterns that are not marked yet still need to be tried.
func (l *List) decide(path []string, matched []bool) bool {
	decided, selected := false, false

	for i := range slices.Backward(l.patterns) {
		p := &l.patterns[i]
		if decided && (p.exclude || matched[i]) {
			continue
		}

		if !p.match(path) {
			continue
		}

		matched[i] = true

		if !decided {
			decided, selected = true, !p.exclude
		}
	}

	return selected
}

func (l *List) names(path string) bool {
	return slices.ContainsFunc(l.patterns, func(p pattern) bool {
		return !p.exclude && p.text == path
	})
}
