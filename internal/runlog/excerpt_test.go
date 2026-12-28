package runlog

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func assertTail(t *testing.T, log string, n, total int, want ...string) {
	t.Helper()

	got, err := tail(strings.NewReader(log), int64(len(log)), n)
	if err != nil {
		t.Fatal(err)
	}

	assertExcerpt(t, got, total, want...)
}

func assertExcerpt(t *testing.T, got Excerpt, total int, want ...string) {
	t.Helper()

	if len(got.Lines) > 1000 {
		t.Fatalf("got %d lines, more than there may ever be", len(got.Lines))
	}

	lines := make([]string, len(got.Lines))
	for i, line := range got.Lines {
		if len(line.Text) > 1000*utf8.UTFMax {
			t.Fatalf("line %d has %d bytes, more than there may ever be", i, len(line.Text))
		}

		lines[i] = line.String()
	}

	if got.Total != total || !slices.Equal(lines, want) {
		t.Errorf("got %.200q of %d lines, want %.200q of %d", lines, got.Total, want, total)
	}
}

func TestTailCounts(t *testing.T) {
	t.Parallel()

	assertTail(t, "", 3, 0)
	assertTail(t, "\n", 3, 1, "")
	assertTail(t, "a\nb\nc\nd\n", 2, 4, "c", "d")
	assertTail(t, "a\nb\nc\nd", 2, 4, "c", "d")
	assertTail(t, "a\nb\n", 2, 2, "a", "b")
	assertTail(t, "a\nb", 2, 2, "a", "b")
	assertTail(t, "a\nb\n", 3, 2, "a", "b")
	assertTail(t, "a\nb\n\n\n", 3, 4, "b", "", "")
	assertTail(t, "a\nb\n", 0, 2)
	assertTail(t, "a\nb", 0, 2)
	assertTail(t, "a\nb\n", -1, 2)

	// Only a code that resets the colour follows the last line break.
	assertTail(t, "a\nb\nc\n\x1b[0m", 2, 3, "b", "c")
	assertTail(t, "a\nb\n\x1b", 1, 2, "b")
	assertTail(t, "a\nb\n\x1b[31", 1, 2, "b")
	assertTail(t, "a\nb\n\x1b]0;title", 1, 2, "b")
	assertTail(t, "\x00\x00", 2, 0)

	many := strings.Repeat("line\n", 3000)
	for _, n := range []int{1001, math.MaxInt} {
		assertTail(t, many, n, 3000, slices.Repeat([]string{"line"}, 1000)...)
	}
}

func TestTailOfEveryLength(t *testing.T) {
	t.Parallel()

	var log strings.Builder

	var lines []string

	for i := range 30 {
		for n := range 35 {
			assertTail(t, log.String(), n, i, lines[max(i-n, 0):]...)
			assertTail(t, log.String()+"end", n+1, i+1, append(slices.Clone(lines[max(i-n, 0):]), "end")...)
		}

		lines = append(lines, strconv.Itoa(i))
		log.WriteString(lines[i] + "\n")
	}
}

func TestLineAsATerminalLeavesIt(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ log, want string }{
		"tab":                        {"a\tb", "a\tb"},
		"carriage return, new line":  {"a\r", "a"},
		"two carriage returns":       {"a\r\r", "a"},
		"progress":                   {"1%\r50%\r100%", "100%"},
		"cleared line":               {"50%\r\x1b[2Kdone\r", "done"},
		"return and a hidden code":   {"a\r\x1b[0m", "a"},
		"return in a cut line":       {strings.Repeat("a", 1500) + "\rb", "b"},
		"NUL":                        {"a\x00b", "ab"},
		"bell and backspace":         {"a\a\bb\v\f\x7f", "ab"},
		"not UTF-8":                  {"a\xff\xfeb\x9b1mc", "a\ufffd\ufffdb\ufffd1mc"},
		"half a character":           {"a\xe2\x82", "a\ufffd\ufffd"},
		"other scripts":              {"é 漢字 🙂", "é 漢字 🙂"},
		"colours":                    {"\x1b[31;1mred\x1b[0m \x1b[38:2::1:2:3mx\x1b[m", "red x"},
		"cursor":                     {"a\x1b[2J\x1b[H\x1b[?25l\x1b[1 qb", "ab"},
		"title ended by BEL":         {"a\x1b]0;title\ab", "ab"},
		"title ended by ST":          {"a\x1b]0;título\x1b\\b", "ab"},
		"link":                       {"\x1b]8;;http://x\x1b\\text\x1b]8;;\x1b\\ after", "text after"},
		"link ended by BEL":          {"\x1b]8;;http://x\atext\x1b]8;;\a after", "text after"},
		"device control":             {"a\x1bP1$r0m\x1b\\b", "ab"},
		"other strings":              {"a\x1bXs\x1b\\b\x1b^p\x1b\\c\x1b_a\x1b\\d", "abcd"},
		"single character":           {"\x1b7a\x1bMb\x1bcc\x1b=d", "abcd"},
		"character set":              {"\x1b(Ba\x1b)0b\x1b#8c\x1b([d\x1b$(Be", "abcde"},
		"8-bit control":              {"a\u009b31mb\u009b0mc", "abc"},
		"8-bit strings":              {"a\u009d0;t\u009cb\u0090q\u009cc\u0098s\x1b\\d\u009ep\u009ce\u009fa\u009cf", "abcdef"},
		"8-bit single":               {"a\u0085\u008db", "ab"},
		"sequence in a sequence":     {"a\x1b[3\x1b[1mb\x1b]0;t\x1b[1mc", "abc"},
		"broken control":             {"a\x1b[3\x00b", "ab"},
		"broken control before text": {"a\x1b[3é", "aé"},
		"escape before text":         {"a\x1bé", "aé"},
		"return ends a string":       {"a\x1b]0;t\rb", "b"},
		"cancelled string":           {"a\x1b]0;t\x18b\x1b]0;t\x00c\x1bPq\td", "abc\td"},
		"unended escape":             {"a\x1b", "a"},
		"unended control":            {"a\x1b[31", "a"},
		"unended string":             {"a\x1b]0;title", "a"},
		"direction overrides":        {"a\u202eb\u202c\u2066c\u2069\u200f", "abc"},
		"invisible":                  {"to\u200bk\u00ade\ufeffn", "token"},
		"line separators":            {"a\u2028b\u2029c", "abc"},
		"at the limit":               {strings.Repeat("é", 1000), strings.Repeat("é", 1000)},
		"beyond the limit":           {strings.Repeat("é", 1005) + "\x1b[0m", strings.Repeat("é", 1000) + " [5 more characters]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// What a line leaves open does not reach into the next.
			assertTail(t, test.log+"\nnext\n", 2, 2, test.want, "next")
			assertTail(t, test.log, 2, 1, test.want)
		})
	}
}

func TestEveryEndOfASequence(t *testing.T) {
	t.Parallel()

	for char := '0'; char <= '~'; char++ {
		if !strings.ContainsRune("[]PX^_", char) {
			assertTail(t, "a\x1b"+string(char)+"b", 1, 1, "ab")
			assertTail(t, "a\x1b("+string(char)+"b", 1, 1, "ab")
		}

		if char >= '@' {
			assertTail(t, "a\x1b[3"+string(char)+"b", 1, 1, "ab")
		}
	}
}

// Blocks with more and with fewer line breaks than are asked for take turns.
func TestTailAcrossUnevenBlocks(t *testing.T) {
	t.Parallel()

	var log strings.Builder

	total := 0

	for i := range 9 {
		breaks := []int{blockSize - 1, 1, 0, 3}[i%4]
		log.WriteString(strings.Repeat("\n", breaks))
		log.WriteString(strings.Repeat("\x00", blockSize-breaks-1))
		log.WriteString(strconv.Itoa(i))

		total += breaks
	}

	for _, n := range []int{0, 1, 2, 3, 4, 5, 9} {
		// The last line starts in the block before the last and goes on to the end.
		want := slices.Repeat([]string{""}, 9)
		want[8] = "8"

		assertTail(t, log.String(), n, total+1, want[9-n:]...)
	}
}

func TestLinesAcrossBlocks(t *testing.T) {
	t.Parallel()

	const content = "é\x1b[31mb\x1b]0;t\x1b\\c\r\nd\n"

	for before := blockSize - len(content); before <= blockSize; before++ {
		assertTail(t, strings.Repeat("\x00", before)+content, 9, 2, "ébc", "d")
		assertTail(t, strings.Repeat("\n", before)+content, 2, before+2, "ébc", "d")
	}
}

func TestNoSequenceSurvives(t *testing.T) {
	t.Parallel()

	log := make([]byte, 0, 1<<20)

	for a := range 256 {
		for b := range 256 {
			log = append(log, 'x', 0x1b, byte(a), byte(b), 0xc2, byte(a), byte(b), '\n')
		}
	}

	const most = 1 << 17

	lines, count, err := readLines(bytes.NewReader(log), most)
	if err != nil || len(lines) != count || count < 1<<16 || count > most {
		t.Fatalf("got %d lines of %d, %v", len(lines), count, err)
	}

	for _, line := range lines {
		if !utf8.ValidString(line.Text) || strings.ContainsFunc(line.Text, func(char rune) bool {
			return char != '\t' && unicode.In(char, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
		}) {
			t.Fatalf("%q could change what a terminal shows", line.Text)
		}
	}
}

// changing gives other content each time it is read. From where that is failing,
// and when there is none left, it fails every time.
type changing []string

const failing = "failing"

var errBroken = errors.New("broken")

func (c *changing) ReadAt(block []byte, offset int64) (int, error) {
	if len(*c) == 0 {
		return 0, errBroken
	}

	content := (*c)[0]
	if content == failing {
		return 0, errBroken
	}

	*c = (*c)[1:]

	return strings.NewReader(content).ReadAt(block, offset)
}

func TestTailOfAChangingLog(t *testing.T) {
	t.Parallel()

	const log = "a\nb\nc\nd\n"

	for name, test := range map[string]struct {
		reads changing
		total int
		want  []string
	}{
		"grown":                      {changing{log + "e\n", log + "e\nf\n"}, 4, []string{"c", "d"}},
		"emptied before":             {changing{"", "", ""}, 0, nil},
		"cut before":                 {changing{"a\nb", "a\nb", "a\nb", "a\nb"}, 2, []string{"a", "b"}},
		"emptied between":            {changing{log, ""}, 2, nil},
		"cut between":                {changing{log, "a\nb\nc", ""}, 3, []string{"c"}},
		"emptied and written, fewer": {changing{log, "abcdefgh"}, 3, []string{"efgh"}},
		"emptied and written, more":  {changing{log, "\n\n\n\n\n\n\n\n"}, 6, []string{"", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tail(&test.reads, int64(len(log)), 2)
			if err != nil {
				t.Fatal(err)
			}

			assertExcerpt(t, got, test.total, test.want...)
		})
	}
}

func TestTailCannotRead(t *testing.T) {
	t.Parallel()

	for _, reads := range []changing{{failing, "a\nb\n"}, {"a\nb\n", failing}} {
		got, err := tail(&reads, 4, 1)
		if !errors.Is(err, errBroken) || got.Lines != nil {
			t.Errorf("got %v, %v, want %v", got, err, errBroken)
		}
	}
}

// repeated is a log of one character, and of another once it has been read to its
// end. It fails if more is asked of it than reading it twice takes.
type repeated struct {
	first, second byte
	size, given   int64
}

func (r *repeated) ReadAt(block []byte, _ int64) (int, error) {
	if r.given >= 2*r.size {
		return 0, errors.New("the log was read more than twice")
	}

	char := r.first
	if r.given >= r.size {
		char = r.second
	}

	for i := range block {
		block[i] = char
	}

	r.given += int64(len(block))

	return len(block), nil
}

// It counts what the whole process allocates, so it runs alone.
func TestTailInBoundedMemory(t *testing.T) { //nolint:paralleltest // See above.
	const size = 2 << 20

	for name, test := range map[string]struct {
		log   repeated
		total int
		want  []Line
		// used is how much may be allocated in all, kept or not.
		used uint64
	}{
		"one line":         {repeated{first: 'x', second: 'x'}, 1, []Line{{strings.Repeat("x", 1000), size - 1000}}, size / 4},
		"NUL bytes":        {repeated{}, 0, nil, size / 4},
		"carriage returns": {repeated{first: '\r', second: '\r'}, 0, nil, size / 4},
		// Without a bound this would hold a line for each byte. Making room for the
		// next lines takes some memory again and again.
		"rewritten as line breaks": {repeated{first: 'x', second: '\n'}, size, make([]Line, 40), 100 * size},
	} {
		var before, after runtime.MemStats

		runtime.ReadMemStats(&before)

		test.log.size = size
		got, err := tail(&test.log, size, 40)

		runtime.ReadMemStats(&after)

		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if len(got.Lines) > 40 || cap(got.Lines) > 200 {
			t.Fatalf("%s: got %d lines, with room for %d", name, len(got.Lines), cap(got.Lines))
		}

		if got.Total != test.total || !slices.Equal(got.Lines, test.want) {
			t.Errorf("%s: got %d lines of %d", name, len(got.Lines), got.Total)
		}

		if used := after.TotalAlloc - before.TotalAlloc; used > test.used {
			t.Errorf("%s: %d bytes of memory for a log of %d", name, used, size)
		}
	}
}

// Interpreting the whole file would take minutes with the race detector.
func TestTailOfALargeLog(t *testing.T) {
	t.Parallel()

	const size = 256 << 20

	file, err := os.Create(filepath.Join(t.TempDir(), "sparse"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close() //nolint:errcheck // Nothing depends on it.

	const end = "\nb\nc\n"

	if _, err = file.WriteAt([]byte(end), size); err != nil {
		t.Fatal(err)
	}

	got, err := tail(file, size+int64(len(end)), 2)
	if err != nil {
		t.Fatal(err)
	}

	assertExcerpt(t, got, 3, "b", "c")
}
