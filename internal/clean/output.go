package clean

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Output is output that was cleaned. Only a Cleaner makes one, so nothing can be
// cut before it is cleaned: a cut could leave half a secret that is not found.
type Output struct {
	text string
}

// String returns the output as it is. Outside a fence, GitHub reads it as Markdown.
func (o Output) String() string {
	return o.text
}

// First returns the first lines, and a line that says how much is left out. The
// limit in characters does not count that line.
func (o Output) First(lines, characters int) Output {
	kept, left := cut(o.lines(), lines, characters, func(line []rune, size int) []rune { return line[:size] })
	if left != "" {
		kept = append(kept, "["+left+" left out]")
	}

	return Output{strings.Join(kept, "\n")}
}

// Last is like First, but returns the last lines.
func (o Output) Last(lines, characters int) Output {
	all := o.lines()
	slices.Reverse(all)

	kept, left := cut(all, lines, characters, func(line []rune, size int) []rune { return line[len(line)-size:] })
	if left != "" {
		kept = append(kept, "["+left+" left out]")
	}

	slices.Reverse(kept)

	return Output{strings.Join(kept, "\n")}
}

func (o Output) lines() []string {
	if o.text == "" {
		return nil
	}

	return strings.Split(strings.TrimSuffix(o.text, "\n"), "\n")
}

// cut returns the first lines within the limits, and says how much is not among
// them. Only if not even one line fits does it shorten that.
func cut(all []string, lines, characters int, shorten func([]rune, int) []rune) (kept []string, left string) {
	for _, line := range all[:min(max(lines, 0), len(all))] {
		size := utf8.RuneCountInString(line)
		if size > characters {
			break
		}

		// Another line needs a line break before it.
		characters -= size + 1

		kept = append(kept, line)
	}

	if len(kept) == 0 && len(all) > 0 && lines > 0 && characters > 0 {
		line := []rune(all[0])
		kept = append(kept, string(shorten(line, characters)))
		left = fmt.Sprintf("%d characters of this line", len(line)-characters)
	}

	switch more := len(all) - len(kept); {
	case more == 0:
		return kept, left
	case left != "":
		left += " and "
		fallthrough
	default:
		return kept, left + fmt.Sprintf("%d more %s", more, map[bool]string{true: "line", false: "lines"}[more == 1])
	}
}

// Fence returns the output as a fenced code block, in which GitHub shows every
// character as it is. The empty lines around it end whatever comes before.
func (o Output) Fence() string {
	longest, run := 0, 0

	for _, char := range o.text {
		// A program that normalises text makes a backquote of the other two.
		if char != '`' && char != '\u1fef' && char != '\uff40' {
			run = 0

			continue
		}

		run++
		longest = max(longest, run)
	}

	fence := strings.Repeat("`", max(longest+1, 3))

	return "\n\n" + fence + "text\n" + strings.TrimSuffix(o.text, "\n") + "\n" + fence + "\n\n"
}
