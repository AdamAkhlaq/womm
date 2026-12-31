package comment

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/clean"
)

// numbered returns lines that end in their number, from 1 on.
func numbered(name string, count, width int) []byte {
	var lines strings.Builder
	for i := range count {
		fmt.Fprintf(&lines, "%s%s %d\n", strings.Repeat("x", width), name, i+1)
	}

	return []byte(lines.String())
}

// section returns the part of a comment about the output of one command.
func section(t *testing.T, text, name string) string {
	t.Helper()

	_, after, found := strings.Cut(text, "\n\n**Output of `"+name+"`**")
	if !found {
		return ""
	}

	if end := regexp.MustCompile("\n\n(\\*\\*Output|- Commit|The output)").FindStringIndex(after); end != nil {
		after = after[:end[0]]
	}

	return after
}

func TestWhenOutputIsShown(t *testing.T) {
	t.Parallel()

	const (
		shown      = "\n\n```text\nLooks [KEY].\n```"
		never      = "\n\nOutput is left out, because `comment.excerpts` is `never`.\n\n"
		unreadable = "\n\nOutput is left out, because womm cannot read these files as `KEY=value` lines and may not know every secret in them: `a'b`, `c`.\n\n"
	)

	files := []string{"a`b", "c"}
	tooHard := []byte(strings.Repeat("a", 1<<20+1))

	for _, test := range []struct {
		excerpts Excerpts
		files    []string
		output   []byte
		section  string
		sentence string
	}{
		{Auto, nil, []byte("Looks hunter2-Zq9x.\n"), shown, ""},
		{Always, nil, []byte("Looks hunter2-Zq9x.\n"), shown, ""},
		{Never, nil, []byte("Looks hunter2-Zq9x.\n"), "", never},
		{Auto, files, []byte("Looks hunter2-Zq9x.\n"), "", unreadable},
		{Always, files, []byte("Looks hunter2-Zq9x.\n"), shown, ""},
		{Never, files, []byte("Looks hunter2-Zq9x.\n"), "", never},
		{Auto, nil, tooHard, " is left out, because it cannot be searched for secrets.", ""},
		{Always, nil, tooHard, " is left out, because it cannot be searched for secrets.", ""},
		{Always, files, tooHard, " is left out, because it cannot be searched for secrets.", ""},
		{Never, nil, tooHard, "", never},
		{Auto, files, tooHard, "", unreadable},
		{Auto, nil, nil, " is empty.", ""},
	} {
		report := passed()
		report.Excerpts, report.Unreadable, report.Rows[4].Output = test.excerpts, test.files, test.output

		got := written(t, report)
		if section := section(t, got, "review"); section != test.section {
			t.Errorf("%s with %d files and %d bytes: the output is shown as %q, want %q", test.excerpts, len(test.files), len(test.output), section, test.section)
		}

		if strings.Count(got, "Output is left out") != min(len(test.sentence), 1) || !strings.Contains(got, test.sentence) {
			t.Errorf("%s with %d files and %d bytes: the comment has no %q:\n%s", test.excerpts, len(test.files), len(test.output), test.sentence, got)
		}
	}

	// Without a command whose output would be shown, there is nothing to explain.
	report := passed()
	report.Excerpts, report.Rows = Never, report.Rows[:4]

	if got := written(t, report); strings.Contains(got, "utput") {
		t.Errorf("the comment speaks of output:\n%s", got)
	}

	for range 11 {
		report.Unreadable = append(report.Unreadable, "file")
	}

	report.Excerpts, report.Rows = Auto, passed().Rows

	if got := written(t, report); !strings.Contains(got, ": "+strings.Repeat("`file`, ", 9)+"`file` and 1 more.\n") {
		t.Errorf("11 files are not cut to 10:\n%s", got)
	}
}

func TestWhichOutputIsShown(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		row   Row
		lines int
	}{
		{Row{Kind: Check, State: Failed}, 40},
		{Row{Kind: Check, State: TimedOut}, 40},
		{Row{Kind: Setup, State: Failed}, 40},
		{Row{Kind: Before, State: TimedOut}, 40},
		{Row{Kind: Versions, State: Failed}, 40},
		{Row{Kind: After, State: Failed}, 40},
		{Row{Kind: Check, Advisory: true, State: Failed}, 200},
		{Row{Kind: Check, Advisory: true, State: Passed, Reused: true}, 200},
		{Row{Kind: Check, Advisory: true, State: TimedOut}, 200},
		{Row{Kind: Check, Advisory: true, State: Blocked}, 0},
		{Row{Kind: Check, State: Passed}, 0},
		{Row{Kind: Check, State: Unverified}, 0},
		{Row{Kind: Setup, State: Passed}, 0},
		{Row{Kind: Setup, Advisory: true, State: Passed}, 0},
	} {
		report := passed()
		test.row.Name, test.row.Output = "this", numbered("line", 300, 0)
		report.Rows = append(report.Rows, test.row)

		if report.Passed = !test.row.blocking() || test.row.good(); !report.Passed {
			report.Mark.State = MarkedFailed
		}

		want := ""
		if test.lines > 0 {
			lines := strings.SplitAfter(string(test.row.Output), "\n")
			want = fmt.Sprintf("\n\n```text\n[%d more lines left out]\n%s```", 300-test.lines, strings.Join(lines[300-test.lines:], ""))
		}

		if got := section(t, written(t, report), "this"); got != want {
			t.Errorf("%s, %s, advisory %t: the output is shown as %q, want %q", test.row.Kind, test.row.State, test.row.Advisory, got, want)
		}
	}

	report := passed()
	report.Rows[4].Earlier = true

	if got := section(t, written(t, report), "review"); got != " (only the end of it was read)\n\n```text\nLooks fine.\n```" {
		t.Errorf("the end of a long log is shown as %q", got)
	}
}

// A secret at the cut must not be shown in part.
func TestOutputIsCleanedBeforeItIsCut(t *testing.T) {
	t.Parallel()

	const wrapped = "hunter2-\nZq9x"

	report := failed()
	report.Rows[2].Output = []byte("a\n" + wrapped + "\n" + strings.Repeat("b\n", 39))

	if got := section(t, written(t, report), "unit"); !strings.Contains(got, "\n[1 more line left out]\n[KEY]\nb\n") {
		t.Errorf("the output is shown as %q", got)
	}
}

func TestOutputEndsNoBlock(t *testing.T) {
	t.Parallel()

	for output, fence := range map[string]string{
		"```\n@name #123\n```\n<!--":       "````",
		"\u1fef\u1fef\uff40`\n<b>x</b>":    "`````",
		"~~~\n    ```\n| a |\n|---|\n- x":  "````",
		strings.Repeat("`", 200) + "\n# x": strings.Repeat("`", 201),
	} {
		report := failed()
		report.Rows[2].Output = []byte(output)

		if got, want := section(t, written(t, report), "unit"), "\n\n"+fence+"text\n"+output+"\n"+fence; got != want {
			t.Errorf("the output is shown as %q, want %q", got, want)
		}
	}
}

// What has the least to do with a run that failed gives way first.
func TestOutputSharesTheRoom(t *testing.T) {
	t.Parallel()

	const cut = " (cut shorter, because the comment has no more room)\n"

	huge := numbered("advice", 200, 1000)
	lines := numbered("reason", 40, 1000)

	report := failed()
	report.Rows = []Row{
		{Name: "review", Kind: Check, Advisory: true, State: Failed, Output: huge},
		{Name: "small", Kind: Check, Advisory: true, State: Failed, Output: []byte("small\n")},
		{Name: "after", Kind: After, State: Failed, Output: numbered("after", 40, 300)},
		{Name: "unit", Kind: Check, State: Failed, Output: lines},
	}

	got := written(t, report)
	if want := "\n\n```text\n" + string(lines) + "```"; section(t, got, "unit") != want {
		t.Error("the output of the failed check is not whole")
	}

	if want := "\n\n```text\n" + string(numbered("after", 40, 300)) + "```"; section(t, got, "after") != want {
		t.Error("the output of the failed after command is not whole")
	}

	if want := "\n\n```text\nsmall\n```"; section(t, got, "small") != want {
		t.Error("the small output is not whole")
	}

	if shown := section(t, got, "review"); !strings.HasPrefix(shown, cut) || !strings.HasSuffix(shown, "xadvice 200\n```") {
		t.Errorf("the output of the advisory check is shown as %q", shown)
	}

	// The failed check comes first, and no more than one line is wasted.
	if first := strings.Index(got, "**Output of `unit`"); first > strings.Index(got, "**Output of `after`") || first > strings.Index(got, "**Output of `review`") {
		t.Error("the output of the failed check is not the first")
	}

	if len(got) > mostBytes || len(got) < mostBytes-1200 {
		t.Errorf("the comment has %d bytes, want nearly %d", len(got), mostBytes)
	}

	// Two that need more than their half get the same.
	report.Rows = []Row{
		{Name: "a", Kind: Check, State: Failed, Output: numbered("a", 40, 2000)},
		{Name: "b", Kind: Check, State: Failed, Output: numbered("b", 40, 3000)},
		{Name: "review", Kind: Check, Advisory: true, State: Failed, Output: huge},
	}

	got = written(t, report)
	a, b := section(t, got, "a"), section(t, got, "b")

	if !strings.HasPrefix(a, cut) || !strings.HasPrefix(b, cut) || len(a)-len(b) > 3100 || len(b)-len(a) > 3100 {
		t.Errorf("two large outputs are shown with %d and %d bytes", len(a), len(b))
	}
}

// Too much output leads to less output, and never to no comment.
func TestAnyOutputFits(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("n", 1000)

	// Together the outputs have a little more than the comment may.
	for name, output := range map[string]struct {
		line        string
		size, count int
	}{
		"lines":            {strings.Repeat("x", 499) + "\n", 500, 150},
		"one line":         {"é", 1, 1},
		"one line each":    {"é", 1, 150},
		"only backticks":   {"`", 1, 1},
		"lines of ticks":   {strings.Repeat("`", 999) + "\n", 1000, 3},
		"short, too often": {"small\n", 10_000, 150},
		"not kept":         {"", 1, 150},
	} {
		report := failed()
		report.Mark, report.Base = Mark{State: Behind, Detail: long}, &Base{long, base}
		report.Version, report.Account = long, long
		report.Rows, report.Warnings = nil, nil

		for range 30 {
			report.Warnings = append(report.Warnings, long)
		}

		for range output.count {
			report.Rows = append(report.Rows, Row{Name: long, Kind: Check, State: Failed, NoOutput: output.line == "", Output: []byte(strings.Repeat(output.line, 65_000/output.count/output.size+1))})
		}

		got := written(t, report)
		if len(got) > mostBytes {
			t.Errorf("%s of %d checks: the comment has %d bytes", name, output.count, len(got))
		}

		shown := strings.Count(got, "\n\n**Output of ")
		if strings.HasPrefix(name, "one line") && strings.Count(got, output.line) < shown*100 {
			t.Errorf("%s of %d checks: less than 100 characters of an output are shown", name, output.count)
		}

		if shown == 0 {
			t.Errorf("%s of %d checks: no output is shown", name, output.count)
		}

		sentence := ""
		if left := min(output.count, mostRows) - shown; left == 1 {
			sentence = "\n\nThe output of 1 more command is left out, because the comment has no more room.\n\n"
		} else if left > 1 {
			sentence = fmt.Sprintf("\n\nThe output of %d more commands is left out, because the comment has no more room.\n\n", left)
		}

		if !strings.Contains(got, sentence) || sentence == "" && strings.Contains(got, "more room.\n") {
			t.Errorf("%s of %d checks: %d outputs are shown, and the comment has no %q", name, output.count, shown, sentence)
		}
	}
}

// A sentence about an output needs room too.
func TestNoRoomForASentence(t *testing.T) {
	t.Parallel()

	name := strings.Repeat("n", longestName)
	kept, left := 0, 0

	with := func(size int) *Report {
		report := failed()
		report.Rows = []Row{
			{Name: "unit", Kind: Check, State: Failed, Output: []byte(strings.Repeat("a", size))},
			{Name: name, Kind: Check, Advisory: true, State: Passed, Reused: true, NoOutput: true},
		}

		return report
	}
	most := mostBytes - len(written(t, with(1)))

	// What the first output leaves gets smaller, until the sentence does not fit. At the
	// end that output is cut, and the comment is full to the last bytes.
	for _, size := range []int{most - 200, most - 150, most - 125, most - 100, most - 75, most - 50, most, most + 300} {
		report := with(size)

		got := written(t, report)
		sentence := strings.Contains(got, "\n\nThe output of 1 more command is left out, because the comment has no more room.\n\n")

		if (section(t, got, name) == "") != sentence {
			t.Errorf("after %d characters, the comment says nothing of the second output, or two things", size)
		}

		if sentence {
			left++
		} else {
			kept++
		}
	}

	if kept == 0 || left == 0 {
		t.Errorf("the sentence was kept %d times and left out %d times", kept, left)
	}
}

func TestOutputOfARowThatIsNotShown(t *testing.T) {
	t.Parallel()

	report := failed()
	report.Rows = nil

	for i := range mostRows + 1 {
		report.Rows = append(report.Rows, Row{Name: fmt.Sprintf("check%d", i), Kind: Check, State: Failed, Output: []byte("a\n")})
	}

	if got := written(t, report); section(t, got, "check99") == "" || section(t, got, "check100") != "" {
		t.Error("the output does not go with the rows of the table")
	}
}

func TestCleanerWithEveryValue(t *testing.T) {
	t.Parallel()

	// Always and Auto need a cleaner for output, and Never does not.
	for excerpts, want := range map[Excerpts]bool{Auto: true, Always: true, Never: false} {
		report := passed()
		report.Excerpts = excerpts

		if _, err := Text(report, &clean.Cleaner{}); (err != nil) != want {
			t.Errorf("%s: the error is %v", excerpts, err)
		}

		// Only the output of the advisory check is shown.
		report.Rows[3].Output, report.Rows[4].Output = report.Rows[4].Output, nil

		if _, err := Text(report, nil); err != nil {
			t.Errorf("%s: there is nothing to clean, but the error is %v", excerpts, err)
		}
	}
}
