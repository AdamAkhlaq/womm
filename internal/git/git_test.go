package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestRunReportsFailure(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	args := []string{"cat-file", "blob", strings.Repeat("1", 40)}

	_, err := find(t, repo.Environ()).Run(t.Context(), &Command{Dir: repo.Dir(), Args: args})

	failure, ok := errors.AsType[*CommandError](err)
	if !ok {
		t.Fatalf("error = %v, want a CommandError", err)
	}

	if !slices.Equal(failure.Args, args) || failure.ExitCode != 128 || failure.Stderr == "" {
		t.Errorf("failure = %+v", failure)
	}

	for _, want := range []string{"git cat-file blob 1111", "exit code 128", failure.Stderr} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
}

// Without the folder the error is misleading: the system names only git, as the
// file that does not exist.
func TestRunNamesFolderWhereGitDoesNotStart(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")

	_, err := find(t, gittest.Environ(t)).Run(t.Context(), &Command{Dir: missing, Args: []string{"version"}})
	if want := fmt.Sprintf("could not run git version in %q: ", missing); !errors.Is(err, fs.ErrNotExist) || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %v, want it to start with %s", err, want)
	}

	// Without a folder git starts in the current one.
	gone := find(t, gittest.Environ(t))
	gone.path = missing

	_, err = gone.Run(t.Context(), &Command{Args: []string{"version"}})
	if want := `could not run git version in ".": `; !errors.Is(err, fs.ErrNotExist) || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %v, want it to start with %s", err, want)
	}
}

func TestRunReturnsOutputWithFailure(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Write("a.txt", "two\n")

	output, err := find(t, repo.Environ()).Run(t.Context(), &Command{Dir: repo.Dir(), Args: []string{"diff", "--exit-code", "--name-only"}})
	if !exitedWith(err, 1) || string(output) != "a.txt\n" {
		t.Errorf("got %q and %v, want the output and exit code 1", output, err)
	}
}

func TestRunShortensStderr(t *testing.T) {
	t.Parallel()

	got := ending([]byte(strings.Repeat("x", 5000) + "the reason\n"))
	if len(got) > maxStderr+3 || !strings.HasPrefix(got, "...x") || !strings.HasSuffix(got, "the reason") {
		t.Errorf("ending = %q", got)
	}
}

func TestRunReadsStdin(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	git := find(t, repo.Environ())
	command := &Command{Dir: repo.Dir(), Args: []string{"cat-file", "--batch-check=%(objecttype)"}, Stdin: []byte(commit + "\nHEAD^{tree}\n")}

	if output, err := runOrStop(t, git, command); err != nil || string(output) != "commit\ntree\n" {
		t.Errorf("output = %q, %v, want a commit and a tree", output, err)
	}

	command.Stdin = nil

	if output, err := runOrStop(t, git, command); err != nil || len(output) != 0 {
		t.Errorf("without input: output = %q, %v, want nothing", output, err)
	}

	// Git exits without reading any of this, which is more than a pipe holds.
	command = &Command{Dir: repo.Dir(), Args: []string{"rev-parse", "HEAD"}, Stdin: make([]byte, 4<<20)}

	if output, err := runOrStop(t, git, command); err != nil || withoutLineEnd(output) != commit {
		t.Errorf("with unread input: output = %q, %v, want %s", output, err, commit)
	}
}

// fifo makes a named pipe and opens it for writing. A script that reads from it
// waits until the test closes that end, or until the test's process is gone,
// however it ends. So no script outlives the tests, even when they time out.
func fifo(t *testing.T, name string) (path string, writer *os.File) {
	t.Helper()

	path = filepath.Join(gittest.TempDir(t), name)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	// Opening for writing alone would wait for a reader.
	writer, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = writer.Close() })

	return path, writer
}

// scriptOutput is fifo for a script that writes. The reader reaches the end once
// the test has closed the writer and every process that holds the pipe is gone.
func scriptOutput(t *testing.T, name string) (path string, writer, reader *os.File) {
	t.Helper()

	path, writer = fifo(t, name)

	reader, err := os.Open(path) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = reader.Close() })

	return path, writer, reader
}

func closeFile(t *testing.T, file *os.File) {
	t.Helper()

	if err := file.Close(); err != nil {
		t.Error(err)
	}
}

func TestRunStopsGitAndWhatItStarted(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		trap  string
		delay time.Duration
	}{
		// A delay this long never ends within the test, so only the request to
		// terminate can have worked.
		"stops when asked":    {"", time.Hour},
		"ignores the request": {"trap '' TERM\n", 50 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			release, releaseWriter := fifo(t, "release")
			started, startedWriter, reader := scriptOutput(t, "started")
			marker := filepath.Join(t.TempDir(), "marker")

			// The script holds the second pipe open for as long as it lives, and
			// nothing releases it from the first unless womm does not stop it.
			ssh := script(t, "ssh", test.trap+"exec 4<'"+release+"' 3>'"+started+"'\necho started >&3\nread -r line <&4\necho written >'"+marker+"'\n")
			git := find(t, append(gittest.Environ(t), "GIT_SSH_COMMAND="+ssh, "GIT_SSH_VARIANT=ssh"))
			git.stopDelay = test.delay

			reason := errors.New("the test stopped it")
			ctx, cancel := context.WithCancelCause(t.Context())
			done := make(chan struct{})
			dir := t.TempDir()

			var runErr error

			go func() {
				defer close(done)

				_, runErr = git.Run(ctx, &Command{Dir: dir, Args: []string{"ls-remote", "ssh://user:secret@host.invalid/x"}, Network: true})
			}()

			lines := bufio.NewReader(reader)
			if _, err := lines.ReadString('\n'); err != nil {
				t.Fatal(err)
			}

			closeFile(t, startedWriter)
			cancel(reason)

			waitOrLetGo(done, func() { _ = releaseWriter.Close() })

			if !errors.Is(runErr, reason) || strings.Contains(runErr.Error(), "secret") {
				t.Errorf("error = %v, want it to wrap the cause and hold no password", runErr)
			}

			// The end of the pipe comes only once the script is gone.
			if _, err := io.Copy(io.Discard, lines); err != nil {
				t.Error(err)
			}

			assertMissing(t, marker, "the script was let go")
		})
	}
}

// background returns the start of a script that leaves a process behind, and a
// function that lets that process go and reports if it was not there any more.
func background(t *testing.T) (start string, letGo func()) {
	t.Helper()

	release, releaseWriter := fifo(t, "release")
	answer, answerWriter, reader := scriptOutput(t, "answer")

	// Both pipes are open before the process starts, so it cannot get stuck on
	// opening one after the test has gone.
	start = "exec 3<&0 4<'" + release + "' 5>'" + answer + "'; (read -r line <&4; echo released >&5) & exec 4<&- 5>&-; "

	return start, func() {
		t.Helper()
		closeFile(t, answerWriter)
		closeFile(t, releaseWriter)

		if got, err := io.ReadAll(reader); err != nil || string(got) != "released\n" {
			t.Errorf("the background process answered %q, %v, so it did not outlive git", got, err)
		}
	}
}

func TestRunDoesNotWaitForBackgroundProcess(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	start, letGo := background(t)

	// Like a connection that ssh keeps open for later: it holds standard error
	// until the test lets it go.
	ssh := script(t, "ssh", start+"\nfor last; do :; done\neval \"git ${last#git-}\"\n")
	git := find(t, append(repo.Environ(), "GIT_SSH_COMMAND="+ssh, "GIT_SSH_VARIANT=ssh"))
	git.stopDelay = time.Hour

	output, err := git.Run(t.Context(), &Command{
		Dir: repo.Dir(), Args: []string{"ls-remote", "ssh://host.invalid" + repo.Dir(), "HEAD"}, Network: true,
	})
	if err != nil || string(output) != commit+"\tHEAD\n" {
		t.Errorf("output = %q, %v, want %s", output, err, commit)
	}

	letGo()
}

func TestRunSucceedsWhenBackgroundProcessKeepsStdin(t *testing.T) {
	t.Parallel()

	start, letGo := background(t)
	git := find(t, gittest.Environ(t))
	git.stopDelay = time.Hour

	// The input is more than a pipe holds, so womm is still writing it when git
	// exits. With Network the process is not stopped.
	output, err := git.Run(t.Context(), &Command{
		Dir: t.TempDir(), Args: []string{"-c", "alias.leave=!" + start + "echo left", "leave"}, Stdin: make([]byte, 4<<20), Network: true,
	})
	if err != nil || string(output) != "left\n" {
		t.Errorf("output = %q, %v, want success", output, err)
	}

	letGo()
}

// The reading stops before anything is written, so only the last read, once git
// has exited, can return it.
func TestFinishReadsWhatIsStillInPipe(t *testing.T) {
	t.Parallel()

	captured, err := newOutput()
	if err != nil {
		t.Fatal(err)
	}

	held, err := syscall.Dup(int(captured.writer.Fd()))
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = syscall.Close(held) }()

	if err := captured.reader.SetReadDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}

	captured.start()
	<-captured.done

	const want = "written last"
	if _, err := syscall.Write(held, []byte(want)); err != nil {
		t.Fatal(err)
	}

	if got, err := captured.finish(); err != nil || string(got) != want {
		t.Errorf("got %q and %v, want %q", got, err, want)
	}
}

func TestOutputIsWholeWhenPipeStaysOpen(t *testing.T) {
	t.Parallel()

	captured, err := newOutput()
	if err != nil {
		t.Fatal(err)
	}

	held, err := syscall.Dup(int(captured.writer.Fd()))
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = syscall.Close(held) }()

	captured.start()

	// Large enough that some of it is still in the pipe when finish is called.
	want := bytes.Repeat([]byte("0123456789abcdef"), 1<<16)
	for rest := want; len(rest) > 0; {
		count, err := syscall.Write(held, rest)
		if err != nil && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			t.Fatal(err)
		}

		rest = rest[max(count, 0):]
	}

	if got, err := captured.finish(); err != nil || !bytes.Equal(got, want) {
		t.Errorf("got %d bytes and %v, want %d", len(got), err, len(want))
	}
}

func TestFinishKeepsNoMoreThanTheLimit(t *testing.T) {
	t.Parallel()

	captured, err := newOutput()
	if err != nil {
		t.Fatal(err)
	}

	held, err := syscall.Dup(int(captured.writer.Fd()))
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = syscall.Close(held) }()

	reads := 0
	captured.limit = 5
	captured.read = func(_ int, into []byte) (int, error) {
		reads++
		if reads > 3 {
			return 0, syscall.EAGAIN
		}

		return copy(into, "abc"), nil
	}

	captured.start()

	if got, err := captured.finish(); err != nil || string(got) != "abcab" {
		t.Errorf("got %q and %v, want the first 5 bytes", got, err)
	}
}

// A background process can write as fast as womm reads. This one always does.
func TestFinishStopsReadingPipeThatIsFilledAgain(t *testing.T) {
	t.Parallel()

	captured, err := newOutput()
	if err != nil {
		t.Fatal(err)
	}

	held, err := syscall.Dup(int(captured.writer.Fd()))
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = syscall.Close(held) }()

	reads := 0
	captured.read = func(_ int, into []byte) (int, error) {
		reads++
		if reads > 1000 {
			return 0, syscall.EAGAIN // Only a broken test comes here.
		}

		return len(into), nil
	}

	captured.start()

	got, err := captured.finish()
	if err != nil || len(got) < maxPipe || len(got) >= 2*maxPipe {
		t.Errorf("got %d bytes after %d reads and %v, want what one pipe can hold", len(got), reads, err)
	}
}

func TestErrorsHoldNoCredentials(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	host := strings.TrimPrefix(server.URL, "http://")

	for name, user := range map[string]string{ //nolint:gosec // The credentials are made up.
		"token as the name":     "ghp_SECRET",
		"name and password":     "name:ghp_SECRET",
		"password holding an @": "name:p@ghp_SECRET",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			address := "http://" + user + "@" + host + "/o/p.git"
			repo := gittest.New(t)
			repo.Git("config", "remote.origin.url", address)

			for _, remote := range []string{"origin", address} {
				_, err := discover(t, repo).Run(t.Context(), &Command{Args: []string{"ls-remote", remote}, Network: true})

				failure, ok := errors.AsType[*CommandError](err)
				if !ok {
					t.Fatalf("error = %v, want a CommandError", err)
				}

				if all := fmt.Sprintf("%v %+v", err, *failure); strings.Contains(all, "SECRET") || !strings.Contains(all, host) {
					t.Errorf("error = %s, want the address without the credentials", all)
				}
			}

			_, err := find(t, repo.Environ()).Run(t.Context(), &Command{Dir: filepath.Join(repo.Dir(), "missing"), Args: []string{"ls-remote", address}})
			if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), host) {
				t.Errorf("error = %v, want the address without the credentials", err)
			}
		})
	}
}

func TestWithoutCredentials(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{ //nolint:gosec // The credentials are made up.
		"https://token@host/a and ssh://me:pass@host:22/b": "https://host/a and ssh://host:22/b",
		"url.https://a:b@host/.insteadOf=gh:":              "url.https://host/.insteadOf=gh:",
		"'http::http://a:b c@host'":                        "'http::http://host'",
		"https://host/@scope/x":                            "https://host/@scope/x",
		"git@github.com:o/p.git":                           "git@github.com:o/p.git",
		"HEAD@{1}":                                         "HEAD@{1}",
	} {
		if got := withoutCredentials(text); got != want {
			t.Errorf("withoutCredentials(%q) = %q, want %q", text, got, want)
		}
	}

	// Cutting first would leave the password without the start of its address.
	long := "http://me:SECRET@host/" + strings.Repeat("x", maxStderr-10)
	if got := ending([]byte(long)); strings.Contains(got, "SECRET") {
		t.Errorf("ending = %q", got)
	}
}

func TestRunNeverAsksForPassword(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	asked := filepath.Join(t.TempDir(), "asked")
	ask := script(t, "ask", "echo \"$1\" >>'"+asked+"'\necho secret\n")

	repo := gittest.New(t)
	repo.Git("config", "core.askPass", ask)

	git := find(t, append(repo.Environ(), "GIT_TERMINAL_PROMPT=1", "GIT_ASKPASS="+ask, "SSH_ASKPASS="+ask, "DISPLAY=:0"))

	_, err := git.Run(t.Context(), &Command{Dir: repo.Dir(), Args: []string{"ls-remote", server.URL}, Network: true})
	if !exitedWith(err, 128) {
		t.Errorf("error = %v, want exit code 128", err)
	}

	assertMissing(t, asked, "git asked for a password")
}

// As the credential helper of the GitHub CLI does.
func TestCredentialHelperAnswersWithTokens(t *testing.T) {
	t.Parallel()

	password := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, given, ok := r.BasicAuth(); ok {
			select {
			case password <- given:
			default:
			}
		}

		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	repo := gittest.New(t)
	repo.Git("config", "credential.helper", `!echo username=me; echo "password=$GH_TOKEN-$GITHUB_TOKEN-$WOMM_GITHUB_TOKEN"; :`)

	git := find(t, append(repo.Environ(), "GH_TOKEN=one", "GITHUB_TOKEN=two", "WOMM_GITHUB_TOKEN=three", "no_proxy=*"))

	_, err := git.Run(t.Context(), &Command{Dir: repo.Dir(), Args: []string{"ls-remote", server.URL}, Network: true})
	if !exitedWith(err, 128) {
		t.Errorf("error = %v, want exit code 128", err)
	}

	select {
	case got := <-password:
		if got != "one-two-" {
			t.Errorf("the helper answered %q", got)
		}
	default:
		t.Error("the server got no password")
	}
}

const sessionFileVariable = "WOMM_TEST_SESSION_FILE"

// TestMain lets the test binary stand in for ssh and say which session it is in, or
// take a role in the tests of Alive.
func TestMain(m *testing.M) {
	if role := os.Getenv(roleVariable); role != "" {
		if err := act(role); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}

		os.Exit(0)
	}

	path := os.Getenv(sessionFileVariable)
	if path == "" {
		handedToTests = handedFiles(91)

		os.Exit(m.Run())
	}

	session, err := sessionID()
	if err == nil {
		err = os.WriteFile(path, []byte(strconv.Itoa(session)), 0o600) //nolint:gosec // The test chose this path.
	}

	if err != nil {
		panic(err)
	}

	os.Exit(1)
}

func sessionID() (int, error) {
	id, _, failure := syscall.RawSyscall(syscall.SYS_GETSID, 0, 0, 0)
	if failure != 0 {
		return 0, failure
	}

	return int(id), nil
}

// A process can open a terminal only if its session has one, and a session that
// was just made has none.
func TestRunGivesGitItsOwnSession(t *testing.T) {
	t.Parallel()

	own, err := sessionID()
	if err != nil {
		t.Fatal(err)
	}

	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "session")
	git := find(t, append(gittest.Environ(t), "GIT_SSH_COMMAND='"+program+"'", "GIT_SSH_VARIANT=ssh", sessionFileVariable+"="+path))

	_, err = git.Run(t.Context(), &Command{Dir: t.TempDir(), Args: []string{"ls-remote", "ssh://host.invalid/x"}, Network: true})
	if !exitedWith(err, 128) {
		t.Errorf("error = %v, want exit code 128", err)
	}

	got, err := os.ReadFile(path) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatal(err)
	}

	if string(got) == strconv.Itoa(own) {
		t.Errorf("git ran in session %s, which is the test's own", got)
	}
}

func TestRunGivesSSHNoWayToAsk(t *testing.T) {
	t.Parallel()

	seen := filepath.Join(t.TempDir(), "seen")
	ssh := script(t, "ssh", `{
	echo "$SSH_ASKPASS_REQUIRE $SSH_ASKPASS $GIT_TERMINAL_PROMPT $GCM_INTERACTIVE $LC_ALL"
} >'`+seen+`'
exit 1
`)

	git := find(t, append(gittest.Environ(t), "GIT_SSH_COMMAND="+ssh, "GIT_SSH_VARIANT=ssh", "SSH_ASKPASS=/bin/echo", "GIT_TERMINAL_PROMPT=1", "LC_ALL=POSIX"))

	_, err := git.Run(t.Context(), &Command{Dir: t.TempDir(), Args: []string{"ls-remote", "ssh://host.invalid/x"}, Network: true})
	if !exitedWith(err, 128) {
		t.Errorf("error = %v, want exit code 128", err)
	}

	got, err := os.ReadFile(seen) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatalf("the developer's ssh command did not run: %v", err)
	}

	if want := "force false 0 never C\n"; string(got) != want {
		t.Errorf("ssh saw %q, want %q", got, want)
	}
}

func TestRunContactsRemoteOnlyWhenAllowed(t *testing.T) {
	t.Parallel()

	var requests atomic.Int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	git := find(t, append(gittest.Environ(t), "GIT_ALLOW_PROTOCOL=http"))
	command := &Command{Dir: t.TempDir(), Args: []string{"ls-remote", server.URL}}

	if _, err := git.Run(t.Context(), command); !exitedWith(err, 128) || requests.Load() != 0 {
		t.Errorf("without Network: error = %v after %d requests, want exit code 128 after none", err, requests.Load())
	}

	command.Network = true

	if _, err := git.Run(t.Context(), command); !exitedWith(err, 128) || requests.Load() == 0 {
		t.Errorf("with Network: error = %v after %d requests, want exit code 128 after at least one", err, requests.Load())
	}
}

func TestRunOpensNoPagerOrEditor(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)

	opened := filepath.Join(t.TempDir(), "opened")
	program := script(t, "program", "echo opened >'"+opened+"'\n")

	for _, name := range []string{"core.pager", "core.editor", "sequence.editor"} {
		repo.Git("config", name, program)
	}

	environ := repo.Environ()
	for _, name := range []string{"PAGER", "GIT_PAGER", "EDITOR", "VISUAL", "GIT_EDITOR", "GIT_SEQUENCE_EDITOR"} {
		environ = append(environ, name+"="+program)
	}

	git := find(t, environ)

	pager, err := git.Run(t.Context(), &Command{Dir: repo.Dir(), Args: []string{"var", "GIT_PAGER"}})
	if err != nil || string(pager) != "cat\n" {
		t.Errorf("pager = %q, %v, want cat", pager, err)
	}

	for _, args := range [][]string{
		{"--paginate", "log"},
		{"-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "--allow-empty"},
		{"-c", "user.name=a", "-c", "user.email=a@example.com", "rebase", "--interactive", "--root"},
	} {
		_, err := git.Run(t.Context(), &Command{Dir: repo.Dir(), Args: args})
		if wantFailure := args[0] == "-c"; (err != nil) != wantFailure {
			t.Errorf("git %q: error = %v", args, err)
		}
	}

	assertMissing(t, opened, "git opened the pager or the editor")
}

func TestRunLeavesStaleIndexAlone(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"status", "--porcelain", "-z"},
		{"diff", "--name-only", "-z"},
		{"diff-index", "--name-only", "-z", "HEAD"},
		{"ls-files", "--modified", "-z"},
	} {
		t.Run(args[0], func(t *testing.T) {
			t.Parallel()

			repo, _ := committed(t)
			git := find(t, repo.Environ())

			repo.MakeIndexStale("a.txt")
			gittest.AssertUnchanged(t, repo.Dir(), func() {
				if _, err := git.Run(t.Context(), &Command{Dir: repo.Dir(), Args: args}); err != nil {
					t.Error(err)
				}
			})
		})
	}
}

func TestRunStartsNoFileSystemMonitor(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)

	started := filepath.Join(t.TempDir(), "started")
	repo.Git("config", "core.fsmonitor", script(t, "monitor", "echo started >'"+started+"'\n"))

	if _, err := find(t, repo.Environ()).Run(t.Context(), &Command{Dir: repo.Dir(), Args: []string{"status"}}); err != nil {
		t.Error(err)
	}

	assertMissing(t, started, "git asked the file system monitor")
}

func TestInheritedVariables(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	other := gittest.New(t)
	other.Write("other.txt", "other\n")
	otherCommit := other.Commit("other")
	otherGitDir := filepath.Join(other.Dir(), ".git")
	trace := filepath.Join(t.TempDir(), "trace")

	git := find(t, append(
		repo.Environ(),
		"GIT_DIR="+otherGitDir,
		"GIT_WORK_TREE="+other.Dir(),
		"GIT_COMMON_DIR="+otherGitDir,
		"GIT_INDEX_FILE="+filepath.Join(otherGitDir, "index"),
		"GIT_OBJECT_DIRECTORY="+filepath.Join(otherGitDir, "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+filepath.Join(otherGitDir, "objects"),
		"GIT_NAMESPACE=elsewhere",
		"GIT_CEILING_DIRECTORIES="+repo.Dir(),
		"GIT_SHALLOW_FILE="+filepath.Join(otherGitDir, "HEAD"),
		"GIT_PREFIX=elsewhere/",
		"GIT_TRACE="+trace,
	))

	repo.Write("sub/b.txt", "")

	repository, err := git.Discover(t.Context(), filepath.Join(repo.Dir(), "sub"))
	if err != nil {
		t.Fatal(err)
	}

	if repository.Root != repo.Dir() || repository.GitDir != filepath.Join(repo.Dir(), ".git") || repository.CommonDir != repository.GitDir {
		t.Errorf("repository = %+v, want the one in %s", repository, repo.Dir())
	}

	head, err := repository.Head(t.Context())
	if err != nil || head.Commit != commit {
		t.Errorf("head = %+v, %v, want %s", head, err, commit)
	}

	assertMissing(t, trace, "git wrote a trace")

	output, err := git.Run(t.Context(), &Command{
		Dir: repo.Dir(), Args: []string{"rev-parse", "HEAD"}, Env: []string{"GIT_DIR=" + otherGitDir},
	})
	if err != nil || strings.TrimSpace(string(output)) != otherCommit {
		t.Errorf("with GIT_DIR on the command: %q, %v, want %s", output, err, otherCommit)
	}
}
