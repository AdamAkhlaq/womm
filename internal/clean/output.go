package clean

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// longestRun is how many backquotes in a row a fence leaves as they are. GitHub's
// parser closes every block at 255 of them, however long its fence is.
const longestRun = 60

// Output is output that was cleaned. Only a Cleaner makes one, so nothing can be
// cut before it is cleaned: a cut could leave half a secret that is not found.
type Output struct {
	text string
	// gone is what Tail left out.
	gone missing
}

// missing is how much of an output is left out: characters of the line at the cut,
// and whole lines.
type missing struct {
	characters, lines int
}

// String returns the output as it is. Outside a fence, GitHub reads it as Markdown.
func (o Output) String() string {
	return o.text
}

// First returns the first lines, and a line that says how much is left out. The
// limit in characters does not count that line.
func (o Output) First(lines, characters int) Output {
	kept, gone := cut(o.lines(), lines, characters, func(line []rune, size int) []rune { return line[:size] })
	if gone != (missing{}) {
		kept = append(kept, gone.line())
	}

	return Output{text: strings.Join(kept, "\n")}
}

// Last is like First, but returns the last lines.
func (o Output) Last(lines, characters int) Output {
	tail := o.Tail(lines, characters)
	if tail.gone == (missing{}) {
		return Output{text: strings.TrimSuffix(tail.text, "\n")}
	}

	return Output{text: strings.TrimSuffix(tail.gone.line()+"\n"+tail.text, "\n")}
}

// Tail returns what Last needs for these or lower limits, and only that stays in
// memory. Nothing in it says yet that something is left out.
func (o Output) Tail(lines, characters int) Output {
	all := o.lines()
	slices.Reverse(all)

	kept, gone := cut(all, lines, characters, func(line []rune, size int) []rune { return line[len(line)-size:] })
	if len(kept) == 0 {
		return Output{gone: missing{lines: gone.lines + o.gone.lines}}
	}

	slices.Reverse(kept)

	// If characters are gone, there is only the line that they were in.
	gone.characters += o.gone.characters
	gone.lines += o.gone.lines

	return Output{strings.Join(kept, "\n") + "\n", gone}
}

func (o Output) lines() []string {
	if o.text == "" {
		return nil
	}

	return strings.Split(strings.TrimSuffix(o.text, "\n"), "\n")
}

// cut returns the first lines within the limits, and how much is not among them.
// Only if not even one line fits does it shorten that.
func cut(all []string, lines, characters int, shorten func([]rune, int) []rune) (kept []string, gone missing) {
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
		gone.characters = len(line) - characters
	}

	gone.lines = len(all) - len(kept)

	return kept, gone
}

// line returns the line that says how much is left out.
func (m missing) line() string {
	var parts []string

	if m.characters > 0 {
		parts = append(parts, fmt.Sprintf("%d characters of this line", m.characters))
	}

	if m.lines > 0 {
		parts = append(parts, fmt.Sprintf("%d more %s", m.lines, map[bool]string{true: "line", false: "lines"}[m.lines == 1]))
	}

	return "[" + strings.Join(parts, " and ") + " left out]"
}

// Fence returns the output as a fenced code block, in which GitHub shows every
// character as it is. Only of a very long run of backquotes it says how many there
// were. The empty lines around the block end whatever comes before.
func (o Output) Fence() string {
	var text strings.Builder

	rest, longest := strings.TrimSuffix(o.text, "\n"), 0

	for {
		start := strings.IndexFunc(rest, backquote)
		if start < 0 {
			break
		}

		end := start + len(rest[start:]) - len(strings.TrimLeftFunc(rest[start:], backquote))
		text.WriteString(rest[:start])

		if run := utf8.RuneCountInString(rest[start:end]); run > longestRun {
			fmt.Fprintf(&text, "[%d backquotes left out]", run)
		} else {
			text.WriteString(rest[start:end])
			longest = max(longest, run)
		}

		rest = rest[end:]
	}

	fence := strings.Repeat("`", max(longest+1, 3))

	return "\n\n" + fence + "text\n" + text.String() + rest + "\n" + fence + "\n\n"
}

// backquote also reports the two characters of which a program that normalises text
// makes a backquote.
func backquote(char rune) bool {
	return char == '`' || char == '\u1fef' || char == '\uff40'
}
