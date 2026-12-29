package setupcache

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/pattern"
)

func TestSelected(t *testing.T) {
	t.Parallel()

	whole := []string{
		"empty/", "link", "node_modules/", "node_modules/.cache/", "node_modules/.cache/x", "node_modules/a/", "node_modules/a/.git/",
		"node_modules/a/.git/HEAD", "node_modules/a/node_modules/", "node_modules/a/node_modules/b", "packages/", "packages/p/",
		"packages/p/node_modules/", "packages/p/node_modules/c", "src/", "src/made.js", "vendor/", "vendor/made", "vendor/made too/",
	}

	for name, test := range map[string]struct {
		entries, want []string
		// opened lists every folder that was looked into.
		opened  string
		leftOut []string
		relied  []string
		why     string
	}{
		"name": {
			entries: []string{"node_modules"}, want: whole[2:10],
			opened: "node_modules node_modules/.cache node_modules/a node_modules/a/.git node_modules/a/node_modules",
		},
		"slash at the end":     {entries: []string{"packages/p/node_modules/"}, want: whole[10:14], opened: "packages packages/p packages/p/node_modules"},
		"stars at the end":     {entries: []string{"packages/p/node_modules/**"}, want: whole[10:14], opened: "packages packages/p packages/p/node_modules"},
		"at any depth":         {entries: []string{"**/node_modules"}, want: slices.Concat(whole[2:10], whole[10:14])},
		"at one depth":         {entries: []string{"packages/*/node_modules"}, want: whole[10:14], opened: "packages packages/p packages/p/node_modules"},
		"exclusion inside":     {entries: []string{"node_modules", "!node_modules/.cache"}, want: slices.Concat(whole[2:3], whole[5:10])},
		"exclusion of nothing": {entries: []string{"node_modules", "!node_modules/.nothing"}, want: whole[2:10]},
		"files excluded":       {entries: []string{"vendor", "!vendor/**/*", "vendor/made too"}, want: slices.Concat(whole[16:17], whole[18:19]), why: "folders with no file to save in them"},
		"included again": {
			entries: []string{"node_modules", "!node_modules/*", "node_modules/.cache/x"}, want: whole[2:5],
		},
		"whole tree": {
			entries: []string{"**"}, want: whole, relied: []string{"src", "vendor"},
			leftOut: []string{".env.local", "src/main.js", "vendor/own/deep/tracked", "vendor/tracked"},
		},
		"exact file": {entries: []string{"src/made.js"}, want: whole[14:16], opened: "src", relied: []string{"src"}},
		"by setup":   {entries: []string{"packages/*/node_modules/c"}, want: whole[10:14], relied: []string{}},
		"partly tracked folder": {
			entries: []string{"vendor"}, want: whole[16:19], opened: "vendor vendor/gone vendor/made_too vendor/own vendor/own/deep",
			leftOut: []string{"vendor/own/deep/tracked", "vendor/tracked"}, relied: []string{"vendor"},
		},
		"escaped name":            {entries: []string{`vend\or/made`}, want: whole[16:18]},
		"link":                    {entries: []string{"link"}, want: whole[1:2], opened: " "},
		"nothing under a link":    {entries: []string{"link/"}, opened: " ", why: `matches "link/"`},
		"empty folder":            {entries: []string{"empty/"}, want: whole[:1], opened: "empty", why: "folders with no file to save in them"},
		"cancelled":               {entries: []string{"vendor", "!vendor"}, opened: " ", why: `the "!" entries in "cache" exclude everything`},
		"cancelled in part":       {entries: []string{"vendor", "src/made.js", "!vendor"}, want: whole[14:16], opened: "src"},
		"only tracked":            {entries: []string{"src/main.js"}, opened: "src", leftOut: []string{"src/main.js"}, why: `matches "src/main.js" in "cache" can be saved: "src/main.js" belongs to the project`},
		"only tracked folder":     {entries: []string{"src/made.js", "vendor/own"}, want: whole[14:16], leftOut: []string{"vendor/own/deep/tracked"}, why: `matches "vendor/own" in "cache" can be saved`},
		"only a pipe":             {entries: []string{"src/made.js", "pipe"}, want: whole[14:16], opened: "src", why: `"pipe" is a named pipe`},
		"one entry unmatched":     {entries: []string{"vendor/made", "node_module"}, want: whole[16:18], opened: "vendor", why: `matches "node_module"`},
		"only in an excluded one": {entries: []string{"src/made.js", "node_modules/a", "!node_modules"}, want: whole[14:16], opened: "src", why: "nothing outside the excluded folders matches"},
		"git":                     {entries: []string{".git/", ".git/**"}, opened: " ", why: `matches ".git/"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			for _, name := range slices.Concat(whole, []string{".git/node_modules/x", ".env.local", "src/main.js", "vendor/tracked", "vendor/own/deep/tracked", "vendor/gone/"}) {
				switch {
				case name == "link":
					must(t, os.Symlink(p.outside, p.from+"/link"))
				case strings.HasSuffix(name, "/"):
					must(t, os.MkdirAll(p.from+"/"+name, 0o700))
				default:
					write(t, p.from+"/"+name)
				}
			}

			must(t, syscall.Mkfifo(p.from+"/pipe", 0o600))

			// The last is a tracked link whose place setup gave to a folder.
			c, err := choose(test.entries, []string{".env.local", "src/main.js", "vendor/tracked", "vendor/own/deep/tracked", "vendor/gone/tracked", "empty"})
			must(t, err)

			copying := newTransfer(c)

			var opened []string

			copying.reached = func(point string) {
				if point == "folder looked at" && !slices.Contains(opened, strings.ReplaceAll(copying.at, " ", "_")) {
					opened = append(opened, strings.ReplaceAll(copying.at, " ", "_"))
				}
			}

			must(t, copying.run(t.Context(), p.from, p.to))
			assertSame(t, "the copy", names(t, p.to), test.want)

			slices.Sort(c.leftOut)
			assertSame(t, "left out", c.leftOut, test.leftOut)

			slices.Sort(c.relied)

			if test.relied != nil {
				assertSame(t, "relied on", c.relied, test.relied)
			}

			if test.opened != "" {
				slices.Sort(opened)
				assertSame(t, "opened", opened, strings.Fields(test.opened))
			}

			if why := c.whyNothing(copying.total); (why == "") != (test.why == "") || !strings.Contains(why, test.why) {
				t.Errorf("why = %q, want it to say %q", why, test.why)
			}
		})
	}
}

// The rules of the note, without any of the ways in which womm avoids work.
func oracle(list *pattern.List, files, folders, leaveOut []string) []string {
	var want []string

	for _, file := range files {
		if list.Match(file) && !slices.Contains(leaveOut, file) && !strings.HasPrefix(file+"/", ".git/") {
			want = append(want, file)
		}
	}

	for _, folder := range folders {
		above := func(path string) bool { return strings.HasPrefix(path, folder) }
		if list.Match(folder) && !slices.ContainsFunc(leaveOut, above) && !strings.HasPrefix(folder, ".git/") {
			want = append(want, folder)
		}
	}

	for _, path := range slices.Clone(want) {
		for i := range len(path) - 1 {
			if path[i] == '/' {
				want = append(want, path[:i+1])
			}
		}
	}

	slices.Sort(want)

	return slices.Compact(want)
}

// someEntries match some of the paths that are made of a, b and c.
var someEntries = []string{
	"a", "a/", "a/**", "*", "a/*", "**/a", "**/b", "**/b/", "a/b", "a/*/c", "**/c/**", "?", "[ab]/c", "b/c/a", "**",
	"!a", "!a/", "!a/*", "!**/b", "!a/b", "!*", "!**/c/**", "!b/**", "!a/**/c", "!?/b", "!.git",
}

func TestRandomTrees(t *testing.T) {
	t.Parallel()

	const trees = 40

	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // The same trees every time.

	for range trees {
		p := prepared(t)

		var files, folders, leaveOut, chosen []string

		for range 12 {
			path := []string{"a", "b", "c", ".git"}[random.IntN(4)]
			for range random.IntN(4) {
				path += "/" + []string{"a", "b", "c", ".git"}[random.IntN(4)]
			}

			// Where one path needs a folder and another a file, the first wins.
			if random.IntN(3) == 0 {
				_ = os.MkdirAll(p.from+"/"+path, 0o700)
			} else if os.MkdirAll(filepath.Dir(p.from+"/"+path), 0o700) == nil {
				_ = os.WriteFile(p.from+"/"+path, nil, 0o600)
			}
		}

		for _, name := range names(t, p.from) {
			switch {
			case strings.HasSuffix(name, "/"):
				folders = append(folders, name)
			default:
				files = append(files, name)

				if random.IntN(3) == 0 {
					leaveOut = append(leaveOut, name)
				}
			}
		}

		for range 1 + random.IntN(4) {
			chosen = append(chosen, someEntries[random.IntN(len(someEntries))])
		}

		c, err := choose(chosen, leaveOut)
		must(t, err, newTransfer(c).run(t.Context(), p.from, p.to))

		got := names(t, p.to)
		slices.Sort(got)

		if want := oracle(c.list, files, folders, leaveOut); !slices.Equal(got, want) {
			t.Fatalf("%q of %q %q without %q gives %q, want %q", chosen, files, folders, leaveOut, got, want)
		}
	}
}

func TestReaches(t *testing.T) {
	t.Parallel()

	for entry, test := range map[string]struct{ yes, no string }{
		// Entries are separated by a space.
		"a !a/b":       {"a a/c", "a/b a/b/c b"},
		"a !a/b a/b/c": {"a a/b a/b/c", "a/b/d b"},
		"a !a/x":       {"a a/b", "a/x b"},
		"a !b/c":       {"a", "b"},
		"a !a/*.js":    {"a a/b", "b"},
		"a/b":          {"a a/b a/b/c", "ab a/bc b"},
		"a/b/":         {"a a/b a/b/c", "ab a/bc b"},
		"a/b/**":       {"a a/b a/b/c", "ab a/bc b"},
		"a/b*/c":       {"a a/b a/x", "ab b"},
		"a/b?/c":       {"a a/bx", "ab b"},
		"a/[bc]/d":     {"a a/b a/c", "ab b"},
		`a/\b/c`:       {"a a/b", "ab b"},
		"**/a":         {"a b b/c", ""},
		"*/a":          {"a b b/c", ""},
		"a/bc":         {"a a/bc", "a/b"},
		"!a":           {"", "a b"},
		"é/{b,c}/d":    {"é é/{b,c}", "é/b"},
	} {
		c, err := choose(strings.Fields(entry), nil)
		must(t, err)

		for folder := range strings.FieldsSeq(test.yes) {
			if !c.reaches(folder) {
				t.Errorf("%q does not reach %q", entry, folder)
			}
		}

		for folder := range strings.FieldsSeq(test.no) {
			if c.reaches(folder) {
				t.Errorf("%q reaches %q", entry, folder)
			}
		}
	}
}

func TestMalformedEntry(t *testing.T) {
	t.Parallel()

	if c, err := choose([]string{"a", "b**"}, nil); err == nil || c != nil {
		t.Errorf("choose = %v, %v, want an error", c, err)
	}
}
