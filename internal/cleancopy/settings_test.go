package cleancopy

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const actAsFilter = "WOMM_TEST_ACT_AS_FILTER"

func TestMain(m *testing.M) {
	if os.Getenv(actAsFilter) == "" {
		os.Exit(m.Run())
	}

	// It ends when git closes its input. This is for a git that never does.
	time.AfterFunc(time.Minute, func() { os.Exit(1) })

	if err := filterFiles(bufio.NewReader(os.Stdin), os.Stdout); err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// filterFiles speaks git's protocol for a filter that handles many files. It
// writes them in capitals.
func filterFiles(input *bufio.Reader, output io.Writer) error {
	// Git sends a greeting and then what it can do, and gets the same back.
	for _, answer := range []string{"git-filter-server\n|version=2\n|", "capability=clean\n|capability=smudge\n|"} {
		if _, err := readPackets(input); err != nil {
			return err
		}

		if err := writePackets(output, strings.Split(answer, "|")...); err != nil {
			return err
		}
	}

	for {
		command, err := readPackets(input)
		if err != nil {
			return err
		}

		content, err := readPackets(input)
		if err != nil {
			return err
		}

		if strings.Contains(command, "command=smudge\n") {
			content = strings.ToUpper(content)
		} else {
			content = strings.ToLower(content)
		}

		if err := writePackets(output, "status=success\n", "", content, "", ""); err != nil {
			return err
		}
	}
}

// readPackets reads up to a packet without content, which ends a list.
func readPackets(input io.Reader) (string, error) {
	var all strings.Builder

	for {
		header := make([]byte, 4)
		if _, err := io.ReadFull(input, header); err != nil {
			return "", err
		}

		length, err := strconv.ParseUint(string(header), 16, 16)
		if err != nil || length == 0 {
			return all.String(), err
		}

		if _, err := io.CopyN(&all, input, int64(length)-4); err != nil {
			return "", err
		}
	}
}

func writePackets(output io.Writer, packets ...string) error {
	for _, packet := range packets {
		header := "0000"
		if packet != "" {
			header = fmt.Sprintf("%04x", len(packet)+4)
		}

		if _, err := io.WriteString(output, header+packet); err != nil {
			return err
		}
	}

	return nil
}

const committedAttributes = `*.auto text=auto
*.text text
*.lf text eol=lf
*.crlf text eol=crlf
*.bin -text
*.utf16 text working-tree-encoding=UTF-16LE
*.id ident
*.upper filter=upper
*.process filter=process
*.undefined filter=undefined
`

// convertible commits files of every kind that git can convert, with exactly the
// bytes given here.
func convertible(t *testing.T) (repo *gittest.Repo, commit string) {
	t.Helper()

	repo = sample(t)

	// One command makes them all, since starting git is slow on some systems.
	var stream strings.Builder

	fmt.Fprintf(&stream, "commit refs/heads/convertible\ncommitter A <a@example.invalid> 1 +0000\ndata 0\nfrom %s\n", repo.Git("rev-parse", "HEAD"))

	add := func(name, mode, content string) {
		fmt.Fprintf(&stream, "M %s inline %s\ndata %d\n%s\n", mode, name, len(content), content)
	}

	add(".gitattributes", "100644", committedAttributes)

	for _, kind := range []string{"plain", "auto", "text", "lf", "crlf", "bin", "utf16", "id", "upper", "process", "undefined", "extra"} {
		add("unix."+kind, "100644", "one\n$id$\ntwo\n")
		add("dir/windows."+kind, "100755", "one\r\n$id$\r\ntwo\r\n")
	}

	add("named.id", "100644", "$Id$\n")
	add("zero.auto", "100644", "one\n\x00two\n")
	add("rules", "100644", "*.extra text eol=crlf\n")

	repo.GitInput([]byte(stream.String()), "fast-import", "--quiet")

	commit = repo.Git("rev-parse", "convertible")

	return repo, commit
}

func useFilters(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	program, err := os.Executable()
	must(t, err)

	for name, value := range map[string]string{
		"filter.upper.clean":      "tr A-Z a-z",
		"filter.upper.smudge":     "tr a-z A-Z",
		"filter.upper.required":   "true",
		"filter.process.process":  actAsFilter + "=1 '" + program + "'",
		"filter.process.required": "true",
	} {
		repo.Git("config", name, value)
	}
}

// contents describes every file outside .git by its mode and its bytes.
func contents(t *testing.T, root string) map[string]string {
	t.Helper()

	found := make(map[string]string)

	must(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}

		if entry.Name() == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}

			return nil
		}

		info, err := entry.Info()
		if err != nil || info.IsDir() {
			return err
		}

		var content []byte
		if info.Mode().IsRegular() {
			content, err = os.ReadFile(path) //nolint:gosec // The test made it.
		} else {
			var target string

			target, err = os.Readlink(path)
			content = []byte(target)
		}

		found[strings.TrimPrefix(path, root+"/")] = fmt.Sprintf("%v %q", info.Mode(), content)

		return err
	}))

	return found
}

func assertSameFiles(t *testing.T, got, want string) {
	t.Helper()

	found, expected := contents(t, got), contents(t, want)
	if len(expected) == 0 {
		t.Fatalf("%s holds no files, so this proves nothing", want)
	}

	for _, path := range gittest.Changes(expected, found) {
		t.Errorf("%s is %s in the copy, want %s", path, found[path], expected[path])
	}
}

// freshStatus makes git read every file again. Without that, what it reports
// depends on when it last did, since a fresh index knows nothing of the disk.
func freshStatus(t *testing.T, repo *gittest.Repo, dir string, args ...string) string {
	t.Helper()

	repo.Git("-C", dir, "read-tree", "HEAD")

	return repo.Git(append(append([]string{"-C", dir}, args...), "status", "--porcelain")...)
}

// writeAgain has git write every file of the index. It passes over a file that is
// there already.
func writeAgain(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	for name := range contents(t, repo.Dir()) {
		must(t, os.Remove(filepath.Join(repo.Dir(), name)))
	}

	repo.Git("checkout-index", "--all")
}

// The copy has to hold what a worktree of the project gets from git itself.
func TestFilesAreAsInWorktree(t *testing.T) {
	t.Parallel()

	extra := "*.extra filter=upper\n*.plain text eol=crlf\n"

	cases := map[string]func(t *testing.T, repo *gittest.Repo){
		"nothing set": func(*testing.T, *gittest.Repo) {},
		"filters":     func(t *testing.T, repo *gittest.Repo) { t.Helper(); useFilters(t, repo) },
		"filter that fails and is not required": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "filter.upper.smudge", "echo half; exit 1")
			repo.Git("config", "filter.process.process", "no-such-program-of-womm")
		},
		"filter with a hostile command": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "filter.upper.smudge", "echo \"$(echo 'a  b')\" '\"' \\\\ ; # ;x\n cat; pwd >/dev/null &&\techo end")
		},
		"filter of the commit": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "filter.upper.smudge", "cat ./a -")
		},
		"info/attributes": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			useFilters(t, repo)
			write(t, filepath.Join(repo.Dir(), ".git", "info", "attributes"), extra)
		},
		"attributes file": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			useFilters(t, repo)

			path := filepath.Join(gittest.TempDir(t), "attributes")
			write(t, path, extra)
			repo.Git("config", "core.attributesFile", path)
		},
		"attributes file is a folder": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Git("config", "core.attributesFile", gittest.TempDir(t))
		},
		"attributes file is under a file": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "core.attributesFile", repo.Dir()+"/a/b")
		},
		"attributes file is missing": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Git("config", "core.attributesFile", gittest.TempDir(t)+"/missing")
		},
		"no attributes file": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "core.attributesFile", os.DevNull)
		},
		"attributes file in the commit": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			write(t, filepath.Join(repo.Dir(), "rules"), "*.extra text eol=crlf\n")
			repo.Git("config", "core.attributesFile", "./rules")
		},
		"project wins over the developer": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "--global", "core.autocrlf", "true")
			repo.Git("config", "core.autocrlf", "false")
		},
		"project empties the developer's": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "--global", "filter.upper.smudge", "tr a-z A-Z")
			repo.Git("config", "--global", "core.attributesFile", "/dev/null")
			repo.Git("config", "filter.upper.smudge", "")
			repo.Git("config", "core.attributesFile", "")
		},
		"names without a value": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			file, err := os.OpenFile(filepath.Join(repo.Dir(), ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
			must(t, err)

			_, err = file.WriteString("[core]\n\tautocrlf\n\teol\n[filter \"upper\"]\n\trequired\n\tsmudge = tr a-z A-Z\n\tclean = tr A-Z a-z\n")
			must(t, err, file.Close())
		},
		"included for the folder": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			path := filepath.Join(gittest.TempDir(t), "included")
			write(t, path, "[core]\n\tautocrlf = true\n[filter \"upper\"]\n\tsmudge = tr a-z A-Z\n")
			repo.Git("config", "--global", "includeIf.gitdir:"+repo.Dir()+"/.path", path)
		},
		// These change how git works, but none of the bytes.
		"settings left behind": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "core.autocrlf", "true")
			repo.Git("config", "core.bigFileThreshold", "1")
			repo.Git("config", "core.safecrlf", "true")
			repo.Git("config", "core.checkStat", "minimal")
			repo.Git("config", "core.trustctime", "false")
			repo.Git("config", "checkout.workers", "4")
			repo.Git("config", "checkout.thresholdForParallelism", "1")
			repo.Git("config", "core.checkRoundtripEncoding", "UTF-16LE")
			repo.Git("config", "i18n.commitEncoding", "ISO-8859-1")
			repo.Git("config", "merge.default", "none")
			repo.Git("config", "merge.none.driver", "false")
		},
	}

	for _, autocrlf := range []string{"true", "input", "false"} {
		for _, eol := range []string{"lf", "crlf", "native"} {
			// Git refuses a repository where these two disagree.
			if autocrlf == "input" && eol == "crlf" {
				continue
			}

			cases["autocrlf "+autocrlf+", eol "+eol] = func(_ *testing.T, repo *gittest.Repo) {
				repo.Git("config", "core.autocrlf", autocrlf)
				repo.Git("config", "core.eol", eol)
			}
		}
	}

	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit := convertible(t)
			set(t, repo)

			source := sourceOf(t, repo)

			var made *Copy

			gittest.AssertUnchanged(t, repo.Dir(), func() { made = created(t, source, commit) })

			dir := filepath.Join(gittest.TempDir(t), "worktree")
			repo.Git("worktree", "add", "--quiet", "--detach", dir, commit)

			check := inCopy(t, made)

			assertSameFiles(t, made.Path(), dir)

			if got, want := freshStatus(t, check, made.Path()), freshStatus(t, repo, dir); got != want {
				t.Errorf("git status in the copy says %q, and %q in a worktree", got, want)
			}
		})
	}
}

// A new worktree is on no branch, so this compares with the project's own files.
func TestSettingsOfTheBranch(t *testing.T) {
	t.Parallel()

	for name, branch := range map[string]string{"project is on the branch": "special", "only a new repository would be": "main"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit := convertible(t)
			repo.Git("symbolic-ref", "HEAD", "refs/heads/special")
			repo.Git("update-ref", "HEAD", commit)
			repo.Git("read-tree", commit)

			path := filepath.Join(gittest.TempDir(t), "included")
			write(t, path, "[core]\n\tautocrlf = true\n")
			repo.Git("config", "--global", "init.defaultBranch", "main")
			repo.Git("config", "--global", "includeIf.onbranch:"+branch+".path", path)

			made := created(t, sourceOf(t, repo), commit)

			writeAgain(t, repo)
			assertSameFiles(t, made.Path(), repo.Dir())
		})
	}
}

func TestSettingsOfLinkedWorktree(t *testing.T) {
	t.Parallel()

	repo, commit := convertible(t)
	repo.Git("config", "extensions.worktreeConfig", "true")
	useFilters(t, repo)
	write(t, filepath.Join(repo.Dir(), ".git", "info", "attributes"), "*.extra filter=upper\n")

	other := repo.AddWorktree("other")
	other.Git("config", "--worktree", "core.autocrlf", "true")
	other.Git("read-tree", commit)
	writeAgain(t, other)

	assertSameFiles(t, created(t, sourceOf(t, other), commit).Path(), other.Dir())
}

// Without the settings in the copy, git would take the files for changed.
func TestGitInCopyKnowsTheSettings(t *testing.T) {
	t.Parallel()

	repo, commit := convertible(t)
	useFilters(t, repo)

	check := inCopy(t, created(t, sourceOf(t, repo), commit))

	if got := freshStatus(t, check, check.Dir()); strings.Contains(got, "unix.upper") {
		t.Errorf("git status names a filtered file: %q", got)
	}

	if got := freshStatus(t, check, check.Dir(), "-c", "filter.upper.clean=cat"); !strings.Contains(got, "unix.upper") {
		t.Errorf("git status says %q without the filter, so this test proves nothing", got)
	}
}

func TestOtherSettingsStayBehind(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]string{
		"core.symlinks": "false", "core.fileMode": "false", "core.ignoreCase": "true", "core.precomposeUnicode": "true",
		"core.sparseCheckout": "true", "core.sparseCheckoutCone": "true", "core.worktree": "", "core.hooksPath": "/hooks",
		"core.fsmonitor": "true", "core.safecrlf": "true", "core.bigFileThreshold": "1", "core.checkStat": "minimal",
		"core.trustctime": "false", "core.protectNTFS": "false", "core.protectHFS": "false", "core.quotePath": "false",
		"core.checkRoundtripEncoding": "UTF-16", "core.longpaths": "true", "checkout.workers": "4",
		"i18n.commitEncoding": "UTF-8", "merge.a.driver": "false", "diff.a.textconv": "cat", "attr.tree": "HEAD",
		"remote.origin.url": "/nowhere", "credential.helper": "cache", "user.signingKey": "key", "commit.gpgSign": "true",
		"alias.st": "status", "include.path": "nowhere", "filter.clean": "cat", "filter.a.other": "b", "filter.a.cleaner": "cat", "core.eol2": "lf",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := sample(t)
			head := repo.Git("rev-parse", "HEAD")

			if name == "core.worktree" {
				value = repo.Dir()
			}

			// Git writes some of these itself, from what it finds out about the disk,
			// and will do so in the copy too.
			setting := strings.ToLower(name) + "="
			if strings.Contains(repo.Git("config", "--local", "--list"), setting+value) {
				value = "false"
			}

			repo.Git("config", name, value)
			write(t, filepath.Join(repo.Dir(), ".git", "info", "sparse-checkout"), "/a\n")

			made := created(t, sourceOf(t, repo), head)
			assertHolds(t, made.Path(), ".git", "a", "link", "run.sh", "src")

			listed := inCopy(t, made).Git("config", "--local", "--list")
			if strings.Contains(listed, setting+value) {
				t.Errorf("the copy has the setting: %s", listed)
			}
		})
	}
}

func TestValuesSurviveExactly(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]string{
		"line breaks": "a\n\nb\n", "spaces": "  a  ", "quotes": `"a' \" \\n`, "comments": "a # b ; c", "dash": "--global", "tab": "\ta\t",
		"not UTF-8": "\xff\xfe", "shell": "$(exit 1)`exit`${HOME}", "empty": "", "long": strings.Repeat("ab ", 20000),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const setting = "filter.An \"odd\" [name]\\.=.clean"

			repo := sample(t)
			repo.Git("config", setting, value)

			source := sourceOf(t, repo)
			tested := exact(t, source, repo.Git("rev-parse", "HEAD"))
			want := repo.Git("config", "--null", "--get", setting)

			made, err := Create(t.Context(), source, tested)
			must(t, err)
			assertGit(t, inCopy(t, made), want, "config", "--local", "--null", "--get", setting)
		})
	}
}

// Git before 2.43 writes this value without its last character.
func TestValueThatOldGitLoses(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	head := repo.Git("rev-parse", "HEAD")

	file, err := os.OpenFile(repo.Dir()+"/.git/config", os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)

	_, err = file.WriteString("[filter \"a\"]\n\tclean = \"cat\r\"\n")
	must(t, err, file.Close())

	if got := repo.Git("config", "--null", "filter.a.clean"); got != "cat\r\x00" {
		t.Fatalf("the project's value is %q, so this test proves nothing", got)
	}

	source := sourceOf(t, repo)

	made, err := Create(t.Context(), source, exact(t, source, head))
	if errors.Is(err, ErrSetting) {
		return
	}

	must(t, err)
	assertGit(t, inCopy(t, made), "cat\r\x00", "config", "--null", "filter.a.clean")
}

// pipe makes a named pipe that lets go of whoever opens it to read, as an empty
// file would, so that wrong code fails its test and does not hang. It says
// whether anybody has opened it.
func pipe(t *testing.T, path string) (opened *atomic.Bool) {
	t.Helper()
	must(t, syscall.Mkfifo(path, 0o600))

	// Links to the pipe keep working if the code under test removes one.
	own := filepath.Join(gittest.TempDir(t), "pipe")
	must(t, os.Link(path, own))

	var over atomic.Bool

	opened = new(atomic.Bool)

	ended := make(chan struct{})

	go func() {
		defer close(ended)

		for !over.Load() {
			// This waits until somebody reads.
			writer, err := os.OpenFile(own, os.O_WRONLY, 0) //nolint:gosec // The test made it.
			if err != nil {
				return
			}

			// The reader waits for the end, so it cannot be ahead of this.
			if !over.Load() {
				opened.Store(true)
			}

			_ = writer.Close()
		}
	}()

	t.Cleanup(func() {
		over.Store(true)

		reader, err := os.OpenFile(own, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // The test made it.
		if err != nil {
			t.Error(err)

			return
		}

		<-ended

		_ = reader.Close()
	})

	return opened
}

func TestOpeningDoesNotWait(t *testing.T) {
	t.Parallel()

	var flags int

	_, _ = openAttributes(func(_ string, flag int, _ fs.FileMode) (*os.File, error) {
		flags = flag

		return nil, fs.ErrNotExist
	}, "")

	if flags != os.O_RDONLY|syscall.O_NONBLOCK {
		t.Errorf("flags = %#x, want reading only, without waiting", flags)
	}
}

func TestSettingsThatCannotBeCarried(t *testing.T) {
	t.Parallel()

	inProject := func(path string) func(t *testing.T, repo *gittest.Repo) {
		return func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			write(t, filepath.Join(repo.Dir(), path), "* text\n")
			repo.Git("config", "core.attributesFile", path)
		}
	}

	for name, test := range map[string]struct {
		set  func(t *testing.T, repo *gittest.Repo)
		says string
	}{
		"attributes file is a pipe": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			path := filepath.Join(t.TempDir(), "pipe")
			pipe(t, path)
			repo.Git("config", "core.attributesFile", path)
		}, "pipe"},
		"info/attributes is a pipe": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			must(t, os.MkdirAll(repo.Dir()+"/.git/info", 0o700))
			pipe(t, repo.Dir()+"/.git/info/attributes")
		}, "info/attributes"},
		"attributes file is not in the commit": {inProject("untracked"), `"untracked"`},
		"attributes file is in the git folder": {inProject(".git/attributes"), `".git/attributes"`},
		"value is too long": {func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "filter.a.clean", strings.Repeat("a", maxValue+1))
		}, "filter.a.clean"},
		"command has no value": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			file, err := os.OpenFile(repo.Dir()+"/.git/config", os.O_APPEND|os.O_WRONLY, 0)
			must(t, err)

			_, err = file.WriteString("[filter \"a\"]\n\tsmudge\n")
			must(t, err, file.Close())
		}, "filter.a.smudge"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := sample(t)
			source := sourceOf(t, repo)
			tested := exact(t, source, repo.Git("rev-parse", "HEAD"))
			test.set(t, repo)

			err := refused(t, source, tested, ErrSetting)
			assertSays(t, err, test.says)

			if len(err.Error()) > 1000 {
				t.Errorf("the error has %d bytes", len(err.Error()))
			}
		})
	}
}

// The developer's own file can say something about the copy's place alone.
func TestSettingOnlyInTheCopy(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	tested := exact(t, source, repo.Git("rev-parse", "HEAD"))

	place, err := source.Storage.CopyPath()
	must(t, err)

	path := filepath.Join(gittest.TempDir(t), "included")
	write(t, path, "[core]\n\tautocrlf = true\n")
	repo.Git("config", "--global", "includeIf.gitdir:"+place+"/.path", path)

	err = refused(t, source, tested, ErrSetting)
	assertSays(t, err, "core.autocrlf")

	if strings.Contains(err.Error(), "could not make") {
		t.Errorf("error = %v, which also blames the disk", err)
	}
}

func TestUnusableFilter(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		settings map[string]string
		want     error
		says     []string
	}{
		"required without a command":     {map[string]string{"required": "yes"}, ErrFilter, []string{`"dir/windows.upper"`, `"upper"`}},
		"required with clean alone":      {map[string]string{"required": "true", "clean": "cat"}, ErrCheckout, []string{"windows.upper", "filter upper"}},
		"required with an empty command": {map[string]string{"required": "true", "smudge": ""}, ErrCheckout, []string{"windows.upper", "filter upper"}},
		"required and not found":         {map[string]string{"required": "true", "smudge": "no-such-program-of-womm"}, ErrCheckout, []string{"no-such-program-of-womm", "windows.upper", "filter upper"}},
		"process that is not found":      {map[string]string{"required": "true", "process": "no-such-program-of-womm"}, ErrCheckout, []string{"no-such-program-of-womm", "windows.upper"}},
		// As a tool does that keeps its keys in the project's git folder.
		"key is in the project": {map[string]string{"required": "true", "smudge": `cat "$(git rev-parse --git-dir)/key" -`}, ErrCheckout, []string{"key", "windows.upper"}},
		"not required":          {map[string]string{"required": "false"}, nil, nil},
		"smudge alone":          {map[string]string{"required": "true", "smudge": "cat"}, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit := convertible(t)
			write(t, filepath.Join(repo.Dir(), ".git", "key"), "the key\n")

			for setting, value := range test.settings {
				repo.Git("config", "filter.upper."+setting, value)
			}

			source := sourceOf(t, repo)
			if test.want == nil {
				_ = created(t, source, commit)

				return
			}

			assertSays(t, refused(t, source, exact(t, source, commit), test.want), test.says...)
		})
	}
}

func TestUnusableFilterThatNothingUses(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitattributes", "link filter=missing\nrun.sh filter=changing\n")
	head := repo.Commit("a link is never filtered")
	// Only the attributes of the commit count.
	repo.Git("config", "filter.changing.smudge", "mkdir -p src; echo '* filter=missing' >src/.gitattributes; cat")
	repo.Git("config", "filter.missing.required", "true")

	_ = created(t, sourceOf(t, repo), head)
}

// A failure here must not look like a project without settings.
func TestSettingsCannotBeRead(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	write(t, repo.Dir()+"/.git/config", "[")

	carried, err := source.conversion(t.Context(), nil)
	if _, ok := errors.AsType[*git.CommandError](err); !ok {
		t.Errorf("conversion = %v, %v, want git's error", carried, err)
	}

	_, err = openAttributes(func(string, int, fs.FileMode) (*os.File, error) { return nil, syscall.EACCES }, "attributes")
	if !errors.Is(err, syscall.EACCES) {
		t.Errorf("error = %v, want the system's", err)
	}
}

func TestCopyWithoutSettingIsNotUsed(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)

	folder, err := Claim(t.Context(), source.Storage)
	must(t, err)

	// Git refuses such a name.
	carried := &conversion{values: map[string]string{"filter.a\nb.clean": "cat"}}

	err = source.fill(t.Context(), repo.Git("rev-parse", "HEAD"), nil, carried, folder)
	if _, ok := errors.AsType[*git.CommandError](err); !ok {
		t.Errorf("error = %v, want git's", err)
	}

	must(t, folder.Remove(t.Context()))
}

func TestSettingCannotBeWritten(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)

	place := gittest.New(t)
	must(t, os.Mkdir(place.Dir()+"/.git/config.lock", 0o700))

	carried := &conversion{values: map[string]string{"filter.a.clean": "secret"}}
	copied := source.Git.Bare(filepath.Join(place.Dir(), ".git"))

	err := carried.apply(t.Context(), copied)
	assertSays(t, err, "filter.a.clean")

	if _, ok := errors.AsType[*git.CommandError](err); !ok || strings.Contains(err.Error(), "secret") {
		t.Errorf("error = %v, want git's own without the value", err)
	}
}
