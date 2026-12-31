package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// suggest says what to write in place of an unknown setting: the closest known
// one if the name looks like a misspelling, otherwise all of them.
func suggest(name string, settings []setting) string {
	names := make([]string, len(settings))
	for i, s := range settings {
		names[i] = s.name
	}

	if near := closest(name, names); near != "" {
		return fmt.Sprintf("Did you mean %q?", near)
	}

	return "Remove it, or use one of: " + strings.Join(names, ", ")
}

// closest returns the known name that the given one looks like a misspelling
// of, or an empty string.
func closest(name string, known []string) string {
	// Comparing very long names would be slow, and none is valid.
	if len(name) > longestCheckName {
		return ""
	}

	found, shortest := "", max(1, len(name)/3)+1

	for _, candidate := range known {
		// The distance is never less than the difference in length.
		if len(candidate)-len(name) >= shortest {
			continue
		}

		if distance := editDistance(name, candidate); distance < shortest {
			found, shortest = candidate, distance
		}
	}

	return found
}

// respell turns a name into lowercase words with the separator between them. It makes
// nothing of an address, because one of the words could be a password.
func respell(name string, separator rune) string {
	if strings.Contains(name, "://") {
		return ""
	}

	words := strings.FieldsFunc(strings.ToLower(name), func(char rune) bool {
		return (char < 'a' || char > 'z') && (char < '0' || char > '9')
	})

	return strings.Join(words, string(separator))
}

func suggestValid(candidate string, isValid func(string) bool) string {
	return didYouMean(candidate, isValid, "Choose another name")
}

// didYouMean suggests the text, or returns otherwise if it cannot be offered.
func didYouMean(text string, isValid func(string) bool, otherwise string) string {
	shown := offer(text, isValid)
	if shown == "" {
		return otherwise
	}

	return keepQuotes("Did you mean "+shown+"?", shown)
}

// offer returns the text as a value to copy into womm.yml: always whole and in
// double quotes, where YAML reads every escape that strconv.Quote writes. It
// returns "" for text that womm would refuse or that is too long to show whole.
func offer(text string, isValid func(string) bool) string {
	if utf8.RuneCountInString(text) > longestOffered || !isValid(text) {
		return ""
	}

	return strconv.Quote(text)
}

// keepQuotes finishes advice that offers values, each as offer returns it.
func keepQuotes(advice string, offered ...string) string {
	if !slices.ContainsFunc(offered, needsQuotes) {
		return advice
	}

	if !strings.HasSuffix(advice, "?") {
		advice += "."
	}

	return advice + " Copy the double quotes too, because YAML would not read the same text without them"
}

// needsQuotes reports whether an offered value means something else, or
// nothing, once its quotes are gone. YAML itself decides, in both forms of list.
func needsQuotes(offered string) bool {
	bare := offered[1 : len(offered)-1]

	return slices.ContainsFunc([]string{"[" + bare + "]", "- " + bare}, func(list string) bool {
		root, src, problems := readDocument([]byte(list))
		if len(problems) > 0 || len(root.Content) != 1 {
			return true
		}

		read := parser{source: src}

		return strconv.Quote(read.text("", root.Content[0])) != offered
	})
}

// accepts turns a method that reads a setting into a test of one value for it.
func accepts[T any](read func(*parser, string, *yaml.Node) T) func(string) bool {
	return func(text string) bool {
		var trial parser

		read(&trial, "", &yaml.Node{Kind: yaml.ScalarNode, Tag: typeText, Style: yaml.DoubleQuotedStyle, Value: text})

		return len(trial.problems) == 0
	}
}

// editDistance counts the single-character insertions, deletions and
// replacements that turn a into b.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}

	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1

		for j := range len(b) {
			replace := diagonal
			if a[i] != b[j] {
				replace++
			}

			diagonal = row[j+1]
			row[j+1] = min(replace, row[j]+1, row[j+1]+1)
		}
	}

	return row[len(b)]
}
