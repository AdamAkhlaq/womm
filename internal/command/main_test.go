package command

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const standIn = "stand-in"

// TestMain lets the test binary act as the commands that the tests run, when its
// first argument is standIn.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == standIn {
		os.Exit(actAs(os.Args[2], os.Args[3:]))
	}

	os.Exit(m.Run())
}

func actAs(name string, args []string) int {
	var err error
	switch name {
	case "print-env":
		for _, variable := range os.Environ() {
			fmt.Println(variable)
		}
	case "print-files":
		fmt.Println(inheritedFiles())
	case "finish-when-asked":
		err = finishWhenAsked(args[0])
	case "run-from-terminal":
		err = runFromTerminal(args[0])
	case "run-many":
		err = runMany(args[0])
	default:
		err = fmt.Errorf("unknown stand-in %q", name)
	}
	if err != nil {
		fmt.Println(err)

		return 1
	}

	return 0
}

// inheritedFiles lists the open files that were handed over when this program
// started. Go marks every file it opens itself to be closed in such a handover.
func inheritedFiles() []int {
	var files []int
	for file := range 1024 {
		flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(file), syscall.F_GETFD, 0)
		if errno == 0 && flags&syscall.FD_CLOEXEC == 0 {
			files = append(files, file)
		}
	}

	return files
}

func finishWhenAsked(ready string) error {
	asked := make(chan os.Signal, 1)
	signal.Notify(asked, syscall.SIGTERM)
	if err := os.WriteFile(ready, []byte("ready\n"), 0o600); err != nil { //nolint:gosec // the test chose the path
		return err
	}
	<-asked
	fmt.Println("tidied up")

	return nil
}

func runFromTerminal(dir string) error {
	terminal, err := os.Open("/dev/tty")
	if err != nil {
		return fmt.Errorf("the test itself has no terminal: %w", err)
	}
	defer terminal.Close() //nolint:errcheck // nothing is written to it

	log := filepath.Join(dir, "log")
	result := Run(context.Background(), Command{
		Text:    "if (: < /dev/tty) 2> /dev/null; then echo opened; else echo refused; fi",
		Dir:     dir,
		LogPath: log,
	})
	output, err := os.ReadFile(log) //nolint:gosec // the test chose the path
	if err != nil {
		return err
	}
	fmt.Printf("passed=%t terminal=%s", result.Passed(), output)

	return nil
}

// runMany runs in a process of its own, where nothing else opens files or starts
// processes, and fails if the commands it runs leave anything behind.
func runMany(dir string) error {
	run := func(text string) {
		Run(context.Background(), Command{
			Text:    text,
			Dir:     dir,
			LogPath: filepath.Join(dir, "log"),
			Timeout: time.Hour,
		})
	}
	run("true")
	files, routines := openFiles(), runtime.NumGoroutine()

	for range 20 {
		run("true")
		run("exit 3")
		run("sleep 1000 & true")
		Run(context.Background(), Command{Text: "true", Dir: dir, LogPath: dir})
	}

	if now := openFiles(); now != files {
		return fmt.Errorf("%d files are open, and %d were before", now, files)
	}
	for deadline := time.Now().Add(10 * time.Second); runtime.NumGoroutine() > routines; runtime.Gosched() {
		if time.Now().After(deadline) {
			return fmt.Errorf("%d goroutines are left, and there were %d before", runtime.NumGoroutine(), routines)
		}
	}
	if pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil); !errors.Is(err, syscall.ECHILD) {
		return fmt.Errorf("a child process is left: wait returned %d, %w", pid, err)
	}
	fmt.Println("nothing left")

	return nil
}

func openFiles() int {
	count := 0
	for file := range 1024 {
		if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(file), syscall.F_GETFD, 0); errno == 0 {
			count++
		}
	}

	return count
}

// standInCommand is a shell command that runs the test binary as a stand-in.
func standInCommand(t *testing.T, name string, args ...string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	words := slices.Concat([]string{self, standIn, name}, args)
	for i, word := range words {
		words[i] = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
	}

	return strings.Join(words, " ")
}

// newCommand returns a command with an environment that holds only a PATH, and
// the setting that stops the race detector from pausing before it exits.
func newCommand(t *testing.T, text string) Command {
	t.Helper()
	dir := t.TempDir()

	return Command{
		Text:    text,
		Dir:     dir,
		Env:     []string{"PATH=/usr/bin:/bin", "GORACE=atexit_sleep_ms=0"},
		LogPath: filepath.Join(dir, "log"),
	}
}

func readLog(t *testing.T, c *Command) string {
	t.Helper()
	output, err := os.ReadFile(c.LogPath)
	if err != nil {
		t.Fatal(err)
	}

	return string(output)
}

// pipe is a named pipe through which a command tells the test how far it is.
type pipe struct {
	path  string
	lines chan string
}

func newPipe(t *testing.T) *pipe {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// Opened for writing too, so that opening does not wait for the command.
	file, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // the test chose the path
	if err != nil {
		t.Fatal(err)
	}

	p := &pipe{path: path, lines: make(chan string, 10)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for scanner := bufio.NewScanner(file); scanner.Scan() && scanner.Text() != "end of test"; {
			p.lines <- scanner.Text()
		}
	}()
	t.Cleanup(func() {
		if _, err := file.WriteString("end of test\n"); err != nil {
			t.Error(err)
		}
		<-done
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})

	return p
}

// next waits for the command's next line. The limit only ends a broken test.
func (p *pipe) next(t *testing.T) string {
	t.Helper()
	select {
	case line := <-p.lines:
		return line
	case <-time.After(time.Minute):
		t.Fatal("the command sent nothing")

		return ""
	}
}

func background(t *testing.T, r runner, c *Command) (stop context.CancelFunc, result <-chan Result) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	results := make(chan Result, 1)
	go func() { results <- r.run(ctx, c) }()
	t.Cleanup(cancel)

	return cancel, results
}
