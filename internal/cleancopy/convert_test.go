package cleancopy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// committed makes a commit of these files in a new repository, with exactly the
// bytes given here.
func committed(t *testing.T, files map[string]string, options ...string) (repo *gittest.Repo, commit string) {
	t.Helper()

	repo = gittest.New(t, options...)

	var stream strings.Builder

	stream.WriteString("commit refs/heads/made\ncommitter A <a@example.invalid> 1 +0000\ndata 0\n")

	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(&stream, "M 100644 inline %s\ndata %d\n%s\n", name, len(files[name]), files[name])
	}

	repo.GitInput([]byte(stream.String()), "fast-import", "--quiet")

	commit = repo.Git("rev-parse", "made")

	return repo, commit
}

// createdAfter makes a copy, and acts in it between the checkout and the comparison.
func createdAfter(t *testing.T, source *Source, commit string, act func(top string)) (*Copy, error) {
	t.Helper()

	entries, err := source.Store.Tree(t.Context(), exact(t, source, commit).Commit)
	must(t, err)

	carried, err := source.conversion(t.Context(), entries)
	must(t, err)

	folder, err := Claim(t.Context(), source.Storage)
	must(t, err)
	t.Cleanup(func() { must(t, folder.Remove(context.WithoutCancel(t.Context()))) })

	folder.reached = func(point string) {
		if point == "checked out" {
			act(folder.path)
		}
	}

	return folder, source.fill(t.Context(), commit, entries, carried, folder)
}

// spoil changes one byte of a file, near its end.
func spoil(t *testing.T, path string) {
	t.Helper()

	content, err := os.ReadFile(path) //nolint:gosec // The test made it.
	must(t, err)

	content[len(content)-3] ^= 1
	must(t, os.WriteFile(path, content, 0o600)) //nolint:gosec // The test made it.
}

// Each of these is written by git with other bytes than it stores, or could be.
func TestConvertedFileIsCompared(t *testing.T) {
	t.Parallel()

	const (
		text  = "one two\nthree four\n"
		ident = "one $Id$ two\nthree four\n"
	)

	for name, test := range map[string]struct {
		attributes, settings string
		// The first are compared on the disk, and the others only as git stores
		// them.
		compared, others map[string]string
	}{
		"attributes": {
			"*.crlf text eol=crlf\n*.auto text=auto eol=crlf\n*.id ident\n*.both text eol=crlf ident\n*.either text=auto eol=crlf ident\n" +
				"*.unknown working-tree-encoding=NOSUCH\n*.unknown-crlf text eol=crlf working-tree-encoding=NOSUCH\n" +
				"*.latin working-tree-encoding=ISO-8859-1\n*.seven working-tree-encoding=UTF-7\n*.wide working-tree-encoding=UTF-16\n*.wider working-tree-encoding=UTF-32LE\n*.text text\n",
			"",
			map[string]string{"a.auto": text, "a.id": ident, "a.both": ident, "a.either": ident, "mixed.text": "one\r\ntwo\nthree\n", "plain": "$Id: x $\nthree\n", "windows.either": "$Id$\r\none\ntwo\n", "windows.crlf": "one\r\ntwo\r\n", "a.unknown": "caf\u00e9 is\n", "a.unknown-crlf": "caf\u00e9 is\n"},
			map[string]string{"mixed.crlf": "one\r\ntwo\nthree\n", "zero.crlf": "a\x00\r\nb\nthree\n", "old.id": "$Id: before $\nthree\n", "a.latin": "caf\u00e9 is\n", "a.seven": "caf\u00e9 is\n", "zero.id": "\x00 $Id: before $\nthree\n", "zz.wide": "caf\u00e9 is\n", "zz.wider": "caf\u00e9 is\n"},
		},
		"core.autocrlf": {
			"*.upper filter=upper\n*.two filter=upper working-tree-encoding=NOSUCH\n*.gone filter=gone\n*.empty filter=empty\n*.id ident\n*.text text\n*.before crlf\n",
			"[core]\n\tautocrlf = true\n[filter \"upper\"]\n\tsmudge = tr a-z A-Z\n\tclean = exit 1\n\trequired = true\n[filter \"gone\"]\n\tclean = cat\n[filter \"empty\"]\n\tsmudge =\n",
			map[string]string{"a": text, "mixed": "one\r\ntwo\nthree\n", "zero": "a\x00\nb\nthree\n", "old": "one\rtwo\nthree\n", "a.gone": text, "a.empty": text, "a.id": ident},
			map[string]string{"a.upper": "one two\nthree\n", "a.two": "one two\nthree\n", "a.text": "one\rtwo\nthree\n", "a.before": "one\rtwo\nthree\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			files := maps.Clone(test.compared)
			maps.Copy(files, test.others)
			files[".gitattributes"] = test.attributes

			repo, commit := committed(t, files)
			configure(t, repo, test.settings)

			// Git would put colours into its answers.
			source := sourceIn(t, repo, t.TempDir(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=color.ui", "GIT_CONFIG_VALUE_0=always")

			// Nothing notices these, and the note says so.
			made, err := createdAfter(t, source, commit, func(top string) {
				for name := range test.others {
					spoil(t, filepath.Join(top, name))
				}
			})
			must(t, err)
			assertVerifies(t, made)

			_, err = createdAfter(t, source, commit, func(top string) {
				for name := range files {
					if name != ".gitattributes" {
						spoil(t, filepath.Join(top, name))
					}
				}
			})
			if !errors.Is(err, ErrAltered) {
				t.Fatalf("error = %v, want %v", err, ErrAltered)
			}

			var want []string
			for _, name := range slices.Sorted(maps.Keys(test.compared)) {
				want = append(want, strconv.Quote(name))
			}

			assertSays(t, err, strings.Join(want, ", ")+": this is not as")

			// Git would not leave these as it stores them.
			_, err = createdAfter(t, source, commit, func(top string) {
				write(t, top+"/a.id", ident)
			})
			assertSays(t, err, `"a.id": this is not as`)
		})
	}
}

// Git's own answer is the only one that womm accepts, for any content.
func TestUndoingIsExact(t *testing.T) {
	t.Parallel()

	files := make(map[string]string)
	rules := map[string]string{"text": "text eol=crlf", "auto": "text=auto eol=crlf", "id": "ident -text", "text-id": "text eol=crlf ident", "auto-id": "text=auto eol=crlf ident"}

	var lines strings.Builder

	for kind, rule := range rules {
		fmt.Fprintf(&lines, "*.%s %s\n", kind, rule)

		for i, content := range []string{
			"", "a", "\n", "\r", "\r\n", "\n\n", "a\n", "a\nb", "a\r\n", "a\r\nb\n", "a\r\r\n", "a\r\r\nb\n", "a\rb\n", "a\n\r", "\n\r\n", "a\x00b\n", "a\x01\n", strings.Repeat("a", 127) + "\x01\n",
			strings.Repeat("a", 128) + "\x01\n", strings.Repeat("a", 127) + "\x7f\n", strings.Repeat("a", 128) + "\x7f\n", strings.Repeat("a", 127) + "\u00e9\n", strings.Repeat("a", 300) + "\rb\n", strings.Repeat("a", 300) + "\x00\n", "a\n\x1a", "a\n\x1a\x1a", "\b\t\x1b\f\n", "a\v\n",
			"$Id$", "$Id$\n", "a $Id$ b $Id$\nc\n", "$Id$Id$\n", "$Id$Id$Id$\n", "$$Id$$\n", "$I$Id$\n", "$Id$$Id$\n", "$Id\n$\n", "$id$\n", "$Id$\r\n", "$Id$\r\nb\n", "$Id: x $\n", "$Id: x y $\n", "$Id: x\n$\n", "$Id:$\n", "$Id: \n", "$Id$\x00\n",
			strings.Repeat("a", 997) + "\n$Id$\n" + strings.Repeat("line\n", 9), strings.Repeat("a\n", 600), strings.Repeat("$Id$\n", 300),
		} {
			// With text=auto, git reads past the end of its memory here, and can crash.
			if kind == "auto-id" && content == "$Id:$\n" {
				continue
			}

			files[fmt.Sprintf("%02d.%s", i, kind)] = content
		}
	}

	files[".gitattributes"] = lines.String()

	for _, format := range []string{"sha1", "sha256"} {
		least := 170

		// One rule is enough to see that the length of a name does not matter.
		if format == "sha256" {
			least = 30

			maps.DeleteFunc(files, func(name, _ string) bool { return name[0] != '.' && !strings.HasSuffix(name, ".auto-id") })
		}

		repo, commit := committed(t, files, "--object-format="+format)
		repo.Git("read-tree", "-m", "-u", commit)

		source := sourceOf(t, repo)
		entries, err := source.Project.Tree(t.Context(), commit)
		must(t, err)

		given, err := attributesOf(t.Context(), source.Project, entries)
		must(t, err)

		carried := &conversion{}

		uncertain, err := carried.uncertain(t.Context(), source.Project, entries, given)
		must(t, err)

		proved := 0

		for _, entry := range entries {
			rules := given[entry.Path]
			written, err := os.ReadFile(filepath.Join(repo.Dir(), entry.Path))
			must(t, err)

			stored := files[entry.Path]

			gives := func(content string) bool {
				return isRight(carried.undoing(commit, entry.Hash, strconv.Itoa(len(stored)), &rules), content)
			}

			if gives(string(written)) {
				proved++
			} else if !uncertain[entry.Path] {
				t.Errorf("%s: %.60q became %.60q, which womm does not accept", entry.Path, stored, written)
			}

			for _, other := range append(changedOnce(string(written), entry.Hash), stored) {
				if other != string(written) && (other != stored || !uncertain[entry.Path]) && gives(other) {
					t.Errorf("%s: %.60q became %.60q, and womm also accepts %.60q", entry.Path, stored, written, other)
				}
			}
		}

		if proved < least {
			t.Errorf("womm accepts %d converted files, want many more", proved)
		}
	}
}

// isRight passes content on as womm does when it reads a file. Everything comes in
// two parts somewhere.
func isRight(u *undoing, content string) bool {
	size := 1
	if len(content) > 100 {
		size = 1000
	}

	_, _ = fmt.Fprintf(u, "blob %d\x00", len(content))

	for part := range slices.Chunk([]byte(content), size) {
		_, _ = u.Write(part)
	}

	_ = u.Sum(nil)

	return u.right
}

// changedOnce returns content with one change each, in one place or everywhere.
func changedOnce(content, hash string) []string {
	var changed []string

	for _, change := range []struct{ old, new string }{
		{"\r\n", "\n"}, {"\r\n", "\r\r\n"}, {"\n", "\r\n"}, {"\n", "\n\n"}, {"\r", ""}, {"a", "b"}, {"Id: ", "Id:"}, {hash[:3], "x"}, {"$Id: " + hash + " $", "$Id$"}, {"", "x"}, {"", "\r"},
	} {
		changed = append(changed, strings.Replace(content, change.old, change.new, 1), strings.ReplaceAll(content, change.old, change.new))
	}

	return slices.DeleteFunc(changed, func(other string) bool { return other == content })
}

// Git fails each time that womm asks.
func TestGitCannotSayHowFilesAreConverted(t *testing.T) {
	t.Parallel()

	found := sourceOf(t, sample(t)).Git
	nowhere := found.Bare(gittest.TempDir(t))
	entries := []git.TreeEntry{{Mode: "100644", Path: "a"}}
	carried := &conversion{}
	crlf := map[string]attributes{"a": {text: "set", eol: "crlf"}}

	_, endingsErr := carried.uncertain(t.Context(), nowhere, entries, crlf)
	_, identErr := carried.uncertain(t.Context(), nowhere, entries, map[string]attributes{"a": {text: "unset", ident: "set"}})

	// Git answers this one without a repository, but not without a folder.
	missing := found.Bare(filepath.Join(gittest.TempDir(t), "missing"))
	encodingErr := carried.forgetUnknown(t.Context(), missing, map[string]attributes{"a": {encoding: "latin1"}})

	for i, err := range []error{endingsErr, identErr, encodingErr} {
		if err == nil {
			t.Errorf("git gave answer %d in a repository that is not there", i)
		}
	}
}
