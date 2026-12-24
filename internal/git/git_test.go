package git

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestRunReportsFailure(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	args := []string{"cat-file", "blob", strings.Repeat("1", 40)}

	_, err := find(t, repo.Environ).Run(t.Context(), Command{Dir: repo.Dir, Args: args})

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

func TestRunReturnsOutputWithFailure(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Write("a.txt", "two\n")

	output, err := find(t, repo.Environ).Run(t.Context(), Command{Dir: repo.Dir, Args: []string{"diff", "--exit-code", "--name-only"}})
	if !exitedWith(err, 1) || string(output) != "a.txt\n" {
		t.Errorf("got %q and %v, want the output and exit code 1", output, err)
	}
}

func TestRunShortensStderr(t *testing.T) {
	t.Parallel()

	got := ending(strings.Repeat("x", 5000) + "the reason\n")
	if len(got) > maxStderr+3 || !strings.HasPrefix(got, "...x") || !strings.HasSuffix(got, "the reason") {
		t.Errorf("ending = %q", got)
	}
}

func TestRunStopsGitAndWhatItStarted(t *testing.T) {
	t.Parallel()

	dir := gittest.TempDir(t)
	started, never := filepath.Join(dir, "started"), filepath.Join(dir, "never")

	for _, path := range []string{started, never} {
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// The script keeps the first pipe open for as long as it lives, then waits on
	// one that nobody writes to.
	ssh := script(t, "ssh", "exec 3>'"+started+"'\necho started >&3\nread -r line <'"+never+"'\n")
	git := find(t, append(gittest.Environ(t), "GIT_SSH_COMMAND="+ssh, "GIT_SSH_VARIANT=ssh"))

	reason := errors.New("the test stopped it")
	ctx, cancel := context.WithCancelCause(t.Context())
	result := make(chan error, 1)

	go func() {
		_, err := git.Run(ctx, Command{Dir: dir, Args: []string{"ls-remote", "ssh://host.invalid/x"}, Network: true})
		result <- err
	}()

	pipe, err := os.Open(started) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = pipe.Close() }()

	reader := bufio.NewReader(pipe)
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}

	cancel(reason)

	if err := <-result; !errors.Is(err, reason) {
		t.Errorf("error = %v, want it to wrap the cause", err)
	}

	// The end of the pipe comes only once the script is gone.
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Error(err)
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

	git := find(t, append(repo.Environ, "GIT_TERMINAL_PROMPT=1", "GIT_ASKPASS="+ask, "SSH_ASKPASS="+ask, "DISPLAY=:0"))

	_, err := git.Run(t.Context(), Command{Dir: repo.Dir, Args: []string{"ls-remote", server.URL}, Network: true})
	if !exitedWith(err, 128) {
		t.Errorf("error = %v, want exit code 128", err)
	}

	assertMissing(t, asked, "git asked for a password")
}

func TestRunGivesSSHNoWayToAsk(t *testing.T) {
	t.Parallel()

	seen := filepath.Join(t.TempDir(), "seen")
	ssh := script(t, "ssh", `{
	echo "$SSH_ASKPASS_REQUIRE $SSH_ASKPASS $GIT_TERMINAL_PROMPT $GCM_INTERACTIVE"
	if (: </dev/tty) 2>/dev/null; then echo terminal; else echo no terminal; fi
} >'`+seen+`'
exit 1
`)

	git := find(t, append(gittest.Environ(t), "GIT_SSH_COMMAND="+ssh, "GIT_SSH_VARIANT=ssh", "SSH_ASKPASS=/bin/echo", "GIT_TERMINAL_PROMPT=1"))

	_, err := git.Run(t.Context(), Command{Dir: t.TempDir(), Args: []string{"ls-remote", "ssh://host.invalid/x"}, Network: true})
	if !exitedWith(err, 128) {
		t.Errorf("error = %v, want exit code 128", err)
	}

	got, err := os.ReadFile(seen) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatalf("the developer's ssh command did not run: %v", err)
	}

	if want := "force false 0 never\nno terminal\n"; string(got) != want {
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
	command := Command{Dir: t.TempDir(), Args: []string{"ls-remote", server.URL}}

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

	environ := repo.Environ
	for _, name := range []string{"PAGER", "GIT_PAGER", "EDITOR", "VISUAL", "GIT_EDITOR", "GIT_SEQUENCE_EDITOR"} {
		environ = append(environ, name+"="+program)
	}

	git := find(t, environ)

	pager, err := git.Run(t.Context(), Command{Dir: repo.Dir, Args: []string{"var", "GIT_PAGER"}})
	if err != nil || string(pager) != "cat\n" {
		t.Errorf("pager = %q, %v, want cat", pager, err)
	}

	for _, args := range [][]string{
		{"--paginate", "log"},
		{"-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "--allow-empty"},
		{"-c", "user.name=a", "-c", "user.email=a@example.com", "rebase", "--interactive", "--root"},
	} {
		_, err := git.Run(t.Context(), Command{Dir: repo.Dir, Args: args})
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
			git := find(t, repo.Environ)

			repo.MakeIndexStale("a.txt")
			gittest.AssertUnchanged(t, repo.Dir, func() {
				if _, err := git.Run(t.Context(), Command{Dir: repo.Dir, Args: args}); err != nil {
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

	if _, err := find(t, repo.Environ).Run(t.Context(), Command{Dir: repo.Dir, Args: []string{"status"}}); err != nil {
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
	otherGitDir := filepath.Join(other.Dir, ".git")
	trace := filepath.Join(t.TempDir(), "trace")

	git := find(t, append(
		repo.Environ,
		"GIT_DIR="+otherGitDir,
		"GIT_WORK_TREE="+other.Dir,
		"GIT_COMMON_DIR="+otherGitDir,
		"GIT_INDEX_FILE="+filepath.Join(otherGitDir, "index"),
		"GIT_OBJECT_DIRECTORY="+filepath.Join(otherGitDir, "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+filepath.Join(otherGitDir, "objects"),
		"GIT_NAMESPACE=elsewhere",
		"GIT_CEILING_DIRECTORIES="+repo.Dir,
		"GIT_SHALLOW_FILE="+filepath.Join(otherGitDir, "HEAD"),
		"GIT_PREFIX=elsewhere/",
		"GIT_TRACE="+trace,
	))

	repo.Write("sub/b.txt", "")

	repository, err := git.Discover(t.Context(), filepath.Join(repo.Dir, "sub"))
	if err != nil {
		t.Fatal(err)
	}

	if repository.Root != repo.Dir || repository.GitDir != filepath.Join(repo.Dir, ".git") || repository.CommonDir != repository.GitDir {
		t.Errorf("repository = %+v, want the one in %s", repository, repo.Dir)
	}

	head, err := repository.Head(t.Context())
	if err != nil || head.Commit != commit {
		t.Errorf("head = %+v, %v, want %s", head, err, commit)
	}

	assertMissing(t, trace, "git wrote a trace")

	output, err := git.Run(t.Context(), Command{
		Dir: repo.Dir, Args: []string{"rev-parse", "HEAD"}, Env: []string{"GIT_DIR=" + otherGitDir},
	})
	if err != nil || strings.TrimSpace(string(output)) != otherCommit {
		t.Errorf("with GIT_DIR on the command: %q, %v, want %s", output, err, otherCommit)
	}
}
