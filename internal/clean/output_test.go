package clean

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestFirstAndLast(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		output            string
		lines, characters int
		first, last       string
	}{
		"nothing":           {"", 5, 100, "", ""},
		"all":               {"a\nb\n", 2, 4, "a\nb", "a\nb"},
		"one line more":     {"a\nb\nc\n", 2, 100, "a\nb\n[1 more line left out]", "[1 more line left out]\nb\nc"},
		"lines more":        {"a\nb\nc\nd", 1, 100, "a\n[3 more lines left out]", "[3 more lines left out]\nd"},
		"exact characters":  {"a\nb\n", 2, 3, "a\nb", "a\nb"},
		"one too few":       {"a\nb\n", 2, 2, "a\n[1 more line left out]", "[1 more line left out]\nb"},
		"empty lines":       {"a\n\n\n", 9, 100, "a\n\n", "a\n\n"},
		"any number":        {"a\nb", math.MaxInt, math.MaxInt, "a\nb", "a\nb"},
		"no characters":     {"abc", 9, 0, "[1 more line left out]", "[1 more line left out]"},
		"less than none":    {"abc", 9, -1, "[1 more line left out]", "[1 more line left out]"},
		"characters":        {"aé\nbb\ncc", 9, 6, "aé\nbb\n[1 more line left out]", "[1 more line left out]\nbb\ncc"},
		"one long line":     {"aébbcc", 9, 2, "aé\n[4 characters of this line left out]", "[4 characters of this line left out]\ncc"},
		"long lines":        {"abc\nxyz", 9, 2, "ab\n[1 characters of this line and 1 more line left out]", "[1 characters of this line and 1 more line left out]\nyz"},
		"line fits alone":   {"abc", 9, 3, "abc", "abc"},
		"no lines":          {"a\nb", 0, 9, "[2 more lines left out]", "[2 more lines left out]"},
		"nothing, no lines": {"", 0, 9, "", ""},
		"below nothing":     {"a\nb", -1, -1, "[2 more lines left out]", "[2 more lines left out]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			output := cleaned(t, nil, test.output)
			if got := output.First(test.lines, test.characters).String(); got != test.first {
				t.Errorf("the first lines are %q, want %q", got, test.first)
			}

			if got := output.Last(test.lines, test.characters).String(); got != test.last {
				t.Errorf("the last lines are %q, want %q", got, test.last)
			}

			// What Tail keeps for higher limits is enough, also if it is used twice.
			tail := output.Tail(max(test.lines, test.lines+2), max(test.characters, test.characters+2))
			tail = tail.Tail(max(test.lines, test.lines+1), max(test.characters, test.characters+1))

			if got := tail.Last(test.lines, test.characters).String(); got != test.last {
				t.Errorf("the last lines of the tail are %q, want %q", got, test.last)
			}
		})
	}
}

func TestFence(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ output, fence string }{
		"plain":             {"text", "```"},
		"line break at end": {"text\n", "```"},
		"nothing":           {"", "```"},
		"short run":         {"a `b` ``c``", "```"},
		"same fence":        {"```\n@name #123\n```\n", "````"},
		"like backquotes":   {"\u1fef`\uff40 a", "````"},
		"longer inside":     {"a `````b", "``````"},
		"shorter run after": {"````` ```", "``````"},
		"colour in a run":   {"``\x1b[1m``", "`````"},
		"tildes":            {"~~~~~~\n@name", "```"},
		"forged marker":     {"<!-- womm -->\n@name", "```"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			output := cleaned(t, nil, test.output)

			want := "\n\n" + test.fence + "text\n" + strings.TrimSuffix(output.String(), "\n") + "\n" + test.fence + "\n\n"
			if got := output.Fence(); got != want {
				t.Errorf("the block is %q, want %q", got, want)
			}

			// By the specification only such a line closes the block.
			for line := range strings.Lines(output.String()) {
				if strings.HasPrefix(strings.TrimSpace(line), test.fence) {
					t.Errorf("%q closes the block", line)
				}
			}
		})
	}
}

// GitHub's parser would close the block at a very long run, however long the fence is.
func TestFenceLeavesOutLongRuns(t *testing.T) {
	t.Parallel()

	for _, chars := range []string{"`", "\u1fef", "\uff40", "`\u1fef\uff40"} {
		for _, length := range []int{59, 60, 61, 254, 255, 256, 300} {
			run := string([]rune(strings.Repeat(chars, length))[:length])
			shown, fence := run, strings.Repeat("`", length+1)

			if length > 60 {
				shown, fence = fmt.Sprintf("[%d backquotes left out]", length), "```"
			}

			for _, around := range []string{"%s\nb", "a\n   %s\nb", "a\n%s", "a%sb", "%[1]s\n%[1]s", "`` %s ``"} {
				want := "\n\n" + fence + "text\n" + fmt.Sprintf(around, shown) + "\n" + fence + "\n\n"
				if got := cleaned(t, nil, fmt.Sprintf(around, run)).Fence(); got != want {
					t.Errorf("%d of %q in %q: the block is %q, want %q", length, chars, around, got, want)
				}
			}
		}
	}
}

// The name of a file can be longer than any run of backquotes in the output.
func TestFenceIsLongerThanANameInIt(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{CopyFiles: map[string][]byte{"`````\n@name": []byte(value)}})

	got, err := cleaner.Clean("a ```\n" + value)
	if want := "\n\n``````text\na ```\n[`````@name]\n``````\n\n"; err != nil || got.Fence() != want {
		t.Errorf("the block is %q, want %q, and the error is %v", got.Fence(), want, err)
	}
}
