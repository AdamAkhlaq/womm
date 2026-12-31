package runlog

import (
	"bytes"
	"errors"
	"io"
	"unicode/utf8"
)

// longestEnd is in characters, of which each byte that is not UTF-8 is one. It is as
// much as internal/clean searches for secrets: with one more, nothing would be shown.
const longestEnd = 1 << 20

// RawEnd returns the end of a command's log, byte for byte: as many whole lines as have
// at most 1,048,576 characters together. Earlier says that the log has more before
// them. If its last line alone is longer, there is no output, but earlier is true. It
// looks at the log as it was at one moment. Errors are as for Open, so a log that is
// not there is a *NoLogError or a *RemovedError, and never an empty output.
//
// The output may hold secrets, and nothing is removed from it. It may only be shown
// or saved through the comment package, which cleans it. For a terminal there is Tail.
func (r Run) RawEnd(command Command) (output []byte, earlier bool, err error) {
	return r.rawEnd(command, openRegular)
}

func (r Run) rawEnd(command Command, open opener) (output []byte, earlier bool, err error) {
	file, size, err := r.open(command, open)
	if err != nil {
		return nil, false, err
	}
	defer file.Close() //nolint:errcheck // nothing was written to it

	output, earlier, err = rawEnd(file, size, longestEnd)
	if err != nil {
		return nil, false, cannotRead(file.Name(), err)
	}

	return output, earlier, nil
}

// rawEnd returns the last lines in the first size bytes of a log, with at most so many
// characters.
func rawEnd(log io.ReaderAt, size int64, characters int) (output []byte, earlier bool, err error) {
	// With one byte more than the characters can have, what is read is too long as a
	// whole if the log has more before it. So start is only 0 at the start of the log.
	offset := max(size-int64(characters)*utf8.UTFMax-1, 0)
	text := make([]byte, size-offset)

	if read, err := log.ReadAt(text, offset); read < len(text) {
		if errors.Is(err, io.EOF) {
			err = errors.New("it got shorter while it was read")
		}

		return nil, false, err
	}

	start := len(text)
	// Each line has a character, so there are never more lines than that.
	for range characters {
		if start == 0 {
			break
		}

		line := bytes.LastIndexByte(text[:start-1], '\n') + 1

		characters -= utf8.RuneCount(text[line:start])
		if characters < 0 {
			break
		}

		start = line
	}

	// A copy, or all that was read would stay in memory with it.
	return bytes.Clone(text[start:]), start > 0, nil
}
