// Command prtitle checks that the pull request title in the PR_TITLE
// environment variable follows the rules in CONTRIBUTING.md.
package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSummaryLength = 72

var (
	titlePattern = regexp.MustCompile(`^([^():! ]+)(\([a-z0-9][a-z0-9._/-]*\))?!?: (.+)$`)
	types        = []string{"feat", "fix", "docs", "test", "refactor", "perf", "build", "ci", "chore"}
)

func main() {
	title := os.Getenv("PR_TITLE")
	if err := checkTitle(title); err != nil {
		fmt.Fprintf(os.Stderr, "The pull request title %q is not valid: %v.\nEdit the title and this check runs again. CONTRIBUTING.md describes the rules.\n", title, err)
		os.Exit(1)
	}
}

func checkTitle(title string) error {
	if title == "" {
		return errors.New("it is empty, or PR_TITLE is not set")
	}

	parts := titlePattern.FindStringSubmatch(title)
	if parts == nil {
		return errors.New("it must look like `type: summary` or `type(scope): summary`, with a lowercase scope and one space after the colon")
	}

	kind, summary := parts[1], parts[3]
	if !slices.Contains(types, kind) {
		return fmt.Errorf("%q is not a known type, use one of: %s", kind, strings.Join(types, ", "))
	}

	if first, _ := utf8.DecodeRuneInString(summary); !unicode.IsLower(first) {
		return errors.New("the summary must start with a lowercase letter")
	}

	if strings.TrimSpace(summary) != summary {
		return errors.New("the summary must not end with a space")
	}

	if strings.HasSuffix(summary, ".") {
		return errors.New("the summary must not end with a full stop")
	}

	if length := utf8.RuneCountInString(summary); length > maxSummaryLength {
		return fmt.Errorf("the summary is %d characters long and the limit is %d", length, maxSummaryLength)
	}

	return nil
}
