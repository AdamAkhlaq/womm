package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// linked is a project whose folder lies on another disk, so to speak, and is
// reached through links in the developer's home folder:
//
//	disk/work/project    the repository, on the branch main
//	disk/work/other      a linked worktree of it, on the branch other
//	disk/work/separate   its git directory is disk/store
//	disk/work/dotgit     its .git is a link to disk/dotgit
//	disk/work/named      its core.worktree names its own folder
//	home/work            a link to disk/work
//	home/project         a link to disk/work/project
//	home/near/project    another link to it
type linked struct {
	*gittest.Repo

	disk, home, commit string
}

// conditions are the names of the conditional includes that each case is asked
// about. In the text, HOME and DISK stand for the two folders.
var conditions = map[string]string{
	"work":     "gitdir:~/work/",
	"stars":    "gitdir:~/work/**",
	"capitals": "gitdir/i:~/WORK/",
	"link":     "gitdir:~/project/",
	"exact":    "gitdir:~/project/.git",
	"near":     "gitdir:~/near/",
	"real":     "gitdir:DISK/work/",
	"branch":   "onbranch:main",
	"remote":   "hasconfig:remote.*.url:https://example.com/**",
}

func newLinked(t *testing.T) *linked {
	t.Helper()

	disk := gittest.TempDir(t)
	repo := gittest.NewIn(t, filepath.Join(disk, "work", "project"))
	repo.Write("sub/a.txt", "one\n")
	commit := repo.Commit("first")
	repo.Git("config", "remote.origin.url", "https://example.com/project.git")
	repo.Git("worktree", "add", "--quiet", "-b", "other", filepath.Join(disk, "work", "other"))
	repo.Git("init", "--quiet", "--initial-branch="+gittest.Branch, "--separate-git-dir="+filepath.Join(disk, "store"), filepath.Join(disk, "work", "separate"))
	repo.Git("init", "--quiet", "--initial-branch="+gittest.Branch, filepath.Join(disk, "work", "dotgit"))

	named := filepath.Join(disk, "work", "named")
	repo.Git("init", "--quiet", "--initial-branch="+gittest.Branch, named)
	repo.Git("-C", named, "config", "core.worktree", named)

	// Git resolves links in the home folder when it reads "~" in a condition.
	home, err := filepath.EvalSymlinks(valueOf(repo.Environ(), "HOME"))
	if err != nil {
		t.Fatal(err)
	}

	near := filepath.Join(home, "near")

	if err := errors.Join(
		os.Rename(filepath.Join(disk, "work", "dotgit", ".git"), filepath.Join(disk, "dotgit")),
		os.Symlink(filepath.Join(disk, "dotgit"), filepath.Join(disk, "work", "dotgit", ".git")),
		os.Mkdir(filepath.Join(disk, "work", "dotgit", "sub"), 0o700),
		os.Mkdir(filepath.Join(named, "sub"), 0o700),
		os.Mkdir(near, 0o700),
		os.Symlink(filepath.Join(disk, "work"), filepath.Join(home, "work")),
		os.Symlink(repo.Dir(), filepath.Join(home, "project")),
		os.Symlink(repo.Dir(), filepath.Join(near, "project")),
	); err != nil {
		t.Fatal(err)
	}

	made := &linked{Repo: repo, disk: disk, home: home, commit: commit}
	for name, condition := range conditions {
		made.include(t, "--global", strings.ReplaceAll(condition, "DISK", disk), "[womm]\n\tseen = "+name+"\n")
	}

	return made
}

// include makes the --global or the --local configuration include a file on a
// condition.
func (l *linked) include(t *testing.T, scope, condition, content string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "included")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	l.Git("config", scope, "--add", "includeIf."+condition+".path", path)
}

func valueOf(environ []string, name string) string {
	value := ""

	for _, variable := range environ {
		if after, found := strings.CutPrefix(variable, name+"="); found {
			value = after
		}
	}

	return value
}

// seen gives the conditions that hold, sorted.
func seen(t *testing.T, run func(command *Command) ([]byte, error)) []string {
	t.Helper()

	output, err := run(&Command{Args: []string{"config", "--get-all", "womm.seen"}})
	if err != nil {
		t.Fatal(err)
	}

	return slices.Sorted(strings.FieldsSeq(string(output)))
}

// This compares womm with git itself, started as a shell in the folder starts it.
// It cannot run beside other tests: each case changes the current folder and PWD.
func TestSettingsAreThoseOfTheShell(t *testing.T) {
	project := newLinked(t)
	worktree := []string{"real", "remote"}
	direct := append([]string{"branch"}, worktree...)
	through := func(names ...string) []string { return slices.Sorted(slices.Values(append(names, direct...))) }
	work := []string{"capitals", "stars", "work"}
	dotgit := slices.Sorted(slices.Values(append([]string{"branch"}, work...)))
	elsewhere := gittest.New(t)

	// The cases of make -C fail when the git on PATH is a shell script, because a
	// shell corrects PWD before it starts the real git.
	for _, test := range []struct {
		name, folder, pwd string
		want              []string
	}{
		{"direct", "DISK/work/project", "", direct},
		{"link above", "HOME/work/project", "", through(work...)},
		{"link itself", "HOME/project", "", through("exact", "link")},
		{"subfolder", "HOME/work/project/sub", "", direct},
		{"worktree", "HOME/work/other", "", worktree},
		{"separate git directory", "HOME/work/separate", "", []string{"branch"}},
		{".git is a link", "HOME/work/dotgit", "", dotgit},
		{".git is a link, subfolder", "HOME/work/dotgit/sub", "", []string{"branch", "real"}},
		{".git is a link, make -C", "HOME/work/dotgit/sub", "HOME/work/dotgit", dotgit},
		{"make -C", "HOME/work/project/sub", "HOME/work/project", through(work...)},
		{"make -C in a worktree", "DISK/work/other", "HOME/work", worktree},
		{"core.worktree", "HOME/work/named", "", []string{"branch", "capitals", "real", "stars", "work"}},
		{"core.worktree, make -C", "HOME/work/named/sub", "HOME/work/named", []string{"branch", "real"}},
		{"PWD unset", "HOME/work/project", "unset", direct},
		{"PWD is another folder", "HOME/work/project", "HOME", direct},
		{"PWD is another repository", "HOME/work/project", elsewhere.Dir(), direct},
		{"PWD is another way", "HOME/work/project", "HOME/near/project", through("near")},
		{"PWD with ..", "HOME/work/project", "HOME/near/../work/project", through("near")},
		{"PWD with .. after a link", "HOME/work/project", "HOME/near/project/../project", through("near")},
		{"PWD with a slash at the end", "HOME/project", "HOME/project/", through("exact", "link")},
	} {
		t.Run(test.name, func(t *testing.T) {
			place := strings.NewReplacer("DISK", project.disk, "HOME", project.home)
			folder, pwd := place.Replace(test.folder), place.Replace(test.pwd)

			t.Chdir(folder)

			switch pwd {
			case "":
				pwd = folder
			case "unset":
				pwd = ""
			}

			t.Setenv("PWD", pwd)

			git := find(t, append(project.Environ(), "PWD="+pwd))
			shell := seen(t, func(command *Command) ([]byte, error) { return git.Run(t.Context(), command) })

			repository, err := git.Discover(t.Context(), ".")
			if err != nil {
				t.Fatal(err)
			}

			gittest.AssertUnchanged(t, project.disk, func() {
				got := seen(t, func(command *Command) ([]byte, error) { return repository.Run(t.Context(), command) })
				if !slices.Equal(got, shell) || !slices.Equal(got, test.want) {
					t.Errorf("womm sees %v, git in the shell %v, want %v", got, shell, test.want)
				}
			})

			if strings.Contains(repository.Root+repository.GitDir+repository.CommonDir, project.home) {
				t.Errorf("%+v has a path with a link in it", repository)
			}
		})
	}
}

// Git takes a PWD of ".." from the project's top folder, where it leads to the
// outer repository. For womm it leads to the project.
func TestSettingsWithRelativePWD(t *testing.T) {
	outer := gittest.New(t)
	outer.Git("config", "womm.seen", "outer")

	inner := gittest.NewIn(t, filepath.Join(outer.Dir(), "inner"))
	inner.Git("config", "womm.seen", "inner")
	inner.Write("sub/a.txt", "")

	t.Chdir(filepath.Join(inner.Dir(), "sub"))
	t.Setenv("PWD", "..")

	repository, err := find(t, append(inner.Environ(), "PWD=..")).Discover(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}

	got := seen(t, func(command *Command) ([]byte, error) { return repository.Run(t.Context(), command) })
	if !slices.Equal(got, []string{"inner"}) {
		t.Errorf("womm sees the settings of %v, want those of inner", got)
	}
}

// Below the top folder git holds another path when the project sets
// core.worktree, and it ignores the setting anywhere else. Here .git is a link, so
// that a condition for the real folder shows which path it is.
func TestSettingsWithCoreWorktree(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		set  func(t *testing.T, repo *gittest.Repo) (environ []string)
		want string
	}{
		"not set": {func(*testing.T, *gittest.Repo) []string { return nil }, "yes\n"},
		"project": {func(_ *testing.T, repo *gittest.Repo) []string {
			repo.Git("config", "core.worktree", repo.Dir())

			return nil
		}, "no\n"},
		"worktree": {func(_ *testing.T, repo *gittest.Repo) []string {
			repo.Git("config", "extensions.worktreeConfig", "true")
			repo.Git("config", "--worktree", "core.worktree", repo.Dir())

			return nil
		}, "no\n"},
		"project and counted variables": {func(_ *testing.T, repo *gittest.Repo) []string {
			repo.Git("config", "core.worktree", repo.Dir())

			return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.worktree", "GIT_CONFIG_VALUE_0=" + repo.Dir()}
		}, "no\n"},
		"project and global": {func(_ *testing.T, repo *gittest.Repo) []string {
			repo.Git("config", "core.worktree", repo.Dir())
			repo.Git("config", "--global", "core.worktree", repo.Dir())

			return nil
		}, "no\n"},
		"global": {func(_ *testing.T, repo *gittest.Repo) []string {
			repo.Git("config", "--global", "core.worktree", repo.Dir())

			return nil
		}, "yes\n"},
		"included by the project": {func(t *testing.T, repo *gittest.Repo) []string {
			t.Helper()

			path := filepath.Join(gittest.TempDir(t), "included")
			repo.Git("config", "--file", path, "core.worktree", repo.Dir())
			repo.Git("config", "include.path", path)

			return nil
		}, "yes\n"},
		"counted variables": {func(_ *testing.T, repo *gittest.Repo) []string {
			return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.worktree", "GIT_CONFIG_VALUE_0=" + repo.Dir()}
		}, "yes\n"},
		"parameters": {func(_ *testing.T, repo *gittest.Repo) []string {
			return []string{"GIT_CONFIG_PARAMETERS='core.worktree=" + repo.Dir() + "'"}
		}, "yes\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			repo.Write("sub/a.txt", "")

			outside := gittest.TempDir(t)
			gitDir := filepath.Join(repo.Dir(), ".git")

			if err := errors.Join(
				os.Rename(gitDir, filepath.Join(outside, "store")),
				os.Symlink(filepath.Join(outside, "store"), gitDir),
			); err != nil {
				t.Fatal(err)
			}

			included := filepath.Join(outside, "real")
			repo.Git("config", "--file", included, "womm.real", "yes")
			repo.Git("config", "--global", "includeIf.gitdir:"+repo.Dir()+"/.path", included)

			git := find(t, append(repo.Environ(), test.set(t, repo)...))
			folder := filepath.Join(repo.Dir(), "sub")

			repository, err := git.Discover(t.Context(), folder)
			if err != nil {
				t.Fatal(err)
			}

			args := []string{"config", "--default=no", "--get", "womm.real"}
			got, gotErr := repository.Run(t.Context(), &Command{Args: args})
			shell, shellErr := git.Run(t.Context(), &Command{Dir: folder, Args: args})

			if err := errors.Join(gotErr, shellErr); err != nil {
				t.Fatal(err)
			}

			if string(got) != test.want || string(shell) != test.want {
				t.Errorf("the condition holds in womm: %q, in the shell: %q, want %q", got, shell, test.want)
			}
		})
	}
}

func TestDiscoverWhenSettingCannotBeRead(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Write("sub/b.txt", "")

	broken := discover(t, repo)
	useScript(t, broken, fmt.Sprintf(`case "$*" in *core.worktree*) exit 3 ;; esac
exec '%s' "$@"
`, broken.git.path))

	if repository, err := broken.git.Discover(t.Context(), filepath.Join(repo.Dir(), "sub")); !exitedWith(err, 3) {
		t.Errorf("found %+v, %v, want the failure of git config", repository, err)
	}
}

// Without following the link first, the ".." would lead to a folder that is not
// there.
func TestDiscoverFollowsLinkBeforeDots(t *testing.T) {
	project := newLinked(t)
	t.Chdir(project.home)

	const folder = "near/project/../other"

	git := find(t, project.Environ())

	for _, given := range []string{folder, project.home + "/" + folder} {
		repository, err := git.Discover(t.Context(), given)
		if want := filepath.Join(project.disk, "work", "other"); err != nil || repository.Root != want {
			t.Errorf("%s: found %+v, %v, want %s", given, repository, err, want)
		}
	}

	repository, err := git.Discover(t.Context(), "project")
	if err != nil {
		t.Fatal(err)
	}

	// The current folder is another one by the time that git runs.
	if _, err := repository.Run(t.Context(), &Command{Args: []string{"rev-parse", "HEAD"}}); err != nil {
		t.Errorf("found by a relative path: %v", err)
	}
}

func TestDiscoverInRemovedFolder(t *testing.T) {
	git := find(t, gittest.Environ(t))
	gone := filepath.Join(t.TempDir(), "gone")

	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Chdir(gone)

	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	want := "could not find the current folder"
	if runtime.GOOS == "darwin" {
		// macOS still gives the name of the folder, but no program starts in it.
		want = "Check that the folder exists"
	}

	if _, err := git.Discover(t.Context(), "."); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want %q", err, want)
	}
}

// The link is turned to another repository before each command that Discover runs.
func TestDiscoverRefusesTwoRepositories(t *testing.T) {
	t.Parallel()

	project := newLinked(t)
	other := gittest.New(t)
	other.Write("sub/a.txt", "")

	git := find(t, project.Environ())

	// This git answers no question when it is asked them all at once.
	const inSteps = "case \"$*\" in *--is-bare-repository*--git-common-dir*) exit 1 ;; esac\n"

	// In a subfolder Discover runs one more command, for core.worktree.
	for _, test := range []struct {
		folder, script string
		commands       int
	}{{"", "", 1}, {"sub", "", 2}, {"", inSteps, 5}, {"sub", inSteps, 6}} {
		for start := 1; start <= test.commands; start++ {
			link := filepath.Join(project.home, fmt.Sprintf("turned-%s%d-%d", test.folder, test.commands, start))
			if err := os.Symlink(project.Dir(), link); err != nil {
				t.Fatal(err)
			}

			count := filepath.Join(t.TempDir(), "count")
			turning := &Repository{git: git}
			useScript(t, turning, fmt.Sprintf(`printf x >> '%s'
if [ $(wc -c < '%s') -eq %d ]; then rm '%s' && ln -s '%s' '%s' || exit 99; fi
%sexec '%s' "$@"
`, count, count, start, link, other.Dir(), link, test.script, git.path))

			if repository, err := turning.git.Discover(t.Context(), filepath.Join(link, test.folder)); !errors.Is(err, ErrMoved) {
				t.Errorf("in %q, turned before command %d of %d: found %+v, %v, want ErrMoved", test.folder, start, test.commands, repository, err)
			}

			if resolved, err := filepath.EvalSymlinks(link); err != nil || resolved != other.Dir() {
				t.Errorf("Discover ran fewer than %d commands, so this test shows nothing: %q, %v", start, resolved, err)
			}
		}
	}
}

// Git's own variables do not lead womm to another repository, so its settings are
// those of the folder, whatever the shell says.
func TestSettingsDoNotGoByInheritedGitDir(t *testing.T) {
	t.Parallel()

	project := newLinked(t)
	git := find(t, append(project.Environ(), "GIT_DIR="+filepath.Join(project.home, "project", ".git")))

	repository, err := git.Discover(t.Context(), filepath.Join(project.home, "work", "project"))
	if err != nil {
		t.Fatal(err)
	}

	got := seen(t, func(command *Command) ([]byte, error) { return repository.Run(t.Context(), command) })
	if want := []string{"branch", "capitals", "real", "remote", "stars", "work"}; !slices.Equal(got, want) {
		t.Errorf("womm sees %v, want %v", got, want)
	}
}

func TestOriginURLFromFileForLinkedFolder(t *testing.T) {
	t.Parallel()

	project := newLinked(t)
	project.Git("config", "--unset", "remote.origin.url")
	// Git refuses an address in an included file next to a condition on addresses.
	project.Git("config", "--global", "--unset", "includeIf."+conditions["remote"]+".path")
	project.include(t, "--local", "gitdir:~/work/", "[remote \"origin\"]\n\turl = gh:project\n[url \"https://example.com/\"]\n\tinsteadOf = gh:\n")

	repository, err := find(t, project.Environ()).Discover(t.Context(), filepath.Join(project.home, "work", "project"))
	if err != nil {
		t.Fatal(err)
	}

	url, found, err := repository.OriginURL(t.Context())
	if want := "https://example.com/project"; err != nil || !found || url != want {
		t.Errorf("origin = %q, %t, %v, want %q", url, found, err, want)
	}
}

// The path that leads to the project can lead to another one a moment later.
func TestRunRefusesAnotherRepository(t *testing.T) {
	t.Parallel()

	project := newLinked(t)
	other := gittest.New(t)
	link := filepath.Join(project.home, "project")

	repository, err := find(t, project.Environ()).Discover(t.Context(), link)
	if err != nil {
		t.Fatal(err)
	}

	marker := filepath.Join(t.TempDir(), "marker")
	turn := "rm '" + link + "' && ln -s '" + other.Dir() + "' '" + link + "'"
	refused := func(when, script string) {
		t.Helper()

		printed := "from before"

		output, err := repository.Run(t.Context(), &Command{Args: []string{"-c", "alias.work=!" + script, "work"}, Stderr: &printed})
		if !errors.Is(err, ErrMoved) || errors.Is(err, ErrNotRepository) || exitedWith(err, 1) || len(output) != 0 || printed != "" {
			t.Errorf("%s: %q, %q, %v, want ErrMoved alone", when, output, printed, err)
		} else if !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), repository.GitDir) {
			t.Errorf("%s: %q does not name both paths", when, err)
		}
	}
	back := func() {
		t.Helper()

		if err := errors.Join(os.Remove(link), os.Symlink(project.Dir(), link)); err != nil {
			t.Fatal(err)
		}
	}

	refused("while git succeeds", "echo out; echo err >&2; "+turn)
	refused("before git starts", "echo ran >'"+marker+"'")
	assertMissing(t, marker, "git was started")

	if head, headErr := repository.Head(t.Context()); headErr != nil || head.Commit != project.commit {
		t.Errorf("HEAD = %+v, %v, want the project's own %s", head, headErr, project.commit)
	}

	// That womm was told to stop, or that something may still run, says more than
	// what became of the path.
	turning := &Command{Args: []string{"-c", "alias.work=!echo out; " + turn, "work"}}
	ended, cancel := context.WithCancel(t.Context())
	cancel()

	if output, stopErr := repository.Run(ended, turning); !errors.Is(stopErr, ErrStopped) || len(output) != 0 {
		t.Errorf("stopped before git starts: %q, %v, want ErrStopped alone", output, stopErr)
	}

	stopNow := make(chan struct{})
	close(stopNow)

	stopped := *repository.git
	stopped.stopNow = stopNow

	if output, stopErr := (&Repository{git: &stopped, reached: link, GitDir: repository.GitDir}).Run(t.Context(), turning); !errors.Is(stopErr, ErrStopped) || len(output) != 0 {
		t.Errorf("stopped at once before git starts: %q, %v, want ErrStopped alone", output, stopErr)
	}

	back()

	ending := &lateContext{Context: t.Context(), late: func() error { return context.Canceled }}
	if output, stopErr := repository.Run(ending, turning); !errors.Is(stopErr, ErrStopped) || len(output) != 0 {
		t.Errorf("stopped: %q, %v, want ErrStopped alone", output, stopErr)
	}

	back()

	stuck := *repository.git
	stuck.stopDelay = time.Millisecond
	stuck.group = grouper{limit: time.Millisecond, kill: neverGoneAnswering(func(int, syscall.Signal) error { return nil })}

	left := *repository
	left.git = &stuck

	if output, leftErr := left.Run(t.Context(), turning); !errors.Is(leftErr, ErrStillRunning) || len(output) != 0 {
		t.Errorf("something may still run: %q, %v, want ErrStillRunning alone", output, leftErr)
	}

	back()
	refused("while git fails", turn+"; exit 1")
	back()

	if _, err := repository.Run(t.Context(), &Command{Args: []string{"rev-parse", "HEAD"}}); err != nil {
		t.Errorf("once the path leads to the project again: %v", err)
	}

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	refused("without the link", "echo ran >'"+marker+"'")
	assertMissing(t, marker, "git was started")
}

func TestStderrOfSuccess(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	repo.Write(".gitattributes", "*.txt filter=broken\n")
	repo.Commit("attributes")

	repository := discover(t, repo)
	run := func(want int, args ...string) string {
		t.Helper()

		printed := "from before"

		_, err := repository.Run(t.Context(), &Command{Args: args, Stderr: &printed})
		if want == 0 && err != nil || want != 0 && !exitedWith(err, want) {
			t.Errorf("git %v: %v, want exit code %d", args, err, want)
		}

		if failure, ok := errors.AsType[*CommandError](err); ok && failure.Stderr != printed {
			t.Errorf("got %q, and the error says %q", printed, failure.Stderr)
		}

		return printed
	}

	if got := run(0, "-c", "filter.broken.smudge=false", "cat-file", "--filters", "HEAD:a.txt"); !strings.Contains(got, "external filter 'false' failed") {
		t.Errorf("a filter that failed printed %q", got)
	}

	if got := run(0, "rev-parse", "HEAD"); got != "" {
		t.Errorf("a command that printed nothing gave %q", got)
	}

	for _, code := range []int{0, 3} {
		got := run(code, "-c", fmt.Sprintf("alias.noisy=!printf '%%02000d end' 0 >&2; exit %d", code), "noisy")
		if len(got) != maxStderr+3 || !strings.HasPrefix(got, "...0") || !strings.HasSuffix(got, "0 end") {
			t.Errorf("exit code %d: %q is not the bounded end", code, got)
		}
	}

	if got := run(0, "-c", "alias.address=!echo https://me:SECRET@host/ >&2", "address"); got != "https://host/" {
		t.Errorf("got %q, want the address without its credentials", got)
	}
}
