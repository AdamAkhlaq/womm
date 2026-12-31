package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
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
	tests := map[string]struct{ home, xdg string }{
		"empty":    {},
		"relative": {home: "home"},
	}

	// A usable HOME does not make up for it, or there would be a second store.
	if runtime.GOOS != "darwin" {
		tests["relative XDG_CACHE_HOME"] = struct{ home, xdg string }{t.TempDir(), "cache"}
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", test.home)
			t.Setenv("XDG_CACHE_HOME", test.xdg)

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

	// Homes whose .git is a file. The cache folder is in one by default.
	separate := homeWithSeparateGitDir(t)
	fromSeparate := separate.AddWorktree("feature")
	linkedHome, fromBare := homeLinkedToBare(t)

	relative := homeWithSeparateGitDir(t)
	fromRelative := relative.AddWorktree("feature")
	write(t, filepath.Join(relative.Dir(), ".git"), "gitdir: ../dotfiles.git\n")

	// Path files that git accepts and does not write itself.
	returns := homeWithSeparateGitDir(t)
	fromReturns := returns.AddWorktree("feature")
	write(t, filepath.Join(returns.Dir(), ".git"), "gitdir: ../dotfiles.git\r\n")

	returnsHome, fromReturnsHome := homeLinkedToBare(t)
	write(t, filepath.Join(discover(t, returnsHome, returnsHome.Dir()).GitDir, "commondir"), "../..\r\n")

	// The link leads beside the git directory, so ".." after it does too.
	linkedPath := homeWithSeparateGitDir(t)
	fromLinkedPath := linkedPath.AddWorktree("feature")
	beside := filepath.Join(filepath.Dir(linkedPath.Dir()), "beside")
	mkdir(t, beside)
	symlink(t, beside, filepath.Join(linkedPath.Dir(), "link"))
	write(t, filepath.Join(linkedPath.Dir(), ".git"), "gitdir: link/../dotfiles.git\n")

	tests := map[string]struct {
		cacheDir   string
		repository *git.Repository
	}{
		"a .git that ends in a carriage return": {
			filepath.Join(returns.Dir(), ".cache"), discover(t, fromReturns, fromReturns.Dir()),
		},
		"a commondir that ends in a carriage return": {
			filepath.Join(returnsHome.Dir(), ".cache"), discover(t, fromReturnsHome, fromReturnsHome.Dir()),
		},
		"a .git that goes up from a link": {
			filepath.Join(linkedPath.Dir(), ".cache"), discover(t, fromLinkedPath, fromLinkedPath.Dir()),
		},
		"a home with a separate git directory": {
			filepath.Join(separate.Dir(), ".cache"), discover(t, fromSeparate, fromSeparate.Dir()),
		},
		"a home that names its git directory by a relative path": {
			filepath.Join(relative.Dir(), ".cache"), discover(t, fromRelative, fromRelative.Dir()),
		},
		"a home that is a worktree of a bare repository": {
			filepath.Join(linkedHome.Dir(), ".cache"), discover(t, fromBare, fromBare.Dir()),
		},
		"a linked worktree, from the main one": {filepath.Join(worktree.Dir(), "a"), main},
		"the top folder":                       {repo.Dir(), main},
		"a folder that exists":                 {filepath.Join(repo.Dir(), "Folder"), main},
		"a folder that does not exist":         {filepath.Join(repo.Dir(), "a", "b"), main},
		"through a link":                       {filepath.Join(link, "a"), main},
		"the git directory":                    {main.CommonDir, main},
		"a linked worktree":                    {worktree.Dir(), linked},
		"the git directory of a worktree":      {linked.GitDir, linked},
		"the main worktree, from another one":  {filepath.Join(repo.Dir(), "a"), linked},
		"a separate working tree":              {apart.Root, &apart},
		"a separate git directory":             {filepath.Join(apart.GitDir, "a"), &apart},
	}

	if other := otherCapitals(repo.Dir()); sameFolder(repo.Dir(), other) {
		tests["the project in other capitals"] = struct {
			cacheDir   string
			repository *git.Repository
		}{filepath.Join(other, "a"), main}
	}

	for _, folder := range []string{repo.Dir(), worktree.Dir(), separate.Dir(), relative.Dir(), linkedHome.Dir(), returns.Dir(), returnsHome.Dir(), linkedPath.Dir()} {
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

// homeWithSeparateGitDir returns a working tree whose git directory is beside it.
func homeWithSeparateGitDir(t *testing.T) *gittest.Repo {
	t.Helper()

	folder := gittest.TempDir(t)
	home := gittest.NewIn(t, filepath.Join(folder, "home"), "--separate-git-dir="+filepath.Join(folder, "dotfiles.git"))
	home.Commit("first")

	return home
}

// homeLinkedToBare returns two linked worktrees of one bare repository.
func homeLinkedToBare(t *testing.T) (home, feature *gittest.Repo) {
	t.Helper()

	origin := gittest.New(t)
	origin.Commit("first")

	bare := origin.Clone("--bare")

	return bare.AddWorktree("home"), bare.AddWorktree("feature")
}

// Other projects, and what is left of one, do not stop womm.
func TestOpenBelowAnotherProject(t *testing.T) {
	t.Parallel()

	home := homeWithSeparateGitDir(t)
	openedFor(t, filepath.Join(home.Dir(), ".cache"), project(t))

	linked, _ := homeLinkedToBare(t)
	openedFor(t, filepath.Join(linked.Dir(), ".cache"), project(t))

	for _, content := range []string{"", "gitdir: ", "gitdir: missing\n", "gitdir: .git/a\n", "no\x00path"} {
		folder := gittest.TempDir(t)
		write(t, filepath.Join(folder, ".git"), content)
		openedFor(t, folder, project(t))
	}
}

func TestOpenWhenAWorktreeCannotBeRead(t *testing.T) {
	t.Parallel()

	// A .git that cannot be followed for another reason than being absent. As
	// root, a mode cannot bring that about, but links in a circle can.
	circle := gittest.TempDir(t)
	symlink(t, ".git", filepath.Join(circle, ".git"))

	gitDir := gittest.TempDir(t)
	symlink(t, "commondir", filepath.Join(gitDir, "commondir"))

	named := gittest.TempDir(t)
	write(t, filepath.Join(named, ".git"), "gitdir: "+gitDir+"\n")

	linked := gittest.TempDir(t)
	symlink(t, gitDir, filepath.Join(linked, ".git"))

	for _, folder := range []string{circle, named, linked} {
		cacheDir := filepath.Join(folder, "a")

		_, err := Open(cacheDir, project(t))
		assertRefusal(t, err, syscall.ELOOP, "ask its owner")
		assertRefusal(t, err, syscall.ELOOP, fmt.Sprintf("set XDG_CACHE_HOME to a folder that is not below %q", folder))
		assertMissing(t, cacheDir)
	}
}

func TestOpenBelowAnUnreadableFile(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	path := filepath.Join(folder, ".git")
	write(t, path, "gitdir: missing\n")
	chmod(t, path, 0)

	// Root can read it all the same, and finds that it leads nowhere.
	var want error
	if os.Geteuid() != 0 {
		want = fs.ErrPermission
	}

	if _, err := Open(folder, project(t)); !errors.Is(err, want) {
		t.Errorf("got the error %v, want %v", err, want)
	}
}

// An ordinary .git folder is another project, or this one, whether or not womm
// may look into it.
func TestOpenBelowAnUnreadableGitFolder(t *testing.T) {
	t.Parallel()

	// This one stops an ordinary user, but not root.
	closed := gittest.TempDir(t)
	closedGitDir := filepath.Join(closed, ".git")
	mkdir(t, closedGitDir)
	chmod(t, closedGitDir, 0)
	t.Cleanup(func() { chmod(t, closedGitDir, 0o700) })

	// This one stops both.
	circle := gittest.TempDir(t)
	circleGitDir := filepath.Join(circle, ".git")
	mkdir(t, circleGitDir)
	symlink(t, "commondir", filepath.Join(circleGitDir, "commondir"))

	for folder, gitDir := range map[string]string{closed: closedGitDir, circle: circleGitDir} {
		worktree := &git.Repository{Root: gittest.TempDir(t), GitDir: gitDir, CommonDir: gitDir}

		_, err := Open(folder, worktree)
		assertRefusal(t, err, ErrInsideProject, "Move the project")

		openedFor(t, folder, project(t))
	}
}

func TestOpenDoesNotReadANamedPipe(t *testing.T) {
	t.Parallel()

	inDotGit := gittest.TempDir(t)
	mkdir(t, filepath.Join(inDotGit, ".git"))
	dotGitUntouched := namedPipe(t, filepath.Join(inDotGit, ".git", "commondir"))

	openedFor(t, inDotGit, project(t))
	dotGitUntouched()

	asDotGit := gittest.TempDir(t)
	asDotGitUntouched := namedPipe(t, filepath.Join(asDotGit, ".git"))

	openedFor(t, asDotGit, project(t))
	asDotGitUntouched()

	gitDir := gittest.TempDir(t)
	namedUntouched := namedPipe(t, filepath.Join(gitDir, "commondir"))
	named := gittest.TempDir(t)
	write(t, filepath.Join(named, ".git"), "gitdir: "+gitDir+"\n")

	if _, err := Open(named, project(t)); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("got the error %v, want one that says what is wrong with commondir", err)
	}

	namedUntouched()
}

// namedPipe makes a named pipe and returns a check that nobody has read it. A
// reader does not wait for ever, because a writer comes, says so and leaves.
func namedPipe(t *testing.T, path string) (assertUntouched func()) {
	t.Helper()

	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	met := make(chan struct{})

	go func() {
		// This waits until somebody opens the pipe to read it.
		writer, err := os.OpenFile(path, os.O_WRONLY, 0) //nolint:gosec // The path is in the test's own folder.

		close(met)

		if err == nil {
			_ = writer.Close()
		}
	}()

	t.Cleanup(func() {
		reader, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // The path is in the test's own folder.
		if err != nil {
			t.Error(err)

			return
		}

		<-met

		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})

	return func() {
		t.Helper()

		select {
		case <-met:
			t.Errorf("the named pipe %s was opened for reading", path)
		default:
		}
	}
}

func chmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()

	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSaysThatThePathMustBeFolders(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	symlink(t, "loop", filepath.Join(folder, "loop"))
	symlink(t, "missing", filepath.Join(folder, "dangling"))
	write(t, filepath.Join(folder, "file"), "")

	for _, name := range []string{"loop", "dangling", "file"} {
		if _, err := Open(filepath.Join(folder, name), project(t)); err == nil || !strings.Contains(err.Error(), "every part of the path is a folder") {
			t.Errorf("%s: got the error %v, want one that says what the path must be", name, err)
		}
	}
}

type fakeInfo struct {
	fs.FileInfo

	status syscall.Stat_t
}

func (*fakeInfo) Mode() fs.FileMode { return privateDir }
func (*fakeInfo) IsDir() bool       { return true }
func (f *fakeInfo) Sys() any        { return &f.status }

// The user and group that run the test are often both 0, so this names others.
func TestInspectComparesTheOwner(t *testing.T) {
	t.Parallel()

	const owner, group = 1234, 5678

	info := &fakeInfo{status: syscall.Stat_t{Uid: owner, Gid: group}}
	for user, want := range map[int]error{owner: nil, group: ErrOtherOwner, 0: ErrOtherOwner} {
		if err := inspect(info, user); !errors.Is(err, want) {
			t.Errorf("for the user %d, inspect gave %v, want %v", user, err, want)
		}
	}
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
		{"RunsPath", "runs/" + folder, storage.RunsPath, false},
		{"PortsDir", "ports", storage.PortsDir, true},
		{"SnapshotsPath", "v1/projects/" + project + "/git", storage.SnapshotsPath, false},
		{"PassesDir", "v1/projects/" + project + "/passes", storage.PassesDir, true},
		{"LastSeenDir", "v1/projects/" + project + "/last-seen", storage.LastSeenDir, true},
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
		"LastSeenDir":   {first.LastSeenDir, second.LastSeenDir},
		"SnapshotsPath": {first.SnapshotsPath, second.SnapshotsPath},
		"PortsDir":      {first.PortsDir, second.PortsDir},
	} {
		if a, b := must(t)(pair[0]()), must(t)(pair[1]()); a != b {
			t.Errorf("%s differs between worktrees: %q and %q", name, a, b)
		}
	}

	var own []string
	for _, method := range []func() (string, error){
		first.CopyPath, first.LockPath, first.RunsPath, first.LogsDir, first.SetupCachesDir,
		second.CopyPath, second.LockPath, second.RunsPath, second.LogsDir, second.SetupCachesDir,
	} {
		own = append(own, must(t)(method()))
	}

	slices.Sort(own)

	if len(slices.Compact(own)) != 10 {
		t.Errorf("two worktrees share a place that belongs to one: %q", own)
	}
}

func withMode(mode fs.FileMode) func(*testing.T, string) {
	return func(t *testing.T, path string) {
		t.Helper()
		mkdir(t, path)

		// Not left to Mkdir, which the umask limits.
		chmod(t, path, mode)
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
