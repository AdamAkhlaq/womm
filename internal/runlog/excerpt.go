package runlog

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	longestExcerpt = 1000
	// longestLine is in characters.
	longestLine = 1000
	blockSize   = 64 * 1024
)

// Excerpt is the end of a log.
type Excerpt struct {
	Lines []Line
	// Total is the number of lines in the whole log.
	Total int
}

// Line is a line of a log, much as a terminal would leave it but without colours.
// It is valid UTF-8 and holds no control character but the tab.
type Line struct {
	Text string
	// Omitted is how many characters at the end of the line are not in Text,
	// because the line is too long.
	Omitted int
}

// String returns the text, and says so if some of the line is missing.
func (l Line) String() string {
	if l.Omitted == 0 {
		return l.Text
	}

	return fmt.Sprintf("%s [%d more characters]", l.Text, l.Omitted)
}

// tail returns the last n lines in the first size bytes of a log.
func tail(log io.ReaderAt, size int64, n int) (Excerpt, error) {
	n = min(max(n, 0), longestExcerpt)

	before, start, err := findTail(io.NewSectionReader(log, 0, size), n)
	if err != nil {
		return Excerpt{}, err
	}

	lines, count, err := readLines(io.NewSectionReader(log, start, size-start), n)
	if err != nil {
		return Excerpt{}, err
	}

	// Counting the lines that were read, and not those that were found, keeps the
	// two in step if the log was emptied in between.
	return Excerpt{Lines: lines, Total: before + count}, nil
}

// findTail returns where the last n lines start and how many lines come before
// them. What follows the last line break is not among the n, because only reading
// it shows whether it is a line.
func findTail(log io.Reader, n int) (before int, start int64, err error) {
	// The start of line i is at i modulo n+1.
	starts := make([]int64, n+1)
	breaks := 0
	offset := int64(0)
	block := make([]byte, blockSize)

	for {
		size, err := log.Read(block)
		found := bytes.Count(block[:size], []byte{'\n'})

		// Only the last breaks of a block can matter, and it may be full of them.
		for i, end := found, size; i > max(found-n-1, 0); i-- {
			end = bytes.LastIndexByte(block[:end], '\n')
			starts[(breaks+i)%len(starts)] = offset + int64(end) + 1
		}

		breaks += found
		offset += int64(size)

		if errors.Is(err, io.EOF) {
			before = max(breaks-n, 0)

			return before, starts[before%len(starts)], nil
		}

		if err != nil {
			return 0, 0, err
		}
	}
}

// readLines returns the last n lines and how many there are. It never holds more,
// since the log may have been rewritten after findTail read it.
func readLines(log io.Reader, n int) (lines []Line, count int, err error) {
	reader := bufio.NewReaderSize(log, blockSize)

	var current line

	for {
		// A byte that is not UTF-8 comes back as U+FFFD, the replacement character.
		char, _, err := reader.ReadRune()
		atEnd := errors.Is(err, io.EOF)

		if err != nil && !atEnd {
			return nil, 0, err
		}

		if char == '\n' || atEnd && current.length > 0 {
			count++

			lines = append(lines, Line{string(current.text), current.omitted})
			if len(lines) > n {
				lines[0] = Line{}
				lines = lines[1:]
			}

			current = line{text: current.text[:0]}
		} else if !atEnd {
			current.add(char)
		}

		if atEnd {
			return lines, count, nil
		}
	}
}

// line is a line that is being read.
type line struct {
	text     []byte
	length   int
	omitted  int
	returned bool
	state    state
}

func (l *line) add(char rune) {
	var outside bool

	l.state, outside = l.state.next(char)

	// Always outside, because it ends any sequence.
	if char == '\r' {
		l.returned = true
	}

	if !outside || char != '\t' && (unicode.IsControl(char) || char > '~' && unicode.In(char, unicode.Cf, unicode.Zl, unicode.Zp)) {
		return
	}

	// Not at the carriage return itself, or a line that ends in \r\n would be
	// empty.
	if l.returned {
		*l = line{text: l.text[:0]}
	}

	if l.length == longestLine {
		l.omitted++

		return
	}

	l.text = utf8.AppendRune(l.text, char)
	l.length++
}

// state is the place in a terminal's escape sequence, as ECMA-48 defines them.
type state int

const (
	outside state = iota
	// escape follows the escape character.
	escape
	// intermediate is in a short sequence, such as one that picks a character set.
	intermediate
	// control is in a control sequence, such as one that sets a colour.
	control
	// message is in a string for the terminal, such as a window title or a link.
	message
)

// next returns the state after a character, and whether the character is outside
// every sequence. One that cannot belong to the sequence it is in ends it, so a
// broken sequence hides as little as possible.
func (s state) next(char rune) (state, bool) {
	switch {
	case char == '\x1b':
		return escape, false
	case s == outside && char <= '~':
		return outside, true
	// The characters from U+0080 on stand for the escape character and another.
	case char == '\u009b', s == escape && char == '[':
		return control, false
	case strings.ContainsRune("\u0090\u0098\u009d\u009e\u009f", char),
		s == escape && strings.ContainsRune("]PX^_", char),
		s == message && !unicode.IsControl(char):
		return message, false
	case s == control && char >= ' ' && char <= '?':
		return control, false
	case (s == escape || s == intermediate) && char >= ' ' && char <= '/':
		return intermediate, false
	case s == control && char >= '@' && char <= '~',
		(s == escape || s == intermediate) && char >= '0' && char <= '~':
		return outside, false
	default:
		return outside, true
	}
}
