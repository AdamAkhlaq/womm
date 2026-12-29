package cleancopy

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/gittest"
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
	check.Git("tag", "new")
	check.Git("branch", "new")
	check.Git("config", "core.autocrlf", "true")
	assertVerifies(t, made)

	must(t, os.Remove(filepath.Join(made.Path(), ".git", "index")))
	assertVerifies(t, made)

	check.Git("symbolic-ref", "HEAD", "refs/heads/new")
	assertVerifies(t, made, `".git/HEAD" no longer names the commit that womm tests, so a git command has moved it`)
}

func TestVerifyListsTen(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	for i := range 11 {
		repo.Write(strconv.Itoa(10+i), "text\n")
	}

	made := created(t, sourceOf(t, repo), repo.Commit("many"))

	var want []string

	for i := range 10 {
		must(t, os.Remove(filepath.Join(made.Path(), strconv.Itoa(20-i))))
		want = append(want, strconv.Quote(strconv.Itoa(11+i))+" is missing")
	}

	assertVerifies(t, made, want...)

	must(t, os.Remove(filepath.Join(made.Path(), "10")))
	assertVerifies(t, made, append(append([]string{`"10" is missing`}, want[:9]...), "and 1 more")...)
}

func TestVerifyIsStopped(t *testing.T) {
	t.Parallel()

	made := created(t, sourceOf(t, sample(t)), plain.commit)
	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())

	// A change does not matter any more.
	must(t, os.Remove(filepath.Join(made.Path(), "a")))

	made.reached = func(point string) {
		if point == "files read" {
			cancel(cause)
		}
	}

	for range 2 {
		changed, err := made.Verify(ctx)
		if len(changed) > 0 || !errors.Is(err, cause) {
			t.Errorf("Verify = %q, %v, want the cause", changed, err)
		}

		assertSays(t, err, "womm was stopped while it compared")
	}
}

// womm reads the files through such a link.
func TestFolderBecomesLinkWhileFilesAreRead(t *testing.T) {
	t.Parallel()

	made := created(t, sourceOf(t, sample(t)), plain.commit)
	made.reached = func(point string) {
		if point != "files read" {
			return
		}

		must(t, os.Rename(made.Path()+"/src", made.Path()+"/moved"), os.Symlink("moved", made.Path()+"/src"))
	}

	assertVerifies(t, made, `"src" is now a link`)
}

func TestVerifyWithoutTheCopy(t *testing.T) {
	t.Parallel()

	source := sourceOf(t, sample(t))

	for name, act := range map[string]func(made *Copy) error{
		"removed": func(made *Copy) error { return made.Remove(t.Context()) },
		"a link to where it is": func(made *Copy) error {
			return errors.Join(os.Rename(made.path, made.path+".moved"), os.Symlink(made.path+".moved", made.path))
		},
		"another folder": func(made *Copy) error {
			return errors.Join(os.Rename(made.path, made.path+".other"), os.Mkdir(made.path, 0o700))
		},
		"a pipe": func(made *Copy) error {
			return errors.Join(os.Rename(made.path, made.path+".kept"), syscall.Mkfifo(made.path, 0o600))
		},
		"never filled, by a bug": func(made *Copy) error { made.made = nil; return nil },
	} {
		made := created(t, source, plain.commit)
		must(t, act(made))

		changed, err := made.Verify(t.Context())
		if len(changed) > 0 {
			t.Errorf("%s: Verify = %q, %v, want an error alone", name, changed, err)
		}

		if name == "never filled, by a bug" {
			assertSays(t, err, "mistake in womm")
		} else {
			assertSays(t, err, "could not look into", "try again")
		}
	}
}

func TestCopyIsReplacedWhileItIsOpened(t *testing.T) {
	t.Parallel()

	made := created(t, sourceOf(t, sample(t)), plain.commit)
	made.reached = func(string) { must(t, os.Rename(made.path, made.path+".moved"), os.Mkdir(made.path, 0o700)) }

	if changed, err := made.Verify(t.Context()); !errors.Is(err, errNotMade) || len(changed) > 0 {
		t.Errorf("Verify = %q, %v, want %v alone", changed, err, errNotMade)
	}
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

	made := created(t, sourceOf(t, sample(t)), plain.commit)
	write(t, made.Path()+"/copy/deep/b", "two\n")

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

		for range 200 {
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

	for name, test := range map[string]struct{ filter, want string }{
		"file":         {"echo x >extra", `"extra", which the commit does not have`},
		"empty folder": {"mkdir -p src/deep/empty/folder", `"src/deep/empty", which`},
		"link":         {"ln -s a src/extra", `"src/extra", which`},
		"pipe":         {`ln "$PIPE" src/.gitattributes`, `"src/.gitattributes", which`},
		"second name":  {"ln a src/second", `"src/second", which`},
		"eleven":       {"for i in 1 2 3 4 5 6 7 8 9 10 11; do mkdir x$i; done", `"x8", and 1 more, which`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := filtered.copied(t, func(repo *gittest.Repo) string {
				filled(t, repo)
				repo.Write(".gitattributes", "z filter=changing\n")
				repo.Write("z", "last\n")

				return repo.Commit("filter")
			})

			fifo := filepath.Join(t.TempDir(), "pipe")
			opened := pipe(t, fifo)

			command := strings.ReplaceAll(test.filter, "$PIPE", fifo)
			repo.Git("config", "--global", "filter.changing.smudge", "{ "+command+"; } >&2; cat")

			source := sourceOf(t, repo)
			assertSays(t, refused(t, source, exact(t, source, filtered.commit), ErrAltered), test.want)

			if opened.Load() {
				t.Error("something read the pipe, and would wait for ever without this test")
			}
		})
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
	must(t, made.confirmNothingElse(t.Context(), topOf(t, made.Path())))

	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)

	if err := made.confirmNothingElse(ctx, topOf(t, made.Path())); !errors.Is(err, cause) {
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
