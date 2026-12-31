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

	"github.com/AdamAkhlaq/womm/internal/survivors"
)

const standIn = "stand-in"

// lifeline names the environment variable that holds the path of a named pipe.
// Only the test binary keeps it open for writing, and nothing is ever written, so
// a read from it ends when the test binary does, in whatever way that happens.
// Every command that would otherwise run for ever waits on it, because each has a
// session of its own and nothing else would end it.
const lifeline = "LIFELINE"

// forever is a shell command that ends only when it is stopped or the test binary
// is gone. Opening a pipe only for reading waits for a writer, who may already be
// gone, so the pipe is first opened for both.
const forever = `{ exec 3<>"$LIFELINE" 4<"$LIFELINE" 3>&-; read -r _ <&4; }`

// patient is a grace period for a command that is expected to end when asked. It
// is far longer than that takes, and short enough for a broken test to wait for.
const patient = 30 * time.Second

// handedToTests are the open files that the test binary was itself handed, as CI does.
// They are listed before any test runs: later, a file that a test is just opening can
// look like one of them for a moment.
var handedToTests []int

// TestMain lets the test binary act as the commands that the tests run, when its
// first argument is standIn.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == standIn {
		if err := endWithTheTests(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(actAs(os.Args[2], os.Args[3:]))
	}

	handedToTests = inheritedFiles()
	code, err := runTests(m)
	if err != nil {
		fmt.Println(err)
		code = 1
	}
	os.Exit(code)
}

func runTests(m *testing.M) (int, error) {
	dir, err := os.MkdirTemp("", "womm-command-test")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir) //nolint:errcheck // only a pipe is left if it fails

	path := filepath.Join(dir, "lifeline")
	err = syscall.Mkfifo(path, 0o600)
	if err != nil {
		return 0, err
	}
	writer, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // the path was just made
	if err != nil {
		return 0, err
	}
	defer writer.Close() //nolint:errcheck // nothing is written to it
	if err := os.Setenv(lifeline, path); err != nil {
		return 0, err
	}

	return m.Run(), nil
}

// endWithTheTests ends a stand-in when the test binary is gone. A stand-in that
// was given no lifeline must be one that ends by itself.
func endWithTheTests() error {
	path := os.Getenv(lifeline)
	if path == "" {
		return nil
	}
	both, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // the tests chose the path
	if err != nil {
		return err
	}
	defer both.Close()           //nolint:errcheck // nothing is written to it
	reader, err := os.Open(path) //nolint:gosec // the tests chose the path
	if err != nil {
		return err
	}
	go func() {
		// Any answer means that the tests are gone.
		_, _ = reader.Read(make([]byte, 1))
		os.Exit(1)
	}()

	return nil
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
	case "print-alive":
		err = printAlive(args[0])
	case "run-with-files":
		err = runWithFiles(args[0], args[1], args[2])
	case "run-with-few-files":
		err = runWithFewFiles(args[0])
	case "run-as-womm":
		err = runAsWomm(args[0], args[1])
	case "finish-when-asked":
		err = finishWhenAsked(args[0])
	case "run-from-terminal":
		err = runFromTerminal(args[0])
	case "run-with-input":
		err = runAndPrint(args[0], "cat; echo end of input")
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

// printAlive lists the open files too, and says whether Command.Alive is the file at
// the path.
func printAlive(path string) error {
	want, err := os.Stat(path) //nolint:gosec // the test chose the path
	if err != nil {
		return err
	}
	got, err := os.NewFile(83, "alive").Stat()
	fmt.Println(inheritedFiles(), err == nil && os.SameFile(got, want))

	return nil
}

// runWithFiles runs a command without and with the file at the path as Command.Alive.
func runWithFiles(dir, path, text string) error {
	alive, err := os.Open(path) //nolint:gosec // the test chose the path
	if err != nil {
		return err
	}
	defer alive.Close() //nolint:errcheck // it was not written to
	for _, each := range []*os.File{nil, alive} {
		if err := runWith(each, dir, text); err != nil {
			return err
		}
	}

	return nil
}

func runWithFewFiles(dir string) error {
	// The soft limit is what counts, and what the error must name.
	limit := syscall.Rlimit{Cur: 64, Max: 100}
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return err
	}

	return runWithFiles(dir, os.DevNull, "echo ran")
}

func runWith(alive *os.File, dir, text string) error {
	log := filepath.Join(dir, fmt.Sprintf("log-%t", alive != nil))
	result := Run(context.Background(), Command{
		Text: text, Dir: dir, Env: []string{"PATH=/usr/bin:/bin", "GORACE=atexit_sleep_ms=0"}, LogPath: log, Alive: alive,
	})
	output, err := os.ReadFile(log) //nolint:gosec // the test chose the path
	if err != nil {
		return err
	}
	fmt.Printf("%s %v\n%s", result.Outcome, result.Err, output)

	return nil
}

// runAsWomm runs a command as a run of womm does, until the test kills it.
func runAsWomm(dir, text string) error {
	run, err := survivors.Begin(filepath.Join(dir, "runs"))
	if err != nil {
		return err
	}
	result := Run(context.Background(), Command{
		Text: text, Dir: dir, Env: []string{"PATH=/usr/bin:/bin"}, LogPath: filepath.Join(dir, "log"), Alive: run.File(),
	})

	return fmt.Errorf("the command ended before womm was killed: %+v", result)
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

	return runAndPrint(dir, "if (: < /dev/tty) 2> /dev/null; then echo opened; else echo refused; fi")
}

func runAndPrint(dir, text string) error {
	log := filepath.Join(dir, "log")
	result := Run(context.Background(), Command{
		Text:    text,
		Dir:     dir,
		Env:     []string{"PATH=/usr/bin:/bin"},
		LogPath: log,
	})
	output, err := os.ReadFile(log) //nolint:gosec // the test chose the path
	if err != nil {
		return err
	}
	fmt.Printf("passed=%t output=%s", result.Passed(), output)

	return nil
}

// runMany runs in a process of its own, where nothing else opens files or starts
// processes, and fails if the commands it runs leave anything behind.
func runMany(dir string) error {
	run := func(text string) {
		Run(context.Background(), Command{
			Text:    text,
			Dir:     dir,
			Env:     []string{lifeline + "=" + os.Getenv(lifeline)},
			LogPath: filepath.Join(dir, "log"),
			Timeout: time.Hour,
		})
	}
	run("true")
	files, routines := openFiles(), runtime.NumGoroutine()

	for range 3 {
		run("true")
		run("exit 3")
		run(forever + " & true")
		if err := runAndStopNow(dir); err != nil {
			return err
		}
		Run(context.Background(), Command{Text: "true", Dir: dir, LogPath: filepath.Join(dir, "missing", "log")})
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

// runAndStopNow cuts short the grace period of a process that was left behind and
// ignores the request to end.
func runAndStopNow(dir string) error {
	stopNow := make(chan struct{})
	r, group := newWatchedRunner()
	go func() {
		<-group.waiting
		close(stopNow)
	}()
	result := r.run(context.Background(), &Command{
		Text:    "trap '' TERM; " + forever + " & true",
		Dir:     dir,
		Env:     []string{lifeline + "=" + os.Getenv(lifeline)},
		LogPath: filepath.Join(dir, "log"),
		Grace:   patient,
		StopNow: stopNow,
	})
	if !result.Passed() || !group.killed.Load() {
		return fmt.Errorf("result = %+v, killed = %t, want a pass and a kill", result, group.killed.Load())
	}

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

// newCommand returns a command with an environment that holds only a PATH, the
// lifeline, and the setting that stops the race detector from pausing before it
// exits.
func newCommand(t *testing.T, text string) Command {
	t.Helper()
	dir := t.TempDir()

	return Command{
		Text:    text,
		Dir:     dir,
		Env:     []string{"PATH=/usr/bin:/bin", "GORACE=atexit_sleep_ms=0", lifeline + "=" + os.Getenv(lifeline)},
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

// pipe is a named pipe through which a command tells the test how far it is. The
// command must open it with <> and not with >, which would wait for ever for a
// test binary that is gone.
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

// background runs a command while the test goes on. However the test ends, it
// waits for the command to be stopped, so c.Grace must be short.
func background(t *testing.T, r runner, c *Command) (stop context.CancelFunc, result <-chan Result) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	results := make(chan Result, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		results <- r.run(ctx, c)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	return cancel, results
}
