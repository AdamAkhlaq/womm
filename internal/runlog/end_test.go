package runlog

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/comment"
)

func TestRawEnd(t *testing.T) {
	t.Parallel()

	// At most 6 characters, so that 25 bytes are read.
	for name, test := range map[string]struct {
		log, output string
		earlier     bool
	}{
		"empty":                {"", "", false},
		"all":                  {"one\n2\n", "one\n2\n", false},
		"no line break at end": {"one\n2", "one\n2", false},
		"one too many":         {"one\n23\n", "23\n", true},
		"from a line on":       {"one\ntwo\n", "two\n", true},
		"exactly one line":     {"a\n12345\n", "12345\n", true},
		"line too long":        {"a\n123456\n", "", true},
		"no line break":        {"1234567", "", true},
		"no line break, fits":  {"123456", "123456", false},
		"empty lines":          {"\n\n\n\n\n\n\n", "\n\n\n\n\n\n", true},
		"line breaks of two":   {"a\r\nb\r\nc\r\n", "b\r\nc\r\n", true},
		"carriage returns":     {"a\r1234567", "", true},
		"colour and zero":      {"a\n\x1b[1m\x00\n", "\x1b[1m\x00\n", true},
		"characters":           {"é\n😀😀😀😀😀\n", "😀😀😀😀😀\n", true},
		"characters, all read": {"é\n😀😀😀😀😀😀", "😀😀😀😀😀😀", true},
		"characters too long":  {"é\n😀😀😀😀😀😀😀", "", true},
		"not UTF-8":            {"a\n\xff\xfe\xf0\x9f\x98\n", "\xff\xfe\xf0\x9f\x98\n", true},
		"not UTF-8, too long":  {"a\n\xff\xff\xff\xff\xff\xff\n", "", true},
		"huge line before":     {strings.Repeat("a", 1000) + "\nb\n", "b\n", true},
		"huge line at end":     {"b\n" + strings.Repeat("a", 1000), "", true},
	} {
		output, earlier, err := rawEnd(strings.NewReader(test.log), int64(len(test.log)), 6)
		if string(output) != test.output || earlier != test.earlier || err != nil {
			t.Errorf("%s: the end is %q, earlier is %t, %v, want %q and %t", name, output, earlier, err, test.output, test.earlier)
		}
	}
}

// The comment has to take what is returned here as it is meant. Only this test needs that
// package: the code of this one does not import it.
func TestRawEndInTheComment(t *testing.T) {
	t.Parallel()

	cleaner, _ := clean.New(clean.Private{})

	shown := func(output []byte, earlier bool) string {
		text, err := comment.Text(&comment.Report{
			Commit: strings.Repeat("a", 40), Mark: comment.Mark{State: comment.MarkedFailed}, Started: time.Unix(1, 0), Excerpts: comment.Auto,
			Rows: []comment.Row{{Name: "unit", Kind: comment.Check, State: comment.Failed, Output: output, Earlier: earlier}},
		}, cleaner)
		if err != nil {
			t.Fatal(err)
		}

		_, text, _ = strings.Cut(text, "**Output of `unit`**")

		return text
	}

	run := start(t, t.TempDir())
	writeLog(t, run, Setup(), "first\n"+strings.Repeat("a", 1<<20-5)+"\nend\n")

	output, earlier, err := run.RawEnd(Setup())
	if err != nil || len(output) != 1<<20 || !earlier {
		t.Fatalf("the end has %d bytes, earlier is %t, %v, want 1048576 and true", len(output), earlier, err)
	}

	if got := shown(output, earlier); !strings.HasPrefix(got, " (only the end of it was read)") || !strings.Contains(got, "\nend\n```\n") {
		t.Errorf("the longest end is shown as %.200q", got)
	}

	// With one character more, all of it would be left out.
	if got := shown(append(output, 'a'), earlier); !strings.HasPrefix(got, " is left out, because it cannot be searched for secrets.") {
		t.Errorf("one character more is shown as %.200q", got)
	}

	// Now the last line alone is too long.
	writeLog(t, run, Setup(), strings.Repeat("a", 1<<20+1))

	output, earlier, err = run.RawEnd(Setup())
	if len(output) != 0 || !earlier || err != nil {
		t.Errorf("of a last line that is too long, the end has %d bytes, earlier is %t, %v, want 0 and true", len(output), earlier, err)
	}

	if got := shown(output, earlier); !strings.HasPrefix(got, " is left out, because its last line is too long to be read.") {
		t.Errorf("a last line that is too long is shown as %.200q", got)
	}
}

// reads is a log without an end. It remembers into what it was read last.
type reads struct {
	bytes int
	last  []byte
}

func (r *reads) ReadAt(block []byte, _ int64) (int, error) {
	r.bytes += len(block)
	r.last = block

	for i := range block {
		block[i] = "a\n"[i%2]
	}

	return len(block), nil
}

func TestRawEndReadsLittle(t *testing.T) {
	t.Parallel()

	var log reads

	output, earlier, err := rawEnd(&log, math.MaxInt64, longestEnd)
	if len(output) < 1<<20-1 || !earlier || err != nil || log.bytes > 4<<20+1 {
		t.Errorf("%d bytes were read, the end has %d, earlier is %t, %v", log.bytes, len(output), earlier, err)
	}

	// If the output were a part of what was read, all of that would stay in memory.
	clear(log.last)

	if bytes.IndexByte(output, 0) >= 0 {
		t.Error("the end is no copy")
	}
}

func TestRawEndOfALogThatChanges(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change  func(path string) error
		output  string
		failure string
	}{
		"grows":   {func(path string) error { return os.WriteFile(path, []byte("one\ntwo\nthree\n"), 0o600) }, "one\ntwo\n", ""},
		"cut":     {func(path string) error { return os.Truncate(path, 5) }, "", "it got shorter while it was read"},
		"emptied": {func(path string) error { return os.Truncate(path, 0) }, "", "it got shorter while it was read"},
		"removed": {os.Remove, "one\ntwo\n", ""},
	} {
		run := start(t, t.TempDir())
		writeLog(t, run, Setup(), "one\ntwo\n")

		output, earlier, err := run.rawEnd(Setup(), func(path string) (*os.File, int64, error) {
			file, size, err := openRegular(path)

			return file, size, errors.Join(err, test.change(path))
		})
		if string(output) != test.output || earlier || (err != nil) != (test.failure != "") {
			t.Errorf("%s: the end is %q, earlier is %t, %v", name, output, earlier, err)
		}

		if test.failure != "" {
			assertAdvice(t, err, test.failure)
			assertAdvice(t, err, logPath(t, run, Setup()))
		}
	}
}

func TestRawEndReportsAFailedRead(t *testing.T) {
	t.Parallel()

	run := start(t, t.TempDir())
	writeLog(t, run, Setup(), "content\n")

	output, earlier, err := run.rawEnd(Setup(), func(path string) (*os.File, int64, error) {
		file, size, err := openRegular(path)
		if err != nil {
			return nil, 0, err
		}

		// Reading a closed file fails.
		err = file.Close()

		return file, size, err
	})
	if !errors.Is(err, os.ErrClosed) || errors.Is(err, io.EOF) || output != nil || earlier {
		t.Errorf("got %q, %t, %v, want %v", output, earlier, err, os.ErrClosed)
	}

	assertAdvice(t, err, "Make sure that")
}
