package copyfiles

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// The same name in Unicode's two forms.
const (
	composed   = ".env.caf\u00e9"
	decomposed = ".env.cafe\u0301"
)

// gitWith returns a folder with a git that is a shell script. In it, "$git" is
// the real one.
func gitWith(t *testing.T, script string) string {
	t.Helper()

	program, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	folder := gittest.TempDir(t)

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	content := []byte("#!/bin/sh\ngit='" + program + "'\n" + script)
	if err := os.WriteFile(filepath.Join(folder, "git"), content, 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	return "PATH=" + folder + ":" + os.Getenv("PATH")
}

// gitThen returns a git that runs a command once a subcommand has finished.
func gitThen(t *testing.T, subcommand, command string) string {
	t.Helper()

	return gitWith(t, "\"$git\" \"$@\"\ncode=$?\ncase \" $* \" in *' "+subcommand+" '*) "+command+" ;; esac\nexit $code\n")
}

// outsideFile returns a folder that is not in the project, and a file in it that
// must not be read.
func outsideFile(t *testing.T) (folder, file string) {
	t.Helper()

	folder = gittest.TempDir(t)
	file = filepath.Join(folder, "id_rsa")
	write(t, file, secret)

	return folder, file
}

// assertCopied copies one entry and compares its content.
func assertCopied(t *testing.T, repo *gittest.Repo, entry, want string) {
	t.Helper()

	cleanCopy := gittest.TempDir(t)

	files, err := Copy(t.Context(), discover(t, repo), []string{entry}, cleanCopy)
	if err != nil {
		t.Fatal(err)
	}

	if len(files) != 1 || string(files[0].Content) != want {
		t.Errorf("files = %v, want one with %q", files, want)
	}

	assertHolds(t, cleanCopy, map[string]string{entry: want})
}

// Every way that a developer's own link may lead to a file.
func TestLinkIsFollowed(t *testing.T) {
	t.Parallel()

	for name, prepare := range map[string]func(t *testing.T, repo *gittest.Repo, outside string) string{
		"to the outside": func(_ *testing.T, _ *gittest.Repo, outside string) string {
			return filepath.Join(outside, "id_rsa")
		},
		"to the outside, relative": func(t *testing.T, repo *gittest.Repo, outside string) string {
			t.Helper()

			target, err := filepath.Rel(filepath.Join(repo.Dir(), "new"), filepath.Join(outside, "id_rsa"))
			if err != nil {
				t.Fatal(err)
			}

			return target
		},
		"to a link outside": func(t *testing.T, _ *gittest.Repo, outside string) string {
			t.Helper()
			link(t, "id_rsa", filepath.Join(outside, "second"))
			link(t, outside, filepath.Join(outside, "folder"))

			return filepath.Join(outside, "folder", "second")
		},
		"to a tracked file": func(_ *testing.T, repo *gittest.Repo, _ string) string {
			repo.Write("dev.example", secret)
			repo.Commit("example")

			return "../dev.example"
		},
		"to a tracked link that stays inside": func(t *testing.T, repo *gittest.Repo, _ string) string {
			t.Helper()
			repo.Write("real.example", secret)
			link(t, "real.example", filepath.Join(repo.Dir(), "dev.example"))
			repo.Commit("example")

			return "../dev.example"
		},
		// `a/..` is the folder above what `a` links to.
		"up from a linked folder inside": func(t *testing.T, repo *gittest.Repo, _ string) string {
			t.Helper()
			repo.Write("deep/b/keep", "")
			repo.Write("deep/dev.example", secret)
			link(t, "../deep/b", filepath.Join(repo.Dir(), "new", "a"))

			return "a/../dev.example"
		},
		"to an absolute path inside": func(_ *testing.T, repo *gittest.Repo, _ string) string {
			repo.Write("dev.example", secret)

			return filepath.Join(repo.Dir(), "dev.example")
		},
		// As with /var on macOS, which is a link to /private/var.
		"to an absolute path inside, spelled through a link": func(t *testing.T, repo *gittest.Repo, outside string) string {
			t.Helper()
			repo.Write("dev.example", secret)
			link(t, filepath.Dir(repo.Dir()), filepath.Join(outside, "alias"))

			return filepath.Join(outside, "alias", filepath.Base(repo.Dir()), "dev.example")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, _ := project(t)
			outside, _ := outsideFile(t)
			repo.Write("new/keep", "")
			link(t, prepare(t, repo, outside), filepath.Join(repo.Dir(), "new", ".env"))

			assertCopied(t, repo, "new/.env", secret)
		})
	}
}

// The developer's link is ignored, and leads to a name in the project that a
// branch has made a link to a file outside.
func TestTrackedLinkIsNotFollowedOut(t *testing.T) {
	t.Parallel()

	for name, target := range map[string]func(t *testing.T, repo *gittest.Repo, outside string) string{
		"relative": func(*testing.T, *gittest.Repo, string) string { return "dev.example" },
		"absolute": func(_ *testing.T, repo *gittest.Repo, _ string) string {
			return filepath.Join(repo.Dir(), "dev.example")
		},
		"in a folder": func(*testing.T, *gittest.Repo, string) string { return "examples/id_rsa" },
		"absolute, in a folder": func(_ *testing.T, repo *gittest.Repo, _ string) string {
			return filepath.Join(repo.Dir(), "examples", "id_rsa")
		},
		"through another name of the project": func(t *testing.T, repo *gittest.Repo, outside string) string {
			t.Helper()
			link(t, repo.Dir(), filepath.Join(outside, "alias"))

			return filepath.Join(outside, "alias", "examples", "id_rsa")
		},
		"relative, out and back": func(t *testing.T, repo *gittest.Repo, outside string) string {
			t.Helper()
			link(t, repo.Dir(), filepath.Join(outside, "alias"))

			target, err := filepath.Rel(repo.Dir(), filepath.Join(outside, "alias", "examples", "id_rsa"))
			if err != nil {
				t.Fatal(err)
			}

			return target
		},
		"through a link outside that leads back": func(t *testing.T, repo *gittest.Repo, outside string) string {
			t.Helper()
			link(t, filepath.Join(repo.Dir(), "dev.example"), filepath.Join(outside, "back"))

			return filepath.Join(outside, "back")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, cleanCopy := project(t)
			outside, file := outsideFile(t)
			link(t, target(t, repo, outside), filepath.Join(repo.Dir(), ".env.local"))
			link(t, file, filepath.Join(repo.Dir(), "dev.example"))
			link(t, outside, filepath.Join(repo.Dir(), "examples"))
			repo.Commit("trap")

			assertRefused(t, repo, cleanCopy, ErrLeavesProject, ".env.local")
			assertHolds(t, cleanCopy, nil)
		})
	}
}

// Another program changes the project between the questions to git and the
// opening of the file, as a `git switch` in another terminal could.
func TestProjectChangesAfterTheQuestions(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		// command runs in the project's folder.
		command string
		linked  bool
		want    error
	}{
		{"folder becomes a link", "mv conf side && ln -s '$outside' conf", false, ErrLeavesProject},
		{"file becomes a link", "ln -sf '$outside/id_rsa' conf/id_rsa", false, ErrLeavesProject},
		{"file disappears", "rm conf/id_rsa", false, ErrMissing},
		{"link gets another target", "ln -sf '$outside/id_rsa' conf/id_rsa", true, ErrChanged},
		{"link disappears", "rm conf/id_rsa", true, ErrChanged},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo, cleanCopy := project(t)
			outside, _ := outsideFile(t)

			if test.linked {
				repo.Write("conf/real", "inside")
				link(t, "real", filepath.Join(repo.Dir(), "conf", "id_rsa"))
			} else {
				repo.Write("conf/id_rsa", "inside")
			}

			command := strings.ReplaceAll(test.command, "$outside", outside)
			repository := discover(t, repo, gitThen(t, "check-ignore", "cd '"+repo.Dir()+"' && "+command))

			files, err := Copy(t.Context(), repository, []string{"conf/id_rsa"}, cleanCopy)
			if !errors.Is(err, test.want) || files != nil {
				t.Errorf("Copy = %d files and error %v, want %v", len(files), err, test.want)
			}

			assertHolds(t, cleanCopy, nil)
		})
	}
}

// Git has written a branch's link and not yet the index that tracks it. In a
// linked worktree both the index and its lock are in that worktree's folder.
func TestLinkDuringGitSwitch(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	_, file := outsideFile(t)

	for _, repo := range []*gittest.Repo{repo, repo.AddWorktree("other")} {
		link(t, file, filepath.Join(repo.Dir(), ".env.local"))
		assertCopied(t, repo, ".env.local", secret)

		lock := filepath.Join(discover(t, repo).GitDir, "index.lock")
		write(t, lock, "")

		_, err := Copy(t.Context(), discover(t, repo), []string{".env.local"}, cleanCopy)
		if !errors.Is(err, ErrIndexLocked) || !strings.Contains(err.Error(), lock) {
			t.Errorf("error = %v, want %v with the path %q", err, ErrIndexLocked, lock)
		}

		// The lock says nothing about a file that is not a link.
		repo.Write(".env.a", "a")
		assertCopied(t, repo, ".env.a", "a")

		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
	}

	// Another worktree's lock says nothing about this one.
	repo.Write(".git/index.lock", "")
	other := repo.AddWorktree("third")
	link(t, file, filepath.Join(other.Dir(), ".env.local"))
	assertCopied(t, other, ".env.local", secret)
}

// The branch's link is there both times womm looks, but git answers while another
// branch is checked out.
func TestLinkDuringTwoGitSwitches(t *testing.T) {
	t.Parallel()

	main, _ := project(t)
	_, file := outsideFile(t)

	for _, repo := range []*gittest.Repo{main, main.AddWorktree("other")} {
		branch := repo.Git("symbolic-ref", "--short", "HEAD")
		repo.Checkout("trap-" + branch)
		link(t, file, filepath.Join(repo.Dir(), ".env.local"))
		repo.Git("add", "--force", ".env.local")
		repo.Commit("trap")

		cleanCopy := gittest.TempDir(t)
		switching := gitWith(t, `case " $* " in
*' ls-files '*) "$git" checkout --quiet '`+branch+`' || exit 99 ;;
*' check-ignore '*)
	"$git" "$@"
	code=$?
	"$git" checkout --quiet 'trap-`+branch+`' || exit 99
	exit $code
	;;
esac
exec "$git" "$@"
`)

		files, err := Copy(t.Context(), discover(t, repo, switching), []string{".env.local"}, cleanCopy)
		if !errors.Is(err, ErrChanged) || files != nil {
			t.Errorf("Copy = %d files and error %v, want %v", len(files), err, ErrChanged)
		}

		assertHolds(t, cleanCopy, nil)
	}
}

// One switch ends between the first look at the branch's link and the questions.
// Another has brought the link back by the second look, but not yet its index. Only
// the index from before the first look shows it.
func TestLinkBetweenGitSwitches(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	_, file := outsideFile(t)
	path := filepath.Join(repo.Dir(), ".env.local")

	repo.Checkout("trap")
	link(t, file, path)
	repo.Git("add", "--force", ".env.local")
	repo.Commit("trap")

	looks := 0
	c := newCopier(discover(t, repo))
	c.readlink = func(root *os.Root, name string) (string, error) {
		looks++
		if looks == 2 {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}

			link(t, file, path)
		}

		target, err := root.Readlink(name)

		if looks == 1 {
			repo.Git("checkout", "--quiet", gittest.Branch)
			// Something of the developer's own is there meanwhile.
			link(t, "mine", path)
		}

		return target, err
	}

	files, err := c.copy(t.Context(), []string{".env.local"}, cleanCopy)
	if !errors.Is(err, ErrChanged) || files != nil || looks != 2 {
		t.Errorf("Copy = %d files and error %v after %d looks, want %v after 2", len(files), err, looks, ErrChanged)
	}

	assertHolds(t, cleanCopy, nil)
}

// Git takes the lock when only the second look at the link is left to do.
func TestLockIsLookedForLast(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write("mine", "inside")
	link(t, "mine", filepath.Join(repo.Dir(), ".env.local"))

	looks := 0
	c := newCopier(discover(t, repo))
	c.readlink = func(root *os.Root, name string) (string, error) {
		looks++
		if looks == 2 {
			repo.Write(".git/index.lock", "")
		}

		return root.Readlink(name)
	}

	if _, err := c.copy(t.Context(), []string{".env.local"}, cleanCopy); !errors.Is(err, ErrIndexLocked) {
		t.Errorf("error = %v, want %v", err, ErrIndexLocked)
	}

	assertHolds(t, cleanCopy, nil)
}

// Whatever the link says after the second look is not followed.
func TestLinkIsReadTwice(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write("mine", "inside")
	link(t, "mine", filepath.Join(repo.Dir(), ".env.local"))

	looks := 0
	c := newCopier(discover(t, repo))
	c.readlink = func(root *os.Root, name string) (string, error) {
		looks++

		return root.Readlink(name)
	}

	if _, err := c.copy(t.Context(), []string{".env.local"}, cleanCopy); err != nil || looks != 2 {
		t.Errorf("error = %v after %d looks, want none after 2", err, looks)
	}
}

// A switch starts between the look at the link and the look at git's own, and
// writes that link again under a name that only the disk takes for the entry's. It
// is then another file with the same target, and nothing but the lock shows it.
func TestTrackedLinkIsWrittenAgain(t *testing.T) {
	t.Parallel()

	const entry, tracked = "conf/\u00c9/key", "conf/\u00e9/key"

	repo, cleanCopy := project(t)
	_, file := outsideFile(t)

	repo.Write(filepath.Dir(entry)+"/a", "")
	link(t, file, filepath.Join(repo.Dir(), entry))
	addLink(t, repo, tracked, file)
	makeOneFile(t, repo, entry, tracked)
	assertRefused(t, repo, cleanCopy, ErrTracked, entry)

	// The new link is made while the old one is there, so that it gets another
	// file number.
	switching := gitThen(t, "ls-files --stage -z", "cd '"+repo.Dir()+"' && { [ -e .git/index.lock ] || {\n"+
		": >.git/index.lock && ln -s '"+file+"' new && rm '"+tracked+"' && mv -f new '"+entry+"' &&\n"+
		"{ [ -L '"+tracked+"' ] || ln '"+entry+"' '"+tracked+"'; }; }; } || code=99")

	files, err := Copy(t.Context(), discover(t, repo, switching), []string{entry}, cleanCopy)
	if !errors.Is(err, ErrIndexLocked) || files != nil {
		t.Errorf("Copy = %d files and error %v, want %v", len(files), err, ErrIndexLocked)
	}

	assertHolds(t, cleanCopy, nil)
}

func TestIndexIsCurrent(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		missing bool
		command string
		want    bool
	}{
		{"same", false, "true", true},
		{"replaced by an equal one", false, "cp -p index new && mv new index", false},
		{"longer, with the same time", false, "cp -p index old && echo >>index && touch -r old index", false},
		{"touched", false, "touch -t 202001010000 index", false},
		{"removed", false, "rm index", false},
		{"never there", true, "true", true},
		{"made", true, "touch index", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			folder := gittest.TempDir(t)
			if !test.missing {
				write(t, filepath.Join(folder, "index"), "index")
			}

			index, err := openIndex(folder)
			if err != nil {
				t.Fatal(err)
			}
			defer index.close()

			command := exec.CommandContext(t.Context(), "sh", "-c", test.command) //nolint:gosec // The commands are the ones above.
			command.Dir = folder

			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, output)
			}

			if got := index.isCurrent(); got != test.want {
				t.Errorf("current = %t, want %t", got, test.want)
			}
		})
	}
}

// addLink puts a link in the index under a name that need not be the one on disk.
func addLink(t *testing.T, repo *gittest.Repo, name, target string) {
	t.Helper()

	addLinkAt(t, repo, "0", name, target)
}

// addLinkAt is addLink for a stage. A file that a merge left in conflict has some
// of the stages 1 to 3, and not 0.
func addLinkAt(t *testing.T, repo *gittest.Repo, stage, name, target string) {
	t.Helper()

	hash := repo.GitInput([]byte(target), "hash-object", "-w", "--stdin")
	repo.GitInput([]byte("120000 "+hash+" "+stage+"\t"+name+"\x00"), "update-index", "-z", "--index-info")
}

// makeOneFile makes two paths lead to the same link. Where the file system takes
// them for one name, they already do.
func makeOneFile(t *testing.T, repo *gittest.Repo, name, other string) {
	t.Helper()

	if _, err := os.Lstat(filepath.Join(repo.Dir(), other)); err == nil {
		return
	}

	if runtime.GOOS == "darwin" {
		t.Fatalf("this test proves nothing on macOS when the temporary folder keeps %q and %q apart. Set TMPDIR to a folder that does not", name, other)
	}

	repo.Write(filepath.Dir(other)+"/a", "")

	if err := os.Link(filepath.Join(repo.Dir(), name), filepath.Join(repo.Dir(), other)); err != nil {
		t.Fatal(err)
	}
}

// What git and the disk hold on a file system for which two spellings are one
// name: the disk answers to the entry, and the index has the other spelling.
func TestTrackedUnderAnotherSpelling(t *testing.T) {
	t.Parallel()

	// Git does this to its arguments on macOS, unless told not to.
	composing := gitWith(t, `case " $* " in *' core.precomposeunicode=false '*) exec "$git" "$@" ;; esac
for argument do
	shift
	set -- "$@" "$(printf %s "$argument" | LC_ALL=C sed 's/`+decomposed+`/`+composed+`/g')"
done
exec "$git" "$@"
`)

	for name, test := range map[string]struct{ entry, tracked string }{
		"capitals in the name":     {".env.a", ".ENV.a"},
		"capitals in a folder":     {"conf/key", "Conf/key"},
		"decomposed in both":       {decomposed, decomposed},
		"composed in the index":    {decomposed, composed},
		"composed in both":         {composed, composed},
		"pattern in the same name": {".env[a]", ".env[a]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, cleanCopy := project(t)
			_, file := outsideFile(t)
			repo.Write("conf/keep", "")
			link(t, file, filepath.Join(repo.Dir(), test.entry))
			addLink(t, repo, test.tracked, file)

			for _, ignoreCase := range []string{"false", "true"} {
				repo.Git("config", "core.ignorecase", ignoreCase)

				files, err := Copy(t.Context(), discover(t, repo, composing), []string{test.entry}, cleanCopy)
				if !errors.Is(err, ErrTracked) || files != nil {
					t.Errorf("with core.ignorecase=%s, Copy = %d files and error %v, want %v", ignoreCase, len(files), err, ErrTracked)
				}
			}

			assertHolds(t, cleanCopy, nil)
		})
	}
}

// The file system finds the tracked link, although its name is not the entry's.
func TestTrackedLinkInOtherCapitals(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ entry, tracked string }{
		{".env.a", ".ENV.a"},
		{"conf/key", "Conf/key"},
		{"conf/a/key", "conf/A/key"},
		{"conf/\u00c9/key", "conf/\u00e9/key"},
	} {
		repo, cleanCopy := project(t)
		_, file := outsideFile(t)

		repo.Write(filepath.Join(filepath.Dir(test.tracked), "keep"), "")
		link(t, file, filepath.Join(repo.Dir(), test.tracked))
		repo.Git("add", "--force", test.tracked)

		want := ErrMissing
		if ignoresCase(t) {
			want = ErrTracked
		}

		assertRefused(t, repo, cleanCopy, want, test.entry)
		assertHolds(t, cleanCopy, nil)
	}
}

// Git tracks the link in a folder whose name it does not take for the entry's, but
// the file system does. A commit with `\u00c9/a` and `\u00e9/key` leaves this
// behind: the folder has the name that git wrote first.
func TestTrackedLinkUnderNameOnlyTheDiskKnows(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ entry, tracked, stage string }{
		"capitals beyond ASCII":                 {"\u00c9", "\u00e9", "0"},
		"sign for the same":                     {"k", "\u212a", "0"},
		"composed on the disk":                  {"\u00e9", "e\u0301", "0"},
		"sign and decomposed":                   {"A\u030a", "\u212b", "0"},
		"only the common version of a conflict": {"\u00c9", "\u00e9", "1"},
		"only our version of a conflict":        {"\u00c9", "\u00e9", "2"},
		"only their version of a conflict":      {"\u00c9", "\u00e9", "3"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, cleanCopy := project(t)
			_, file := outsideFile(t)
			entry, tracked := "conf/"+test.entry+"/key", "conf/"+test.tracked+"/key"

			repo.Write(filepath.Dir(entry)+"/a", "")
			link(t, file, filepath.Join(repo.Dir(), entry))
			addLinkAt(t, repo, test.stage, tracked, file)
			makeOneFile(t, repo, entry, tracked)

			_, err := Copy(t.Context(), discover(t, repo), []string{entry}, cleanCopy)
			if !errors.Is(err, ErrTracked) || !strings.Contains(err.Error(), strconv.Quote(tracked)) {
				t.Errorf("error = %v, want %v with git's name %q", err, ErrTracked, tracked)
			}

			assertHolds(t, cleanCopy, nil)
		})
	}
}

// The limit is written out here, so that a change of it is noticed.
func TestChainOfLinks(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	outside, last := outsideFile(t)

	for i := range 41 {
		next := filepath.Join(outside, fmt.Sprint(i))
		link(t, last, next)
		last = next
	}

	link(t, filepath.Join(outside, "39"), filepath.Join(repo.Dir(), ".env.a"))
	link(t, filepath.Join(outside, "40"), filepath.Join(repo.Dir(), ".env.b"))

	assertCopied(t, repo, ".env.a", secret)
	assertRefused(t, repo, cleanCopy, ErrLinkLoop, ".env.b")
}

func TestOtherRepositories(t *testing.T) {
	t.Parallel()

	const deep = "new/sub/deep/.env"

	for name, prepare := range map[string]func(repo *gittest.Repo){
		"nested repository": func(repo *gittest.Repo) {
			repo.Git("init", "--quiet", "new/sub")
		},
		"worktree or submodule": func(repo *gittest.Repo) {
			repo.Write("new/sub/.git", "gitdir: elsewhere\n")
		},
		"submodule that was not fetched": func(repo *gittest.Repo) {
			repo.GitInput([]byte("160000 "+strings.Repeat("1", 40)+"\tnew/sub\x00"), "update-index", "-z", "--index-info")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, cleanCopy := project(t)
			_, file := outsideFile(t)
			repo.Write("new/sub/deep/keep", "")
			link(t, file, filepath.Join(repo.Dir(), deep))
			prepare(repo)

			assertRefused(t, repo, cleanCopy, ErrOtherRepository, deep)
			assertHolds(t, cleanCopy, nil)

			// Its neighbour is not affected.
			repo.Write("new/subway/.env", "a")
			assertCopied(t, repo, "new/subway/.env", "a")
		})
	}
}

// The developer has replaced a tracked file by a folder.
func TestFolderInPlaceOfTrackedFile(t *testing.T) {
	t.Parallel()

	repo, _ := project(t)
	addLink(t, repo, "new", "content")
	repo.Write("new/.env", secret)
	assertCopied(t, repo, "new/.env", secret)
}

// Only git's answer that a file is not ignored has an error of its own. A git
// that failed has not said that the file is ignored.
func TestGitFails(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write("conf/.env", secret)
	link(t, filepath.Join(repo.Dir(), "conf", ".env"), filepath.Join(repo.Dir(), ".env.link"))

	for _, words := range []string{"ls-files --stage", "precomposeunicode=false ls-files", "precomposeunicode=true ls-files", "check-ignore"} {
		failing := gitWith(t, "case \" $* \" in *'"+words+" '*) exit 128 ;; esac\nexec \"$git\" \"$@\"\n")

		for _, entry := range []string{"conf/.env", ".env.link"} {
			files, err := Copy(t.Context(), discover(t, repo, failing), []string{entry}, cleanCopy)

			failure, ok := errors.AsType[*git.CommandError](err)
			if !ok || failure.ExitCode != 128 || files != nil {
				t.Errorf("with a failing git %s, Copy(%q) = %d files and error %v", words, entry, len(files), err)
			}
		}

		assertHolds(t, cleanCopy, nil)
	}
}
