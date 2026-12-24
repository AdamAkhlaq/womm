package git

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// output collects what a program writes to a pipe, up to the moment the program
// has exited. Waiting for the end of the pipe instead would mean waiting for any
// background process that inherited it, such as a credential cache.
type output struct {
	reader, writer *os.File
	buffer         bytes.Buffer
	done           chan struct{}
	err            error
}

func newOutput() (*output, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("could not make a pipe: %w", err)
	}

	return &output{reader: reader, writer: writer, done: make(chan struct{})}, nil
}

// start begins reading. The program must have started, because this closes
// womm's own copy of the writing end.
func (o *output) start() {
	_ = o.writer.Close()

	go func() {
		defer close(o.done)

		_, o.err = o.buffer.ReadFrom(o.reader)
	}()
}

// finish returns everything that was written before it was called. The program
// must have exited.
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

// drain reads what is already in the pipe, without waiting for more.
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
		for {
			count, problem := syscall.Read(int(descriptor), chunk)

			switch {
			case errors.Is(problem, syscall.EINTR):
			case errors.Is(problem, syscall.EAGAIN), problem == nil && count == 0:
				return true
			case problem != nil:
				readErr = problem

				return true
			default:
				o.buffer.Write(chunk[:count])
			}
		}
	})

	return errors.Join(err, readErr)
}

func (o *output) close() {
	_ = o.writer.Close()
	_ = o.reader.Close()
}
