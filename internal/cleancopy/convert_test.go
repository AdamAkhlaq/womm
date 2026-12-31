package cleancopy

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"context"
	"crypto/sha1" //nolint:gosec // Git names what it stores with it.
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/unsupported"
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

// comparison returns what compares the files of a copy with the commit, as Create
// does after the checkout.
func comparison(t *testing.T, source *Source, commit, top string) func() error {
	t.Helper()

	entries, err := source.Store.Tree(t.Context(), commit)
	must(t, err)

	carried, err := source.conversion(t.Context(), entries)
	must(t, err)

	repository := source.Git.Bare(filepath.Join(top, ".git"), settings...)

	given, err := attributesOf(t.Context(), repository, entries)
	must(t, err)

	before := &observation{disk: abilities{modes: true, links: true}}

	return func() error {
		_, err := before.confirmContent(t.Context(), commit, repository, topOf(t, top), entries, carried, given)

		return err
	}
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
				"*.latin working-tree-encoding=ISO-8859-1\n*.seven working-tree-encoding=UTF-7\n*.wide working-tree-encoding=UTF-16\n*.wider working-tree-encoding=UTF-32LE\n*.marked working-tree-encoding=UTF-16BE-BOM\n*.eol eol=crlf\n*.text text\n",
			"",
			map[string]string{"a.auto": text, "a.id": ident, "a.both": ident, "a.either": ident, "mixed.text": "one\r\ntwo\nthree\n", "plain": "$Id: x $\nthree\n", "windows.either": "$Id$\r\none\ntwo\n", "windows.crlf": "one\r\ntwo\r\n", "twice.id": "$Id$Id$ two\n", "a.eol": text},
			map[string]string{
				"mixed.crlf": "one\r\ntwo\nthree\n", "zero.crlf": "a\x00\r\nb\nthree\n", "old.id": "$Id: before $\nthree\n", "a.latin": "caf\u00e9 is\n", "a.seven": "caf\u00e9 is\n", "zero.id": "\x00 $Id: before $\nthree\n", "zz.wide": "caf\u00e9 is\n", "zz.wider": "caf\u00e9 is\n", "zz.marked": "caf\u00e9 is\n",
				"a.unknown": "caf\u00e9 is\n", "a.unknown-crlf": "caf\u00e9 is\n", "mixed.eol": "one\r\ntwo\nthree\n",
			},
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

			made, err := createdAfter(t, source, commit, func(top string) {
				compare := comparison(t, source, commit, top)

				// Doing it twice undoes it.
				spoilAll := func(names map[string]string) {
					for name := range names {
						spoil(t, filepath.Join(top, name))
					}
				}

				delete(files, ".gitattributes")
				spoilAll(files)

				err := compare()
				if !errors.Is(err, ErrAltered) {
					t.Fatalf("error = %v, want %v", err, ErrAltered)
				}

				spoilAll(files)

				var want []string
				for _, name := range slices.Sorted(maps.Keys(test.compared)) {
					want = append(want, strconv.Quote(name))
				}

				assertSays(t, err, strings.Join(want, ", ")+": this is not as")

				// Git would not leave this one as it stores it, and it replaces the first
				// of two idents that share a dollar.
				restore := setAside(t, top+"/a.id")
				write(t, top+"/a.id", ident)

				if _, found := files["twice.id"]; found {
					defer setAside(t, top+"/twice.id")()

					write(t, top+"/twice.id", "$Id$Id: "+repo.Git("rev-parse", commit+":twice.id")+" $ two\n")
				}

				err = compare()
				assertSays(t, err, `"a.id"`, "this is not as")

				if strings.Contains(err.Error(), "twice.id") != (files["twice.id"] != "") {
					t.Errorf("error = %v, want it to name twice.id if it is there", err)
				}

				restore()

				// Nothing notices these, and the note says so.
				spoilAll(test.others)
			})
			must(t, err)
			assertVerifies(t, made)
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
			"$Id$", "$Id$\n", "$Id$Id$", "a$Id$Id$Id$$Id$Id$\n", "$Id$Id$\r\n$Id$$Id$\n$Id$Id$$I$I", "a $Id$ b $Id$\nc\n", "$Id$Id$\n", "$Id$Id$Id$\n", "$$Id$$\n", "$I$Id$\n", "$Id$$Id$\n", "$Id\n$\n", "$id$\n", "$Id$\r\n", "$Id$\r\nb\n", "$Id: x $\n", "$Id: x y $\n", "$Id: x\n$\n", "$Id:$\n", "$Id: \n", "$Id$\x00\n",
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

			gives := func(content string) int {
				return timesRight(func() *undoing { return carried.undoing(commit, entry.Hash, strconv.Itoa(len(stored)), &rules) }, content)
			}

			if gives(string(written)) == 2 {
				proved++
			} else if !uncertain[entry.Path] {
				t.Errorf("%s: %.60q became %.60q, which womm does not accept", entry.Path, stored, written)
			}

			for _, other := range append(changedOnce(string(written), entry.Hash), stored) {
				if other != string(written) && (other != stored || !uncertain[entry.Path]) && gives(other) > 0 {
					t.Errorf("%s: %.60q became %.60q, and womm also accepts %.60q", entry.Path, stored, written, other)
				}
			}
		}

		if proved < least {
			t.Errorf("womm accepts %d converted files, want many more", proved)
		}
	}
}

// timesRight passes content on as womm does when it reads a file, once in single
// bytes and once in large parts.
func timesRight(newUndoing func() *undoing, content string) int {
	times := 0

	for _, size := range []int{1, 1000} {
		u := newUndoing()
		_, _ = fmt.Fprintf(u, "blob %d\x00", len(content))

		for part := range slices.Chunk([]byte(content), size) {
			_, _ = u.Write(part)
		}

		if _ = u.Sum(nil); u.right {
			times++
		}
	}

	return times
}

// changedOnce returns content with one change each, in one place or everywhere.
func changedOnce(content, hash string) []string {
	var changed []string

	for _, change := range []struct{ old, new string }{
		{"\r\n", "\n"}, {"\r\n", "\r\r\n"}, {"\n", "\r\n"}, {"\n", "\n\n"}, {"\r", ""}, {"a", "b"}, {"Id: ", "Id:"}, {hash[:3], "x"}, {"$Id: " + hash + " $", "$Id$"}, {"$Id: " + hash + " $Id$", "$Id$Id: " + hash + " $"}, {"", "x"}, {"", "\r"},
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

	for i, err := range []error{endingsErr, identErr} {
		if err == nil {
			t.Errorf("git gave answer %d in a repository that is not there", i)
		}
	}
}

// Git's answer comes in more than one part.
func TestAttributesOfManyFiles(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	write(t, repo.Dir()+"/.git/info/attributes", "first ident\nlast eol=crlf\n")

	files := make([]git.TreeEntry, maxAsked+1)
	for i := range files {
		files[i] = git.TreeEntry{Mode: "100644", Path: strconv.Itoa(i)}
	}

	files[0].Path, files[maxAsked].Path = "first", "last"
	links := slices.Repeat([]git.TreeEntry{{Mode: "120000", Path: "link"}}, maxAsked)

	project := sourceOf(t, repo).Project

	given, err := attributesOf(t.Context(), project, append(links, files...))
	must(t, err)

	if len(given) != len(files) || given["first"].ident != "set" || given["last"].eol != "crlf" || given["1"].ident != "unspecified" {
		t.Errorf("git answered for %d of %d files, and with %v and %v", len(given), len(files), given["first"], given["last"])
	}

	// Git fails for a path like this one, in whichever part it is.
	for _, i := range []int{0, maxAsked} {
		files[i].Path = "../outside"

		if _, err := attributesOf(t.Context(), project, files); err == nil {
			t.Errorf("no error, although git could not answer for file %d", i)
		}

		files[i].Path = "inside"
	}
}

// Whichever of its git commands is killed, Create fails and leaves nothing behind.
func TestGitIsKilled(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t, map[string]string{
		".gitattributes": "*.eol eol=crlf\n*.id ident\n", "mixed.eol": "one\r\ntwo\n", "old.id": "$Id: old $\n", "plain": "one\n",
	})

	program, err := exec.LookPath("git")
	must(t, err)

	folder := gittest.TempDir(t)
	writeProgram(t, folder+"/git", "#!/bin/sh\nread -r left <'"+folder+"/left'\necho $((left - 1)) >'"+folder+"/left'\n[ \"$left\" != 1 ] || kill -9 $$\nexec '"+program+"' \"$@\"\n")
	write(t, folder+"/left", "0\n")

	// A required filter without a command makes womm ask for the attributes once more.
	configure(t, repo, "[filter \"unused\"]\n\trequired = true\n")

	source := sourceIn(t, repo, t.TempDir(), "PATH="+folder+":/usr/bin:/bin")
	tested := exact(t, source, commit)

	for start := 1; ; start++ {
		if start > 100 {
			t.Fatal("Create still failed after 100 starts of git, so git itself must be broken")
		}

		write(t, folder+"/left", strconv.Itoa(start)+"\n")

		made, err := Create(t.Context(), source, tested)
		if err == nil {
			must(t, made.Remove(t.Context()))

			left, readErr := os.ReadFile(filepath.Join(folder, "left")) //nolint:gosec // The test made it.
			must(t, readErr)

			// Git was not started so often, or womm took no notice.
			if more, notNumber := strconv.Atoi(strings.TrimSpace(string(left))); notNumber != nil || more < 1 || start < 20 {
				t.Errorf("Create succeeded although start %d of git was killed, %q", start, left)
			}

			return
		}

		if made != nil || !errors.Is(err, ErrCrashed) || strings.Contains(err.Error(), "disk") {
			t.Fatalf("start %d of git was killed: Create = %v, %v, want no copy and %v", start, made, err, ErrCrashed)
		}

		assertNothingLeft(t, source)
	}
}

// Git shows these like the forms without a value, and does something else for them.
func TestWordsForAttributes(t *testing.T) {
	t.Parallel()

	// For these womm expects what git writes.
	harmless := []string{
		"text", "-text", "ident", "crlf", "-crlf", "filter", "text ident -filter", "text=other", "text=unspecified crlf", "crlf=unspecified", "ident=unset", "ident=unspecified",
		"eol=set", "eol=unset", "text filter=set", "working-tree-encoding=set", "working-tree-encoding=unset", "working-tree-encoding=unspecified",
	}
	files := map[string]string{"a.i": "a\nb\n", "deep/b.i": "$Id$\n", "rules": "* text=set\n"}

	var rules strings.Builder

	for i, rule := range harmless {
		name := strconv.Itoa(i)
		files[name] = "a\n$Id$\n"
		rules.WriteString(name + " " + rule + "\n")
	}

	files[".gitattributes"] = "[attr]mine text=set\n" + rules.String()

	repo, commit := committed(t, files)
	// The checkout does not go by the rules in the commit, which are not on the disk
	// when it begins.
	configure(t, repo, "[core]\n\teol = crlf\n\tattributesFile = rules\n")
	must(t, created(t, sourceOf(t, repo), commit).Remove(t.Context()))

	configure(t, repo, "[filter \"unset\"]\n\trequired = true\n")

	// With one of the first of these, the pathspecs would match nothing.
	source := sourceIn(t, repo, t.TempDir(), "GIT_LITERAL_PATHSPECS=1", "GIT_NOGLOB_PATHSPECS=1", "GIT_ICASE_PATHSPECS=1", "GIT_ATTR_SOURCE="+commit+"^{tree}")
	tested := exact(t, source, commit)

	repo.Git("read-tree", commit)

	entries, err := source.Project.Tree(t.Context(), commit)
	must(t, err)

	for rule, test := range map[string]struct{ filter, says string }{
		"text=set": {"", "`text`"}, "text=unset": {"", "`-text`"}, "crlf=set": {"", "`crlf`"}, "crlf=unset": {"", "`-crlf`"}, "ident=set": {"", "`ident`"}, "mine": {"", "`text`"},
		"filter=set": {"filter.set.smudge", "another name"}, "filter=unset": {"filter.unset.required", "another name"}, "filter=unspecified": {"filter.unspecified.process", "another name"},
	} {
		// Rules that are written another way do not hide this one. In the second form
		// no other file has a rule at all.
		for _, others := range []string{"* -text -crlf -ident -filter\n", "* !text !crlf !ident !filter\n"} {
			write(t, repo.Dir()+"/.git/info/attributes", others+"*.i "+rule+"\n")

			given, err := attributesOf(t.Context(), source.Project, entries)
			must(t, err)

			carried := &conversion{values: map[string]string{test.filter: ""}}
			err = carried.refuseWords(t.Context(), source.Project, given)
			assertSays(t, err, `"a.i", "deep/b.i", with`, "`"+strings.Replace(rule, "mine", "text=set", 1)+"`", test.says)

			// Git converts no link, and womm does not ask for the attributes of one.
			delete(given, "a.i")
			delete(given, "deep/b.i")

			given["0"] = attributes{text: "set"}
			must(t, carried.refuseWords(t.Context(), source.Project, given))
		}

		// Nothing else would refuse these.
		if rule == "text=set" || rule == "filter=unset" {
			assertSays(t, refused(t, source, tested, ErrAttribute), `"a.i", "deep/b.i", with`)
		}
	}
}

// Git can write the right bytes from a wrong object, or wrong ones that have the
// name from the commit. Here one checkout writes all the files from wrong objects,
// and then each has to be found while the others are right.
func TestFileInWrongObject(t *testing.T) {
	t.Parallel()

	const lf, crlf = "a\nb\n", "a\r\nb\r\n"

	type file struct {
		rule, right, wrong string
		// size is what the wrong object says, if that is not the right size.
		size int
	}

	for name, test := range map[string]struct {
		settings string
		files    map[string]file
	}{
		"filters": {"[filter \"swap\"]\n\tsmudge = tr a-z n-za-m\n[filter \"upper\"]\n\tsmudge = tr a-z A-Z\n[filter \"clean\"]\n\tclean = cat\n", map[string]file{
			"already converted":     {"text eol=crlf", lf, crlf, 0},
			"ident written out":     {"ident", "$Id$ x\n", "$Id: old $ x\n", 0},
			"filter undoes it":      {"filter=swap", lf, "n\no\n", 0},
			"filter does it":        {"filter=upper", "NOP\n", "nop\n", 0},
			"text eol=crlf":         {"text eol=crlf", crlf, lf, 0},
			"eol=crlf":              {"eol=crlf", crlf, "a\nb\r\n", 0},
			"ident, text, eol=crlf": {"ident text eol=crlf", crlf, lf, 0},
			// The object goes on after its end. By most rules git leaves that out.
			"more, no rule":             {"", lf, lf + "c\n", 0},
			"more, text=auto":           {"text=auto", lf, lf + "c\n", 0},
			"more, text=auto, eol=crlf": {"text=auto eol=crlf", lf, lf + "c\n", 0},
			"more, filter with clean":   {"filter=clean", lf, lf + "c\n", 0},
			// These are right but for what they hold.
			"other":               {"", "two\n", "one\n", 0},
			"other, filter":       {"filter=upper", "two\n", "one\n", 0},
			"other, line endings": {"text eol=crlf", "two\n", "one\n", 0},
			"other, encoding":     {"text working-tree-encoding=UTF-16LE", "two\n", "one\n", 0},
			"link, other":         {"", "a", "two\n", 6},
			// Git checks these out with the right bytes, but other commands of git in a
			// check would show other ones.
			"too small":  {"", "two\n", "two\n", 3},
			"too large":  {"", "two\n", "two\n", 7},
			"far beyond": {"text eol=crlf", "two\n", "two\n", 99999999999},
			// Git makes the right link of these two.
			"link, too large": {"", "a", "a\x00", 4},
			"link, with more": {"", "a", "ab", 3},
		}},
		"core.eol": {"[core]\n\teol = crlf\n", map[string]file{"text": {"text", crlf, lf, 0}}},
		"core.autocrlf": {"[core]\n\tautocrlf = true\n", map[string]file{
			"crlf": {"crlf", crlf, "a\nb\r\n", 0},
			"more": {"", lf, lf + "c\n", 0},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var rules, listing strings.Builder

			repo := gittest.New(t)
			right, wrong := make(map[string]string), make(map[string]string)
			objects := make(map[string]string)

			for i, name := range slices.Sorted(maps.Keys(test.files)) {
				// No two files share an object.
				file, own := test.files[name], strconv.Itoa(10+i)
				size := len(own + file.right)
				content := fmt.Sprintf("blob %d\x00%s", size, own+file.right)
				hash := fmt.Sprintf("%x", sha1.Sum([]byte(content))) //nolint:gosec // Git names what it stores with it.

				objects[name] = filepath.Join(repo.Dir(), ".git", "objects", hash[:2], hash[2:])
				right[name], wrong[name] = packed(t, content), packed(t, fmt.Sprintf("blob %d\x00%s", cmp.Or(file.size, size), own+file.wrong))
				write(t, objects[name], right[name])

				mode := "100644"
				if strings.HasPrefix(name, "link") {
					mode = "120000"
				}

				fmt.Fprintf(&listing, "%s blob %s\t%s\n", mode, hash, name)
				fmt.Fprintf(&rules, "%q %s\n", name, file.rule)
			}

			configure(t, repo, test.settings)
			write(t, repo.Dir()+"/.git/info/attributes", rules.String())

			commit := repo.Git("commit-tree", "-m", "files", repo.GitInput([]byte(listing.String()), "mktree"))
			source := sourceOf(t, repo)

			putAll := func(contents map[string]string) {
				for name, content := range contents {
					write(t, objects[name], content)
				}
			}

			putAll(wrong)

			_, err := createdAfter(t, source, commit, func(top string) {
				putAll(right)

				compare := comparison(t, source, commit, top)

				for name := range objects {
					write(t, objects[name], wrong[name])
					assertSays(t, compare(), strconv.Quote(name)+", object ", "hash mismatch", ErrDamaged.Error())
					write(t, objects[name], right[name])
				}

				putAll(wrong)
			})
			if !errors.Is(err, ErrDamaged) {
				t.Errorf("error = %v, want %v", err, ErrDamaged)
			}
		})
	}
}

// packed is an object as git stores it.
func packed(t *testing.T, content string) string {
	t.Helper()

	var stored bytes.Buffer

	writer := zlib.NewWriter(&stored)
	_, err := writer.Write([]byte(content))
	must(t, err, writer.Close())

	return stored.String()
}

// Only a signal means that git crashed.
func TestCrashIsTold(t *testing.T) {
	t.Parallel()

	failed := &git.CommandError{Args: []string{"some-command"}, ExitCode: 1, Stderr: "the reason"}
	if err := stopped(t.Context(), failed); errors.Is(err, ErrCrashed) || !errors.Is(err, error(failed)) {
		t.Errorf("error = %v, want %v", err, failed)
	}

	killed := &git.CommandError{Args: []string{"some-command"}, ExitCode: -1, Stderr: "the reason"}

	// The project has lost this commit, but that is not why git crashed.
	source := sourceOf(t, sample(t))
	if err := source.explain(t.Context(), strings.Repeat("1", len(plain.commit)), killed); !errors.Is(err, error(killed)) {
		t.Errorf("explain = %v, want %v", err, killed)
	}

	err := stopped(t.Context(), fmt.Errorf("advice about the disk: %w", killed))
	assertSays(t, err, "git some-command: ", "a newer one may work", "the reason")

	found, ok := errors.AsType[*git.CommandError](err)
	if !ok || found != killed || !errors.Is(err, ErrCrashed) || strings.Contains(err.Error(), "disk") || strings.Contains(err.Error(), "Correct the problem") {
		t.Errorf("error = %v, want only the advice of %v", err, ErrCrashed)
	}
}

// womm finds no pointer in what git stores for any of these. Git writes a mark
// before some of them. Which one it writes for UTF-16 depends on the system, but only
// the file for that order of bytes becomes a pointer.
func TestPointerOnlyOnDisk(t *testing.T) {
	t.Parallel()

	const start = "version https://git-lfs.github.com/spec/v1\n"

	pointer := start + "oid sha256:" + strings.Repeat("1", 64) + "\nsize 5\n"
	padded := pointer + strings.Repeat(" ", 5000)

	stored := func(order binary.ByteOrder) string {
		var text strings.Builder
		for pair := range slices.Chunk([]byte(start+strings.Repeat(" ", 5001)), 2) {
			text.WriteRune(rune(order.Uint16(pair)))
		}

		return text.String()
	}

	little, big := stored(binary.LittleEndian), stored(binary.BigEndian)

	repo, commit := committed(t, map[string]string{
		"a.filtered": "text\n", "padded": padded, "far in": strings.Repeat(" ", 900) + padded,
		"little.UTF-16LE-BOM": little, "big.UTF-16LE-BOM": big, "little.UTF-16BE-BOM": little, "big.UTF-16BE-BOM": big, "little.UTF-16": little, "big.UTF-16": big,
	})
	repo.Git("read-tree", commit)

	rules := "*.filtered filter=pointer\n*.ebcdic working-tree-encoding=IBM037\n"
	for _, encoding := range []string{"UTF-16LE-BOM", "UTF-16BE-BOM", "UTF-16"} {
		rules += "*." + encoding + " working-tree-encoding=" + encoding + "\n"
	}

	write(t, repo.Dir()+"/.git/info/attributes", rules)

	// An encoding alone is enough, in a project that has none of the settings.
	source := sourceOf(t, repo)
	assertSays(t, refusedAny(t, source, commit), "Git LFS files (", "little.UTF-16LE-BOM")

	configure(t, repo, "[filter \"pointer\"]\n\tsmudge = \"echo 'version https://git-lfs.github.com/spec/v1'; cat\"\n")

	want := []string{"a.filtered", "big.UTF-16BE-BOM", "far in", "little.UTF-16LE-BOM", "padded"}

	hash := repo.GitInput([]byte(pointer), "-c", "core.safecrlf=false", "hash-object", "-w", "--stdin", "--path=a.ebcdic")
	// Git LFS leaves links alone.
	link := repo.GitInput([]byte(pointer), "hash-object", "-w", "--no-filters", "--stdin")

	// If they are the same, git does not know this encoding here.
	if hash != link {
		want = append(want, "a.ebcdic")
		repo.Git("update-index", "--add", "--cacheinfo", "100644,"+hash+",a.ebcdic")
	}

	repo.Git("update-index", "--add", "--cacheinfo", "120000,"+link+",link")
	commit = repo.Git("commit-tree", "-m", "pointers", repo.Git("write-tree"))

	must(t, unsupported.Check(t.Context(), source.Project, commit))

	found, ok := errors.AsType[*unsupported.ContentError](refusedAny(t, source, commit))
	if !ok || found.Commit != commit {
		t.Fatalf("error = %v, want that there are pointers", found)
	}

	either := func(name string) bool { return strings.HasSuffix(name, ".UTF-16") }
	if !slices.ContainsFunc(found.LFSFiles.Listed, either) || found.LFSFiles.Total != len(want)+1 {
		t.Errorf("error = %v, want the pointers %q and one of the two in UTF-16", found, want)
	}

	slices.Sort(want)

	if got := slices.DeleteFunc(found.LFSFiles.Listed, either); !slices.Equal(got, want) {
		t.Errorf("the pointers are %q, want %q", got, want)
	}
}

// What a filter has changed says nothing about the commit, so that comes first.
func TestPointerAndAlteredFile(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t, map[string]string{".gitattributes": "z filter=pointer\n", "a": "text\n", "z": "text\n"})
	configure(t, repo, "[filter \"pointer\"]\n\tsmudge = \"echo other >a; echo 'version https://git-lfs.github.com/spec/v1'\"\n")

	source := sourceOf(t, repo)
	assertSays(t, refused(t, source, exact(t, source, commit), ErrAltered), `"a": this is not`)

	// One pointer alone is enough.
	configure(t, repo, "[filter \"pointer\"]\n\tsmudge = echo 'version https://git-lfs.github.com/spec/v1'\n")
	assertSays(t, refusedAny(t, source, commit), "Git LFS files (1):", "z")
}

// Git LFS would write a setting into the copy, and so would show that it ran.
func TestGitLFSDoesNotRun(t *testing.T) { //nolint:tparallel // The cases share a project.
	t.Parallel()

	repo, commit := committed(t, map[string]string{".gitattributes": "*.bin filter=lfs\n", "a.bin": "real content\n", "empty.bin": ""})
	source, restore := sourceOf(t, repo), keepSettings(t, repo)

	filters := map[string]string{
		"smudge": "smudge = echo other", "process": "process = false", "both": "smudge = echo other\n\tprocess = false",
	}

	if program, err := exec.LookPath("git-lfs"); err == nil {
		filters["Git LFS"] = "smudge = '" + program + "' smudge -- %f\n\tprocess = '" + program + "' filter-process"
	}

	for name, filter := range filters { //nolint:paralleltest // The cases share a project.
		t.Run(name, func(t *testing.T) {
			defer restore()

			configure(t, repo, "[filter \"lfs\"]\n\t"+filter+"\n\trequired = true\n")

			made := created(t, source, commit)

			content, err := os.ReadFile(made.Path() + "/a.bin")
			if err != nil || string(content) != "real content\n" {
				t.Errorf("a.bin = %q, %v, want its real content", content, err)
			}

			config, err := os.ReadFile(made.Path() + "/.git/config")
			if err != nil || strings.Contains(string(config), "[lfs]") || !strings.Contains(string(config), "[filter \"lfs\"]") {
				t.Errorf("the copy's configuration, %v, want the filter and no setting of Git LFS:\n%s", err, config)
			}
		})
	}
}

// Under another name womm cannot turn Git LFS off, so it asks Git LFS to replace
// nothing. That Git LFS ran is reason enough to refuse the copy.
func TestGitLFSUnderAnotherName(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t, map[string]string{".gitattributes": "*.bin filter=other\n", "a.bin": "text\n"})
	configure(t, repo, "[filter \"lfs\"]\n\tsmudge = cat\n[filter \"other\"]\n\tsmudge = echo skip $GIT_LFS_SKIP_SMUDGE\n")

	source := sourceOf(t, repo)

	content, err := os.ReadFile(created(t, source, commit).Path() + "/a.bin")
	if err != nil || string(content) != "skip 1\n" {
		t.Errorf("a.bin = %q, %v, want that the filter has the variable", content, err)
	}

	configure(t, repo, "[filter \"other\"]\n\tsmudge = git config --local lfs.repositoryformatversion 0 && cat\n")
	assertSays(t, refused(t, source, exact(t, source, commit), ErrAltered), `".git/config": this is not`)
}

func refusedAny(t *testing.T, source *Source, commit string) error {
	t.Helper()

	made, err := Create(t.Context(), source, exact(t, source, commit))
	if made != nil || err == nil {
		t.Fatalf("Create = %v, %v, want no copy", made, err)
	}

	assertNothingLeft(t, source)

	return err
}

func TestManyPointers(t *testing.T) {
	t.Parallel()

	files := map[string]string{".gitattributes": "* filter=pointer\n"}
	for i := range 12 {
		files["f"+strconv.Itoa(10+i)] = "text\n"
	}

	repo, commit := committed(t, files)
	configure(t, repo, "[filter \"pointer\"]\n\tsmudge = echo '  version https://git-lfs.github.com/spec/v1'\n")

	err := refusedAny(t, sourceOf(t, repo), commit)
	assertSays(t, err, "Git LFS files (13):", "f18")

	if strings.Contains(err.Error(), "f19") {
		t.Errorf("error = %v, want only ten names", err)
	}
}

func TestWarning(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t, map[string]string{
		".gitattributes": "a filter=failing\n", "a": "text\n",
		// Git LFS does not read this far.
		"late": strings.Repeat(" ", 1024) + "version https://git-lfs.github.com/spec/v1\n",
	})

	source := sourceOf(t, repo)

	for name, test := range map[string]struct {
		command string
		want    []string
	}{
		"nothing":                   {"cat", nil},
		"fails":                     {"exit 3", []string{"external filter", "failed", "\nerror: "}},
		"prints much":               {"head -c 1000000 /dev/zero | tr '\\\\0' 0 >&2; echo the end >&2; exit 1", []string{"...", "000", "the end"}},
		"prints control characters": {"printf 'one\\\\ttwo \\\\033[31m\\\\r\\\\007\\\\302\\\\233\\\\342\\\\200\\\\256\\\\377 three\\\\n' >&2; cat", []string{"one two \uFFFD[31m\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD three"}},
	} {
		repo.Git("config", "filter.failing.smudge", strings.ReplaceAll(test.command, `\\`, `\`))

		made := created(t, source, commit)
		got := made.Warning()

		if (len(test.want) == 0) != (got == "") || len(got) > 1100 {
			t.Errorf("%s: Warning has %d bytes: %.300q", name, len(got), got)
		}

		for _, want := range test.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: Warning = %.300q, want %q in it", name, got, want)
			}
		}

		must(t, made.Remove(t.Context()))
	}
}

// womm makes a folder for a submodule, which is one more for Remove.
func TestSubmoduleThatIsTooDeep(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)

	for folders, want := range map[int]bool{1022: true, 1023: false} {
		repo.GitInput([]byte("commit refs/heads/deep\ncommitter A <a@example.invalid> 1 +0000\ndata 0\nM 160000 "+plain.commit+" "+strings.Repeat("d/", folders)+"m\n\n"), "fast-import", "--quiet", "--force")

		entries, err := source.read(t.Context(), exact(t, source, repo.Git("rev-parse", "deep")))
		if (err == nil) != want || want && (len(entries) != 1 || entries[0].Type != git.TypeCommit) {
			t.Errorf("read = %d entries, %v for a submodule inside %d folders", len(entries), err, folders)
		}
	}
}
