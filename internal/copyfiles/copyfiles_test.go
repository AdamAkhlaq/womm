package copyfiles

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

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

// ignoresCase says whether the temporary folder ignores capitals. The tests that
// ask are about that, and only macOS in CI covers it, so there it must.
func ignoresCase(t *testing.T) bool {
	t.Helper()

	folder := t.TempDir()
	write(t, filepath.Join(folder, "a"), "")

	_, err := os.Lstat(filepath.Join(folder, "A"))
	ignores := err == nil

	t.Logf("the temporary folder ignores capitals: %t", ignores)

	if runtime.GOOS == "darwin" && !ignores {
		t.Fatal("this test proves nothing on macOS when the temporary folder does not ignore capitals. Set TMPDIR to a folder that does")
	}

	return ignores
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
		".env.others":     "#!/bin/sh\n",
	}

	for path, content := range want {
		repo.Write(path, content)
	}

	// `*` in an entry must not match this file and make the entry look tracked.
	repo.Write("odd/ab", "tracked")
	repo.Git("add", "--force", "odd/ab")
	repo.Commit("odd")

	if err := os.Chmod(filepath.Join(repo.Dir(), ".env.script"), 0o711); err != nil { //nolint:gosec // The test is about this mode.
		t.Fatal(err)
	}

	if err := os.Chmod(filepath.Join(repo.Dir(), ".env.others"), 0o655); err != nil { //nolint:gosec // The test is about this mode.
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
		{"named pipe", ".env.local", ErrNotRegularFile, func(t *testing.T, repo *gittest.Repo, _ string) {
			t.Helper()
			pipe(t, filepath.Join(repo.Dir(), ".env.local"))
		}},
		{"link to a named pipe inside", ".env.local", ErrNotRegularFile, func(t *testing.T, repo *gittest.Repo, _ string) {
			t.Helper()
			pipe(t, filepath.Join(repo.Dir(), ".env.pipe"))
			link(t, ".env.pipe", filepath.Join(repo.Dir(), ".env.local"))
		}},
		{"link to a named pipe outside", ".env.local", ErrNotRegularFile, func(t *testing.T, repo *gittest.Repo, outside string) {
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
		{"deep link as parent", "conf/a/b/.env", ErrBehindLink, func(t *testing.T, repo *gittest.Repo, _ string) {
			t.Helper()
			repo.Write("conf/a/other/.env", secret)
			link(t, "other", filepath.Join(repo.Dir(), "conf", "a", "b"))
		}},
		{"links in a circle", ".env.a", ErrLinkLoop, func(t *testing.T, repo *gittest.Repo, _ string) {
			t.Helper()
			link(t, ".env.b", filepath.Join(repo.Dir(), ".env.a"))
			link(t, ".env.a", filepath.Join(repo.Dir(), ".env.b"))
		}},
		{"dangling link to the outside", ".env.a", ErrDanglingLink, func(t *testing.T, repo *gittest.Repo, outside string) {
			t.Helper()
			link(t, filepath.Join(outside, "nothing"), filepath.Join(repo.Dir(), ".env.a"))
		}},
		{"link through a file outside", ".env.a", syscall.ENOTDIR, func(t *testing.T, repo *gittest.Repo, outside string) {
			t.Helper()
			link(t, filepath.Join(outside, "id_rsa", "a"), filepath.Join(repo.Dir(), ".env.a"))
		}},
		{"name that is too long", ".env" + strings.Repeat("a", 300), ErrNameTooLong, nil},
		{"folder name that is too long", strings.Repeat("a", 300) + "/.env", ErrNameTooLong, nil},
		{"link in the middle", "conf/a/b/.env", ErrBehindLink, func(t *testing.T, repo *gittest.Repo, _ string) {
			t.Helper()
			repo.Write("conf/other/b/.env", secret)
			link(t, "other", filepath.Join(repo.Dir(), "conf", "a"))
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

// pipe makes a named pipe with no writer. Opening it for reading must not wait,
// which TestOpeningDoesNotWait checks. If something does wait, this lets it go on,
// so that the tests end. It decides nothing itself.
func pipe(t *testing.T, path string) {
	t.Helper()

	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})

	t.Cleanup(func() {
		cancel()
		<-stopped
	})

	go func() {
		defer close(stopped)

		look := time.NewTicker(time.Second)
		defer look.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-look.C:
			}

			if writer, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil { //nolint:gosec // The test made the pipe.
				_ = writer.Close()
			}
		}
	}()
}

func TestOpeningDoesNotWait(t *testing.T) {
	t.Parallel()

	var flags int

	_, _ = openSource(func(_ string, flag int, _ fs.FileMode) (*os.File, error) {
		flags = flag

		return nil, fs.ErrNotExist
	}, "")

	if flags != os.O_RDONLY|syscall.O_NONBLOCK {
		t.Errorf("flags = %#x, want reading only, without waiting", flags)
	}
}

func TestRefusedPaths(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repository := discover(t, repo)

	for _, entry := range []string{
		"", ".", "a\x00b", "..", "../project/.env", "a/../../b", "/etc", "./.env", "a//b", "certs/", ".git", ".git/config", ".GIT/config",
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
		{"link to the outside as parent", ErrBehindCommittedLink, func(t *testing.T, cleanCopy, outside string) {
			t.Helper()
			link(t, outside, filepath.Join(cleanCopy, "conf"))
		}, func(outside string) map[string]string { return map[string]string{"conf": "-> " + outside} }},
		{"link inside the copy as parent", ErrBehindCommittedLink, func(t *testing.T, cleanCopy, _ string) {
			t.Helper()
			write(t, filepath.Join(cleanCopy, "other", "a"), "a")
			link(t, "other", filepath.Join(cleanCopy, "conf"))
		}, func(string) map[string]string { return map[string]string{"conf": "-> other", "other/a": "a"} }},
		{"deep link as parent", ErrBehindCommittedLink, func(t *testing.T, cleanCopy, _ string) {
			t.Helper()
			write(t, filepath.Join(cleanCopy, "conf", "a", "other", "a"), "a")
			link(t, "other", filepath.Join(cleanCopy, "conf", "a", "b"))
		}, func(string) map[string]string {
			return map[string]string{"conf/a/b": "-> other", "conf/a/other/a": "a"}
		}},
		{"deep link in the middle", ErrBehindCommittedLink, func(t *testing.T, cleanCopy, _ string) {
			t.Helper()
			write(t, filepath.Join(cleanCopy, "conf", "other", "b", "a"), "a")
			link(t, "other", filepath.Join(cleanCopy, "conf", "a"))
		}, func(string) map[string]string { return map[string]string{"conf/a": "-> other", "conf/other/b/a": "a"} }},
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

			entry := "conf/.env"
			if strings.HasPrefix(test.name, "deep") {
				entry = "conf/a/b/.env"
			}

			repo, cleanCopy := project(t)
			repo.Write(entry, secret)

			outside := gittest.TempDir(t)
			write(t, filepath.Join(outside, "canary"), "untouched")
			test.prepare(t, cleanCopy, outside)

			gittest.AssertUnchanged(t, outside, func() {
				assertRefused(t, repo, cleanCopy, test.want, entry)
			})
			assertHolds(t, cleanCopy, test.holds(outside))
		})
	}
}

// The message says which folder in the path is wrong.
func TestErrorNamesFolder(t *testing.T) {
	t.Parallel()

	repo, cleanCopy := project(t)
	repo.Write("conf/a/file", "")
	link(t, "a", filepath.Join(repo.Dir(), "conf", "link"))

	for _, folder := range []string{"conf/a/file", "conf/link"} {
		_, err := Copy(t.Context(), discover(t, repo), []string{folder + "/b/.env"}, cleanCopy)
		if err == nil || !strings.Contains(err.Error(), `"`+folder+`"`) {
			t.Errorf("error = %v, want one that names %q", err, folder)
		}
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
