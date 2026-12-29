package snapshot

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// opening is a project and womm's storage for it, as one run sees them.
type opening struct {
	git          *git.Git
	storage      *storage.Storage
	project      *git.Repository
	cacheDir     string
	folder       string
	snapshots    string
	beforeRename func()
}

func prepare(ctx context.Context, environ []string, cacheDir, folder string, options ...git.Option) (*opening, error) {
	found, err := git.Find(ctx, environ, options...)
	if err != nil {
		return nil, err
	}

	project, err := found.Discover(ctx, folder)
	if err != nil {
		return nil, err
	}

	place, err := storage.Open(cacheDir, project)
	if err != nil {
		return nil, err
	}

	path, err := place.SnapshotsPath()

	return &opening{
		git: found, storage: place, project: project, cacheDir: cacheDir, folder: folder, snapshots: path, beforeRename: func() {},
	}, err
}

func prepared(t *testing.T, repo *gittest.Repo, cacheDir string, environ ...string) *opening {
	t.Helper()

	run, err := prepare(t.Context(), append(repo.Environ(), environ...), cacheDir, repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	return run
}

func (o *opening) open(ctx context.Context) (*Store, error) {
	return open(ctx, o.git, o.storage, o.project, o.beforeRename)
}

func (o *opening) opened(t *testing.T) *Store {
	t.Helper()

	store, err := Open(t.Context(), o.git, o.storage, o.project)
	if err != nil {
		t.Fatal(err)
	}

	return store
}

// opened returns the store of a repository in a cache folder of its own.
func opened(t *testing.T, repo *gittest.Repo) *Store {
	t.Helper()

	return prepared(t, repo, t.TempDir()).opened(t)
}

// template is a repository that is made once and copied for each test that wants
// one like it. Most of the time that these tests take goes into starting git,
// and a copy starts none.
type template struct {
	make   func(repo *gittest.Repo)
	once   sync.Once
	dir    string
	commit string
}

// templates is the folder of all templates. TestMain makes and removes it.
var templates string

func (m *template) copy(t *testing.T) (repo *gittest.Repo, commit string) {
	t.Helper()

	m.once.Do(func() {
		dir, err := os.MkdirTemp(templates, "*") //nolint:usetesting // It outlives the test that makes it.
		if err != nil {
			t.Fatal(err)
		}

		original := gittest.NewIn(t, dir)
		m.make(original)
		m.commit = original.Git("rev-parse", "HEAD")
		m.dir = dir
	})

	if m.dir == "" {
		t.Fatal("the repository to copy could not be made, as another test says")
	}

	dir := filepath.Join(gittest.TempDir(t), "project")
	if err := os.CopyFS(dir, os.DirFS(m.dir)); err != nil {
		t.Fatal(err)
	}

	return gittest.Open(t, dir), m.commit
}

func firstCommit(repo *gittest.Repo) {
	repo.Write("womm.yml", "version: 1\n")
	repo.Write("src/deep/a.txt", "one\n")
	repo.Commit("first")
}

var oneCommit = &template{make: firstCommit}

func committed(t *testing.T, initArgs ...string) (repo *gittest.Repo, commit string) {
	t.Helper()

	if len(initArgs) == 0 {
		return oneCommit.copy(t)
	}

	repo = gittest.New(t, initArgs...)
	firstCommit(repo)

	commit = repo.Git("rev-parse", "HEAD")

	return repo, commit
}

func assertExact(t *testing.T, store *Store, repo *gittest.Repo, commit string) {
	t.Helper()

	got, err := store.Exact(t.Context(), commit)
	if want := (Snapshot{Kind: Exact, Commit: commit, Tree: repo.Git("rev-parse", commit+"^{tree}"), OwnFiles: true}); err != nil || got != want {
		t.Errorf("Exact = %+v, %v, want %+v", got, err, want)
	}
}

// assertUsable checks that a commit and all of its folders and files are there.
// It asks once, and does not rely on Exact.
func assertUsable(t *testing.T, store *Store, commit string) {
	t.Helper()

	if _, err := store.Run(t.Context(), &git.Command{Args: []string{"rev-list", "--objects", "--no-walk", "--quiet", commit}}); err != nil {
		t.Errorf("the store cannot use %s: %v", commit, err)
	}
}

func gitOutput(t *testing.T, store *Store, command *git.Command) string {
	t.Helper()

	output, err := store.Run(t.Context(), command)
	if err != nil {
		t.Fatal(err)
	}

	return strings.TrimSuffix(string(output), "\n")
}

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // The test chose this path.
		t.Fatal(err)
	}
}

// script writes a shell script and returns its path.
func script(t *testing.T, name, body string) string {
	t.Helper()

	path := filepath.Join(gittest.TempDir(t), name)

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	return path
}

func assertMissing(t *testing.T, path, complaint string) {
	t.Helper()

	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s (stat gave %v)", complaint, err)
	}
}

// assertOnlyStore checks that nothing is left beside the store.
func assertOnlyStore(t *testing.T, snapshots string) {
	t.Helper()

	entries, err := os.ReadDir(filepath.Dir(snapshots))
	if err != nil {
		t.Fatal(err)
	}

	for _, entry := range entries {
		if entry.Name() != filepath.Base(snapshots) {
			t.Errorf("%s was left beside the store", entry.Name())
		}
	}
}

const (
	helperVariable = "WOMM_TEST_OPEN"
	halfWay        = "half way\n"
	// leaveVariable holds the pipe that leaveInGroup waits for.
	leaveVariable = "WOMM_TEST_LEAVE"
)

// TestMain lets the test binary be another womm that opens a store, or a program
// that leaves something in git's process group.
func TestMain(m *testing.M) {
	if pipe := os.Getenv(leaveVariable); pipe != "" {
		leaveInGroup(pipe)
	}

	if os.Getenv(helperVariable) == "" {
		os.Exit(runTests(m))
	}

	if err := openInHelper(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

// leaveInGroup puts a process into the group that it was started in and leaves
// that group. It never waits for the process, which therefore stays a member
// even when it is killed. This is over when nobody has the pipe open for writing
// any more, or after a minute.
func leaveInGroup(pipe string) {
	time.AfterFunc(time.Minute, func() { os.Exit(1) })

	reader, err := os.Open(pipe) //nolint:gosec // The test chose this path.
	if err == nil {
		err = exec.Command("/bin/sleep", "30").Start() //nolint:noctx // Nothing may wait for it.
	}

	if err = errors.Join(err, syscall.Setpgid(0, 0)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	// Whoever started this goes on when the output ends.
	fmt.Println("left")

	_ = os.Stdout.Close()
	_, _ = io.Copy(io.Discard, reader)

	os.Exit(0)
}

func runTests(m *testing.M) int {
	var err error
	if templates, err = os.MkdirTemp("", "womm-templates-*"); err != nil {
		fmt.Println(err)

		return 1
	}

	defer func() { _ = os.RemoveAll(templates) }()

	return m.Run()
}

type order struct {
	CacheDir, Folder, Commit string
}

// openInHelper reads what to do, stops when its store is ready but not in place,
// and goes on when it reads anything more. It ends when the test's process does,
// because its input does.
func openInHelper() error {
	ctx := context.Background()
	input := json.NewDecoder(os.Stdin)

	var given order
	if err := input.Decode(&given); err != nil {
		return err
	}

	run, err := prepare(ctx, os.Environ(), given.CacheDir, given.Folder)
	if err != nil {
		return err
	}

	run.beforeRename = func() {
		fmt.Print(halfWay)

		var more struct{}
		if input.Decode(&more) != nil {
			os.Exit(1)
		}
	}

	store, err := run.open(ctx)
	if err != nil {
		return err
	}

	snapshot, err := store.Exact(ctx, given.Commit)
	if err != nil {
		return err
	}

	fmt.Println(snapshot.Tree)

	return nil
}

type helper struct {
	cmd    *exec.Cmd
	input  *json.Encoder
	output *bufio.Reader
}

// startHelper starts another womm and returns when it is half way.
func startHelper(t *testing.T, repo *gittest.Repo, cacheDir, commit string) *helper {
	t.Helper()

	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), program) //nolint:gosec // The program is this test.
	cmd.Env = append(repo.Environ(), helperVariable+"=1")
	cmd.Stderr = os.Stderr

	input, inputErr := cmd.StdinPipe()

	output, outputErr := cmd.StdoutPipe()
	if err := errors.Join(inputErr, outputErr); err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	started := &helper{cmd: cmd, input: json.NewEncoder(input), output: bufio.NewReader(output)}
	if err := started.input.Encode(order{CacheDir: cacheDir, Folder: repo.Dir(), Commit: commit}); err != nil {
		t.Fatal(err)
	}

	if line, err := started.output.ReadString('\n'); err != nil || line != halfWay {
		t.Fatalf("the other womm printed %q, %v", line, err)
	}

	return started
}

func (h *helper) letGo(t *testing.T) {
	t.Helper()

	if err := h.input.Encode(struct{}{}); err != nil {
		t.Error(err)
	}
}

func (h *helper) assertPrints(t *testing.T, want string) {
	t.Helper()

	got, readErr := io.ReadAll(h.output)
	if err := errors.Join(readErr, h.cmd.Wait()); err != nil || string(got) != want+"\n" {
		t.Errorf("the other womm printed %q, %v, want %s", got, err, want)
	}
}
