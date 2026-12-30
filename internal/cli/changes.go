package cli

import (
	"regexp"
	"strconv"
	"strings"
)

// changeWords has a fixed word for each thing that a comparison of the clean copy
// says of a path, by how its text begins. The first that fits counts.
var changeWords = []struct{ text, word string }{
	{"is missing", "missing"},
	{"has other content", "other_content"},
	{"is now a program", "executable"},
	{"is no longer a program", "not_executable"},
	{"is now ", "other_kind"},
	{"leads somewhere else", "other_target"},
	{"changed while womm read it", "changing"},
	{"can no longer be ", "unreadable"},
	{"no longer names the commit ", "other_commit"},
	{"was removed or replaced", "removed_or_replaced"},
}

var moreChanges = regexp.MustCompile(`^and (\d+) more$`)

// addChanges takes the lines of a comparison apart. They begin with the quoted path,
// or with words for the clean copy as a whole, and the last can be a count.
func (o *object) addChanges(when string, lines []string) {
	for _, line := range lines {
		if more := moreChanges.FindStringSubmatch(line); more != nil {
			count, _ := strconv.Atoi(more[1])
			o.ChangesOmitted += count

			continue
		}

		made := change{Change: "other", When: when, Text: line}
		text := strings.TrimPrefix(line, "the clean copy itself ")

		if quoted, err := strconv.QuotedPrefix(line); err == nil {
			path, _ := strconv.Unquote(quoted)
			made.Path, text = &path, strings.TrimPrefix(line[len(quoted):], " ")
		}

		for _, each := range changeWords {
			if strings.HasPrefix(text, each.text) {
				made.Change = each.word

				break
			}
		}

		o.Changes = append(o.Changes, made)
	}
}
