package cleancopy

import (
	"context"
	"crypto/sha1" //nolint:gosec // Git names what it stores with it.
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

// The engine takes the method as it is.
var _ = engine.Input{Verify: new(Copy).Verify}

func assertVerifies(t *testing.T, made *Copy, want ...string) {
	t.Helper()

	changed, err := made.Verify(t.Context())
	must(t, err)

	if !slices.Equal(changed, want) {
		t.Errorf("Verify = %q, want %q", changed, want)
	}
}

func TestVerify(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write("src/other", "three\n")
	repo.Write("new\nline", "four\n")

	long := strings.Repeat("a", 150) + "/" + strings.Repeat("b", 150)
	repo.Write(long, "six\n")

	invalid := "invalid \xff"
	if runtime.GOOS == "linux" {
		repo.Write(invalid, "five\n") // The disks of macOS refuse such a name.
	}

	made := created(t, sourceOf(t, repo), repo.Commit("more files"))
	in := func(name string) string { return filepath.Join(made.Path(), name) }
	aside := filepath.Join(gittest.TempDir(t), "aside")

	// Each case may move the path aside first, and gets it back afterwards.
	replace := func(name string, act func(path string) error) func() error {
		return func() error { return errors.Join(os.Rename(in(name), aside), act(in(name))) }
	}
	linkTo := func(target string) func(path string) error {
		return func(path string) error { return os.Symlink(target, path) }
	}
	nothing := func(string) error { return nil }
	rewrite := func(content string) func(path string) error {
		return func(path string) error { return os.WriteFile(path, []byte(content), 0o600) }
	}

	outside := gittest.TempDir(t)
	write(t, outside+"/deep/b", "two\n")
	write(t, outside+"/other", "three\n")
	write(t, in("elsewhere/deep/b"), "two\n")
	write(t, in("elsewhere/other"), "three\n")

	for _, test := range []struct {
		name string
		act  func() error
		want string
	}{
		{"a", func() error {
			info, err := os.Stat(in("a"))

			return errors.Join(err, replace("a", rewrite("onf\n"))(), os.Chtimes(in("a"), info.ModTime(), info.ModTime()))
		}, `"a" has other content`},
		{"a", replace("a", func(path string) error { return errors.Join(rewrite("one\n")(path), chmod(path, 0o700)) }), `"a" is now a program`},
		{"run.sh", replace("run.sh", rewrite("exit\n")), `"run.sh" is no longer a program`},
		{"src/deep/b", replace("src/deep/b", nothing), `"src/deep/b" is missing`},
		{"a", replace("a", linkTo("elsewhere/other")), `"a" is now a link`},
		{"link", replace("link", linkTo("src/deeq")), `"link" leads somewhere else`},
		{"link", replace("link", rewrite("src/deep")), `"link" is now a file`},
		{"link", replace("link", nothing), `"link" is missing`},
		{"a", replace("a", func(path string) error { return os.Mkdir(path, 0o700) }), `"a" is now a folder`},
		{"a", replace("a", func(path string) error { return syscall.Mkfifo(path, 0o600) }), `"a" is now a named pipe`},
		{"src", replace("src", linkTo("elsewhere")), `"src" is now a link`},
		{"src", replace("src", linkTo(outside)), `"src" is now a link`},
		{"src", replace("src", rewrite("")), `"src" is now a file`},
		{"src", replace("src", nothing), `"src" is missing`},
		{"src/deep", replace("src/deep", linkTo("../elsewhere/deep")), `"src/deep" is now a link`},
		{"new\nline", replace("new\nline", nothing), `"new\nline" is missing`},
		{".git/HEAD", replace(".git/HEAD", rewrite("ref: refs/heads/main\n")), `".git/HEAD" no longer names the commit that womm tests, so a git command has moved it`},
		{".git/HEAD", replace(".git/HEAD", nothing), `".git/HEAD" is missing`},
		{".git/HEAD", replace(".git/HEAD", linkTo("../a")), `".git/HEAD" is now a link`},
		{".git", replace(".git", nothing), `".git" is missing`},
		{long, replace(long, nothing), `"` + long[:100] + "..." + long[201:] + `" is missing`},
		{invalid, replace(invalid, rewrite("")), `"invalid \xff" has other content`},
		{"a", replace("a", func(path string) error { return syscall.Mknod(path, syscall.S_IFSOCK|0o600, 0) }), `"a" is now a socket`},
	} {
		if runtime.GOOS != "linux" && (test.name == invalid || strings.HasSuffix(test.want, "socket")) {
			continue
		}

		must(t, test.act())
		assertVerifies(t, made, test.want)
		must(t, os.RemoveAll(in(test.name)), os.Rename(aside, in(test.name)))
		assertVerifies(t, made)
	}
}

// womm is not told of what a check adds, or does to git's own files.
func TestVerifyLooksOnlyAtTheCommit(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitignore", "ignored\n")
	made := created(t, sourceOf(t, repo), repo.Commit("ignore"))
	check := inCopy(t, made)

	write(t, filepath.Join(made.Path(), "ignored"), "")
	write(t, filepath.Join(made.Path(), "src", "added"), "")
	pipe(t, filepath.Join(made.Path(), "src", ".gitattributes"))
	must(t, chmod(filepath.Join(made.Path(), "a"), 0o666))
	check.Git("add", "src/added")
	write(t, filepath.Join(made.Path(), ".git", "refs", "tags", "new"), plain.commit+"\n")
	write(t, filepath.Join(made.Path(), ".git", "config"), "")
	assertVerifies(t, made)

	must(t, os.Remove(filepath.Join(made.Path(), ".git", "index")))
	assertVerifies(t, made)

	check.Git("switch", "--quiet", "--create", "new")
	assertVerifies(t, made, `".git/HEAD" no longer names the commit that womm tests, so a git command has moved it`)
}

// handmade returns a copy as Create leaves it, but without git.
func handmade(t *testing.T) *Copy {
	t.Helper()

	made := prepared(t)
	made.written = map[string]state{headFile: headOf(strings.Repeat("1", 40)), "run.sh": {mode: 0o100}, "link": {mode: fs.ModeSymlink}}

	for _, name := range []string{"a", "src/deep/b", "10", "11", "12", "13", "14", "15", "16", "17", "18", "19", "20"} {
		made.written[name] = state{}
	}

	fill(t, made)

	for name := range made.written {
		states, err := readFiles(t.Context(), topOf(t, made.path), []git.TreeEntry{{Path: name}}, sha1.New, func(_ int, err error) error { return err })
		must(t, err)

		made.written[name] = states[0]
	}

	return made
}

// fill makes the folder of a handmade copy.
func fill(t *testing.T, made *Copy) {
	t.Helper()

	for name, want := range made.written {
		if want.mode == fs.ModeSymlink {
			must(t, os.MkdirAll(made.path, 0o700), os.Symlink("src/deep", filepath.Join(made.path, name)))

			continue
		}

		write(t, filepath.Join(made.path, name), "content\n")
		must(t, chmod(filepath.Join(made.path, name), 0o600|want.mode))
	}

	var err error
	made.made, err = os.Lstat(made.path)
	must(t, err)
}

func TestVerifyListsTen(t *testing.T) {
	t.Parallel()

	made := handmade(t)

	var want []string

	for i := range 10 {
		must(t, os.Remove(filepath.Join(made.path, strconv.Itoa(20-i))))
		want = append(want, strconv.Quote(strconv.Itoa(11+i))+" is missing")
	}

	assertVerifies(t, made, want...)

	must(t, os.Remove(filepath.Join(made.path, "10")))
	assertVerifies(t, made, append(append([]string{`"10" is missing`}, want[:9]...), "and 1 more")...)
}

func TestVerifyIsStopped(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())

	// A change does not matter any more, nor does the loss of the copy.
	must(t, os.Remove(filepath.Join(made.path, "a")))

	made.reached = func(point string) {
		if point == "files read" {
			cancel(cause)
		}
	}

	for range 3 {
		changed, err := made.Verify(ctx)
		if len(changed) > 0 || !errors.Is(err, cause) {
			t.Errorf("Verify = %q, %v, want the cause", changed, err)
		}

		assertSays(t, err, "womm was stopped while it compared")

		if ctx.Err() != nil {
			must(t, os.RemoveAll(made.path))
		}
	}
}

// womm reads the files through such a link.
func TestFolderBecomesLinkWhileFilesAreRead(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	made.reached = func(point string) {
		if point == "files read" {
			must(t, os.Rename(made.path+"/src", made.path+"/moved"), os.Symlink("moved", made.path+"/src"))
		}
	}

	assertVerifies(t, made, `"src" is now a link`)
}

// The disk may give the number of the old folder to what takes its place. Each
// case runs often enough to meet that, on a disk that does it at all.
func TestCopyIsLost(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		again func(made *Copy) error
		// files are what else the answer can be, where that happens.
		files string
	}{
		"nothing": {func(*Copy) error { return nil }, ""},
		"folder":  {func(made *Copy) error { return os.Mkdir(made.path, 0o700) }, `".git" is missing`},
		"other repository": {func(made *Copy) error {
			return errors.Join(os.MkdirAll(made.path+"/.git", 0o700), os.WriteFile(made.path+"/.git/HEAD", []byte("ref: refs/heads/main\n"), 0o600))
		}, `".git/HEAD" no longer names`},
		"file": {func(made *Copy) error { return os.WriteFile(made.path, nil, 0o600) }, ""},
		"pipe": {func(made *Copy) error { return syscall.Mkfifo(made.path, 0o600) }, ""},
		"link": {func(made *Copy) error { return os.Symlink(made.path+".kept", made.path) }, ""},
	} {
		made := handmade(t)
		must(t, os.Mkdir(made.path+".kept", 0o700))

		for range 10 {
			must(t, os.RemoveAll(made.path), test.again(made))

			changed, err := made.Verify(t.Context())
			if err != nil || len(changed) == 0 || changed[0] != "the clean copy itself was removed or replaced" && (test.files == "" || !strings.HasPrefix(changed[0], test.files)) {
				t.Errorf("%s: Verify = %q, %v, want that the copy is lost", name, changed, err)
			}

			must(t, os.RemoveAll(made.path))
			fill(t, made)
			assertVerifies(t, made)
		}
	}
}

// The first is a link to the copy itself, and the others happen while womm opens it.
func TestCopyIsReplacedByItself(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	aside := made.path + ".moved"
	lost := "the clean copy itself was removed or replaced"

	must(t, os.Rename(made.path, aside), os.Symlink(aside, made.path))
	assertVerifies(t, made, lost)

	for _, act := range []func() error{
		func() error { return os.Mkdir(made.path, 0o700) },
		func() error { return syscall.Mkfifo(made.path, 0o600) },
		func() error { return nil },
	} {
		must(t, os.RemoveAll(made.path), os.Rename(aside, made.path))

		made.reached = func(string) { must(t, os.Rename(made.path, aside), act()) }
		assertVerifies(t, made, lost)

		made.reached = func(string) {}
	}
}

func TestCopyCannotBeOpened(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	path := made.path
	must(t, chmod(path, 0))
	t.Cleanup(func() { must(t, chmod(path, 0o700)) })

	if !canReadAll(t) {
		assertVerifies(t, made, "the clean copy itself can no longer be opened: permission denied")
	}

	must(t, chmod(path, 0o700))

	// This fails for whoever may read everything too.
	made.path += "/" + strings.Repeat("a", 300)
	assertVerifies(t, made, "the clean copy itself can no longer be opened: file name too long")

	made.made = nil

	_, err := made.Verify(t.Context())
	assertSays(t, err, "mistake in womm")
}

// canReadAll says whether permissions do not stop this process.
func canReadAll(t *testing.T) bool {
	t.Helper()

	closed := filepath.Join(gittest.TempDir(t), "closed")
	write(t, closed, "")
	must(t, chmod(closed, 0))

	_, err := os.ReadFile(closed) //nolint:gosec // The test made it.

	return err == nil
}

// A failure of the system is no change. Reading the first byte of this file is one.
func TestVerifyCannotRead(t *testing.T) {
	t.Parallel()

	made, err := os.Stat("/proc/self")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("only Linux has a file that always fails")
	}

	folder := newCopy("/proc/" + strconv.Itoa(os.Getpid()))
	folder.made, folder.written = made, map[string]state{"mem": {}}

	if changed, err := folder.Verify(t.Context()); !errors.Is(err, syscall.EIO) || len(changed) > 0 {
		t.Errorf("Verify = %q, %v, want %v alone", changed, err, syscall.EIO)
	}
}

// The limit is for the whole process, so this runs in one of its own.
func TestCopyCannotBeOpenedForNow(t *testing.T) {
	t.Parallel()

	const alone = "WOMM_TEST_FEW_OPEN_FILES"

	if os.Getenv(alone) == "" {
		program, err := os.Executable()
		must(t, err)

		command := exec.CommandContext(t.Context(), program, "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout=1m") //nolint:gosec // It is this program.
		command.Env = append(os.Environ(), alone+"=1", "GORACE=atexit_sleep_ms=0")

		output, err := command.CombinedOutput()
		if err != nil || !strings.Contains(string(output), "--- PASS: "+t.Name()) {
			t.Errorf("%v\n%s", err, output)
		}

		return
	}

	made := handmade(t)

	var limit syscall.Rlimit
	must(t, syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit))

	limit.Cur = 64
	must(t, syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit))

	var (
		held []*os.File
		err  error
	)

	for err == nil {
		var file *os.File
		if file, err = os.Open(os.DevNull); err == nil {
			held = append(held, file)
		}
	}

	changed, err := made.Verify(t.Context())

	// The test needs some again to end.
	for _, file := range held {
		must(t, file.Close())
	}

	if !errors.Is(err, syscall.EMFILE) || len(changed) > 0 {
		t.Errorf("Verify = %q, %v, want %v alone", changed, err, syscall.EMFILE)
	}

	assertVerifies(t, made)
}

func TestDifference(t *testing.T) {
	t.Parallel()

	for want, now := range map[string]struct {
		mode    fs.FileMode
		problem error
	}{
		"is now a socket":                          {fs.ModeSocket, errNotRegular},
		"is now a device":                          {fs.ModeDevice | fs.ModeCharDevice, errNotRegular},
		"changed while womm read it":               {0, errReplaced},
		"can no longer be read: permission denied": {0, &fs.PathError{Op: "open", Path: "a", Err: syscall.EACCES}},
	} {
		if got := (state{}).difference(state{mode: now.mode}, now.problem); got != want {
			t.Errorf("difference = %q, want %q", got, want)
		}
	}
}

// Verify must not wait, and must see what is there all the time that it looks.
func TestVerifyWhileFilesAreSwapped(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	write(t, made.path+"/copy/deep/b", "content\n")

	for name, put := range map[string]func(path string) error{
		"a":      func(path string) error { return syscall.Mkfifo(path, 0o600) },
		"run.sh": func(path string) error { return os.Symlink("a", path) },
		"src":    func(path string) error { return os.Symlink("copy", path) },
	} {
		var (
			step  atomic.Int64
			ended = make(chan struct{})
			over  = make(chan struct{})
		)

		path := filepath.Join(made.Path(), name)
		must(t, put(path+".new"))

		// The number is odd while something moves.
		swap := func(from, to string) {
			step.Add(1)

			if err := errors.Join(os.Rename(path, to), os.Rename(from, path)); err != nil {
				t.Error(err)
			}

			step.Add(1)
		}

		go func() {
			defer close(over)

			for {
				swap(path+".new", path+".old")
				runtime.Gosched()
				swap(path+".old", path+".new")

				select {
				case <-ended:
					return
				default:
				}
			}
		}()

		for range 100 {
			before := step.Load()
			changed, err := made.Verify(t.Context())
			after := step.Load()

			if err != nil {
				t.Error(err)
			}

			if swapped := before%4 == 2; before == after && before%2 == 0 && swapped != (len(changed) > 0) {
				t.Errorf("%s: Verify = %q, and it was swapped: %v", name, changed, swapped)
			}
		}

		close(ended)
		<-over
		assertVerifies(t, made)
	}
}

func TestExtraPaths(t *testing.T) {
	t.Parallel()

	repo := filtered.copied(t, func(repo *gittest.Repo) string {
		filled(t, repo)
		repo.Write(".gitattributes", "z filter=changing\n")
		repo.Write("z", "last\n")

		return repo.Commit("filter")
	})

	fifo := filepath.Join(t.TempDir(), "pipe")
	opened := pipe(t, fifo)

	repo.Git("config", "--global", "filter.changing.smudge", "{ echo x >extra; mkdir -p src/deep/empty/folder; ln -s a src/extra; "+
		`ln "`+fifo+`" src/.gitattributes; ln a src/second; for i in 1 2 3 4 5 6; do mkdir x$i; done; } >&2; cat`)

	source := sourceOf(t, repo)
	assertSays(t, refused(t, source, exact(t, source, filtered.commit), ErrAltered),
		`"extra", "src/.gitattributes", "src/deep/empty", "src/extra", "src/second", "x1", "x2", "x3", "x4", "x5", and 1 more, which the commit does not have`)

	if opened.Load() {
		t.Error("something read the pipe, and would wait for ever without this test")
	}
}

func TestLookForOtherPathsEnds(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	top := topOf(t, made.path)

	// The commit's own paths do not count, and its deepest folder is in one other.
	must(t, made.confirmNothingElse(t.Context(), top, 0, 2))

	if err := made.confirmNothingElse(t.Context(), top, 0, 1); !errors.Is(err, ErrAltered) {
		t.Errorf("error = %v, want %v for a folder too deep", err, ErrAltered)
	}

	write(t, made.path+"/extra", "")
	write(t, made.path+"/other", "")

	err := made.confirmNothingElse(t.Context(), top, 1, 2)
	assertSays(t, err, `"extra", "other", which`)

	// The folders and files of the commit are 19, and .git counts for the disk.
	write(t, made.path+"/third", "")
	assertSays(t, made.confirmNothingElse(t.Context(), top, 0, 2), "entries")
}

func TestCommitThatIsTooDeep(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)

	deep := func(folders int) snapshot.Snapshot {
		repo.GitInput([]byte("commit refs/heads/deep\ncommitter A <a@example.invalid> 1 +0000\ndata 0\nM 100644 "+repo.Git("rev-parse", "HEAD:a")+" "+strings.Repeat("d/", folders)+"f\n\n"), "fast-import", "--quiet", "--force")

		return exact(t, source, repo.Git("rev-parse", "deep"))
	}

	_, err := Create(t.Context(), source, deep(1024))
	assertSays(t, err, "inside 1024 folders or more", "further up")
	assertNothingLeft(t, source)

	// A path on macOS cannot be long enough to check this one out.
	if entries, err := source.read(t.Context(), deep(1023)); err != nil || len(entries) != 1 {
		t.Errorf("read = %d files, %v, want one file inside 1023 folders", len(entries), err)
	}
}

// Such a disk lists a name in another way than the commit writes it.
func TestDiskThatWritesNamesDifferently(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	hash := repo.Git("rev-parse", "HEAD:a")
	repo.Git("update-index", "--add", "--cacheinfo", "100644,"+hash+",Folder/a", "--cacheinfo", "100644,"+hash+",folder/b")
	repo.Git("commit", "--quiet", "--message", "folders")

	made := created(t, sourceOf(t, repo), repo.Git("rev-parse", "HEAD"))

	// On Linux this stands in for it.
	made.written["./src/./other"], made.written["./empty"] = state{}, state{mode: fs.ModeDir}
	must(t, os.Mkdir(made.Path()+"/empty", 0o700))
	write(t, made.Path()+"/src/other", "")
	must(t, made.confirmNothingElse(t.Context(), topOf(t, made.Path()), 0, 2))

	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)

	if err := made.confirmNothingElse(ctx, topOf(t, made.Path()), 0, 2); !errors.Is(err, cause) {
		t.Errorf("error = %v, want the cause", err)
	}
}

// The content would be the same, so only the comparison of the two looks sees it.
func TestSwapBetweenLookAndOpen(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	top := topOf(t, folder)
	write(t, folder+"/other", "content")

	for name, put := range map[string]func(path string) error{
		"file": func(path string) error { return os.WriteFile(path, []byte("content"), 0o600) },
		"link": func(path string) error { return os.Symlink("other", path) },
	} {
		write(t, filepath.Join(folder, name), "content")

		seen, err := top.Lstat(name)
		must(t, err, os.Rename(filepath.Join(folder, name), filepath.Join(folder, name+".old")), put(filepath.Join(folder, name)))

		if _, err := readContent(t.Context(), top.OpenFile, name, seen, hashFor("")(), make([]byte, 10)); !errors.Is(err, errReplaced) {
			t.Errorf("%s: error = %v, want %v", name, err, errReplaced)
		}
	}
}
