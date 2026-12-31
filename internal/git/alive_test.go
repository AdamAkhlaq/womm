package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/survivors"
)

// With roleVariable set, the test binary acts as womm in a process of its own, or as a
// program that git starts.
const (
	roleVariable = "WOMM_TEST_ROLE"
	// The other variables hold the file that Alive gives, the file that roleReport adds
	// a line to, and the script that a git starts.
	aliveVariable  = "WOMM_TEST_ALIVE"
	reportVariable = "WOMM_TEST_REPORT"
	scriptVariable = "WOMM_TEST_SCRIPT"

	// roleReport says which files it was handed, and whether 83 is the one from Alive.
	roleReport = "report"
	// roleCompare is womm, whose git starts roleReport in every way.
	roleCompare = "compare"
	// roleFewFiles is womm with a low limit on open files.
	roleFewFiles = "few-files"
	// roleFilter and roleNetwork are a run of womm, whose git starts the script as a
	// filter, or in place of ssh.
	roleFilter  = "filter"
	roleNetwork = "network"
)

func act(role string) error {
	switch role {
	case roleReport:
		return report()
	case roleCompare:
		return compare()
	case roleFewFiles:
		return findWithFewFiles()
	default:
		return runScript(role)
	}
}

// handedFiles lists the open files from a number on that this program was handed when it
// started. Go marks every file that it opens itself to be closed in such a handover.
func handedFiles(from int) []int {
	var files []int

	for file := from; file < 1024; file++ {
		flags, _, failure := syscall.Syscall(syscall.SYS_FCNTL, uintptr(file), syscall.F_GETFD, 0)
		if failure == 0 && flags&syscall.FD_CLOEXEC == 0 {
			files = append(files, file)
		}
	}

	return files
}

// handedToTests are the open files from 91 on that the test binary was itself handed, as
// CI does. They are listed before any test runs: later, a file that a test is just
// opening can look like one of them for a moment.
var handedToTests []int

func report() error {
	want, err := os.Stat(os.Getenv(aliveVariable)) //nolint:gosec // The test chose this path.
	if err != nil {
		return err
	}

	got, err := os.NewFile(83, "alive").Stat()
	right := err == nil && os.SameFile(got, want)

	path, err := os.OpenFile(os.Getenv(reportVariable), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600) //nolint:gosec // The test chose this path.
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(path, "%v %t\n", handedFiles(0), right)

	return errors.Join(err, path.Close())
}

// self is this program. Its first argument can be a path from another folder.
func self() string {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}

	return path
}

// reporting are two commands that start roleReport. The second one fails, because that
// gives no answer as ssh does.
func reporting() (local, network *Command) {
	local = &Command{Args: []string{"-c", "alias.report=!'" + self() + "'", "report"}}
	network = &Command{Args: []string{"ls-remote", "ssh://host.invalid/x"}, Network: true}

	return local, network
}

func reportingEnvironment(environ []string, alive, path string) []string {
	return append(environ,
		"GIT_SSH_COMMAND='"+self()+"'", "GIT_SSH_VARIANT=ssh",
		roleVariable+"="+roleReport, aliveVariable+"="+alive, reportVariable+"="+path)
}

func compare() error {
	alive, err := os.Open(os.Getenv(aliveVariable)) //nolint:gosec // The test chose this path.
	if err != nil {
		return err
	}
	defer alive.Close() //nolint:errcheck // It was not written to.

	var known *os.File

	environ := reportingEnvironment(os.Environ(), alive.Name(), os.Getenv(reportVariable))
	local, network := reporting()

	for _, options := range [][]Option{nil, {Alive(func() *os.File { return known })}} {
		git, err := Find(context.Background(), environ, options...)
		if err != nil {
			return err
		}

		for _, known = range []*os.File{nil, alive} {
			if _, err := git.Run(context.Background(), local); err != nil {
				return err
			}

			if _, err := git.Run(context.Background(), network); !exitedWith(err, 128) {
				return fmt.Errorf("a remote that does not answer gives the error %w", err)
			}
		}
	}

	return nil
}

func findWithFewFiles() error {
	limit := syscall.Rlimit{Cur: 64, Max: 64}
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return err
	}

	_, without := Find(context.Background(), os.Environ())
	_, with := Find(context.Background(), os.Environ(), Alive(func() *os.File { return nil }))
	fmt.Printf("%v\n%v", without, with)

	return nil
}

// runScript is a run of womm in the current folder, which the test kills.
func runScript(role string) error {
	folder, err := os.Getwd()
	if err != nil {
		return err
	}

	run, err := survivors.Begin(filepath.Join(folder, "runs"))
	if err != nil {
		return err
	}

	program := os.Getenv(scriptVariable)

	git, err := Find(context.Background(), append(os.Environ(), "GIT_SSH_COMMAND="+program, "GIT_SSH_VARIANT=ssh"), Alive(run.File))
	if err != nil {
		return err
	}

	command := &Command{Dir: filepath.Join(folder, "project"), Args: []string{"add", "file"}}
	if role == roleFilter {
		command.Env = []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=filter.wait.clean", "GIT_CONFIG_VALUE_0=" + program}
	} else {
		command = &Command{Args: []string{"ls-remote", "ssh://host.invalid/x"}, Network: true}
	}

	_, err = git.Run(context.Background(), command)

	return fmt.Errorf("git ended before womm was killed: %w", err)
}

// inRole returns this program in a role, in a process of its own.
func inRole(t *testing.T, role string, variables ...string) *exec.Cmd {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), self()) //nolint:gosec // It is this test binary.
	cmd.Env = append(append(gittest.Environ(t), roleVariable+"="+role), variables...)

	return cmd
}

// A process of its own is handed files here as womm could be: two of them below and
// above the number of the file from Alive, and one at that number, as from another run.
func TestAliveIsTheOnlyFileAdded(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	alive, reported := filepath.Join(folder, "alive"), filepath.Join(folder, "reported")

	if err := os.WriteFile(alive, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	handed, err := os.Open(folder) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatal(err)
	}
	defer handed.Close() //nolint:errcheck // It was not written to.

	womm := inRole(t, roleCompare, aliveVariable+"="+alive, reportVariable+"="+reported)
	womm.ExtraFiles = make([]*os.File, 90-firstExtra+1)

	for _, number := range []int{5, 83, 90} {
		womm.ExtraFiles[number-firstExtra] = handed
	}

	output, err := womm.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}

	got, err := os.ReadFile(reported) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatal(err)
	}

	all := func(files ...int) string { return fmt.Sprint(append(files, handedToTests...)) }
	want := strings.Join([]string{
		// Without the option, which changes nothing: a command and one with Network, twice.
		all(0, 1, 2, 5, 83, 90) + " false", all(0, 1, 2, 5, 83, 90) + " false",
		all(0, 1, 2, 5, 83, 90) + " false", all(0, 1, 2, 5, 83, 90) + " false",
		// With it, before the file is known.
		all(0, 1, 2, 90) + " false", all(0, 1, 2, 90) + " false",
		// With the file, which only the first one gets.
		all(0, 1, 2, 83, 90) + " true", all(0, 1, 2, 90) + " false",
	}, "\n") + "\n"
	if string(got) != want {
		t.Errorf("what git started has the files\n%swant\n%s", got, want)
	}
}

func TestAliveHoldsForEverythingFromOneGit(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	reported := filepath.Join(t.TempDir(), "reported")

	alive, err := os.Create(filepath.Join(t.TempDir(), "alive"))
	if err != nil {
		t.Fatal(err)
	}
	defer alive.Close() //nolint:errcheck // Nothing is written to it.

	git, err := Find(t.Context(), reportingEnvironment(repo.Environ(), alive.Name(), reported), Alive(func() *os.File { return alive }))
	if err != nil {
		t.Fatal(err)
	}

	repository, err := git.Discover(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	local, _ := reporting()

	for name, one := range map[string]*Repository{"discovered": repository, "bare": git.Bare(repository.GitDir)} {
		if _, err := one.Run(t.Context(), local); err != nil {
			t.Fatal(err)
		}

		if got, err := os.ReadFile(reported); err != nil || !strings.HasSuffix(string(got), " true\n") { //nolint:gosec // The test made this path.
			t.Errorf("%s: what git started says %q, %v, want it to have the file", name, got, err)
		}

		if err := os.Truncate(reported, 0); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClosedAliveStartsNothing(t *testing.T) {
	t.Parallel()

	alive, err := os.Create(filepath.Join(t.TempDir(), "alive"))
	if err != nil {
		t.Fatal(err)
	}

	git, err := Find(t.Context(), gittest.Environ(t), Alive(func() *os.File { return alive }))
	if err != nil {
		t.Fatal(err)
	}

	closeFile(t, alive)

	output, err := git.Run(t.Context(), &Command{Args: []string{"version"}})

	const want = "git version: git could not be given its files, because the one that shows whether git still runs was closed before. This is a fault in womm"
	if len(output) != 0 || err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("output = %q, error = %v, want no output and %q", output, err, want)
	}
}

func TestAliveWithALowFileLimit(t *testing.T) {
	t.Parallel()

	output, err := inRole(t, roleFewFiles).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}

	const want = "<nil>\ngit version: git could not be given its files, because at most 64 files may be open at once. Raise the limit to at least 256, such as with `ulimit -n 256`, and run womm again: "
	if !strings.HasPrefix(string(output), want) || strings.Contains(string(output), "the folder exists") {
		t.Errorf("without and with the option: %s\nwant %s", output, want)
	}
}

func TestNextRunFindsTheGitOfAKilledOne(t *testing.T) {
	t.Parallel()

	for role, found := range map[string]bool{roleFilter: true, roleNetwork: false} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			folder := filepath.Dir(repo.Dir())
			runs := filepath.Join(folder, "runs")

			if filepath.Base(repo.Dir()) != "project" {
				t.Fatalf("the project is %q, and the stand-in for womm looks for it as project", repo.Dir())
			}

			repo.Write(".gitattributes", "file filter=wait\n")
			repo.Write("file", "content\n")

			release, releaseWriter := fifo(t, "release")
			started, startedWriter, reader := scriptOutput(t, "started")
			program := script(t, "waits", "exec 4<'"+release+"' 3>'"+started+"'\necho started >&3\nread -r line <&4\necho released >&3\n")

			womm := inRole(t, role, scriptVariable+"="+program)
			womm.Dir = folder
			womm.Stdout, womm.Stderr = os.Stdout, os.Stderr

			if err := womm.Start(); err != nil {
				t.Fatal(err)
			}

			lines := bufio.NewReader(reader)
			if line, err := lines.ReadString('\n'); err != nil {
				t.Fatalf("%q, %v", line, err)
			}

			if err := womm.Process.Kill(); err != nil {
				t.Fatal(err)
			}

			_ = womm.Wait()

			run, err := survivors.Begin(runs)
			running, ok := errors.AsType[*survivors.StillRunningError](err)

			switch {
			case !found && err == nil:
				err = run.End()
				if err != nil {
					t.Error(err)
				}
			case !found || !ok:
				t.Errorf("the next run gets the error %v, and what git started should be found: %t", err, found)
			case (len(running.Processes) >= 2) != (runtime.GOOS == "linux"):
				t.Errorf("the processes are %v, want git and what it started on Linux", running.Processes)
			}

			closeFile(t, startedWriter)
			closeFile(t, releaseWriter)

			// It answers, so it ran all along, and the end comes when it is gone.
			if rest, err := io.ReadAll(lines); err != nil || string(rest) != "released\n" {
				t.Errorf("what git started said %q, %v", rest, err)
			}

			// Git itself goes on for a moment, and writes in the project.
			if ok {
				waitUntilFree(t, running.Files[0])
			}
		})
	}
}

// waitUntilFree returns when nothing has the lock any more.
func waitUntilFree(t *testing.T, path string) {
	t.Helper()

	file, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close() //nolint:errcheck // Nothing is written to it.

	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
	for errors.Is(err, syscall.EINTR) {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
	}

	if err != nil {
		t.Fatal(err)
	}
}
