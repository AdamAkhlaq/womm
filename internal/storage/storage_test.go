package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const privateDir = fs.ModeDir | 0o700

func TestCacheDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "")

	inHome := filepath.Join(home, ".cache")
	if runtime.GOOS == "darwin" {
		inHome = filepath.Join(home, "Library", "Caches")
	}

	if got, err := CacheDir(); err != nil || got != inHome {
		t.Errorf("CacheDir() = %q, %v, want %q", got, err, inHome)
	}

	moved := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", moved)

	want := moved
	if runtime.GOOS == "darwin" {
		want = inHome
	}

	if got, err := CacheDir(); err != nil || got != want {
		t.Errorf("with XDG_CACHE_HOME set, CacheDir() = %q, %v, want %q", got, err, want)
	}
}

func TestCacheDirUnknown(t *testing.T) {
	for name, home := range map[string]string{"empty": "", "relative": "home"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", home)
			t.Setenv("XDG_CACHE_HOME", "")

			_, err := CacheDir()
			assertRefusal(t, err, ErrNoCacheDir, "Set HOME")
		})
	}
}

func TestOpenMakesAPrivateRoot(t *testing.T) {
	t.Parallel()

	// The cache folder itself is missing for a new user.
	home := gittest.TempDir(t)
	cacheDir := filepath.Join(home, "a", "cache")
	repository := project(t)

	storage := openedFor(t, cacheDir, repository)
	if want := filepath.Join(cacheDir, "womm"); storage.root != want {
		t.Errorf("the root is %q, want %q", storage.root, want)
	}

	assertMode(t, filepath.Join(home, "a"), privateDir)
	assertMode(t, cacheDir, privateDir)
	assertMode(t, storage.root, privateDir)

	kept := filepath.Join(storage.root, "kept")
	write(t, kept, "still here")

	again := openedFor(t, cacheDir, repository)
	if again.root != storage.root {
		t.Errorf("the second root is %q, want %q", again.root, storage.root)
	}

	assertContent(t, kept, "still here")
}

func TestOpenFollowsALinkedCacheFolder(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	link := filepath.Join(folder, "link")
	symlink(t, folder, link)

	// Neither the cache folder nor womm's folder in it exists yet.
	storage := openedFor(t, filepath.Join(link, "cache"), project(t))
	if want := filepath.Join(folder, "cache", "womm"); storage.root != want {
		t.Errorf("the root is %q, want the resolved path %q", storage.root, want)
	}
}

func TestOpenRefuses(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		arrange func(t *testing.T, root string)
		user    int
		want    error
		advice  string
	}{
		"a link to a folder": {
			arrange: func(t *testing.T, root string) {
				t.Helper()
				symlink(t, t.TempDir(), root)
			},
			want: ErrSymbolicLink, advice: "Remove the link",
		},
		"a link to nothing": {
			arrange: func(t *testing.T, root string) {
				t.Helper()
				symlink(t, filepath.Join(t.TempDir(), "missing"), root)
			},
			want: ErrSymbolicLink, advice: "Remove the link",
		},
		"a file": {
			arrange: func(t *testing.T, root string) {
				t.Helper()
				write(t, root, "")
			},
			want: ErrNotFolder, advice: "Move it away",
		},
		"another user's folder": {
			arrange: mkdir,
			user:    1,
			want:    ErrOtherOwner, advice: "run it without",
		},
		"a folder its group may write": {
			arrange: withMode(0o720), want: ErrOpenToOthers, advice: "Remove the folder",
		},
		"a folder others may write": {
			arrange: withMode(0o702), want: ErrOpenToOthers, advice: "Remove the folder",
		},
		"a folder its group may read": {
			arrange: withMode(0o740), want: ErrOpenToOthers, advice: "Remove the folder",
		},
		"a folder others may enter": {
			arrange: withMode(0o701), want: ErrOpenToOthers, advice: "Remove the folder",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cacheDir := gittest.TempDir(t)
			root := filepath.Join(cacheDir, "womm")
			test.arrange(t, root)

			before := gittest.Fingerprint(t, cacheDir)

			// The folder's real owner is whoever runs the test, so the test
			// pretends to be somebody else.
			_, err := open(cacheDir, project(t), os.Geteuid()+test.user)
			assertRefusal(t, err, test.want, test.advice)

			if !strings.Contains(err.Error(), root) {
				t.Errorf("the message does not name %s: %v", root, err)
			}

			if changed := gittest.Changes(before, gittest.Fingerprint(t, cacheDir)); len(changed) > 0 {
				t.Errorf("a refusal changed %q", changed)
			}
		})
	}
}

func TestOpenRefusesARelativeCacheFolder(t *testing.T) {
	t.Chdir(t.TempDir())

	_, err := Open("cache", project(t))
	assertRefusal(t, err, ErrNoCacheDir, "absolute path")
	assertMissing(t, "cache")
}

func TestOpenRefusesInsideTheProject(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Commit("first")
	mkdir(t, filepath.Join(repo.Dir(), "Folder"))

	link := filepath.Join(t.TempDir(), "link")
	symlink(t, repo.Dir(), link)

	main := discover(t, repo, repo.Dir())
	worktree := repo.AddWorktree("other")
	linked := discover(t, worktree, worktree.Dir())

	// A git directory away from its working tree, and not named .git.
	apart := *project(t)
	apart.GitDir = filepath.Join(gittest.TempDir(t), "store.git")
	apart.CommonDir = apart.GitDir
	mkdir(t, apart.GitDir)

	tests := map[string]struct {
		cacheDir   string
		repository *git.Repository
	}{
		"the top folder":                      {repo.Dir(), main},
		"a folder that exists":                {filepath.Join(repo.Dir(), "Folder"), main},
		"a folder that does not exist":        {filepath.Join(repo.Dir(), "a", "b"), main},
		"through a link":                      {filepath.Join(link, "a"), main},
		"the git directory":                   {main.CommonDir, main},
		"a linked worktree":                   {worktree.Dir(), linked},
		"the git directory of a worktree":     {linked.GitDir, linked},
		"the main worktree, from another one": {filepath.Join(repo.Dir(), "a"), linked},
		"a separate working tree":             {apart.Root, &apart},
		"a separate git directory":            {filepath.Join(apart.GitDir, "a"), &apart},
	}

	if other := otherCapitals(repo.Dir()); sameFolder(repo.Dir(), other) {
		tests["the project in other capitals"] = struct {
			cacheDir   string
			repository *git.Repository
		}{filepath.Join(other, "a"), main}
	}

	for _, folder := range []string{repo.Dir(), worktree.Dir()} {
		gittest.AssertUnchanged(t, folder, func() {
			for name, test := range tests {
				if _, err := Open(test.cacheDir, test.repository); !errors.Is(err, ErrInsideProject) {
					t.Errorf("%s: Open(%q) gave %v, want ErrInsideProject", name, test.cacheDir, err)
				}
			}
		})
	}

	_, err := Open(repo.Dir(), main)
	assertRefusal(t, err, ErrInsideProject, "Move the project")
}

func TestOpenRefusesAProjectInItsOwnPlace(t *testing.T) {
	t.Parallel()

	cacheDir := gittest.TempDir(t)
	repo := gittest.NewIn(t, filepath.Join(cacheDir, "womm"))

	_, err := Open(cacheDir, discover(t, repo, repo.Dir()))
	assertRefusal(t, err, ErrInsideProject, "Move the project")
}

func TestOpenBesideTheProject(t *testing.T) {
	t.Parallel()

	repository := project(t)

	// The path starts with the project's, but the folder is not in it.
	openedFor(t, repository.Root+"-cache", repository)

	// A run of womm inside a clean copy has its project in womm's folder.
	outer := opened(t)
	copied := filepath.Join(must(t)(outer.CopyPath()), ".git")
	mkdir(t, copied)
	openedFor(t, filepath.Dir(outer.root), &git.Repository{Root: filepath.Dir(copied), GitDir: copied, CommonDir: copied})
}

func TestOpenWithoutTheProject(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	missing := filepath.Join(t.TempDir(), "missing")

	_, err := Open(cacheDir, &git.Repository{Root: missing, GitDir: missing, CommonDir: missing})
	assertRefusal(t, err, fs.ErrNotExist, "Make sure")
	assertMissing(t, filepath.Join(cacheDir, "womm"))
}

func TestLayout(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	folder, project := storage.folder, storage.project

	if folder == project {
		t.Fatalf("the working folder and the project share the id %q, so this test cannot tell them apart", folder)
	}

	tests := []struct {
		name, want string
		got        func() (string, error)
		exists     bool
	}{
		{"CopyPath", "copies/" + folder, storage.CopyPath, false},
		{"LockPath", "locks/" + folder, storage.LockPath, false},
		{"PortsDir", "ports", storage.PortsDir, true},
		{"SnapshotsPath", "v1/projects/" + project + "/git", storage.SnapshotsPath, false},
		{"PassesDir", "v1/projects/" + project + "/passes", storage.PassesDir, true},
		{"LogsDir", "v1/folders/" + folder + "/logs", storage.LogsDir, true},
		{"SetupCachesDir", "v1/folders/" + folder + "/setup", storage.SetupCachesDir, true},
	}

	for _, test := range tests {
		got := must(t)(test.got())
		if want := filepath.Join(storage.root, test.want); got != want {
			t.Errorf("%s() = %q, want %q", test.name, got, want)
		}

		private := got
		if !test.exists {
			assertMissing(t, got)

			private = filepath.Dir(got)
		}

		for ; private != storage.root; private = filepath.Dir(private) {
			assertMode(t, private, privateDir)
		}

		if again := must(t)(test.got()); again != got {
			t.Errorf("%s() = %q the second time, want %q", test.name, again, got)
		}
	}
}

func TestLayoutReportsWhatIsInTheWay(t *testing.T) {
	t.Parallel()

	storage := opened(t)
	write(t, filepath.Join(storage.root, "v1"), "")
	write(t, filepath.Join(storage.root, "copies"), "")

	for name, method := range map[string]func() (string, error){
		"PassesDir": storage.PassesDir, "CopyPath": storage.CopyPath,
	} {
		if path, err := method(); err == nil || path != "" || !strings.Contains(err.Error(), "try again") {
			t.Errorf("%s() = %q, %v, want an error with advice", name, path, err)
		}
	}
}

func TestWorktreesShareTheProjectOnly(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Commit("first")
	worktree := repo.AddWorktree("other")

	cacheDir := t.TempDir()
	first := openedFor(t, cacheDir, discover(t, repo, repo.Dir()))
	second := openedFor(t, cacheDir, discover(t, worktree, worktree.Dir()))

	for name, pair := range map[string][2]func() (string, error){
		"PassesDir":     {first.PassesDir, second.PassesDir},
		"SnapshotsPath": {first.SnapshotsPath, second.SnapshotsPath},
		"PortsDir":      {first.PortsDir, second.PortsDir},
	} {
		if a, b := must(t)(pair[0]()), must(t)(pair[1]()); a != b {
			t.Errorf("%s differs between worktrees: %q and %q", name, a, b)
		}
	}

	var own []string
	for _, method := range []func() (string, error){
		first.CopyPath, first.LockPath, first.LogsDir, first.SetupCachesDir,
		second.CopyPath, second.LockPath, second.LogsDir, second.SetupCachesDir,
	} {
		own = append(own, must(t)(method()))
	}

	slices.Sort(own)

	if len(slices.Compact(own)) != 8 {
		t.Errorf("two worktrees share a place that belongs to one: %q", own)
	}
}

func withMode(mode fs.FileMode) func(*testing.T, string) {
	return func(t *testing.T, path string) {
		t.Helper()
		mkdir(t, path)

		// Not left to Mkdir, which the umask limits.
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()

	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func assertRefusal(t *testing.T, err, want error, advice string) {
	t.Helper()

	if !errors.Is(err, want) {
		t.Fatalf("got the error %v, want %v", err, want)
	}

	if !strings.Contains(err.Error(), advice) {
		t.Errorf("the message does not say %q: %v", advice, err)
	}
}
