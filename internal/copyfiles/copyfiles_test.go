package copyfiles

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const secret = "NAME=canary\n"

// project returns a repository that ignores what these tests copy, and an empty
// clean copy.
func project(t *testing.T) (repo *gittest.Repo, cleanCopy string) {
	t.Helper()

	repo = gittest.New(t)
	repo.Write(".gitignore", ".env*\n/secrets/*\n/conf/*\n!/conf/tracked\nodd/\n/:*\n")
	repo.Commit("first")

	return repo, gittest.TempDir(t)
}

func discover(t *testing.T, repo *gittest.Repo, environ ...string) *git.Repository {
	t.Helper()

	program, err := git.Find(t.Context(), append(repo.Environ(), environ...))
	if err != nil {
		t.Fatal(err)
	}

	repository, err := program.Discover(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	return repository
}

func link(t *testing.T, target, path string) {
	t.Helper()

	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func ignoresCase(t *testing.T) bool {
	t.Helper()

	folder := t.TempDir()
	write(t, filepath.Join(folder, "a"), "")

	_, err := os.Lstat(filepath.Join(folder, "A"))

	return err == nil
}

// assertHolds compares the regular files and links in a folder with the wanted
// contents. A link is described by its target.
func assertHolds(t *testing.T, folder string, want map[string]string) {
	t.Helper()

	got := map[string]string{}

	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		name, err := filepath.Rel(folder, path)
		if err != nil {
			return err
		}

		if entry.Type()&fs.ModeSymlink != 0 {
			target, linkErr := os.Readlink(path)
			got[name] = "-> " + target

			return linkErr
		}

		content, err := os.ReadFile(path) //nolint:gosec // The path comes from walking the test's own folder.
		got[name] = string(content)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	if !maps.Equal(got, want) {
		t.Errorf("%s holds %q, want %q", folder, got, want)
	}
}

// assertRefused checks that copying fails for the wanted reason, names the last
// entry and prints no secret.
func assertRefused(t *testing.T, repo *gittest.Repo, cleanCopy string, want error, entries ...string) {
	t.Helper()

	files, err := Copy(t.Context(), discover(t, repo), entries, cleanCopy)
	if !errors.Is(err, want) || files != nil {
		t.Fatalf("Copy(%q) = %v files and error %v, want %v", entries, len(files), err, want)
	}

	if message := err.Error(); !strings.Contains(message, entries[len(entries)-1]) || strings.Contains(message, "canary") {
		t.Errorf("the error does not name the entry, or prints its content: %s", message)
	}
}

func TestCopy(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	want := map[string]string{
		".env.local":      secret,
		".env.empty":      "",
		".env.unfinished": "A=1\nB=no line break",
		"new/deep/.env":   "\x00\xff\r\n",
		":colon":          "1",
		"odd/a*":          "2",
		"odd/line\nbreak": "3",
		".env.script":     "#!/bin/sh\n",
	}

	for path, content := range want {
		repo.Write(path, content)
	}

	// `*` in an entry must not match this file and make the entry look tracked.
	repo.Write("odd/ab", "tracked")
	repo.Git("add", "--force", "odd/ab")
	repo.Commit("odd")

	if err := os.Chmod(filepath.Join(repo.Dir(), ".env.script"), 0o755); err != nil { //nolint:gosec // The test is about this mode.
		t.Fatal(err)
	}

	if err := os.Chmod(filepath.Join(repo.Dir(), ".env.local"), 0o444); err != nil { //nolint:gosec // The test is about this mode.
		t.Fatal(err)
	}

	// Not the order of the names, so that sorting would show.
	entries := slices.SortedFunc(maps.Keys(want), func(a, b string) int { return strings.Compare(b, a) })
	repository := discover(t, repo)

	var files []File

	repo.MakeIndexStale(".gitignore")
	gittest.AssertUnchanged(t, repo.Dir(), func() {
		var err error
		if files, err = Copy(t.Context(), repository, entries, cleanCopy); err != nil {
			t.Error(err)
		}
	})

	assertHolds(t, cleanCopy, want)

	got := make([]string, 0, len(files))

	for _, file := range files {
		got = append(got, file.Path)
		script := file.Path == ".env.script"

		if string(file.Content) != want[file.Path] || file.Executable != script {
			t.Errorf("%q was returned as %q, executable %t", file.Path, file.Content, file.Executable)
		}

		info, err := os.Stat(filepath.Join(cleanCopy, file.Path))
		if err != nil {
			t.Fatal(err)
		}

		mode := fs.FileMode(0o600)
		if script {
			mode = 0o700
		}

		if info.Mode() != mode {
			t.Errorf("%q has mode %s, want %s", file.Path, info.Mode(), mode)
		}
	}

	if !slices.Equal(got, entries) {
		t.Errorf("order = %q, want %q", got, entries)
	}

	if info, err := os.Stat(filepath.Join(cleanCopy, "new")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("a new folder has mode %v (%v), want 0700", info.Mode(), err)
	}
}

func TestLinkedWorktree(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	worktree := repo.AddWorktree("other")

	repo.Write(".env.local", "from the main one")
	assertRefused(t, worktree, cleanCopy, ErrMissing, ".env.local")

	worktree.Write(".env.local", "from the linked one")

	if _, err := Copy(t.Context(), discover(t, worktree), []string{".env.local"}, cleanCopy); err != nil {
		t.Fatal(err)
	}

	assertHolds(t, cleanCopy, map[string]string{".env.local": "from the linked one"})
}

// A link that git ignores was made by the developer, so it is followed, and the
// copy is a file of its own.
func TestIgnoredLinkIsFollowed(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	outside := gittest.TempDir(t)
	write(t, filepath.Join(outside, "shared"), secret)
	link(t, filepath.Join(outside, "shared"), filepath.Join(repo.Dir(), ".env.local"))

	files, err := Copy(t.Context(), discover(t, repo), []string{".env.local"}, cleanCopy)
	if err != nil {
		t.Fatal(err)
	}

	if len(files) != 1 || string(files[0].Content) != secret {
		t.Errorf("files = %v", files)
	}

	assertHolds(t, cleanCopy, map[string]string{".env.local": secret})
}

func TestRefusedSources(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		entry   string
		want    error
		prepare func(t *testing.T, repo *gittest.Repo, outside string)
	}{
		{"missing", ".env.local", ErrMissing, nil},
		{"missing folder", "new/.env", ErrMissing, nil},
		{"tracked", ".env.local", ErrTracked, func(_ *testing.T, repo *gittest.Repo, _ string) {
			repo.Write(".env.local", secret)
			repo.Git("add", "--force", ".env.local")
		}},
		{"not ignored", "plain", ErrNotIgnored, func(_ *testing.T, repo *gittest.Repo, _ string) {
			repo.Write("plain", secret)
		}},
		{"ignored and then not", "conf/tracked", ErrNotIgnored, func(_ *testing.T, repo *gittest.Repo, _ string) {
			repo.Write("conf/tracked", secret)
		}},
		{"folder", ".env.d", ErrNotRegularFile, func(_ *testing.T, repo *gittest.Repo, _ string) {
			repo.Write(".env.d/a", secret)
		}},
		{"folder that is not ignored", "plain", ErrNotRegularFile, func(_ *testing.T, repo *gittest.Repo, _ string) {
			repo.Write("plain/a", secret)
		}},
		{"link to a folder", ".env.local", ErrNotRegularFile, func(t *testing.T, repo *gittest.Repo, outside string) {
			t.Helper()
			link(t, outside, filepath.Join(repo.Dir(), ".env.local"))
		}},
		{"dangling link", ".env.local", ErrDanglingLink, func(t *testing.T, repo *gittest.Repo, _ string) {
			t.Helper()
			link(t, "nothing", filepath.Join(repo.Dir(), ".env.local"))
		}},
		// Opening either pipe would wait for ever. The test would then reach the
		// time limit of go test.
		{"named pipe", ".env.local", ErrNotRegularFile, func(t *testing.T, repo *gittest.Repo, _ string) {
			t.Helper()
			pipe(t, filepath.Join(repo.Dir(), ".env.local"))
		}},
		{"link to a named pipe", ".env.local", ErrNotRegularFile, func(t *testing.T, repo *gittest.Repo, outside string) {
			t.Helper()
			pipe(t, filepath.Join(outside, "pipe"))
			link(t, filepath.Join(outside, "pipe"), filepath.Join(repo.Dir(), ".env.local"))
		}},
		{"tracked link", ".env.local", ErrTracked, func(t *testing.T, repo *gittest.Repo, outside string) {
			t.Helper()
			link(t, filepath.Join(outside, "id_rsa"), filepath.Join(repo.Dir(), ".env.local"))
			repo.Git("add", "--force", ".env.local")
		}},
		{"tracked link as parent", "secrets/id_rsa", ErrBehindLink, func(t *testing.T, repo *gittest.Repo, outside string) {
			t.Helper()
			link(t, outside, filepath.Join(repo.Dir(), "secrets"))
			repo.Commit("trap")
		}},
		{"link inside the project as parent", "conf/.env", ErrBehindLink, func(t *testing.T, repo *gittest.Repo, _ string) {
			t.Helper()
			repo.Write("other/.env", secret)
			link(t, "other", filepath.Join(repo.Dir(), "conf"))
		}},
		{"file as parent", ".env.local/a", ErrNotFolder, func(_ *testing.T, repo *gittest.Repo, _ string) {
			repo.Write(".env.local", secret)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo, cleanCopy := project(t)
			outside := gittest.TempDir(t)
			write(t, filepath.Join(outside, "id_rsa"), secret)

			if test.prepare != nil {
				test.prepare(t, repo, outside)
			}

			assertRefused(t, repo, cleanCopy, test.want, test.entry)
			assertHolds(t, cleanCopy, nil)
		})
	}
}

func pipe(t *testing.T, path string) {
	t.Helper()

	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRefusedPaths(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repository := discover(t, repo)

	for _, entry := range []string{
		"", ".", "..", "../project/.env", "a/../../b", "/etc", "./.env", "a//b", "certs/", ".git", ".git/config", ".GIT/config",
	} {
		if _, err := Copy(t.Context(), repository, []string{entry}, cleanCopy); !errors.Is(err, ErrPath) {
			t.Errorf("error for %q = %v, want %v", entry, err, ErrPath)
		}
	}

	if _, err := Copy(t.Context(), &git.Repository{Root: "."}, nil, cleanCopy); err == nil {
		t.Error("a relative working folder was accepted")
	}

	if _, err := Copy(t.Context(), repository, nil, "."); err == nil {
		t.Error("a relative clean copy was accepted")
	}
}

func TestRefusedDestinations(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		want    error
		prepare func(t *testing.T, cleanCopy, outside string)
		holds   func(outside string) map[string]string
	}{
		{"link to the outside as parent", ErrBehindLink, func(t *testing.T, cleanCopy, outside string) {
			t.Helper()
			link(t, outside, filepath.Join(cleanCopy, "conf"))
		}, func(outside string) map[string]string { return map[string]string{"conf": "-> " + outside} }},
		{"link inside the copy as parent", ErrBehindLink, func(t *testing.T, cleanCopy, _ string) {
			t.Helper()
			write(t, filepath.Join(cleanCopy, "other", "a"), "a")
			link(t, "other", filepath.Join(cleanCopy, "conf"))
		}, func(string) map[string]string { return map[string]string{"conf": "-> other", "other/a": "a"} }},
		{"file as parent", ErrNotFolder, func(t *testing.T, cleanCopy, _ string) {
			t.Helper()
			write(t, filepath.Join(cleanCopy, "conf"), "a")
		}, func(string) map[string]string { return map[string]string{"conf": "a"} }},
		{"existing file", ErrExists, func(t *testing.T, cleanCopy, _ string) {
			t.Helper()
			write(t, filepath.Join(cleanCopy, "conf", ".env"), "a")
		}, func(string) map[string]string { return map[string]string{"conf/.env": "a"} }},
		{"existing link to the outside", ErrExists, func(t *testing.T, cleanCopy, outside string) {
			t.Helper()
			write(t, filepath.Join(cleanCopy, "conf", "a"), "a")
			link(t, filepath.Join(outside, "new"), filepath.Join(cleanCopy, "conf", ".env"))
		}, func(outside string) map[string]string {
			return map[string]string{"conf/a": "a", "conf/.env": "-> " + filepath.Join(outside, "new")}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo, cleanCopy := project(t)
			repo.Write("conf/.env", secret)

			outside := gittest.TempDir(t)
			write(t, filepath.Join(outside, "canary"), "untouched")
			test.prepare(t, cleanCopy, outside)

			gittest.AssertUnchanged(t, outside, func() {
				assertRefused(t, repo, cleanCopy, test.want, "conf/.env")
			})
			assertHolds(t, cleanCopy, test.holds(outside))
		})
	}
}

func TestFirstProblemStops(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.a", "a")
	repo.Write(".env.c", "c")

	assertRefused(t, repo, cleanCopy, ErrMissing, ".env.a", ".env.b")
	assertHolds(t, cleanCopy, map[string]string{".env.a": "a"})

	_, err := Copy(t.Context(), discover(t, repo), []string{".env.b", ".env.c"}, cleanCopy)
	if !errors.Is(err, ErrMissing) {
		t.Errorf("error = %v, want %v", err, ErrMissing)
	}

	assertHolds(t, cleanCopy, map[string]string{".env.a": "a"})
}

func TestDuplicate(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.a", "a")
	assertRefused(t, repo, cleanCopy, ErrDuplicate, ".env.a", ".env.a")
}

func TestNamesThatDifferInCapitals(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.a", secret)
	write(t, filepath.Join(cleanCopy, ".ENV.a"), "committed")

	if ignoresCase(t) {
		assertRefused(t, repo, cleanCopy, ErrExists, ".env.a")
		assertHolds(t, cleanCopy, map[string]string{".ENV.a": "committed"})

		return
	}

	if _, err := Copy(t.Context(), discover(t, repo), []string{".env.a"}, cleanCopy); err != nil {
		t.Fatal(err)
	}

	assertHolds(t, cleanCopy, map[string]string{".ENV.a": "committed", ".env.a": secret})
}

// Git calls .env.a ignored although the file system finds the tracked link.
func TestTrackedLinkInOtherCapitals(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	outside := gittest.TempDir(t)
	write(t, filepath.Join(outside, "id_rsa"), secret)
	link(t, filepath.Join(outside, "id_rsa"), filepath.Join(repo.Dir(), ".ENV.a"))
	repo.Git("add", "--force", ".ENV.a")

	want := ErrMissing
	if ignoresCase(t) {
		want = ErrOtherName
	}

	assertRefused(t, repo, cleanCopy, want, ".env.a")
	assertHolds(t, cleanCopy, nil)
}

func TestSizeLimit(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.large", strings.Repeat("a", maxSize))
	repo.Write(".env.larger", strings.Repeat("a", maxSize+1))

	files, err := Copy(t.Context(), discover(t, repo), []string{".env.large"}, cleanCopy)
	if err != nil || len(files) != 1 || len(files[0].Content) != maxSize {
		t.Errorf("a file of %d bytes gave %d files and error %v", maxSize, len(files), err)
	}

	assertRefused(t, repo, cleanCopy, ErrTooLarge, ".env.larger")
}

func TestUnreadableFile(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root can read a file whatever its mode")
	}

	repo, cleanCopy := project(t)
	repo.Write(".env.local", secret)

	if err := os.Chmod(filepath.Join(repo.Dir(), ".env.local"), 0); err != nil {
		t.Fatal(err)
	}

	assertRefused(t, repo, cleanCopy, fs.ErrPermission, ".env.local")
	assertHolds(t, cleanCopy, nil)
}

// Only git's answer that a file is not ignored has an error of its own. A git
// that failed has not said that the file is ignored.
func TestGitFails(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.local", secret)

	program, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	for _, subcommand := range []string{"ls-files", "check-ignore"} {
		repository := discover(t, repo, "PATH="+failingGit(t, program, subcommand))

		files, err := Copy(t.Context(), repository, []string{".env.local"}, cleanCopy)

		failure, ok := errors.AsType[*git.CommandError](err)
		if !ok || failure.ExitCode != 128 || files != nil {
			t.Errorf("with a failing git %s, Copy = %d files and error %v", subcommand, len(files), err)
		}

		assertHolds(t, cleanCopy, nil)
	}
}

// failingGit returns a folder with a git that fails for one subcommand.
func failingGit(t *testing.T, program, subcommand string) string {
	t.Helper()

	folder := gittest.TempDir(t)
	script := "#!/bin/sh\ncase \" $* \" in *\" " + subcommand + " \"*) exit 128 ;; esac\nexec '" + program + "' \"$@\"\n"

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(filepath.Join(folder, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	return folder
}

func TestFailedWriteLeavesNoFile(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write("new/.env", secret)

	half := func(file *os.File, content []byte) (int, error) {
		written, err := file.Write(content[:len(content)/2])

		return written, errors.Join(err, syscall.ENOSPC)
	}

	files, err := copyWith(t.Context(), discover(t, repo), []string{"new/.env"}, cleanCopy, half)
	if !errors.Is(err, syscall.ENOSPC) || files != nil {
		t.Errorf("Copy = %d files and error %v, want %v", len(files), err, syscall.ENOSPC)
	}

	assertHolds(t, cleanCopy, nil)
}

// What is returned must be what was written, even when the project's file
// changes at the last moment.
func TestSourceChangesDuringCopy(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.local", "old")

	changing := func(file *os.File, content []byte) (int, error) {
		repo.Write(".env.local", "newer")

		return file.Write(content)
	}

	files, err := copyWith(t.Context(), discover(t, repo), []string{".env.local"}, cleanCopy, changing)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(files[0].Content, []byte("old")) {
		t.Errorf("content = %q, want the old one", files[0].Content)
	}

	assertHolds(t, cleanCopy, map[string]string{".env.local": "old"})
}

func TestInterrupted(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write(".env.a", "a")

	cause := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	repository := discover(t, repo)

	stopping := func(file *os.File, content []byte) (int, error) {
		cancel(cause)

		return file.Write(content)
	}

	// The second file is missing, which must not hide the interruption.
	files, err := copyWith(ctx, repository, []string{".env.a", ".env.b"}, cleanCopy, stopping)
	if !errors.Is(err, cause) || files != nil {
		t.Errorf("Copy = %d files and error %v, want %v", len(files), err, cause)
	}
}
