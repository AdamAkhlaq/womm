package cleancopy

import (
	"errors"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func assertChanges(t *testing.T, made *Copy, want ...Change) {
	t.Helper()

	got, err := made.Changes(t.Context())
	must(t, err)

	if !slices.Equal(got, want) {
		t.Errorf("Changes = %#v, want %#v", got, want)
	}

	assertVerifies(t, made, Lines(want)...)
}

func TestChanges(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 300)

	for _, test := range []struct {
		act  func(made *Copy) error
		want Change
		line string
	}{
		{func(made *Copy) error { return os.Remove(made.path + "/a") }, Change{"a", Missing, ""}, `"a" is missing`},
		{func(made *Copy) error { return os.WriteFile(made.path+"/a", []byte("other\n"), 0o600) }, Change{"a", OtherContent, ""}, `"a" has other content`},
		{func(made *Copy) error { return chmod(made.path+"/a", 0o700) }, Change{"a", NowExecutable, ""}, `"a" is now a program`},
		// The kind says what matters more.
		{func(made *Copy) error {
			return errors.Join(os.WriteFile(made.path+"/a", []byte("other\n"), 0o600), chmod(made.path+"/a", 0o700))
		}, Change{"a", NowExecutable, ""}, `"a" is now a program`},
		{func(made *Copy) error { return chmod(made.path+"/run.sh", 0o600) }, Change{"run.sh", NotExecutable, ""}, `"run.sh" is no longer a program`},
		{func(made *Copy) error {
			return errors.Join(os.Remove(made.path+"/a"), syscall.Mkfifo(made.path+"/a", 0o600))
		}, Change{"a", OtherKind, "a named pipe"}, `"a" is now a named pipe`},
		{func(made *Copy) error {
			return errors.Join(os.Rename(made.path+"/src", made.path+"/moved"), os.Symlink("moved", made.path+"/src"))
		}, Change{"src", OtherKind, "a link"}, `"src" is now a link`},
		{func(made *Copy) error {
			return errors.Join(os.Remove(made.path+"/link"), os.Symlink("a", made.path+"/link"))
		}, Change{"link", OtherTarget, ""}, `"link" leads somewhere else`},
		{func(made *Copy) error {
			made.written[long] = state{}

			return nil
		}, Change{long, Unreadable, "file name too long"}, `"` + long[:100] + "..." + long[:100] + `" can no longer be read: file name too long`},
		{func(made *Copy) error {
			return os.WriteFile(made.path+"/.git/HEAD", []byte("ref: refs/heads/main\n"), 0o600)
		}, Change{".git/HEAD", OtherCommit, ""}, `".git/HEAD" no longer names the commit that womm tests, so a git command has moved it`},
		{func(made *Copy) error { return os.RemoveAll(made.path) }, Change{"", RemovedOrReplaced, ""}, "the clean copy itself was removed or replaced"},
		{func(made *Copy) error {
			made.path += "/" + long

			return nil
		}, Change{"", Unreadable, "file name too long"}, "the clean copy itself can no longer be opened: file name too long"},
	} {
		t.Run(test.line, func(t *testing.T) {
			t.Parallel()

			made := handmade(t)
			assertChanges(t, made)
			must(t, test.act(made))
			assertChanges(t, made, test.want)

			if got := test.want.String(); got != test.line {
				t.Errorf("the line is %q, want %q", got, test.line)
			}
		})
	}

	if got, want := (Change{"a", Changing, ""}).String(), `"a" changed while womm read it`; got != want {
		t.Errorf("the line is %q, want %q", got, want)
	}
}

// A path is given as it is, and only the line is made fit to be read.
func TestPathOfChangeIsWhole(t *testing.T) {
	t.Parallel()

	paths := map[string]string{
		"two\nlines":             `"two\nlines" is missing`,
		`a "quoted" name`:        `"a \"quoted\" name" is missing`,
		"\u00e9 and \u202e turn": `"é and \u202e turn" is missing`,
	}

	if runtime.GOOS == "linux" {
		paths["invalid \xff"] = `"invalid \xff" is missing` // The disks of macOS refuse such a name.
	}

	deep := strings.Repeat(strings.Repeat("d", 99)+"/", 50)
	deep = deep[:len(deep)-1] + "e"
	paths[deep] = `"` + deep[:100] + "..." + deep[4900:] + `" is missing`

	for name, line := range paths {
		t.Run(shorten(name), func(t *testing.T) {
			t.Parallel()

			made := handmade(t)
			must(t, made.top.MkdirAll(path.Dir(name), 0o700), made.top.WriteFile(name, []byte("other\n"), 0o600))
			made.written[name] = state{}
			assertChanges(t, made, Change{name, OtherContent, ""})

			must(t, made.top.Remove(name))
			assertChanges(t, made, Change{name, Missing, ""})
			assertVerifies(t, made, line)
		})
	}
}

// Changes has every entry, and only the lines are cut off after ten.
func TestOrderOfChanges(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	must(t, os.Mkdir(made.path+"/dir", 0o700))

	names := []string{"B", "c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "dir-b", "dir.b", "dir/b", "dirb", "\u00e9"}
	want := make([]Change, 0, len(names))
	made.written = make(map[string]state)

	for _, name := range names {
		made.written[name] = state{}
		want = append(want, Change{name, Missing, ""})
	}

	assertChanges(t, made, want...)

	lines := Lines(want)
	if len(lines) != 11 || lines[0] != `"B" is missing` || lines[9] != `"c8" is missing` || lines[10] != "and 5 more" {
		t.Errorf("Lines = %q, want ten of %d and how many more there are", lines, len(want))
	}
}

// They are the words that --json has for them.
func TestWordsOfKinds(t *testing.T) {
	t.Parallel()

	kinds := []ChangeKind{Missing, OtherContent, NowExecutable, NotExecutable, OtherKind, OtherTarget, Changing, Unreadable, OtherCommit, RemovedOrReplaced}
	words := []ChangeKind{"missing", "other_content", "executable", "not_executable", "other_kind", "other_target", "changing", "unreadable", "other_commit", "removed_or_replaced"}

	if !slices.Equal(kinds, words) {
		t.Errorf("the kinds are %q, want %q", kinds, words)
	}
}
