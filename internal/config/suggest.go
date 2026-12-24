package config

import (
	"fmt"
	"strconv"
	"strings"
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

// respell turns a name into lowercase words with the separator between them.
func respell(name string, separator rune) string {
	words := strings.FieldsFunc(strings.ToLower(name), func(char rune) bool {
		return (char < 'a' || char > 'z') && (char < '0' || char > '9')
	})

	return strings.Join(words, string(separator))
}

func suggestValid(candidate string, isValid func(string) bool) string {
	if isValid(candidate) {
		return "Did you mean " + strconv.Quote(candidate) + "?"
	}

	return "Choose another name"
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
