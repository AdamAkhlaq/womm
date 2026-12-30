package clean

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func cleaned(t *testing.T, variables map[string]string, output string) string {
	t.Helper()

	cleaner, _ := New(Private{Variables: variables})

	text, err := cleaner.Clean(output)
	if err != nil {
		t.Fatal(err)
	}

	return text
}

func TestCleanRemovesSecrets(t *testing.T) {
	t.Parallel()

	const lines = "first line 1\nsecond line\nthird"

	for name, test := range map[string]struct{ value, output, want string }{
		"alone":                     {value, value, "[KEY]"},
		"in a line":                 {value, "a " + value + " b\n", "a [KEY] b\n"},
		"twice in a row":            {value, value + value, "[KEY][KEY]"},
		"an ordinary word":          {"production", "in production mode", "in [KEY] mode"},
		"seven characters":          {"hunter2", "hunter2", "hunter2"},
		"repeats itself":            {"abababab", "xababababab", "x[KEY]"},
		"starts again inside":       {value, "hunter2-" + value, "hunter2-[KEY]"},
		"colour inside":             {value, "hun\x1b[1;31mter2\x1b[0m-Zq9x", "[KEY]"},
		"colour before":             {value, "\x1b[31m" + value + "\x1b[m!", "[KEY]!"},
		"link inside":               {value, "hunter2\x1b]8;;http://a\x07-Zq9x", "[KEY]"},
		"8-bit colour inside":       {value, "hunter2\u009b31m-Zq9x", "[KEY]"},
		"lone escape before":        {value, "\x1b" + value, "[KEY]"},
		"colour broken off":         {value, "\x1b[1;2" + value, "[KEY]"},
		"title broken off":          {value, "\x1b]0;" + value + "\n", "[KEY]\n"},
		"broken off, then colour":   {value, "\x1b[1;2hun\x1b[1mter2\x1b[-Zq9x", "[KEY]"},
		"broken off inside":         {"abcd1234;5mxyz", "abcd\x1b[31234;5mxyz", "[KEY]"},
		"sequence is in the value":  {"abc[31mdefg", "abc\x1b[31mdefg", "[KEY]"},
		"control characters inside": {value, "h\x00u\rnt\x7fer2\u200b-\u202eZq9x", "[KEY]"},
		"invisible in the value":    {"hun\u200bter2-\x01Zq9x", value, "[KEY]"},
		"wrapped":                   {value, "  hunter2\r\n \t-Zq9x", "  [KEY]"},
		"wrapped, not indented":     {"hunter2 -Zq9x", "hunter2\n -Zq9x", "[KEY]"},
		"written over inside":       {value, "hunter2\nxxx\r-Zq9x", "[KEY]"},
		"empty line inside":         {value, "hunter2\n \n-Zq9x", "hunter2\n \n-Zq9x"},
		"lines":                     {lines, "a " + lines + " b", "a [KEY] b"},
		"lines with other endings":  {strings.ReplaceAll(lines, "\n", "\r\n"), lines, "[KEY]"},
		"one line of several":       {lines, "> second line\n> x", "> [KEY]\n> x"},
		"not valid UTF-8":           {"hunter2\xff-Zq9", "hunter2\xff-Zq9 \xff", "[KEY] \ufffd"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, map[string]string{"KEY": test.value}, test.output); got != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

func TestCleanWithSeveralSecrets(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		variables    map[string]string
		output, want string
	}{
		"one in another":  {map[string]string{"A": "12345678", "B": "0123456789"}, "0123456789 12345678", "[B] [A]"},
		"one starts both": {map[string]string{"A": "12345678", "B": "1234567890"}, "1234567890 12345678", "[B] [A]"},
		"overlap":         {map[string]string{"A": "abcdefgh", "B": "efghijklmn"}, "abcdefghijklmn!", "[B]!"},
		"overlap chain":   {map[string]string{"A": "abcdefghij", "B": "ijklmnop", "C": "opqrstuv"}, "abcdefghijklmnopqrstuv!", "[A]!"},
		"side by side":    {map[string]string{"A": "abcdefgh", "B": "ijklmnop"}, "abcdefghijklmnop", "[A][B]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, test.variables, test.output); got != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

func TestCleanLeavesOnlyText(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ output, want string }{
		"nothing":            {"", ""},
		"colours":            {"\x1b[1;31mred\x1b[0m\tand\n", "red\tand\n"},
		"colon colours":      {"\x1b[38:2::1:2:3mred", "red"},
		"character set":      {"\x1b(Bplain", "plain"},
		"saved place":        {"\x1b7text\x1b8", "text"},
		"title":              {"\x1b]0;title\x07text", "text"},
		"title in 8 bits":    {"\u009d0;title\u009ctext", "text"},
		"link":               {"\x1b]8;;https://a.b\x1b\\text\x1b]8;;\x1b\\", "text"},
		"message at the end": {"a\n\x1b]0;b\nc", "a\n\nc"},
		"broken sequence":    {"\x1b[1;2\nnext", "\nnext"},
		"escape at the end":  {"text\x1b", "text"},
		"progress":           {"start\n10%\r20%\rdone\nend", "start\ndone\nend"},
		"progress in colour": {"10%\r\x1b[K\x1b[1mdone", "done"},
		"Windows lines":      {"a\r\nb\r\n", "a\nb\n"},
		"control characters": {"a\x00b\bc\x7fd\u0085e", "abcde"},
		"direction":          {"a\u202eb\u2066c\u200fd\u200be\ufefff\u2028g", "abcdefg"},
		"not valid UTF-8":    {"a\xffb\xc3", "a\ufffdb\ufffd"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, nil, test.output); got != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

func TestNameOfAFileIsCleaned(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{CopyFiles: map[string][]byte{"a\x1b[1m\nb": []byte(value)}})
	if got, err := cleaner.Clean(value); got != "[a[1mb]" || err != nil {
		t.Errorf("cleaned output is %q, want [a[1mb], and the error %v", got, err)
	}
}

// manySecrets returns more secrets than a repository is likely to have.
func manySecrets() Private {
	random := rand.New(rand.NewPCG(20261230, 1)) //nolint:gosec // The test has to repeat itself.
	variables := map[string]string{"MODE": "production", "RULE": "----------", "SAME": strings.Repeat("p", 40)}

	for i := range 100 {
		var word strings.Builder
		for range 10 + random.IntN(50) {
			word.WriteByte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"[random.IntN(62)])
		}

		variables[fmt.Sprintf("KEY%d", i)] = word.String()
	}

	variables["PEM"] = strings.Join(slices.Sorted(maps.Values(variables)), "\n")

	return Private{Variables: variables}
}

// An ordinary log must stay far from the limit, or output would be left out for
// no reason.
func TestStepsOfAnOrdinaryLog(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(manySecrets())

	for name, line := range map[string]string{
		"colours": "\x1b[32m✓\x1b[0m \x1b[2mcompiling the package in production... done\x1b[22m (12 ms)\n",
		"rules":   strings.Repeat("-", 80) + "\r\n\r\n",
		"path":    "    at Object.<anonymous> (/home/user/project/node_modules/parser/lib/index.js:10:5)\n",
		"spinner": "\r\x1b[K\x1b[36m|\x1b[39m pulling",
	} {
		search := newSearch(text(strings.Repeat(line, 1000)))
		search.regions(cleaner)

		if most := stepsByCharacter * len(search.text) / 2; search.steps > most {
			t.Errorf("%s: %d characters took %d steps, want at most %d", name, len(search.text), search.steps, most)
		}
	}
}

func TestStepsAreCounted(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": value}})
	search := newSearch(text(value))
	search.regions(cleaner)

	if search.steps != 2*len(value) {
		t.Errorf("the search took %d steps, want one to read and one to compare each of %d characters", search.steps, len(value))
	}
}

// Many ways lead to one place. What follows from there is tried only once.
func TestStepsAreNotRepeated(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": "ppppppppq"}})
	search := newSearch(text(strings.Repeat("p\x1b]p", 15)))
	search.regions(cleaner)

	if most := 30_000; search.steps > most {
		t.Errorf("the search took %d steps, want at most %d", search.steps, most)
	}
}

// Whatever the output is, the work is in proportion to its length.
func TestStepsHaveALimit(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(manySecrets())

	for name, test := range map[string]struct {
		output  string
		tooHard bool
	}{
		"titles that never end": {strings.Repeat("p\x1b]", 10_000), true},
		"colours between":       {strings.Repeat("p\x1b[1m", 10_000), true},
		"the same letter":       {strings.Repeat("p", 20_000), false},
		"characters not shown":  {strings.Repeat("p"+strings.Repeat("\x00", 1000), 200), true},
		"one long title":        {"p\x1b]" + strings.Repeat("p", 20_000), false},
		"many not shown":        {"p" + strings.Repeat("\x00", 100_000), false},
		"indents":               {strings.Repeat("p\n"+strings.Repeat(" ", 2000), 10), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			search := newSearch(text(test.output))
			search.regions(cleaner)

			// The last step may skip the whole text.
			if most := search.most + len(search.text) + 20; search.steps > most {
				t.Errorf("%d characters took %d steps, want at most %d", len(search.text), search.steps, most)
			}

			got, err := cleaner.Clean(test.output)
			if errors.Is(err, ErrTooHard) != test.tooHard || err != nil && got != "" {
				t.Errorf("the error is %v and the output has %d bytes, want an error: %t", err, len(got), test.tooHard)
			}
		})
	}
}

// Secrets are printed with colours inside, after broken sequences and wrapped.
func TestNoSecretIsEverLeft(t *testing.T) {
	t.Parallel()

	characters := strings.Split(`abcdefXYZ0123456789-_=+/\"'<>&%$#@!~.:;,mK[] é€`, "")
	noise := []string{"\x1b[31m", "\x1b[0m", "\x1b(B", "\x00", "\u202e", "\x1b]0;t\x07", "\r", "\n  "}
	broken := []string{"", "", "\x1b", "\x1b[", "\x1b[1;2", "\x1b]0;", "\x1b(", "\u009b3", "\u202e", "\r"}

	random := rand.New(rand.NewPCG(20261230, 2)) //nolint:gosec // The test has to repeat itself.
	pick := func(all []string) string { return all[random.IntN(len(all))] }
	word := func(least, most int) string {
		var word strings.Builder
		for range least + random.IntN(most-least+1) {
			word.WriteString(pick(characters))
		}

		return word.String()
	}

	for round := range 3000 {
		secrets := map[string]string{}
		for i := range 1 + random.IntN(4) {
			secrets[fmt.Sprintf("K%d", i)] = "s" + word(7, 30) + "e"
		}

		var output strings.Builder

		for range 1 + random.IntN(8) {
			output.WriteString(word(0, 12) + pick(broken))

			for _, char := range secrets[fmt.Sprintf("K%d", random.IntN(len(secrets)))] {
				output.WriteRune(char)

				if random.IntN(6) == 0 {
					output.WriteString(pick(noise))
				}
			}
		}

		got := cleaned(t, secrets, output.String())
		for _, secret := range secrets {
			if strings.Contains(got, secret) {
				t.Fatalf("round %d: %q is in %q, from %q", round, secret, got, output.String())
			}
		}
	}
}
