package run_test

import (
	"errors"
	"fmt"
	"maps"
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
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	development = "v0.0.0-development"

	// firstFile is womm.yml when the project last fetched. Its two ends are far
	// enough apart for a change to each to merge.
	firstFile = "version: 1\n\nparallel: 1\n\nchecks:\n  - name: unit\n    run: make unit\n"
	addition  = "  - name: from-base\n    run: make all\n"
	workFile  = "version: 1\nparallel: 99\nchecks: [{name: working-folder, run: make}]\n"

	largest = 1 << 20
)

// made is the project that every test copies, and is only read. Most of the time
// that such tests take goes into starting git, and a copy starts none.
var made struct {
	dir string
	// With -count the tests run several times in one process, which has one folder.
	project, commands sync.Once
	// commits holds the tip of each branch of the project. Those of origin have
	// "origin/" in front, and are not the ones that the project last fetched.
	commits map[string]string
	// configs holds the commit of each of the configs, in a project of their own.
	configs map[string]string
}

const (
	startedVariable  = "WOMM_TEST_STARTED"
	finishedVariable = "WOMM_TEST_FINISHED"
	lockVariable     = "WOMM_TEST_LOCK"
)

// TestMain lets the test binary be a git that takes long, or a command that looks
// whether a lock is held. Not every system has a program for that.
func TestMain(m *testing.M) {
	if started := os.Getenv(startedVariable); started != "" {
		takeLong(started, os.Getenv(finishedVariable))
	}

	if path := os.Getenv(lockVariable); path != "" {
		_, err := lock.Acquire(path)
		if _, held := errors.AsType[*lock.HeldError](err); held {
			os.Exit(0)
		}

		fmt.Fprintln(os.Stderr, "the lock is not held", err)
		os.Exit(1)
	}

	os.Exit(runTests(m))
}

// takeLong writes to a pipe and then waits to be killed. If nobody does that, it
// makes a file that lets the test fail. It ends by itself whatever the test does,
// and starts no other program, because one that is left behind may stay in the
// process table and look as if it still ran.
func takeLong(started, finished string) {
	// Open for reading too, so that this waits for nobody.
	pipe, err := os.OpenFile(started, os.O_RDWR, 0) //nolint:gosec // The test chose this path.
	if err == nil {
		_, err = pipe.WriteString("started")
	}

	if err == nil {
		<-time.After(10 * time.Second)

		err = os.WriteFile(finished, nil, 0o600) //nolint:gosec // The test chose this path.
	}

	fmt.Fprintln(os.Stderr, "nobody stopped this git", err)
	os.Exit(1)
}

func runTests(m *testing.M) int {
	folder, err := os.MkdirTemp("", "womm-run-*")
	if err != nil {
		fmt.Println(err)

		return 1
	}

	defer func() { _ = os.RemoveAll(folder) }()

	made.dir = folder

	return m.Run()
}

// makeProject makes the project once, before any test copies it.
func makeProject(t *testing.T) {
	t.Helper()

	origin := gittest.NewIn(t, filepath.Join(made.dir, "origin"))
	origin.Write("src/a.txt", "one\n")
	origin.Commit("before womm")
	origin.Git("branch", "start")
	origin.Write("womm.yml", firstFile)
	origin.Commit("first womm.yml")

	origin.Git("clone", "--quiet", "file://"+origin.Dir(), filepath.Join(made.dir, "project"))
	project := gittest.Open(t, filepath.Join(made.dir, "project"))

	// None of this is fetched.
	origin.Write("womm.yml", firstFile+addition)
	origin.Commit("another check")
	commitOn(origin, "old", "start", func() { origin.Write("old.txt", "old\n") })
	commitOn(origin, "modules", "main", func() { addSubmodule(origin) })

	commitOn(project, "feature", "main", func() {
		project.Write("womm.yml", strings.Replace(firstFile, "parallel: 1", "requires: \">=9.0.0\"\nparallel: 3", 1))
	})
	commitOn(project, "conflict", "main", func() { project.Write("womm.yml", firstFile+"  - name: other\n    run: make other\n") })
	commitOn(project, "broken", "main", func() { project.Write("womm.yml", "version: 1\nrequires: \">=9.0.0\"\ncheck: []\n") })
	commitOn(project, "large", "main", func() { project.Write("womm.yml", strings.Repeat("#", largest)) })
	commitOn(project, "huge", "main", func() { project.Write("womm.yml", strings.Repeat("#", largest+1)) })
	commitOn(project, "early", "origin/start", func() { project.Write("early.txt", "early\n") })
	commitOn(project, "modules", "main", func() { addSubmodule(project) })
	commitOn(project, "link", "main", func() {
		if err := os.Remove(filepath.Join(project.Dir(), "womm.yml")); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink("src/a.txt", filepath.Join(project.Dir(), "womm.yml")); err != nil {
			t.Fatal(err)
		}
	})
	project.Git("checkout", "--quiet", "main")
	project.Git("branch", "apart", project.Git("commit-tree", "-m", "apart", "main^{tree}"))

	made.commits = tips(project, "")
	maps.Copy(made.commits, tips(origin, "origin/"))
}

func commitOn(repo *gittest.Repo, branch, start string, change func()) {
	repo.Git("checkout", "--quiet", "--no-track", "-b", branch, start)
	change()
	repo.Git("add", "--update")
	repo.Git("add", "--intent-to-add", ".")
	repo.Git("commit", "--quiet", "--all", "--message="+branch)
}

// addSubmodule adds only the entry, as in a clone that never fetched it.
func addSubmodule(repo *gittest.Repo) {
	repo.Git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",library")
	repo.Write("library/README", "")
}

func tips(repo *gittest.Repo, prefix string) map[string]string {
	found := map[string]string{}

	for line := range strings.Lines(repo.Git("for-each-ref", "--format=%(refname:lstrip=2) %(objectname)", "refs/heads")) {
		name, commit, _ := strings.Cut(strings.TrimSpace(line), " ")
		found[prefix+name] = commit
	}

	return found
}

// project is a copy of the project, with a cache folder of its own.
type project struct {
	repo    *gittest.Repo
	options run.Options
}

// copyAt returns a copy whose HEAD is a branch, or a commit when detached. Its
// working files are those of main and a womm.yml that no commit has.
func copyAt(t *testing.T, head string) *project {
	t.Helper()

	dir := filepath.Join(gittest.TempDir(t), "project")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(made.dir, "project"))); err != nil {
		t.Fatal(err)
	}

	repo := gittest.Open(t, dir)
	repo.Write("womm.yml", workFile)
	repo.Write(".git/HEAD", head+"\n")

	return &project{repo: repo, options: run.Options{
		Dir: filepath.Join(dir, "src"), Environ: repo.Environ(), CacheDir: gittest.TempDir(t), Version: development,
	}}
}

// template is a repository with one commit. It is made once, and every test gets a copy,
// which starts no git.
type template struct {
	name  string
	files map[string]string
	once  sync.Once
}

func (m *template) copy(t *testing.T) *gittest.Repo {
	t.Helper()

	from := filepath.Join(made.dir, m.name)
	m.once.Do(func() {
		repo := gittest.NewIn(t, from)
		for path, content := range m.files {
			repo.Write(path, content)
		}

		repo.Commit("first")
	})

	dir := filepath.Join(gittest.TempDir(t), "project")
	if err := os.CopyFS(dir, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}

	return gittest.Open(t, dir)
}

func onBranch(name string) string {
	return "ref: refs/heads/" + name
}

// objectPath is where the project keeps the womm.yml of the commit at HEAD.
func (p *project) objectPath() string {
	hash := p.repo.Git("rev-parse", "HEAD:womm.yml")

	return filepath.Join(p.repo.Dir(), ".git", "objects", hash[:2], hash[2:])
}

func (p *project) loseFile(t *testing.T) {
	t.Helper()

	if err := os.Remove(p.objectPath()); err != nil {
		t.Fatal(err)
	}
}

// damageFile changes the checksum at the end, so git can still tell the size.
func (p *project) damageFile(t *testing.T) {
	t.Helper()

	path := p.objectPath()

	content, err := os.ReadFile(path) //nolint:gosec // The path is in the test's own copy.
	if err != nil {
		t.Fatal(err)
	}

	content[len(content)-1]++

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, content, 0o400); err != nil { //nolint:gosec // The path is in the test's own copy.
		t.Fatal(err)
	}
}

// withoutOrigin makes the address of origin lead nowhere.
func (p *project) withoutOrigin(t *testing.T) {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(p.repo.Dir(), ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}

	changed := strings.Replace(string(content), "/origin\n", "/gone\n", 1)
	if changed == string(content) {
		t.Fatalf("the project's configuration does not name origin: %s", content)
	}

	p.repo.Write(".git/config", changed)
}

// storage is where womm keeps what belongs to the project. A test that only wants to look
// there needs no Choose, which starts git many times.
func (p *project) storage(t *testing.T) *storage.Storage {
	t.Helper()

	place, err := storage.Open(p.options.CacheDir, &git.Repository{Root: p.repo.Dir(), CommonDir: filepath.Join(p.repo.Dir(), ".git")})
	if err != nil {
		t.Fatal(err)
	}

	return place
}

func (p *project) lockPath(t *testing.T) string {
	t.Helper()

	return ask(t, p.storage(t).LockPath)
}

func (p *project) assertLockFree(t *testing.T) {
	t.Helper()

	held, err := lock.Acquire(p.lockPath(t))
	if err != nil {
		t.Errorf("the lock is not free: %v", err)

		return
	}

	if err := held.Release(); err != nil {
		t.Error(err)
	}
}

// assertUnchanged reports what an action changes in the project. The times of
// git's objects do not count, as the note on the snapshot store says.
func (p *project) assertUnchanged(t *testing.T, action func()) {
	t.Helper()

	describe := func() map[string]string {
		found := gittest.Fingerprint(t, p.repo.Dir())

		for path, facts := range found {
			if strings.HasPrefix(path, filepath.Join(".git", "objects")) {
				parts := strings.SplitN(facts, " ", 3)
				found[path] = parts[0] + " " + parts[2]
			}
		}

		return found
	}

	before := describe()

	action()

	for _, path := range gittest.Changes(before, describe()) {
		t.Errorf("%q in the project was changed, added or removed", path)
	}
}

// useStandIn puts a script in the place of git. It runs the given shell command
// when git gets the given arguments, and then the real git.
func (p *project) useStandIn(t *testing.T, arguments, command string) {
	t.Helper()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	folder := gittest.TempDir(t)
	content := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *'%s'*) %s ;; esac\nexec '%s' \"$@\"\n", arguments, command, installed)

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(filepath.Join(folder, "git"), []byte(content), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	p.options.Environ = append(p.repo.Environ(), "PATH="+folder)
}
