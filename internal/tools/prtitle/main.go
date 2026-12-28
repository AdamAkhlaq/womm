// Command prtitle checks that the pull request title in the PR_TITLE
// environment variable follows the rules in CONTRIBUTING.md.
package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSummaryLength = 72

var (
	titlePattern = regexp.MustCompile(`^([^():!]+)(\([^()]*\))?!?:(.*)$`)
	scopePattern = regexp.MustCompile(`^\([a-z0-9][a-z0-9._/-]*\)$`)
	types        = []string{"feat", "fix", "docs", "test", "refactor", "perf", "build", "ci", "chore"}
)

func main() {
	title := os.Getenv("PR_TITLE")

	problems := checkTitle(title)
	if len(problems) == 0 {
		fmt.Printf("The pull request title %s is valid.\n", quote(title))

		return
	}

	fmt.Fprintf(os.Stderr, "The pull request title %s is not valid:\n", quote(title))

	for _, problem := range problems {
		fmt.Fprintf(os.Stderr, "- %s\n", problem)
	}

	fmt.Fprintln(os.Stderr, "Edit the title and this check runs again. CONTRIBUTING.md describes the rules.")
	os.Exit(1)
}

// quote makes text from a title safe to print in a GitHub Actions log. The
// runner obeys ##[command] anywhere in a line, and ::command:: at its start.
func quote(text string) string {
	return strings.ReplaceAll(strconv.Quote(text), "##[", `#\x23[`)
}

func checkTitle(title string) []string {
	if title == "" {
		return []string{"it is empty, or PR_TITLE is not set"}
	}

	parts := titlePattern.FindStringSubmatch(title)
	if parts == nil {
		return []string{"it must look like `type: summary` or `type(scope): summary`"}
	}

	kind, scope, rest := parts[1], parts[2], parts[3]

	var problems []string

	if !slices.Contains(types, kind) {
		problems = append(problems, fmt.Sprintf("%s is not a known type, use one of: %s", quote(kind), strings.Join(types, ", ")))
	}

	if scope != "" && !scopePattern.MatchString(scope) {
		problems = append(problems, "the scope must start with a lowercase letter or a digit and use only those and . _ / -")
	}

	return append(problems, checkSummary(rest)...)
}

// checkSummary takes everything after the colon, including the space.
func checkSummary(rest string) []string {
	summary := strings.TrimSpace(rest)
	if summary == "" {
		return []string{"the summary is missing"}
	}

	var problems []string

	if !strings.HasPrefix(rest, " "+summary) {
		problems = append(problems, "there must be exactly one space after the colon")
	}

	if !strings.HasSuffix(rest, summary) {
		problems = append(problems, "the summary must not end with a space")
	}

	if first, _ := utf8.DecodeRuneInString(summary); !unicode.IsLower(first) {
		problems = append(problems, "the summary must start with a lowercase letter")
	}

	if strings.HasSuffix(summary, ".") {
		problems = append(problems, "the summary must not end with a full stop")
	}

	if length := utf8.RuneCountInString(summary); length > maxSummaryLength {
		problems = append(problems, fmt.Sprintf("the summary is %d characters long and the limit is %d", length, maxSummaryLength))
	}

	return problems
}
