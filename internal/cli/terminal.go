package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"unicode"
)

const (
	blockSize = 64 * 1024
	// longestSequence is in bytes, and far more than any real one needs.
	longestSequence = 128
)

// controlSequence matches what follows the escape character in a sequence that
// sets a colour, moves the cursor or erases, as ECMA-48 defines them.
var controlSequence = regexp.MustCompile(`^\[[0-?]*[\x20-\x2f]*[\x40-\x7e]`)

// copyForTerminal copies text so that nothing in it can drive a terminal. It
// leaves control sequences out and makes every other character that is not plain
// text visible, much as less does. A carriage return starts a new line, so it
// overwrites nothing.
func copyForTerminal(to io.Writer, from io.Reader) error {
	reader := bufio.NewReaderSize(from, blockSize)
	writer := bufio.NewWriterSize(to, blockSize)

	for {
		// A byte that is not UTF-8 comes back as U+FFFD, the replacement character.
		char, _, err := reader.ReadRune()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}

			return errors.Join(err, writer.Flush())
		}

		if err := writeVisible(writer, char, reader); err != nil {
			return err
		}
	}
}

// writeVisible writes what to show for a character, and reads the rest of a
// control sequence that the character starts.
func writeVisible(to *bufio.Writer, char rune, rest *bufio.Reader) error {
	var err error

	switch {
	case char == '\r':
		if next, _ := rest.Peek(1); string(next) != "\n" {
			err = to.WriteByte('\n')
		}
	case char == '\x1b':
		next, _ := rest.Peek(longestSequence)
		if sequence := controlSequence.Find(next); sequence != nil {
			_, err = rest.Discard(len(sequence))
		} else {
			_, err = to.WriteString("^[")
		}
	case char <= '\x7f' && unicode.IsControl(char) && char != '\n' && char != '\t':
		// The writer keeps its first error, and the next write returns it too.
		_ = to.WriteByte('^')
		_, err = to.WriteRune(char ^ '@')
	case char > '\x7f' && (unicode.IsControl(char) || unicode.In(char, unicode.Cf, unicode.Zl, unicode.Zp)):
		_, err = fmt.Fprintf(to, "<U+%04X>", char)
	default:
		_, err = to.WriteRune(char)
	}

	return err
}
