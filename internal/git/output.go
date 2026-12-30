package git

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

// maxPipe is more than a pipe holds. That is 64 KiB unless a program asks for
// more, and Linux grants an ordinary user no more than this by default.
const maxPipe = 1 << 20

// output collects what a program writes to a pipe, up to the moment the program
// has exited. Waiting for the end of the pipe instead would mean waiting for any
// background process that inherited it, such as a credential cache.
type output struct {
	reader, writer *os.File
	buffer         bytes.Buffer
	// limit is how much goes into the buffer, or zero for everything.
	limit int
	done  chan struct{}
	err   error
	// read is syscall.Read, for what is left in the pipe.
	read func(descriptor int, into []byte) (int, error)
}

func newOutput() (*output, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("could not make a pipe: %w", err)
	}

	return &output{reader: reader, writer: writer, done: make(chan struct{}), read: syscall.Read}, nil
}

// start begins reading. The program must have started, because this closes
// womm's own copy of the writing end.
func (o *output) start() {
	_ = o.writer.Close()

	go func() {
		defer close(o.done)

		var kept io.Reader = o.reader
		if o.limit > 0 {
			kept = io.LimitReader(o.reader, int64(o.limit))
		}

		// The program can only end once everything has been read.
		if _, o.err = o.buffer.ReadFrom(kept); o.err == nil {
			_, o.err = io.Copy(io.Discard, o.reader)
		}
	}()
}

// finish returns everything that was written before it was called, and perhaps
// some of what a background process writes meanwhile. The program must have
// exited.
func (o *output) finish() ([]byte, error) {
	defer o.close()

	if err := o.reader.SetReadDeadline(time.Now()); err != nil {
		return nil, fmt.Errorf("could not stop reading: %w", err)
	}

	<-o.done

	if errors.Is(o.err, os.ErrDeadlineExceeded) {
		o.err = o.drain()
	}

	return o.buffer.Bytes(), o.err
}

// drain reads what is already in the pipe, without waiting for more. A background
// process can fill the pipe as fast as this empties it, so there is a limit.
func (o *output) drain() error {
	if err := o.reader.SetReadDeadline(time.Time{}); err != nil {
		return fmt.Errorf("could not read the rest: %w", err)
	}

	pipe, err := o.reader.SyscallConn()
	if err != nil {
		return fmt.Errorf("could not read the rest: %w", err)
	}

	var readErr error

	chunk := make([]byte, 64<<10)
	err = pipe.Read(func(descriptor uintptr) bool {
		for taken := 0; taken < maxPipe; {
			count, problem := o.read(int(descriptor), chunk)

			switch {
			case errors.Is(problem, syscall.EINTR):
			case errors.Is(problem, syscall.EAGAIN), problem == nil && count == 0:
				return true
			case problem != nil:
				readErr = problem

				return true
			default:
				rest := chunk[:count]
				if o.limit > 0 {
					rest = rest[:min(count, o.limit-o.buffer.Len())]
				}

				o.buffer.Write(rest)
				taken += count
			}
		}

		return true
	})

	return errors.Join(err, readErr)
}

func (o *output) close() {
	_ = o.writer.Close()
	_ = o.reader.Close()
}
