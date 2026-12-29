package cleancopy

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/runenv"
)

const actAsFilter = "WOMM_TEST_ACT_AS_FILTER"

func TestMain(m *testing.M) {
	if os.Getenv(actAsFilter) == "" {
		os.Exit(run(m))
	}

	// It ends when git closes its input. This is for a git that never does.
	time.AfterFunc(time.Minute, func() { os.Exit(1) })

	if err := filterFiles(bufio.NewReader(os.Stdin), os.Stdout); err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(m *testing.M) int {
	var err error

	models, err = os.MkdirTemp("", "womm-cleancopy")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}
	defer func() { _ = os.RemoveAll(models) }()

	return m.Run()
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

var manyKinds = model{name: "kinds"}

// convertible commits files of every kind that git can convert, with exactly the
// bytes given here.
func convertible(t *testing.T) (repo *gittest.Repo, commit string) {
	t.Helper()

	repo = manyKinds.copied(t, func(repo *gittest.Repo) string {
		filled(t, repo)
		commitKinds(repo)

		return repo.Git("rev-parse", "convertible")
	})

	return repo, manyKinds.commit
}

func commitKinds(repo *gittest.Repo) {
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
	add("no-text", "100644", "* -text\n")

	repo.GitInput([]byte(stream.String()), "fast-import", "--quiet")
}

// configure adds lines to the project's configuration, without starting git.
func configure(t *testing.T, repo *gittest.Repo, lines string) {
	t.Helper()

	file, err := os.OpenFile(filepath.Join(repo.Dir(), ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)

	_, err = file.WriteString(lines)
	must(t, err, file.Close())
}

// processFilter is the command that runs this program as a filter. Without the
// second variable the race detector would make it wait a second at its end.
func processFilter(t *testing.T) string {
	t.Helper()

	program, err := os.Executable()
	must(t, err)

	return actAsFilter + "=1 GORACE=atexit_sleep_ms=0 '" + program + "'"
}

func useFilters(t *testing.T, repo *gittest.Repo) {
	t.Helper()

	configure(t, repo, "[filter \"upper\"]\n\tclean = tr A-Z a-z\n\tsmudge = tr a-z A-Z\n\trequired = true\n"+
		"[filter \"process\"]\n\tprocess = "+processFilter(t)+"\n\trequired = true\n")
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

// touched is the last time that freshStatus gave to files.
var touched atomic.Int64

// freshStatus makes git read every file again. Without that, what it reports
// depends on when it last did. No index can know the times that this gives.
func freshStatus(t *testing.T, repo *gittest.Repo, dir string, args ...string) string {
	t.Helper()

	next := time.Unix(touched.Add(1), 0)

	for name := range contents(t, dir) {
		path := filepath.Join(dir, name)

		info, err := os.Lstat(path)
		must(t, err)

		if info.Mode().IsRegular() {
			must(t, os.Chtimes(path, next, next))
		}
	}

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
			configure(t, repo, "[filter \"upper\"]\n\tsmudge = \"echo half; exit 1\"\n")
			configure(t, repo, "[filter \"process\"]\n\tprocess = no-such-program-of-womm\n")
		},
		"filter with a hostile command": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "filter.upper.smudge", "echo \"$(echo 'a  b')\" '\"' \\\\ ; # ;x\n cat; pwd >/dev/null &&\techo end")
		},
		"filter of the commit": func(_ *testing.T, repo *gittest.Repo) {
			configure(t, repo, "[filter \"upper\"]\n\tsmudge = cat ./a -\n")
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
			configure(t, repo, "[core]\n\tattributesFile = "+path+"\n")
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
		// It is on the disk when womm looks, and was not when git looked.
		"attributes file in the commit that converts nothing": func(_ *testing.T, repo *gittest.Repo) {
			configure(t, repo, "[core]\n\tautocrlf = true\n\tattributesFile = no-text\n")
		},
		"project wins over the developer": func(_ *testing.T, repo *gittest.Repo) {
			repo.Git("config", "--global", "core.autocrlf", "true")
			repo.Git("config", "core.autocrlf", "false")
		},
		"project empties the developer's": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			repo.Git("config", "--global", "filter.upper.smudge", "tr a-z A-Z")
			repo.Git("config", "--global", "core.attributesFile", "/dev/null")
			repo.Git("config", "--global", "attr.tree", "convertible")
			configure(t, repo, "[filter \"upper\"]\n\tsmudge =\n[core]\n\tattributesFile =\n[attr]\n\ttree =\n")
		},
		"names without a value": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			configure(t, repo, "[core]\n\tautocrlf\n\teol\n[filter \"upper\"]\n\trequired\n\tsmudge = tr a-z A-Z\n\tclean = tr A-Z a-z\n")
		},
		"included for the folder": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			path := filepath.Join(gittest.TempDir(t), "included")
			write(t, path, "[core]\n\tautocrlf = true\n[filter \"upper\"]\n\tsmudge = tr a-z A-Z\n")
			repo.Git("config", "--global", "includeIf.gitdir:"+repo.Dir()+"/.path", path)
		},
		// These change how git works, but none of the bytes.
		"settings left behind": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			configure(t, repo, "[core]\n\tautocrlf = true\n\tbigFileThreshold = 1\n\tsafecrlf = true\n\tcheckStat = minimal\n\ttrustctime = false\n"+
				"\tcheckRoundtripEncoding = UTF-16LE\n[checkout]\n\tworkers = 4\n\tthresholdForParallelism = 1\n"+
				"[i18n]\n\tcommitEncoding = ISO-8859-1\n[merge]\n\tdefault = none\n[merge \"none\"]\n\tdriver = false\n")
		},
		// Versions that do not know optional paths take this for a relative one.
		"optional attributes file is missing": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			configure(t, repo, "[core]\n\tattributesFile = :(optional)"+gittest.TempDir(t)+"/missing\n")
		},
		"optional attributes file": func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			path := filepath.Join(gittest.TempDir(t), "attributes")
			write(t, path, extra)
			configure(t, repo, "[core]\n\tattributesFile = :(optional)"+path+"\n")
		},
	}

	for _, autocrlf := range []string{"true", "input", "false"} {
		for _, eol := range []string{"lf", "crlf", "native"} {
			// Git goes by the second setting only if the first is false.
			if autocrlf != "false" && eol != "crlf" {
				continue
			}

			cases["autocrlf "+autocrlf+", eol "+eol] = func(t *testing.T, repo *gittest.Repo) {
				t.Helper()
				configure(t, repo, "[core]\n\tautocrlf = "+autocrlf+"\n\teol = "+eol+"\n")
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

	repo := sample(t)
	head := plain.commit
	own := "\n" + repo.Git("config", "--local", "--list") + "\n"

	var (
		lines  strings.Builder
		others []string
	)

	for name, value := range map[string]string{
		"core.symlinks": "false", "core.fileMode": "false", "core.ignoreCase": "true", "core.precomposeUnicode": "true",
		"core.sparseCheckout": "true", "core.sparseCheckoutCone": "true", "core.hooksPath": "/hooks",
		"core.fsmonitor": "true", "core.safecrlf": "true", "core.bigFileThreshold": "1", "core.checkStat": "minimal",
		"core.trustctime": "false", "core.protectNTFS": "false", "core.protectHFS": "false", "core.quotePath": "false",
		"core.checkRoundtripEncoding": "UTF-16", "core.longpaths": "true", "checkout.workers": "4",
		"i18n.commitEncoding": "UTF-8", "merge.a.driver": "false", "diff.a.textconv": "cat",
		"remote.origin.url": "/nowhere", "credential.helper": "cache", "user.signingKey": "key", "commit.gpgSign": "true",
		"alias.st": "status", "include.path": "nowhere", "filter.clean": "cat", "filter.a.other": "b", "filter.a.cleaner": "cat", "core.eol2": "lf",
		"x.core.eol": "crlf",
	} {
		// Git writes some of these itself, from what it finds out about the disk,
		// and will do so in the copy too.
		setting := "\n" + strings.ToLower(name) + "="
		if strings.Contains(own, setting+value+"\n") {
			value = "false"
		}

		first, last := strings.Index(name, "."), strings.LastIndex(name, ".")
		section := name[:first]

		if first != last {
			section += ` "` + name[first+1:last] + `"`
		}

		fmt.Fprintf(&lines, "[%s]\n\t%s = %s\n", section, name[last+1:], value)

		others = append(others, setting+value+"\n")
	}

	configure(t, repo, lines.String())
	write(t, filepath.Join(repo.Dir(), ".git", "info", "sparse-checkout"), "/a\n")

	inProject := "\n" + repo.Git("config", "--local", "--list") + "\n"
	made := created(t, sourceOf(t, repo), head)
	listed := "\n" + inCopy(t, made).Git("config", "--local", "--list") + "\n"

	assertHolds(t, made.Path(), ".git", "a", "link", "run.sh", "src")

	for _, setting := range others {
		if !strings.Contains(inProject, setting) {
			t.Errorf("the project has no %q, so this proves nothing", setting)
		}

		if strings.Contains(listed, setting) {
			t.Errorf("the copy has %q", setting)
		}
	}
}

// This one keeps git from working in the project like the others do.
func TestOtherWorkTreeStaysBehind(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Git("config", "core.worktree", repo.Dir())

	made := created(t, sourceOf(t, repo), plain.commit)

	assertHolds(t, made.Path(), ".git", "a", "link", "run.sh", "src")
	assertGit(t, inCopy(t, made), made.Path(), "rev-parse", "--show-toplevel")
}

func TestValuesSurviveExactly(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	want := make(map[string]string)

	for name, value := range map[string]string{
		"line breaks": "a\n\nb\n", "spaces": "  a  ", "quotes": `"a' \" \\n`, "comments": "a # b ; c", "dash": "--global", "tab": "\ta\t",
		"not UTF-8": "\xff\xfe", "shell": "$(exit 1)`exit`${HOME}", "empty": "", "long": strings.Repeat("ab  ", 16<<10),
	} {
		setting := `filter.An "odd" [name]\.=` + name + ".clean"
		want[setting] = value

		repo.Git("config", setting, value)
	}

	made := created(t, sourceOf(t, repo), plain.commit)

	found := make(map[string]string)

	for record := range strings.SplitSeq(inCopy(t, made).Git("config", "--local", "--null", "--get-regexp", `^filter\.`), "\x00") {
		if name, value, ok := strings.Cut(record, "\n"); ok {
			found[name] = value
		}
	}

	if !maps.Equal(found, want) {
		t.Errorf("the copy has %.500q, want %.500q", found, want)
	}
}

// A check gets few of the developer's variables, and none that starts with GIT_
// unless the config names it.
func TestStatusInCheck(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	write(t, filepath.Join(folder, "git", "config"), "[core]\n\tautocrlf = true\n")

	// A check gets none of these variables.
	for name, settings := range map[string][]string{
		"setting in the environment": {"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.autocrlf", "GIT_CONFIG_VALUE_0=true"},
		"folder with a config file":  {"XDG_CONFIG_HOME=" + folder},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit := convertible(t)
			useFilters(t, repo)

			// This names the only global file, so git would not look for another.
			environ := slices.DeleteFunc(slices.Clone(repo.Environ()), func(variable string) bool {
				return strings.HasPrefix(variable, "GIT_CONFIG_GLOBAL=")
			})

			assertStatusInCheck(t, repo, commit, append(environ, settings...))
		})
	}
}

// assertStatusInCheck compares git status in a check with that in a worktree.
// The environment turns core.autocrlf on.
func assertStatusInCheck(t *testing.T, repo *gittest.Repo, commit string, environ []string) {
	t.Helper()

	made := created(t, sourceWith(t, repo, t.TempDir(), environ), commit)

	id, err := runenv.NewRunID()
	must(t, err)

	forCheck, err := runenv.New(environ, config.Env{}, nil, runenv.Run{ID: id, Root: made.Path()})
	must(t, err)

	status := func(dir string, environ []string) string {
		var printed string

		for _, args := range [][]string{{"read-tree", "HEAD"}, {"status", "--porcelain"}} {
			command := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // The arguments are above.
			command.Dir, command.Env = dir, environ

			output, commandErr := command.Output()
			must(t, commandErr)

			printed = string(output)
		}

		return printed
	}

	dir := filepath.Join(gittest.TempDir(t), "worktree")
	repo.Git("-c", "core.autocrlf=true", "worktree", "add", "--quiet", "--detach", dir, commit)
	assertSameFiles(t, made.Path(), dir)

	want := status(dir, environ)
	if got := status(made.Path(), forCheck.Variables()); got != want {
		t.Errorf("git status in a check says %q, and %q in a worktree", got, want)
	}
}

func TestDifferent(t *testing.T) {
	t.Parallel()

	want := map[string]string{"a": "1", "b": ""}

	for name, found := range map[string]map[string]string{
		"":  {"a": "1", "b": ""},
		"a": {"a": "2", "b": ""},
		"b": {"a": "1"},
		"c": {"a": "1", "b": "", "c": ""},
	} {
		if got := different(want, found); got != name {
			t.Errorf("different(%v, %v) = %q, want %q", want, found, got, name)
		}
	}
}

// Git before 2.43 writes this value without its last character. It comes from the
// environment, so it is in force in the copy all the same.
func TestValueThatOldGitLoses(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceIn(t, repo, t.TempDir(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=filter.a.clean", "GIT_CONFIG_VALUE_0=cat\r")

	made, err := Create(t.Context(), source, exact(t, source, plain.commit))
	if errors.Is(err, ErrSetting) {
		assertSays(t, err, "filter.a.clean", "a newer git")

		return
	}

	must(t, err)
	assertGit(t, inCopy(t, made), "cat\r\x00", "config", "--local", "--null", "filter.a.clean")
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
			configure(t, repo, "[core]\n\tattributesFile = "+path+"\n")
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
			configure(t, repo, "[core]\n\tattributesFile = "+path+"\n")
		}, "pipe"},
		"info/attributes is a pipe": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			must(t, os.MkdirAll(repo.Dir()+"/.git/info", 0o700))
			pipe(t, repo.Dir()+"/.git/info/attributes")
		}, "info/attributes"},
		"attributes file is not in the commit": {inProject("untracked"), `"untracked"`},
		"attributes file is in the git folder": {inProject(".git/attributes"), `".git/attributes"`},
		"attributes file is outside": {func(_ *testing.T, repo *gittest.Repo) {
			configure(t, repo, "[core]\n\tattributesFile = ../rules\n")
		}, `"../rules"`},
		"optional attributes file is outside": {func(_ *testing.T, repo *gittest.Repo) {
			configure(t, repo, "[core]\n\tattributesFile = :(optional)src/../../rules\n")
		}, `"src/../../rules"`},
		"attributes file is a link to nothing": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()
			must(t, os.Symlink("nowhere", repo.Dir()+"/untracked"))
			repo.Git("config", "core.attributesFile", "untracked")
		}, `"untracked"`},
		"attributes file is a pipe at home": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			pipe(t, filepath.Join(homeOf(t, repo), "pipe"))
			repo.Git("config", "core.attributesFile", "~/pipe")
		}, "/pipe"},
		"attributes file is too large": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			path := filepath.Join(gittest.TempDir(t), "attributes")
			write(t, path, "")
			must(t, os.Truncate(path, maxFile))
			configure(t, repo, "[core]\n\tattributesFile = "+path+"\n")
		}, "100 MiB"},
		"info/attributes is too large": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			path := filepath.Join(repo.Dir(), ".git", "info", "attributes")
			write(t, path, "")
			must(t, os.Truncate(path, maxFile))
		}, "100 MiB"},
		"attributes from a tree":             {func(_ *testing.T, repo *gittest.Repo) { repo.Git("config", "attr.tree", "HEAD") }, "git config --local attr.tree"},
		"attributes from a tree, everywhere": {func(_ *testing.T, repo *gittest.Repo) { repo.Git("config", "--global", "attr.tree", "main") }, "git config --local attr.tree"},
		"command has no value": {func(t *testing.T, repo *gittest.Repo) {
			t.Helper()

			configure(t, repo, "[filter \"a\"]\n\tsmudge\n")
		}, "filter.a.smudge"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := sample(t)
			source := sourceOf(t, repo)
			test.set(t, repo)

			// Create does this before it makes anything.
			carried, err := source.conversion(t.Context(), nil)
			if carried != nil || !errors.Is(err, ErrSetting) {
				t.Errorf("conversion = %v, %v, want the error %v", carried, err, ErrSetting)
			}

			assertSays(t, err, test.says)

			if len(err.Error()) > 1000 {
				t.Errorf("the error has %d bytes", len(err.Error()))
			}
		})
	}
}

// This leads out of the home folder and back, which is the same place from
// everywhere.
func TestAttributesFileAtHome(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	home := homeOf(t, repo)

	write(t, filepath.Join(home, "rules"), "a -text\n")
	repo.Git("config", "core.attributesFile", "~/../../"+filepath.Base(filepath.Dir(home))+"/"+filepath.Base(home)+"/rules")

	source := sourceOf(t, repo)

	if _, err := source.conversion(t.Context(), nil); err != nil {
		t.Error(err)
	}
}

// homeOf is the folder of the global file, which is never the real home folder.
func homeOf(t *testing.T, repo *gittest.Repo) string {
	t.Helper()

	global := repo.Git("config", "--global", "--show-origin", "--get", "maintenance.auto")
	home := filepath.Dir(strings.TrimPrefix(strings.Fields(global)[0], "file:"))

	if !strings.HasPrefix(home, os.TempDir()) {
		t.Fatalf("the home folder is %q, which the test did not make", home)
	}

	return home
}

func TestSettingsStopCreate(t *testing.T) {
	t.Parallel()

	for name, line := range map[string]string{
		"attr.tree":      "[attr]\n\ttree = HEAD\n",
		"filter.a.clean": "[filter \"a\"]\n\tclean = " + strings.Repeat("a", 64<<10+1) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := sample(t)
			configure(t, repo, line)

			source := sourceOf(t, repo)

			err := refused(t, source, exact(t, source, plain.commit), ErrSetting)
			assertSays(t, err, name)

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
	tested := exact(t, source, plain.commit)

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

func TestUnusableFilter(t *testing.T) { //nolint:tparallel // The cases share a project.
	t.Parallel()

	repo, commit := convertible(t)
	write(t, filepath.Join(repo.Dir(), ".git", "key"), "the key\n")

	configFile := filepath.Join(repo.Dir(), ".git", "config")
	original, err := os.ReadFile(configFile) //nolint:gosec // The test made it.
	must(t, err)

	source := sourceOf(t, repo)
	tested := exact(t, source, commit)

	for name, test := range map[string]struct { //nolint:paralleltest // The cases share a project.
		settings map[string]string
		want     error
		says     []string
	}{
		"optional without a command":     {map[string]string{"required": "false"}, nil, nil},
		"required without a command":     {map[string]string{"required": "yes"}, ErrFilter, []string{`"dir/windows.upper"`, `"upper"`}},
		"required with clean alone":      {map[string]string{"required": "true", "clean": "cat"}, ErrCheckout, []string{"windows.upper", "filter upper"}},
		"required with an empty command": {map[string]string{"required": "true", "smudge": ""}, ErrCheckout, []string{"windows.upper", "filter upper"}},
		"required and not found":         {map[string]string{"required": "true", "smudge": "no-such-program-of-womm"}, ErrCheckout, []string{"no-such-program-of-womm", "windows.upper", "filter upper"}},
		"process that is not found":      {map[string]string{"required": "true", "process": "no-such-program-of-womm"}, ErrCheckout, []string{"no-such-program-of-womm", "windows.upper"}},
		// As a tool does that keeps its keys in the project's git folder.
		"key is in the project": {map[string]string{"required": "true", "smudge": `cat "$(git rev-parse --git-dir)/key" -`}, ErrCheckout, []string{"key", "windows.upper"}},
		"smudge alone":          {map[string]string{"required": "true", "smudge": "cat"}, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			lines := "[filter \"upper\"]\n"
			for setting, value := range test.settings {
				lines += "\t" + setting + " = " + strings.ReplaceAll(value, `"`, `\"`) + "\n"
			}

			write(t, configFile, string(original)+lines)

			if test.want == nil {
				must(t, created(t, source, commit).Remove(t.Context()))

				return
			}

			assertSays(t, refused(t, source, tested, test.want), test.says...)
		})
	}
}

func TestUnusableFilterThatNothingUses(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitattributes", "link filter=missing\nrun.sh filter=changing\n")
	head := repo.Commit("a link is never filtered")
	configure(t, repo, "[filter \"missing\"]\n\trequired = true\n[filter \"\"]\n\trequired = true\n[filter \"unspecified\"]\n\trequired = true\n")

	source := sourceOf(t, repo)
	_ = created(t, source, head)

	// Only the attributes of the commit count, so this is no unusable filter.
	configure(t, repo, "[filter \"changing\"]\n\tsmudge = \"mkdir -p src; echo '* filter=missing' >src/.gitattributes; cat\"\n")
	assertSays(t, refused(t, source, exact(t, source, head), ErrAltered), `"src/.gitattributes"`)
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

	// Git cannot tell which file this is.
	unknown := sample(t)
	source = sourceOf(t, unknown)
	configure(t, unknown, "[core]\n\tattributesFile = ~womm-has-no-such-user/file\n")

	carried, err = source.conversion(t.Context(), nil)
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

	err = source.fill(t.Context(), plain.commit, nil, carried, folder)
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

	err := carried.apply(t.Context(), copied, nil)
	assertSays(t, err, "filter.a.clean")

	if _, ok := errors.AsType[*git.CommandError](err); !ok || strings.Contains(err.Error(), "secret") {
		t.Errorf("error = %v, want git's own without the value", err)
	}
}
