package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// shape is a folder to discover, and whether one start of git gives a clear
// answer there.
type shape struct {
	folder string
	atOnce bool
}

// shapes makes a repository of every kind that womm can meet.
func shapes(t *testing.T) (environ []string, made map[string]shape) {
	t.Helper()

	repo, _ := committed(t)
	repo.Write("sub/b.txt", "")

	parent := gittest.TempDir(t)
	in := func(name string) string { return filepath.Join(parent, name) }
	worktree := repo.AddWorktree("other")
	bare := repo.Clone("--bare")
	ofBare := bare.AddWorktree("of-bare")

	repo.Git("init", "--quiet", "--separate-git-dir="+in("store"), in("separate"))
	repo.Git("clone", "--quiet", "--depth=1", "file://"+repo.Dir(), in("shallow"))

	outer := gittest.NewIn(t, in("outer"))
	outer.Git("-c", "protocol.file.allow=always", "submodule", "--quiet", "add", repo.Dir(), "module")

	named := gittest.NewIn(t, in("named"))
	named.Git("config", "core.worktree", parent)

	elsewhere := gittest.NewIn(t, in("elsewhere"))
	elsewhere.Git("config", "core.worktree", t.TempDir())

	// Here the git directory lies in the working tree that it names.
	around := gittest.NewIn(t, in("around"))
	around.Git("config", "core.worktree", around.Dir())

	refused := gittest.NewIn(t, in("refused"))
	refused.Git("config", "core.repositoryFormatVersion", "99")

	dotgit := gittest.NewIn(t, in("dotgit"))

	if err := errors.Join(
		os.Symlink(repo.Dir(), in("link")),
		os.Rename(filepath.Join(dotgit.Dir(), ".git"), in("moved")),
		os.Symlink(in("moved"), filepath.Join(dotgit.Dir(), ".git")),
	); err != nil {
		t.Fatal(err)
	}

	made = map[string]shape{
		"main worktree":              {repo.Dir(), true},
		"subfolder":                  {filepath.Join(repo.Dir(), "sub"), true},
		"linked worktree":            {worktree.Dir(), true},
		"worktree of a bare one":     {ofBare.Dir(), true},
		"through a link":             {in("link"), true},
		"subfolder through a link":   {in("link/sub"), true},
		"path with ..":               {in("link") + "/sub/..", true},
		"separate git directory":     {in("separate"), true},
		".git is a link":             {dotgit.Dir(), true},
		"shallow":                    {in("shallow"), true},
		"around a submodule":         {outer.Dir(), true},
		"submodule":                  {in("outer/module"), true},
		"core.worktree":              {named.Dir(), true},
		"inside git directory":       {filepath.Join(repo.Dir(), ".git"), false},
		"deeper in git directory":    {filepath.Join(repo.Dir(), ".git", "refs"), false},
		"git directory in its files": {filepath.Join(around.Dir(), ".git"), true},
		"files kept elsewhere":       {elsewhere.Dir(), true},
		"bare":                       {bare.Dir(), false},
		"inside bare":                {filepath.Join(bare.Dir(), "refs"), false},
		"no repository":              {t.TempDir(), false},
		"refused":                    {refused.Dir(), false},
		"missing":                    {in("missing"), false},
	}

	for _, name := range []string{" a b ", "a\rb", "a\\nb", "a\nb", "a\n", "\n", "a\xff"} {
		folder := in(name)
		if err := os.Mkdir(folder, 0o700); err != nil {
			if runtime.GOOS == "darwin" {
				t.Logf("this file system refuses the name %q: %v", name, err)

				continue
			}

			t.Fatal(err)
		}

		gittest.NewIn(t, folder)

		made[fmt.Sprintf("folder %q", name)] = shape{folder, !strings.Contains(name, "\n")}
	}

	return repo.Environ(), made
}

// One start of git must give what the separate questions give, or nothing.
func TestLocateAtOnceIsLocateInSteps(t *testing.T) {
	t.Parallel()

	environ, made := shapes(t)
	other, _ := committed(t)

	plain := find(t, environ)
	pointed := find(t, append(environ, "GIT_DIR="+filepath.Join(other.Dir(), ".git"), "GIT_WORK_TREE="+other.Dir(), "GIT_COMMON_DIR="+other.Dir()))

	for name, test := range made {
		for variables, git := range map[string]*Git{"": plain, ", with variables that name another repository": pointed} {
			atOnce, onceErr := git.locateAtOnce(t.Context(), test.folder)
			if answered := atOnce != nil || onceErr != nil; answered != test.atOnce {
				t.Errorf("%s%s: one start gave %+v, %v, want an answer: %t", name, variables, atOnce, onceErr, test.atOnce)
			}

			inSteps, stepsErr := git.locateInSteps(t.Context(), test.folder)
			if (inSteps == nil) == (stepsErr == nil) {
				t.Errorf("%s%s: the steps gave %+v, %v", name, variables, inSteps, stepsErr)
			}

			if test.atOnce {
				assertSame(t, name+variables, atOnce, inSteps, onceErr, stepsErr)
			}

			located, err := git.locate(t.Context(), test.folder)
			assertSame(t, name+variables, located, inSteps, err, stepsErr)
		}
	}
}

func assertSame(t *testing.T, name string, got, want *Repository, gotErr, wantErr error) {
	t.Helper()

	if (got == nil) != (want == nil) || got != nil && *got != *want || fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
		t.Errorf("%s: got %+v, %v, want %+v, %v", name, got, gotErr, want, wantErr)
	}
}

// counted returns a git that runs a script first, and a function that says how
// often it was started. In the script, atOnce holds when all is asked together.
func counted(t *testing.T, git *Git, body string) (replaced *Git, starts func() int) {
	t.Helper()

	log := filepath.Join(gittest.TempDir(t), "log")
	replaced = new(*git)
	replaced.path = script(t, "git", fmt.Sprintf(`printf x >>'%s'
atOnce() { case "$*" in *--is-bare-repository*--git-common-dir*) ;; *) false ;; esac; }
%s
exec '%s' "$@"
`, log, body, git.path))

	return replaced, func() int {
		content, err := os.ReadFile(log) //nolint:gosec // The path is in the test's own folder.
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}

		return len(content)
	}
}

func TestLocateStartsGitOnce(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	git, starts := counted(t, find(t, repo.Environ()), "")

	if _, err := git.Discover(t.Context(), repo.Dir()); err != nil || starts() != 1 {
		t.Errorf("git was started %d times, %v, want once", starts(), err)
	}
}

// Whatever git prints for all the questions together, womm uses it only when it
// can be nothing but one answer to each.
func TestLocateAsksAgainWhenUnclear(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	installed := find(t, repo.Environ())

	want, err := installed.locateInSteps(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	const facts = `false\nfalse\ntrue\nfalse\n`

	for name, printed := range map[string]string{
		"nothing":                 ``,
		"an answer missing":       facts + `/a\n/b\n`,
		"an answer too many":      facts + `/a\n/b\n/c\n/d\n`,
		"more after the last":     facts + `/a\n/b\n/c\n/d`,
		"no line end":             facts + `/a\n/b\n/c`,
		"an empty path":           facts + `/a\n\n/c\n`,
		"a relative top folder":   facts + `a\n/b\n/c\n`,
		"a relative last path":    facts + `/a\n/b\n.git\n`,
		"a failure after answers": facts + `/a\n/b\n/c\n'; exit 128; printf '`,
	} {
		git, starts := counted(t, installed, "if atOnce \"$@\"; then printf '"+printed+"'; exit 0; fi")

		got, err := git.locate(t.Context(), repo.Dir())
		if err != nil || starts() != 5 {
			t.Errorf("%s: %d starts, %v, want one and then four", name, starts(), err)

			continue
		}

		got.git = want.git
		assertSame(t, name, got, want, nil, nil)
	}
}

// Asked one by one, a question without a good answer is an error.
func TestLocateInStepsRefusesWhatIsNoAnswer(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	installed := find(t, repo.Environ())

	for name, test := range map[string]struct{ script, want string }{
		"facts":           {`case "$*" in *--is-bare-repository*) echo maybe; exit ;; esac`, "git rev-parse printed something womm does not understand: \"maybe"},
		"a relative path": {`case "$*" in *"absolute --git-dir") echo .git; exit ;; esac`, "git rev-parse --git-dir printed something womm does not understand: \".git"},
		"a failed path":   {`case "$*" in *"absolute --git-dir") echo reason >&2; exit 7 ;; esac`, "reason"},
	} {
		git, _ := counted(t, installed, `if atOnce "$@"; then exit 1; fi; `+test.script)

		if got, err := git.locate(t.Context(), repo.Dir()); got != nil || err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %+v, %v, want an error with %q", name, got, err, test.want)
		}
	}
}

// A path can be long, and twice of it hides the rest of the message.
func TestDiscoverNamesTheFolderOnce(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	installed := find(t, repo.Environ())

	withoutGit := *installed
	withoutGit.path = filepath.Join(t.TempDir(), "git")

	// This git is gone once it has answered the first of the separate questions.
	vanishing, _ := counted(t, installed, `if atOnce "$@"; then exit 1; fi; rm "$0"`)

	stuck := func() *Git {
		git := *installed
		git.stopDelay = time.Millisecond
		git.group = grouper{limit: time.Millisecond, kill: neverGoneAnswering(func(int, syscall.Signal) error { return nil })}

		return &git
	}
	stuckAndBroken := stuck()
	stuckAndBroken.feed = func(io.WriteCloser, []byte) func() error {
		return func() error { return errors.New("the test broke the input") }
	}

	missing := filepath.Join(repo.Dir(), "missing")

	for name, test := range map[string]struct {
		git          *Git
		folder, want string
	}{
		"missing folder":                 {installed, missing, "could not run git rev-parse "},
		"missing git":                    {&withoutGit, repo.Dir(), "could not run git rev-parse "},
		"git gone between two questions": {vanishing, repo.Dir(), "could not run git rev-parse "},
		"no repository":                  {installed, t.TempDir(), ErrNotRepository.Error()},
		"something still runs":           {stuck(), repo.Dir(), ErrStillRunning.Error()},
		"that and no way to talk to git": {stuckAndBroken, repo.Dir(), "the test broke the input"},
	} {
		_, err := test.git.Discover(t.Context(), test.folder)
		if err == nil || !strings.Contains(err.Error(), test.want) || strings.Count(err.Error(), test.folder) != 1 {
			t.Errorf("%s: error = %v, want %q and the folder once", name, err, test.want)
		}
	}
}

// Nothing more may be started while something may still run, and nothing at all
// once womm was told to stop.
func TestLocateWhenGitDoesNotEndWell(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	git, starts := counted(t, find(t, repo.Environ()), "")
	ended, cancel := context.WithCancel(t.Context())
	cancel()

	named := fmt.Sprintf("%q: ", repo.Dir())

	if _, err := git.locate(ended, repo.Dir()); !errors.Is(err, ErrStopped) || !strings.HasPrefix(err.Error(), named) || starts() != 0 {
		t.Errorf("stopped: %d starts, %v, want none and ErrStopped with the folder", starts(), err)
	}

	// A caller must close the channel and not send on it. A value that a command
	// takes and answers with ErrStopped ends the search all the same.
	stopNow := make(chan struct{}, 1)
	stopNow <- struct{}{}

	git.stopNow = stopNow

	if _, err := git.locate(t.Context(), repo.Dir()); !errors.Is(err, ErrStopped) || !strings.HasPrefix(err.Error(), named) || starts() != 0 {
		t.Errorf("stopped by a value: %d starts, %v, want none and ErrStopped with the folder", starts(), err)
	}

	git.group = grouper{limit: time.Millisecond, kill: neverGoneAnswering(func(int, syscall.Signal) error { return nil })}
	git.stopDelay = time.Millisecond

	if _, err := git.locate(t.Context(), repo.Dir()); !errors.Is(err, ErrStillRunning) || !strings.HasPrefix(err.Error(), named) || starts() != 1 {
		t.Errorf("still running: %d starts, %v, want one and ErrStillRunning with the folder", starts(), err)
	}
}
