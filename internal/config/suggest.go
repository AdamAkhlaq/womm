package config

import (
	"fmt"
	"strings"
)

// suggest says what to write in place of an unknown setting: the closest known
// one if the name looks like a misspelling, otherwise all of them.
func suggest(name string, settings []setting) string {
	names := make([]string, len(settings))
	closest, shortest := "", max(1, len(name)/3)+1

	for i, s := range settings {
		names[i] = s.name

		if distance := editDistance(name, s.name); distance < shortest {
			closest, shortest = s.name, distance
		}
	}

	if closest != "" {
		return fmt.Sprintf("Did you mean %q?", closest)
	}

	return "Remove it, or use one of: " + strings.Join(names, ", ")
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
