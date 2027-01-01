package comment

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/clean"
)

// Excerpts says when output is shown, as comment.excerpts does in womm.yml.
type Excerpts string

// Auto shows output unless a copy file may hold secrets that are not known.
const (
	Auto   Excerpts = "auto"
	Always Excerpts = "always"
	Never  Excerpts = "never"
)

const (
	// failedLines and advisoryLines are how many lines of an output are shown at most.
	failedLines   = 40
	advisoryLines = 200
	// fewestCharacters is how much of an output has to fit, or it is left out.
	fewestCharacters = 100
	mostFiles        = 10
)

// lines returns how many lines of its output are shown at most.
func (r *Row) lines() int {
	switch {
	case r.Kind == Check && r.Advisory && r.started():
		return advisoryLines
	case r.State == Failed, r.State == TimedOut:
		return failedLines
	default:
		return 0
	}
}

// group is lowest for the output that gets its room first.
func (r *Row) group() int {
	switch {
	case r.counts():
		return 0
	case r.Kind != Check:
		return 1
	default:
		return 2
	}
}

// Needed returns which rows need their output, the most important ones first. They are places
// in Rows. The comment shows no output of any other, so nobody need read its log.
func (r *Report) Needed() []int {
	if r.withheld() != "" {
		return nil
	}

	rows, _ := r.shown()

	var needed []int

	for i := range r.Rows {
		if row := &r.Rows[i]; row.lines() > 0 && !row.NoOutput && slices.Contains(rows, row) {
			needed = append(needed, i)
		}
	}

	slices.SortStableFunc(needed, func(a, b int) int {
		one, other := &r.Rows[a], &r.Rows[b]

		return cmp.Or(cmp.Compare(one.group(), other.group()), cmp.Compare(one.rank(), other.rank()))
	})

	return needed
}

// needsCleaner reports whether the report has anything that may hold secrets.
func (r *Report) needsCleaner() bool {
	return r.Mark.Detail != "" || len(r.Warnings) > 0 ||
		r.withheld() == "" && slices.ContainsFunc(r.Rows, func(row Row) bool { return row.lines() > 0 && len(row.Output) > 0 })
}

// withheld says why no output is shown at all, or nothing if it may be.
func (r *Report) withheld() string {
	switch {
	case r.Excerpts == Never:
		return "Output is left out, because `comment.excerpts` is `never`."
	case r.Excerpts == Auto && len(r.Unreadable) > 0:
		var names []string
		for _, name := range r.Unreadable[:min(len(r.Unreadable), mostFiles)] {
			names = append(names, span(name, longestName))
		}

		files := strings.Join(names, ", ")
		if more := len(r.Unreadable) - mostFiles; more > 0 {
			files += fmt.Sprintf(" and %d more", more)
		}

		return "Output is left out, because womm cannot read these files as `KEY=value` lines and may not know every secret in them: " + files + "."
	default:
		return ""
	}
}

// outputs returns the paragraphs with the output of the shown rows. Together with the
// two line breaks before each they have at most room bytes.
func (r *Report) outputs(cleaner *clean.Cleaner, room int) []string {
	rows, _ := r.shown()
	rows = slices.DeleteFunc(rows, func(row *Row) bool { return row.lines() == 0 })

	if len(rows) == 0 {
		return nil
	}

	if reason := r.withheld(); reason != "" {
		return []string{reason}
	}

	noRoom := func(left int) string {
		return "The output of " + count(left, "more command") + " is left out, because the comment has no more room."
	}
	room -= len(noRoom(len(rows))) + 2

	var paragraphs []string

	left := 0

	for group := range 3 {
		var excerpts []*excerpt

		for _, row := range rows {
			if row.group() == group {
				excerpts = append(excerpts, newExcerpt(row, cleaner, room))
			}
		}

		room -= share(excerpts, room)

		for _, each := range excerpts {
			if each.text == "" {
				left++
			} else {
				paragraphs = append(paragraphs, each.text)
			}
		}
	}

	if left > 0 {
		paragraphs = append(paragraphs, noRoom(left))
	}

	return paragraphs
}

// excerpt is the part of the comment about the output of one row.
type excerpt struct {
	row *Row
	// output is only the end that may be shown, because the whole takes much memory.
	output clean.Output
	// whole is the text with as many lines as are allowed, and text the one that fits.
	whole, text string
	// size is the length of whole, which is empty if it cannot fit.
	size int
	// fixed is set if there is no output that could be cut.
	fixed bool
}

// newExcerpt cleans the output of a row. What cannot fit into room bytes is not kept.
func newExcerpt(row *Row, cleaner *clean.Cleaner, room int) *excerpt {
	title := "**Output of " + span(row.Name, longestName) + "**"

	fixed := func(says string) *excerpt {
		return &excerpt{fixed: true, whole: title + says, size: len(title + says)}
	}

	switch {
	case row.NoOutput:
		return fixed(" is left out, because womm did not keep it.")
	case row.Gap != "":
		return fixed(" is left out, because " + string(row.Gap) + ".")
	case len(row.Output) == 0 && row.Earlier:
		return fixed(" is left out, because its last line is too long to be read.")
	case len(row.Output) == 0:
		return fixed(" is empty.")
	case room < fewestCharacters:
		// To clean it takes time, and hardly anything of it could be shown.
		return &excerpt{fixed: true, size: math.MaxInt}
	}

	output, err := cleaner.Clean(string(row.Output))
	if err != nil {
		return fixed(" is left out, because it cannot be searched for secrets.")
	}

	whole := (&excerpt{row: row, output: output}).with(math.MaxInt)
	each := &excerpt{row: row, output: output.Tail(row.lines(), room), size: len(whole)}

	if each.size <= room {
		each.whole = whole
	}

	return each
}

// with returns the text with at most so many characters of the output.
func (e *excerpt) with(characters int) string {
	title := "**Output of " + span(e.row.Name, longestName) + "**"
	if e.row.Earlier {
		title += " (only the end of it was read)"
	}

	if characters < math.MaxInt {
		title += " (cut shorter, because the comment has no more room)"
	}

	return title + "\n\n" + strings.Trim(e.output.Last(e.row.lines(), characters).Fence(), "\n")
}

// share gives each excerpt its text, or none if it does not fit, and returns how many
// bytes they take. Each gets the same room, and what one does not need goes to those
// that need more.
func share(excerpts []*excerpt, room int) (used int) {
	bySize := slices.SortedStableFunc(slices.Values(excerpts), func(a, b *excerpt) int { return cmp.Compare(a.size, b.size) })

	for i, each := range bySize {
		each.text = each.fit((room-used)/(len(bySize)-i) - 2)
		if each.text != "" {
			used += len(each.text) + 2
		}
	}

	return used
}

// fit returns the text with as much of the output as there is room for.
func (e *excerpt) fit(room int) string {
	if e.size <= room {
		return e.whole
	}

	if e.fixed {
		return ""
	}

	fits := ""

	for low, high := fewestCharacters, room; low <= high; {
		middle := (low + high) / 2
		if text := e.with(middle); len(text) <= room {
			fits, low = text, middle+1
		} else {
			high = middle - 1
		}
	}

	return fits
}
