package cli

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestCopyForTerminal(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", 3*blockSize)

	tests := []struct {
		name string
		text string
		want string
	}{
		{"plain", "one\n\ttwo ~é世😀\n\n", "one\n\ttwo ~é世😀\n\n"},
		{"empty", "", ""},
		{"very long line", long, long},
		{"colours", "\x1b[1;38:5:9mred\x1b[m and \x1b[Kerased", "red and erased"},
		{"cursor", "a\x1b[2Ab\x1b[?25lc\x1b[1 qd", "abcd"},
		{"sequence across two blocks", long[:blockSize-2] + "\x1b[31mred", long[:blockSize-2] + "red"},
		{"broken sequence", "\x1b[31\nred \x1b[", "^[[31\nred ^[["},
		{"sequence without an end", "\x1b[" + strings.Repeat("1", 200) + "m", "^[[" + strings.Repeat("1", 200) + "m"},
		{"window title", "\x1b]0;title\x07 \x1b]0;title\x1b\\", "^[]0;title^G ^[]0;title^[\\"},
		{"reset", "\x1bc", "^[c"},
		{"other control characters", "\x00\b\v\f\x0e\x7f", "^@^H^K^L^N^?"},
		{"control characters above ASCII", "\u009b31m\u0085", "<U+009B>31m<U+0085>"},
		{"format characters", "a\u202eb\u200bc\u2028d\u2029\ufeff", "a<U+202E>b<U+200B>c<U+2028>d<U+2029><U+FEFF>"},
		{"carriage returns", "10%\r20%\r\nnext\r\r\nlast\r", "10%\n20%\nnext\n\nlast\n"},
		{"carriage return across two blocks", long[:blockSize-1] + "\r\nb", long[:blockSize-1] + "\nb"},
		{"not UTF-8", "a\xff\x9b31m\xc3", "a\ufffd\ufffd31m\ufffd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var got strings.Builder
			if err := copyForTerminal(&got, strings.NewReader(tt.text)); err != nil {
				t.Fatal(err)
			}

			if got.String() != tt.want {
				t.Errorf("got %.200q, want %.200q", got.String(), tt.want)
			}
		})
	}
}

// Each text is at an edge of what is left out or made visible.
func TestCopyForTerminalAtTheEdges(t *testing.T) {
	t.Parallel()

	parameters := func(n int) string { return "\x1b[" + strings.Repeat("1", n) + "m" }

	for text, want := range map[string]string{
		"\x1b[0?m":                "",
		"\x1b[ m\x1b[/m\x1b[1 /m": "",
		"\x1b[@\x1b[~":            "",
		"\x1b[\x7f":               "^[[^?",
		"\x1b[1/1m \x1b[@1m":      "^[[1/1m 1m",
		"\x1b[1\x1fm":             "^[[1^_m",
		"\x1b[ 1m":                "^[[ 1m",
		// The longest sequence has 128 bytes after the escape character.
		parameters(126):           "",
		parameters(127):           "^[" + parameters(127)[1:],
		"~\x7f\u0080\u009f\u00a0": "~^?<U+0080><U+009F>\u00a0",
		"\x1f ":                   "^_ ",
	} {
		var got strings.Builder
		if err := copyForTerminal(&got, strings.NewReader(text)); err != nil || got.String() != want {
			t.Errorf("%q gave %q and the error %v, want %q", text, got.String(), err, want)
		}
	}
}

func TestCopyForTerminalPassesOnErrors(t *testing.T) {
	t.Parallel()

	broken := errors.New("broken")

	var got strings.Builder

	err := copyForTerminal(&got, io.MultiReader(strings.NewReader("so far"), iotest.ErrReader(broken)))
	if !errors.Is(err, broken) || got.String() != "so far" {
		t.Errorf("a broken log gave %q and the error %v", got.String(), err)
	}

	for _, length := range []int{10, 5 * blockSize} {
		text := strings.NewReader(strings.Repeat("x", length))
		if err := copyForTerminal(failingWriter{broken}, text); !errors.Is(err, broken) {
			t.Errorf("%d characters to a broken writer gave the error %v", length, err)
		}

		if length > blockSize && text.Len() == 0 {
			t.Error("the log was read to its end for a writer that is broken")
		}
	}
}
