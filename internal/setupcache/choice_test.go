package setupcache

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestSelected(t *testing.T) {
	t.Parallel()

	whole := []string{
		"empty/", "link", "node_modules/", "node_modules/.cache/", "node_modules/.cache/x", "node_modules/a/", "node_modules/a/.git/",
		"node_modules/a/.git/HEAD", "node_modules/a/node_modules/", "node_modules/a/node_modules/b", "packages/", "packages/p/",
		"packages/p/node_modules/", "packages/p/node_modules/c", "src/", "src/made.js", "vendor/", "vendor/made",
	}

	for name, test := range map[string]struct {
		entries, want []string
		// opened lists every folder that was looked into.
		opened  string
		leftOut []string
		why     string
	}{
		"name": {
			entries: []string{"node_modules"}, want: whole[2:10],
			opened: "node_modules node_modules/.cache node_modules/a node_modules/a/.git node_modules/a/node_modules",
		},
		"slash at the end": {entries: []string{"packages/p/node_modules/"}, want: whole[10:14], opened: "packages packages/p packages/p/node_modules"},
		"stars at the end": {entries: []string{"packages/p/node_modules/**"}, want: whole[10:14], opened: "packages packages/p packages/p/node_modules"},
		"at any depth":     {entries: []string{"**/node_modules"}, want: slices.Concat(whole[2:10], whole[10:14])},
		"at one depth":     {entries: []string{"packages/*/node_modules"}, want: whole[10:14], opened: "packages packages/p packages/p/node_modules"},
		"exclusion inside": {entries: []string{"node_modules", "!node_modules/.cache"}, want: slices.Concat(whole[2:3], whole[5:10])},
		"included again": {
			entries: []string{"node_modules", "!node_modules/*", "node_modules/.cache/x"}, want: whole[2:5],
		},
		"whole tree":            {entries: []string{"**"}, want: whole, leftOut: []string{".env.local", "src/main.js", "vendor/tracked"}},
		"exact file":            {entries: []string{"src/made.js"}, want: whole[14:16], opened: "src"},
		"partly tracked folder": {entries: []string{"vendor"}, want: whole[16:18], opened: "vendor", leftOut: []string{"vendor/tracked"}},
		"escaped name":          {entries: []string{`vend\or/made`}, want: whole[16:18]},
		"link":                  {entries: []string{"link"}, want: whole[1:2], opened: " "},
		"nothing under a link":  {entries: []string{"link/"}, opened: " ", why: `matches "link/"`},
		"empty folder":          {entries: []string{"empty/"}, want: whole[:1], opened: "empty", why: "selects no file"},
		"cancelled":             {entries: []string{"vendor", "!vendor"}, leftOut: nil, opened: "vendor", why: "selects no file"},
		"only tracked":          {entries: []string{"src/main.js"}, opened: "src", leftOut: []string{"src/main.js"}, why: "selects no file"},
		"one entry unmatched":   {entries: []string{"vendor/made", "node_module"}, want: whole[16:18], opened: "vendor", why: `matches "node_module"`},
		"git":                   {entries: []string{".git/", ".git/**"}, opened: " ", why: `matches ".git/"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := prepared(t)
			for _, name := range slices.Concat(whole, []string{".git/node_modules/x", ".env.local", "src/main.js", "vendor/tracked"}) {
				switch {
				case name == "link":
					must(t, os.Symlink(p.outside, p.from+"/link"))
				case strings.HasSuffix(name, "/"):
					must(t, os.MkdirAll(p.from+"/"+name, 0o700))
				default:
					write(t, p.from+"/"+name)
				}
			}

			// The last is a tracked link whose place setup gave to a folder.
			c, err := choose(test.entries, []string{".env.local", "src/main.js", "vendor/tracked", "tracked/but/gone", "empty"})
			must(t, err)

			copying := newTransfer(c)

			var opened []string

			copying.reached = func(point string) {
				if point == "folder looked at" && !slices.Contains(opened, copying.at) {
					opened = append(opened, copying.at)
				}
			}

			must(t, copying.run(t.Context(), p.from, p.to))
			assertSame(t, "the copy", names(t, p.to), test.want)

			slices.Sort(c.leftOut)
			assertSame(t, "left out", c.leftOut, test.leftOut)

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

func TestReaches(t *testing.T) {
	t.Parallel()

	for entry, test := range map[string]struct{ yes, no string }{
		"a/b":       {"a a/b a/b/c", "ab a/bc b"},
		"a/b/":      {"a a/b a/b/c", "ab a/bc b"},
		"a/b/**":    {"a a/b a/b/c", "ab a/bc b"},
		"a/b*/c":    {"a a/b a/x", "ab b"},
		"a/b?/c":    {"a a/bx", "ab b"},
		"a/[bc]/d":  {"a a/b a/c", "ab b"},
		`a/\b/c`:    {"a a/b", "ab b"},
		"**/a":      {"a b b/c", ""},
		"*/a":       {"a b b/c", ""},
		"a/bc":      {"a a/bc", "a/b"},
		"!a":        {"", "a b"},
		"é/{b,c}/d": {"é é/{b,c}", "é/b"},
	} {
		c, err := choose([]string{entry}, nil)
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
