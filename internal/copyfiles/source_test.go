package copyfiles

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

// Git has written a branch's link and not yet the index that tracks it.
func TestLinkDuringGitSwitch(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	_, file := outsideFile(t)
	link(t, file, filepath.Join(repo.Dir(), ".env.local"))
	repo.Write(".git/index.lock", "")

	assertRefused(t, repo, cleanCopy, ErrChanged, ".env.local")

	// The lock says nothing about a file that is not a link.
	repo.Write(".env.a", "a")
	assertCopied(t, repo, ".env.a", "a")
}

// index puts a link in the index under a name that need not be the one on disk.
func index(t *testing.T, repo *gittest.Repo, name, target string) {
	t.Helper()

	hash := repo.GitInput([]byte(target), "hash-object", "-w", "--stdin")
	repo.GitInput([]byte("120000 "+hash+"\t"+name+"\x00"), "update-index", "-z", "--index-info")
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
			index(t, repo, test.tracked, file)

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
	} {
		repo, cleanCopy := project(t)
		_, file := outsideFile(t)

		repo.Write(filepath.Join(filepath.Dir(test.tracked), "keep"), "")
		link(t, file, filepath.Join(repo.Dir(), test.tracked))
		repo.Git("add", "--force", test.tracked)

		want := ErrMissing
		if ignoresCase(t) {
			want = ErrOtherName
		}

		assertRefused(t, repo, cleanCopy, want, test.entry)
		assertHolds(t, cleanCopy, nil)
	}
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
	index(t, repo, "new", "content")
	repo.Write("new/.env", secret)
	assertCopied(t, repo, "new/.env", secret)
}

// Only git's answer that a file is not ignored has an error of its own. A git
// that failed has not said that the file is ignored.
func TestGitFails(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write("conf/.env", secret)

	for _, words := range []string{"ls-files --stage", "precomposeunicode=false ls-files", "precomposeunicode=true ls-files", "check-ignore"} {
		failing := gitWith(t, "case \" $* \" in *'"+words+" '*) exit 128 ;; esac\nexec \"$git\" \"$@\"\n")
		files, err := Copy(t.Context(), discover(t, repo, failing), []string{"conf/.env"}, cleanCopy)

		failure, ok := errors.AsType[*git.CommandError](err)
		if !ok || failure.ExitCode != 128 || files != nil {
			t.Errorf("with a failing git %s, Copy = %d files and error %v", words, len(files), err)
		}

		assertHolds(t, cleanCopy, nil)
	}
}
