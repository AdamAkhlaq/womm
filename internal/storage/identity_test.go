package storage

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// Changing an id moves the clean copy and forgets every pass, so these are
// pinned. The hashes were worked out by another program.
func TestIDsAreStable(t *testing.T) {
	t.Parallel()

	tests := []struct{ got, want string }{
		{folderID("/home/dev/My Project"), "my-project-cu5zbxfi3qs6cfzr"},
		{projectID("/home/dev/My Project/.git"), "my-project-cm5clj2xhyrvjaco"},
		{projectID("/srv/tools.git"), "tools-git-3vvop4nc3uxeluji"},
	}

	for _, test := range tests {
		if test.got != test.want {
			t.Errorf("got the id %q, want %q", test.got, test.want)
		}
	}
}

func TestReadablePart(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"":                       "",
		"/":                      "",
		".":                      "",
		"..":                     "",
		"---":                    "",
		".config":                "config",
		"-rf":                    "rf",
		"trailing.-":             "trailing",
		"a/../b":                 "a-b",
		"a  b!":                  "a-b",
		"line\nbreak\x00":        "line-break",
		"MiXeD":                  "mixed",
		"caf\u00e9":              "caf",
		"\u65e5\u672c":           "",
		"\xff\xfebytes":          "bytes",
		"\u212aelvin":            "elvin",
		"exactly-16-chars":       "exactly-16-chars",
		"exactly-16-chars-more":  "exactly-16-chars",
		"fifteen-letters-and":    "fifteen-letters",
		strings.Repeat("x", 300): strings.Repeat("x", 16),
	} {
		if got := readable(name); got != want {
			t.Errorf("readable(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestIDsAreSafeAndDistinct(t *testing.T) {
	t.Parallel()

	paths := []string{
		"/", "/a", "/A", "/a/a", "/a b", "/a-b", "/a_b", "/a/b", "/.", "/..", "/...", "/-", "/--", "/.a", "/-a",
		"/caf\u00e9", "/cafe\u0301", "/CAF\u00c9", "/\xff", "/\xfe", "/a\n", "/a\x00",
		"/" + strings.Repeat("x", 300), "/" + strings.Repeat("x", 301),
		"/one/project", "/two/project", "/one/Project",
	}
	safe := regexp.MustCompile(`^([a-z0-9]+-)*[a-z2-7]{16}$`)
	seen := map[string]string{}

	for _, path := range paths {
		id := folderID(path)
		if !safe.MatchString(id) || len(id) > 33 {
			t.Errorf("the id of %q is %q, which is not a safe name", path, id)
		}

		if again := folderID(path); again != id {
			t.Errorf("the id of %q is first %q and then %q", path, id, again)
		}

		if other, taken := seen[id]; taken {
			t.Errorf("%q and %q share the id %q", other, path, id)
		}

		seen[id] = path
	}
}

// On a file system that ignores case, a folder can be reached through a path
// typed with other capitals. It must still have one id, or it would have two
// locks.
func TestIDsIgnoreTheCapitalsTyped(t *testing.T) {
	t.Parallel()

	parent := filepath.Join(gittest.TempDir(t), "Parent")
	repo := gittest.NewIn(t, filepath.Join(parent, "Project"))
	repo.Write("Sub/file", "")
	repo.Commit("first")

	if !sameFolder(parent, otherCapitals(parent)) {
		if runtime.GOOS == "darwin" && os.Getenv("CI") != "" {
			t.Fatal("the temporary folder of this macOS runner does not ignore case, so nothing tests that a folder has one id: use a runner whose disk does")
		}

		t.Skip("the file system of the temporary folder does not ignore case, so a folder has only one path here")
	}

	worktree := repo.AddWorktree("other")

	for name, test := range map[string]struct {
		repo  *gittest.Repo
		typed string
	}{
		"the project":           {repo, otherCapitals(repo.Dir())},
		"a folder above it":     {repo, filepath.Join(otherCapitals(parent), "Project")},
		"a folder in it":        {repo, filepath.Join(repo.Dir(), "SUB")},
		"all, from a subfolder": {repo, filepath.Join(otherCapitals(parent), "PROJECT", "SUB")},
		"a linked worktree":     {worktree, otherCapitals(worktree.Dir())},
	} {
		want := discover(t, test.repo, test.repo.Dir())
		got := discover(t, test.repo, test.typed)

		if a, b := folderID(want.Root), folderID(got.Root); a != b {
			t.Errorf("%s: from %q git reports %q, not %q, with the ids %q and %q", name, test.typed, got.Root, want.Root, b, a)
		}

		if a, b := projectID(want.CommonDir), projectID(got.CommonDir); a != b {
			t.Errorf("%s: from %q git reports %q, not %q, with the ids %q and %q", name, test.typed, got.CommonDir, want.CommonDir, b, a)
		}
	}
}

// otherCapitals changes only the last part of the path, because the folders
// above it may be on another file system.
func otherCapitals(path string) string {
	name := filepath.Base(path)

	changed := strings.ToUpper(name)
	if changed == name {
		changed = strings.ToLower(name)
	}

	return filepath.Join(filepath.Dir(path), changed)
}

func sameFolder(a, b string) bool {
	first, err := os.Stat(a)
	if err != nil {
		return false
	}

	second, err := os.Stat(b)

	return err == nil && os.SameFile(first, second)
}
