package comment

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/clean"
)

const (
	commit = "3f9c2ab0c1d2e3f405162738495a6b7c8d9e0f1a"
	base   = "77aa01e0c1d2e3f405162738495a6b7c8d9e0f1a"
	last   = "\n\nThis result is self-reported from a developer's machine. GitHub did not run these checks.\n"
)

var started = time.Date(2026, 12, 31, 12, 20, 40, 0, time.FixedZone("", 3600))

func passed() *Report {
	return &Report{
		Commit: commit, Passed: true, Mark: Mark{State: MarkedPassed}, Excerpts: Auto,
		Started: started, Took: 9*time.Minute + 32*time.Second, Version: "v0.1.0", Account: "octocat",
		Rows: []Row{
			{Name: "setup", Kind: Setup, State: Passed, Took: 12 * time.Second, Reused: true, Ran: started.Add(-2 * time.Hour)},
			{Name: "before command 1", Kind: Before, State: Passed},
			{Name: "unit", Kind: Check, State: Passed, Took: 41 * time.Second, Reused: true, Ran: started.Add(-119 * time.Minute)},
			{Name: "e2e", Kind: Check, State: Passed, Took: 8*time.Minute + 31*time.Second},
			{Name: "review", Kind: Check, Advisory: true, State: Passed, Took: 52 * time.Second, Output: []byte("Looks fine.\n")},
		},
	}
}

func failed() *Report {
	report := passed()
	report.Passed, report.Mark.State, report.Took = false, MarkedFailed, 7*time.Second
	report.Rows = []Row{
		{Name: "setup", Kind: Setup, State: Passed, Took: 12 * time.Second, Reused: true},
		{Name: "lint", Kind: Check, State: Passed, Took: 4 * time.Second},
		{Name: "unit", Kind: Check, State: Failed, ExitCode: 1, Took: 7 * time.Second, Output: []byte("--- FAIL: TestLogin\n\x1b[31mgot 500\x1b[0m\n")},
		{Name: "e2e", Kind: Check, State: Blocked, BlockedBy: "unit"},
		{Name: "after command 1", Kind: After, State: Failed, ExitCode: 1, Took: time.Second, NoOutput: true},
	}
	report.Warnings = []string{"after command 1 did not pass, so something may still be running"}

	return report
}

func behind() *Report {
	report := passed()
	report.Base, report.Mark.State = &Base{"main", base}, Behind

	return report
}

func written(t *testing.T, report *Report) string {
	t.Helper()

	cleaner, _ := clean.New(clean.Private{Home: []string{"/home/al"}, Variables: map[string]string{"KEY": "hunter2-Zq9x", "MODE": "production"}})

	text, err := Text(report, cleaner)
	if err != nil {
		t.Fatal(err)
	}

	return text
}

func TestText(t *testing.T) {
	t.Parallel()

	const (
		head  = "| Check | Result | Time | Run |\n|---|---|---|---|\n"
		facts = "- Commit: `" + commit + "`\n- Tested: the commit's own files\n- Run: 31 December 2026, 11:20 UTC, with womm `v0.1.0`, by `octocat`" + last
		rows  = head + "| `setup` | passed | 12s | reused from 31 December 2026, 09:20 UTC |\n" +
			"| `unit` | passed | 41s | reused from 31 December 2026, 09:21 UTC |\n" +
			"| `e2e` | passed | 8m 31s | fresh |\n" +
			"| `review` | advisory, exit 0 | 52s | fresh |\n\n" +
			"**Output of `review`**\n\n```text\nLooks fine.\n```\n\n"
	)

	for name, test := range map[string]struct {
		report *Report
		want   string
	}{
		"passed": {passed(), "**womm: 2 checks passed (1 reused) in 9m 32s**\n\nMarked `3f9c2ab` as passed.\n\n" + rows + facts},
		"failed": {failed(), "**womm: 1 of 3 checks failed in 7s**\n\nMarked `3f9c2ab` as failed.\n\n" +
			"**Warnings**\n\n- `after command 1 did not pass, so something may still be running`\n\n" + head +
			"| `setup` | passed | 12s | reused |\n" +
			"| `lint` | passed | 4s | fresh |\n" +
			"| `unit` | failed, exit 1 | 7s | fresh |\n" +
			"| `e2e` | not started, because `unit` did not pass | - | - |\n" +
			"| `after command 1` | failed, exit 1 (only a warning) | 1s | fresh |\n\n" +
			"**Output of `unit`**\n\n```text\n--- FAIL: TestLogin\ngot 500\n```\n\n" +
			"**Output of `after command 1`** is left out, because womm did not keep it.\n\n" + facts},
		"behind its base": {behind(), "**womm: 2 checks passed (1 reused) in 9m 32s, for the merge result**\n\n" +
			"Not marked: `3f9c2ab` is behind `main`, so its own files are not what was tested. Merge it and run womm on `main`, or update the branch and run womm again.\n\n" +
			rows + strings.Replace(facts, "the commit's own files", "the merge result with `main` at `"+base+"`", 1)},
	} {
		if got := written(t, test.report); got != test.want {
			t.Errorf("%s: the comment is\n%s\nwant\n%s", name, got, test.want)
		}
	}
}

// Tidying up that failed does not make a check that passed untrue.
func TestFailedAfterIsNoFailedRun(t *testing.T) {
	t.Parallel()

	report := passed()
	report.Rows = append(report.Rows, Row{Name: "after command 1", Kind: After, State: Failed, ExitCode: 1})

	if got := written(t, report); !strings.HasPrefix(got, "**womm: 2 checks passed (1 reused) in 9m 32s**\n\nMarked `3f9c2ab` as passed.") {
		t.Errorf("the comment is\n%s", got)
	}
}

func TestMarks(t *testing.T) {
	t.Parallel()

	const earlier = " GitHub may still show an earlier result."

	for state, want := range map[MarkState]string{
		NotOnGitHub: "Not marked: GitHub did not know `3f9c2ab` yet. Push it and run womm again.",
		Refused:     "Not marked: `3f9c2ab` could not be marked." + earlier,
		Unreachable: "Not marked: GitHub could not be reached to mark `3f9c2ab`." + earlier,
		PassGone:    "Not marked: a saved pass for `3f9c2ab` does not count any more." + earlier,
		Unknown:     "It is not known whether `3f9c2ab` was marked, because GitHub's answer was lost." + earlier,
	} {
		report := passed()
		report.Mark = Mark{State: state}

		if got := strings.Split(written(t, report), "\n\n")[1]; got != want {
			t.Errorf("%s: the comment says %q, want %q", state, got, want)
		}

		report.Mark.Detail = "403 for hunter2-Zq9x in /home/al/x"
		if got := strings.Split(written(t, report), "\n\n")[1]; got != want+" Reason: `403 for [KEY] in ~/x`" {
			t.Errorf("%s: with a reason, the comment says %q", state, got)
		}
	}

	report := behind()
	report.Passed, report.Rows[2] = false, Row{Name: "unit", Kind: Check, State: Failed, ExitCode: 1}

	if got := strings.Split(written(t, report), "\n\n")[1]; got != "Not marked: `3f9c2ab` is behind `main`, so its own files are not what was tested." {
		t.Errorf("a failed merge result is told to be merged: %q", got)
	}
}

func TestRows(t *testing.T) {
	t.Parallel()

	const second = time.Second

	for _, test := range []struct {
		row  Row
		want string
	}{
		{Row{Kind: Setup, State: Failed, ExitCode: 2, Took: second}, "failed, exit 2 | 1s | fresh"},
		{Row{Kind: Before, State: TimedOut, Took: second}, "timed out | 1s | fresh"},
		{Row{Kind: Versions, State: NotStarted}, "not started | - | -"},
		{Row{Kind: Check, State: Failed, Took: second}, "failed | 1s | fresh"},
		{Row{Kind: Check, State: NoStart}, "failed, because it could not be started | - | -"},
		{Row{Kind: Check, Advisory: true, State: NoStart}, "advisory, failed, because it could not be started | - | -"},
		{Row{Kind: Check, State: Failed, Signal: 9, Took: second}, "ended by signal 9 | 1s | fresh"},
		{Row{Kind: Check, State: Unverified, Took: second}, "does not count, because files changed or could not be compared | 1s | fresh"},
		{Row{Kind: Check, State: Unverified}, "does not count, because files changed or could not be compared | - | -"},
		{Row{Kind: Check, State: TimedOut, Took: -second}, "timed out | 0s | fresh"},
		{Row{Kind: Check, Advisory: true, State: Failed, ExitCode: 3, Reused: true, Ran: started, Took: 3661 * second}, "advisory, exit 3 | 1h 1m 1s | reused from 31 December 2026, 11:20 UTC"},
		{Row{Kind: Check, Advisory: true, State: Failed, Signal: 9, Took: second}, "advisory, ended by signal 9 | 1s | fresh"},
		{Row{Kind: Check, Advisory: true, State: Blocked, BlockedBy: "a|b"}, "advisory, not started, because `a¦b` did not pass | - | -"},
		{Row{Kind: After, State: TimedOut, Took: second}, "timed out (only a warning) | 1s | fresh"},
	} {
		report := passed()
		test.row.Name = "this"
		report.Rows = append(report.Rows, test.row)

		if report.Passed = !test.row.blocking() || test.row.good(); !report.Passed {
			report.Mark.State = MarkedFailed
		}

		if got := written(t, report); !strings.Contains(got, "\n| `this` | "+test.want+" |\n") {
			t.Errorf("%+v has no row %q in\n%s", test.row, test.want, got)
		}
	}
}

func TestMissing(t *testing.T) {
	t.Parallel()

	got := Missing(strings.Repeat("3f", 20))
	if !strings.Contains(got, strings.Repeat("3f", 20)) || strings.Contains(got, "passed") || strings.Contains(got, "failed") {
		t.Errorf("the comment is %q", got)
	}
}

func TestHeadline(t *testing.T) {
	t.Parallel()

	check := func(state State) Row { return Row{Name: "a", Kind: Check, State: state} }

	for _, test := range []struct {
		rows []Row
		want string
	}{
		{[]Row{check(Passed)}, "1 check passed in 9m 32s"},
		{[]Row{check(Failed), check(TimedOut), check(Unverified)}, "2 of 3 checks failed in 9m 32s"},
		{[]Row{check(Failed), check(Blocked)}, "1 of 2 checks failed in 9m 32s"},
		{[]Row{check(NoStart), check(Blocked), check(Passed)}, "1 of 3 checks failed in 9m 32s"},
		{[]Row{{Name: "setup", Kind: Setup, State: Failed}, check(Blocked), check(Passed)}, "failed, 1 of 2 checks not started in 9m 32s"},
		{[]Row{{Name: "setup", Kind: Setup, State: Failed}, check(Passed)}, "failed in 9m 32s"},
		{[]Row{{Name: "setup", Kind: Setup, State: Unverified}, check(NotStarted)}, "failed, because files in the clean copy could not be compared, after 9m 32s"},
		{[]Row{check(Unverified), check(Passed)}, "failed, because files in the clean copy could not be compared, after 9m 32s"},
	} {
		report := passed()
		report.Rows = test.rows

		if report.Passed = test.rows[0].good(); !report.Passed {
			report.Mark.State = MarkedFailed
		}

		if got, _, _ := strings.Cut(written(t, report), "\n"); got != "**womm: "+test.want+"**" {
			t.Errorf("the first line is %q, want %q", got, test.want)
		}
	}
}

func TestSetupThatWasNotNeeded(t *testing.T) {
	t.Parallel()

	report := passed()
	report.Rows[0] = Row{Name: "setup", Kind: Setup, State: NotNeeded}

	for i := range report.Rows {
		report.Rows[i].Reused = report.Rows[i].Kind == Check
	}

	got := written(t, report)
	for _, want := range []string{"**womm: 2 checks passed (2 reused) in 9m 32s**\n\nMarked `3f9c2ab` as passed.\n", "\n| `setup` | not needed, because every check was reused | - | - |\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the comment has no %q:\n%s", want, got)
		}
	}

	// The sentence would not be true, also if only an advisory check ran.
	for i := range report.Rows {
		if report.Rows[i].Kind != Check {
			continue
		}

		report.Rows[i].Reused = false

		cleaner, _ := clean.New(clean.Private{})
		if _, err := Text(report, cleaner); err == nil {
			t.Errorf("there is no error although %s was not reused", report.Rows[i].Name)
		}

		report.Rows[i].Reused = true
	}
}

func TestNothingToWriteFrom(t *testing.T) {
	t.Parallel()

	reason, warning := passed(), passed()
	reason.Mark = Mark{State: Refused, Detail: "a"}
	warning.Warnings = []string{"a"}

	output, hidden := passed(), passed()
	hidden.Excerpts = Never

	for _, report := range []*Report{reason, warning} {
		report.Excerpts = Never
	}

	for _, cleaner := range []*clean.Cleaner{nil, {}} {
		for _, report := range []*Report{nil, reason, warning, output} {
			if text, err := Text(report, cleaner); err == nil || text != "" {
				t.Errorf("the comment is %q, and there is no error", text)
			}
		}

		if _, err := Text(hidden, cleaner); err != nil {
			t.Errorf("nothing has to be cleaned, but the error is %v", err)
		}
	}
}

// A mistake of the caller must never read as a pass.
func TestReportContradictsItself(t *testing.T) {
	t.Parallel()

	cleaner, _ := clean.New(clean.Private{})

	for name, change := range map[string]func(*Report){
		"passed with a failed check":         func(r *Report) { r.Rows[3].State = Failed },
		"passed with an unverified check":    func(r *Report) { r.Rows[3].State = Unverified },
		"passed with a check not started":    func(r *Report) { r.Rows[3].State = NotStarted },
		"passed with a blocked check":        func(r *Report) { r.Rows[3].State = Blocked },
		"passed with a check that timed out": func(r *Report) { r.Rows[3].State = TimedOut },
		"passed with a failed setup":         func(r *Report) { r.Rows[0].State, r.Rows[0].Reused = Failed, false },
		"passed with an advisory setup":      func(r *Report) { r.Rows[0] = Row{Kind: Setup, Advisory: true, State: Failed} },
		"passed with a failed before":        func(r *Report) { r.Rows[1].State = Failed },
		"passed with failed versions":        func(r *Report) { r.Rows[1].Kind, r.Rows[1].State = Versions, Failed },
		"passed without a blocking check":    func(r *Report) { r.Rows[2].Advisory, r.Rows[3].Advisory = true, true },
		"passed without rows":                func(r *Report) { r.Rows = nil },
		"passed with an exit code":           func(r *Report) { r.Rows[3].ExitCode = 1 },
		"passed with a signal":               func(r *Report) { r.Rows[3].Signal = 9 },
		"a check that was not needed":        func(r *Report) { r.Rows[3].State = NotNeeded },
		"failed without a failure":           func(r *Report) { r.Passed, r.Mark.State = false, MarkedFailed },
		"a reused failure": func(r *Report) {
			r.Passed, r.Mark.State, r.Rows[3].State, r.Rows[3].Reused = false, MarkedFailed, Failed, true
		},
		"a pass marked as failed": func(r *Report) { r.Mark.State = MarkedFailed },
		"a failure marked as passed": func(r *Report) {
			r.Passed, r.Rows[3].State = false, Failed
		},
		"a failure without its pass": func(r *Report) {
			r.Passed, r.Rows[3].State, r.Mark.State = false, Failed, PassGone
		},
		"a marked merge result":            func(r *Report) { r.Base = &Base{"main", base} },
		"a merge result marked as failed":  func(r *Report) { r.Base, r.Mark.State = &Base{"main", base}, MarkedFailed },
		"a merge result that was refused":  func(r *Report) { r.Base, r.Mark.State = &Base{"main", base}, Refused },
		"behind without a base":            func(r *Report) { r.Mark.State = Behind },
		"no mark":                          func(r *Report) { r.Mark.State = "" },
		"a kind that is not known":         func(r *Report) { r.Rows[3].Kind = "" },
		"a state that is not known":        func(r *Report) { r.Rows[3].State = "interrupted" },
		"an advisory state, not known":     func(r *Report) { r.Rows[4].State = "" },
		"no value for showing output":      func(r *Report) { r.Excerpts = "" },
		"output without a log":             func(r *Report) { r.Rows[4].NoOutput = true },
		"output that could not be read":    func(r *Report) { r.Rows[4].Gap = Unreadable },
		"two reasons for no output":        func(r *Report) { r.Rows[4].Output, r.Rows[4].NoOutput, r.Rows[4].Gap = nil, true, TooMuch },
		"another reason for no output":     func(r *Report) { r.Rows[4].Output, r.Rows[4].Gap = nil, "because" },
		"a short commit":                   func(r *Report) { r.Commit = commit[:7] },
		"a commit with something after it": func(r *Report) { r.Commit = commit + "\n" },
		"a commit with something before":   func(r *Report) { r.Commit = "a" + commit },
		"a commit in capitals":             func(r *Report) { r.Commit = strings.ToUpper(commit) },
		"a short base":                     func(r *Report) { r.Base, r.Mark.State = &Base{"main", base[:7]}, Behind },
		"no time":                          func(r *Report) { r.Started = time.Time{} },
	} {
		report := passed()
		change(report)

		if text, err := Text(report, cleaner); err == nil || text != "" {
			t.Errorf("%s: the error is %v, and the comment is\n%s", name, err, text)
		}
	}
}

// hostile holds texts that do something on GitHub unless they are made safe.
var hostile = []string{
	"`", "``` \n```\n", "`@name`", "a` @name `b", "\\`", "\\", "a\\|b", "|", "| a | b |", "\n\n# title\n", "\r\n| x |", "\u2028- [ ] x", "\u0085> x",
	"@name @org/team", "#123 GH-1 org/repo#1 " + base, "<!-- womm -->", "<!--", "-->", "</code></td></table><img src=x onerror=x>", "<details><pre><script>",
	"[a](https://example.com)", "![a](https://example.com/a.png)", "https://example.com www.example.com a@example.com", "**a** _b_ ~~c~~ :smile: $`x`$", "&#64;name &#96; &#10; &vert;",
	"\u202etxt.exe\u2066", "a\x1b[31m\x00\x7f\u200b", "\xff\xfe`", " ", "\t", strings.Repeat("`|\n@é漢😀", 500),
}

var spans = regexp.MustCompile("`[^`\n]+`")

func TestNothingFromOutsideGetsOut(t *testing.T) {
	t.Parallel()

	fill := func(text string) *Report {
		report := failed()
		report.Mark = Mark{State: Behind, Detail: text}
		report.Base = &Base{text, base}
		report.Version, report.Account = text, text
		report.Rows[2].Name, report.Rows[3].Name, report.Rows[3].BlockedBy = text, text, text
		report.Warnings = []string{text, text}
		report.Rows[4].Name = text

		return report
	}

	want := spans.ReplaceAllString(written(t, fill("harmless")), "")

	for _, text := range hostile {
		got := written(t, fill(text))
		if outside := spans.ReplaceAllString(got, ""); outside != want {
			t.Errorf("%q: outside of its spans the comment is\n%s\nwant\n%s", text, outside, want)
		}

		for _, inside := range spans.FindAllString(got, -1) {
			if strings.ContainsAny(inside, "|\r\t\x1b\x00\x7f\u0085\u2028\u202e\u2066\u200b") {
				t.Errorf("%q: the span %q has a character that must not be there", text, inside)
			}
		}
	}
}

func TestSpan(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ text, want string }{
		{"unit", "`unit`"},
		{" a \t b\r\nc ", "`a b c`"},
		{"a`b|c", "`a'b¦c`"},
		{"a\u202eb\x00c\u00add", "`abcd`"},
		{" \u200b ", "`(none)`"},
		{"a\u1fefb\uff40c\uff5cd", "`a'b'c¦d`"},
		{"\xff", "`\ufffd`"},
		{"1234567890", "`1234567890`"},
		{"12345678901", "`1234567890…`"},
		{"123456789é", "`123456789…`"},
		{"1234567890é", "`1234567890…`"},
	} {
		if got := span(test.text, 10); got != test.want {
			t.Errorf("the span of %q is %q, want %q", test.text, got, test.want)
		}
	}
}

func TestSecretsAreRemoved(t *testing.T) {
	t.Parallel()

	report := failed()
	report.Rows[2].Name = "production"
	// The secret goes over the place at which the warning is cut.
	report.Warnings = []string{strings.Repeat("a", longestText-3) + " hunter2-Zq9x", strings.Repeat("a", 1<<20+1)}

	got := written(t, report)
	for _, want := range []string{" [K…`\n", "\n- (left out, because it cannot be searched for secrets)\n", "| `production` |"} {
		if !strings.Contains(got, want) {
			t.Errorf("the comment has no %q:\n%s", want, got)
		}
	}
}

func TestCommentIsNeverTooLong(t *testing.T) {
	t.Parallel()

	report := failed()
	report.Excerpts = Never
	report.Mark, report.Base = Mark{State: Behind, Detail: strings.Repeat("d", 1000)}, &Base{strings.Repeat("b", 1000), base}
	report.Version, report.Account = strings.Repeat("v", 1000), strings.Repeat("c", 1000)
	report.Rows = nil

	for i := range 300 {
		long := strings.Repeat("n", 1000)
		report.Rows = append(report.Rows, Row{Name: fmt.Sprintf("good%d", i), Kind: Check, State: Passed}, Row{Name: long, Kind: Check, Advisory: true, State: Blocked, BlockedBy: long})
		report.Warnings = append(report.Warnings, long)
	}

	report.Rows = append(report.Rows, Row{Name: "bad1", Kind: Check, State: Failed}, Row{Name: "bad2", Kind: Check, State: Failed})

	got := written(t, report)
	// The outputs that are shown later need most of the room.
	if len(got) > mostBytes*3/4 {
		t.Errorf("the comment has %d bytes, want at most %d", len(got), mostBytes*3/4)
	}

	for _, want := range []string{
		"**womm: 2 of 302 checks failed in 7s, for the merge result**", "|---|\n| `bad1` | failed | 0s | fresh |\n| `bad2` |", " |\n\nand 502 more\n\n", "`\n- and 281 more\n\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the comment has no %q", want)
		}
	}

	if rows := strings.Count(got, "\n| `"); rows != mostRows {
		t.Errorf("the comment has %d rows, want %d", rows, mostRows)
	}
}
