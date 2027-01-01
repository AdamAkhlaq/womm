package config

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// runningVersion is the womm that reads the file in tests that do not vary it.
const runningVersion = "v0.5.0"

// restOfFile completes a file that has neither a version nor any checks.
const restOfFile = "\nversion: 1\nchecks: [{name: a, run: x}]\n"

// planExample returns the example in section 6 of the plan, with the extra
// checks that the plan shows on their own added to the end of its list.
func planExample(tb testing.TB) string {
	tb.Helper()

	plan, err := os.ReadFile("../../docs/plan.md")
	if err != nil {
		tb.Fatal(err)
	}

	_, section, _ := strings.Cut(string(plan), "\n## 6. ")
	section, _, _ = strings.Cut(section, "\n## 7. ")

	var blocks []string

	for {
		_, rest, found := strings.Cut(section, "\n```yaml\n")
		if !found {
			break
		}

		block, after, closed := strings.Cut(rest, "\n```\n")
		if !closed {
			tb.Fatal("section 6 of the plan has an unclosed yaml block")
		}

		blocks = append(blocks, block+"\n")
		section = after
	}

	if len(blocks) != 2 {
		tb.Fatalf("section 6 of the plan has %d yaml blocks, want 2: the full example and the extra checks", len(blocks))
	}

	return strings.Join(blocks, "")
}

func TestParsePlanExample(t *testing.T) {
	t.Parallel()

	got, err := Parse([]byte(planExample(t)), runningVersion)
	if err != nil {
		t.Fatal(err)
	}

	want := &Config{
		Version:  1,
		Requires: ">=0.1.0",
		Base:     "main",
		Parallel: new(4),
		MaxAge:   24 * time.Hour,
		Repo:     "octo/app",
		Copy:     []string{".env.local"},
		Env: Env{
			Set:              map[string]string{"CI": "true"},
			Inherit:          []string{"NODE_ENV"},
			InheritUntracked: []string{"SSH_AUTH_SOCK", "DOCKER_HOST"},
		},
		Versions: []string{"node --version"},
		Ports:    []string{"app", "db"},
		Setup: &Setup{
			Run:     "pnpm install --frozen-lockfile",
			Files:   []string{"pnpm-lock.yaml", "package.json", ".npmrc"},
			Cache:   []string{"node_modules"},
			Timeout: 30 * time.Minute,
		},
		Before:  []string{"./scripts/test-db-create.sh"},
		After:   []string{"./scripts/test-db-drop.sh"},
		Comment: Comment{Enabled: true, Excerpts: ExcerptsAuto},
		Checks: []Check{
			{Name: "lint", Run: "pnpm lint", Timeout: 30 * time.Minute},
			{Name: "unit", Run: "pnpm test", Timeout: 30 * time.Minute, Files: []string{"src/**", "package.json"}},
			{Name: "build", Run: "pnpm build", Timeout: 30 * time.Minute},
			{Name: "e2e", Run: "PORT=$WOMM_PORT_APP pnpm e2e", Timeout: 20 * time.Minute, Needs: []string{"build"}},
			{Name: "review", Run: "./scripts/review.sh", Timeout: 30 * time.Minute, Advisory: true},
			{Name: "api", Run: "pnpm test", Timeout: 30 * time.Minute, Dir: "packages/api", MaxAge: new(time.Hour)},
			{Name: "changelog", Run: "./scripts/check-changelog.sh", Timeout: 30 * time.Minute, UsesGit: true},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseSettings(t *testing.T) {
	t.Parallel()

	// Each case is completed by restOfFile and starts from what that gives.
	tests := []struct {
		name  string
		input string
		want  func(c *Config)
	}{
		{"requires", `requires: ">=0.1.0"`, func(c *Config) { c.Requires = ">=0.1.0" }},
		{"comment above a command", "before:\n  - |\n    # why\n\n    x\n", func(c *Config) { c.Before = []string{"# why\n\nx\n"} }},
		{"comment after a command", "before: ['x # why']", func(c *Config) { c.Before = []string{"x # why"} }},
		{"folded block of text", "before:\n  - >\n    one\n    two\n", func(c *Config) { c.Before = []string{"one two\n"} }},
		{"quoted text on several lines", "before:\n  - \"one\n    two\"\n", func(c *Config) { c.Before = []string{"one two"} }},
		{"unquoted text with a comment after it", "before:\n  - é one   # why\n    # more\n", func(c *Config) { c.Before = []string{"é one"} }},
		{"unquoted text after a byte order mark", "\ufeffbefore: [one two]", func(c *Config) { c.Before = []string{"one two"} }},
		{"percent sign inside text", "before:\n  - date +%s\n  - |\n    %x\n", func(c *Config) { c.Before = []string{"date +%s", "%x\n"} }},
		{"escaped line separator", `base: "a\u2028b"`, func(c *Config) { c.Base = "a\u2028b" }},
		{"base", "base: none", func(c *Config) { c.Base = "none" }},
		{"parallel", "parallel: 12", func(c *Config) { c.Parallel = new(12) }},
		{"max_age", "max_age: 90s", func(c *Config) { c.MaxAge = 90 * time.Second }},
		{"max_age never", "max_age: 0", func(c *Config) { c.MaxAge = 0 }},
		{"repo", "repo: octo/app", func(c *Config) { c.Repo = "octo/app" }},
		{"copy", "copy: [a, b]", func(c *Config) { c.Copy = []string{"a", "b"} }},
		{"empty list is set", "copy: []", func(c *Config) { c.Copy = []string{} }},
		{"env.set", `env: {set: {A: x, B: "", C: "0"}}`, func(c *Config) { c.Env.Set = map[string]string{"A": "x", "B": "", "C": "0"} }},
		{"env.inherit", "env: {inherit: [A]}", func(c *Config) { c.Env.Inherit = []string{"A"} }},
		{"env.inherit_untracked", "env: {inherit_untracked: [A]}", func(c *Config) { c.Env.InheritUntracked = []string{"A"} }},
		{"versions", "versions: [go version]", func(c *Config) { c.Versions = []string{"go version"} }},
		{"ports", "ports: [app]", func(c *Config) { c.Ports = []string{"app"} }},
		{"setup with defaults", "setup: {run: x}", func(c *Config) { c.Setup = &Setup{Run: "x", Timeout: 30 * time.Minute} }},
		{"setup.files", "setup: {run: x, files: [a]}", func(c *Config) { c.Setup = &Setup{Run: "x", Files: []string{"a"}, Timeout: 30 * time.Minute} }},
		{"setup.cache", "setup: {run: x, files: [b], cache: [a]}", func(c *Config) {
			c.Setup = &Setup{Run: "x", Files: []string{"b"}, Cache: []string{"a"}, Timeout: 30 * time.Minute}
		}},
		{"setup.timeout", "setup: {run: x, timeout: 1h}", func(c *Config) { c.Setup = &Setup{Run: "x", Timeout: time.Hour} }},
		{"before", "before: [x]", func(c *Config) { c.Before = []string{"x"} }},
		{"after", "after: [x]", func(c *Config) { c.After = []string{"x"} }},
		{"comment.enabled", "comment: {enabled: false}", func(c *Config) { c.Comment.Enabled = false }},
		{"comment.excerpts auto", "comment: {excerpts: auto}", func(*Config) {}},
		{"comment.excerpts always", "comment: {excerpts: always}", func(c *Config) { c.Comment.Excerpts = ExcerptsAlways }},
		{"comment.excerpts never", "comment: {excerpts: never}", func(c *Config) { c.Comment.Excerpts = ExcerptsNever }},
		{"byte order mark", "\ufeffbase: main", func(c *Config) { c.Base = "main" }},
		{"windows line endings", "base: main\r\nrepo: octo/app\r\n", func(c *Config) { c.Base, c.Repo = "main", "octo/app" }},
		{"document markers around one document", "---\nbase: main" + restOfFile + "...\n", func(c *Config) { c.Base = "main" }},
		{"quoted special characters", `copy: ["!a", '*b', "&c"]`, func(c *Config) { c.Copy = []string{"!a", "*b", "&c"} }},
		{"special characters inside text", "copy: [a!b, src/**, a&b]", func(c *Config) { c.Copy = []string{"a!b", "src/**", "a&b"} }},
		{"block of text", "before:\n  - |\n    one\n    !two\n", func(c *Config) { c.Before = []string{"one\n!two\n"} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			want := &Config{
				Version: 1,
				MaxAge:  24 * time.Hour,
				Comment: Comment{Enabled: true, Excerpts: ExcerptsAuto},
				Checks:  []Check{{Name: "a", Run: "x", Timeout: 30 * time.Minute}},
			}
			tt.want(want)

			input := tt.input
			if !strings.Contains(input, restOfFile) {
				input += restOfFile
			}

			got, err := Parse([]byte(input), runningVersion)
			if err != nil {
				t.Fatal(err)
			}

			if !reflect.DeepEqual(got, want) {
				t.Errorf("got  %+v\nwant %+v", got, want)
			}
		})
	}
}

func TestParseCheckSettings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  func(c *Check)
	}{
		{"defaults", "", func(*Check) {}},
		{"files", "files: [a, '!b']", func(c *Check) { c.Files = []string{"a", "!b"} }},
		{"needs", "needs: [b, c]", func(c *Check) { c.Needs = []string{"b", "c"} }},
		{"timeout", "timeout: 45s", func(c *Check) { c.Timeout = 45 * time.Second }},
		{"advisory", "advisory: true", func(c *Check) { c.Advisory = true }},
		{"advisory false", "advisory: false", func(*Check) {}},
		{"dir", "dir: packages/api", func(c *Check) { c.Dir = "packages/api" }},
		{"max_age", "max_age: 2h", func(c *Check) { c.MaxAge = new(2 * time.Hour) }},
		{"max_age never is not the same as not set", "max_age: 0", func(c *Check) { c.MaxAge = new(time.Duration(0)) }},
		{"uses_git", "uses_git: true", func(c *Check) { c.UsesGit = true }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			want := Check{Name: "a", Run: "x", Timeout: 30 * time.Minute}
			tt.want(&want)

			input := "version: 1\nchecks:\n  - {name: b, run: y}\n  - {name: c, run: z}\n  - name: a\n    run: x\n    " + tt.input + "\n"

			config, err := Parse([]byte(input), runningVersion)
			if err != nil {
				t.Fatal(err)
			}

			if len(config.Checks) != 3 || !reflect.DeepEqual(config.Checks[2], want) {
				t.Errorf("got  %+v\nwant %+v", config.Checks, want)
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	t.Parallel()

	const (
		tag       = `this starts with "!", which YAML reads as a tag`
		anchor    = `this starts with "&", which YAML reads as an anchor`
		alias     = `this starts with "*", which YAML reads as an alias`
		comments  = "holds only comments, so it would succeed without running anything"
		joined    = "this unquoted text continues on the next line, and YAML would join the lines with spaces"
		directive = `this line starts with "%", which YAML reads as a directive`
		inside    = "checks:\n  - name: a\n    run: x\n    "
	)

	type test struct {
		name  string
		input string
		// Each entry is the start of one line of the error, after "womm.yml:".
		want []string
	}

	// These are parts of a file. The errors that say the version or the checks
	// are missing are not compared.
	fragments := []test{
		{"second document", "version: 1\n---\nversion: 1\n", []string{"2:1: a second YAML document starts here"}},
		{"empty second document", "version: 1\n---\n", []string{"2:1: a second YAML document starts here"}},
		{"broken second document", "version: 1\n---\na: [b\n", []string{`4:1: expected a comma or the end of the "["`}},

		{"misspelt check setting", inside + "need: [b]\n", []string{`4:5: unknown setting "need" in a check. Did you mean "needs"?`}},
		{"misspelt top-level setting", "check: []\n", []string{`1:1: unknown setting "check" in womm.yml. Did you mean "checks"?`}},
		{"misspelt env setting", "env: {inherits: []}\n", []string{`1:7: unknown setting "inherits" in "env". Did you mean "inherit"?`}},
		{"unlike any setting", "comment: {colour: red}\n", []string{`1:11: unknown setting "colour" in "comment". Remove it, or use one of: enabled, excerpts`}},
		{"check setting at the top level", "advisory: true\n", []string{`1:1: unknown setting "advisory" in womm.yml. Remove it, or use one of: version, requires,`}},
		{"unknown setup setting", "setup: {run: x, needs: []}\n", []string{`1:17: unknown setting "needs" in "setup"`}},
		{"setting names are case-sensitive", "Base: main\n", []string{`1:1: unknown setting "Base" in womm.yml. Did you mean "base"?`}},

		{"duplicate setting", "base: a\nrepo: octo/b\nbase: c\n", []string{`3:1: "base" is already set on line 1. Keep only one of them`}},
		{"duplicate check setting", inside + "run: y\n", []string{`4:5: "run" is already set on line 3`}},
		{"duplicate variable", "env: {set: {A: x, A: y}}\n", []string{`1:19: "A" is already set on line 1`}},
		{"duplicate written with quotes", "base: a\n\"base\": b\n", []string{`2:1: "base" is already set on line 1`}},

		{"unquoted exclusion", inside + "files:\n      - src/**\n      - !src/generated/**\n", []string{"6:9: " + tag}},
		{"lone exclamation mark", "base: ! main\n", []string{"1:7: " + tag}},
		{"lone exclamation mark before quotes", "base: ! \"main\"\n", []string{"1:7: " + tag}},
		{"lone exclamation mark on a list", "copy: ! []\n", []string{"1:7: " + tag}},
		{"standard tag", "version: !!int 1\n", []string{"1:10: " + tag}},
		{"standard tag on text", "repo: !!str 1\n", []string{"1:7: " + tag}},
		{"standard tag on a list", "copy: !!seq []\n", []string{"1:7: " + tag}},
		{"tag on a setting name", "!!str base: main\n", []string{"1:1: " + tag}},
		{"tag on a zero duration", "max_age: !!int 0\n", []string{"1:10: " + tag}},
		{"anchor and alias", "copy: &a [x]\nversions: *a\n", []string{"1:7: " + anchor, "2:11: " + alias}},
		{"alias to a zero duration", "parallel: &0 0\nmax_age: *0\n", []string{"1:11: " + anchor, "2:10: " + alias}},
		{"anchor on nothing", "base: &a\n", []string{"1:7: " + anchor}},
		{"anchor on a setting name", "&a base: main\n", []string{"1:1: " + anchor}},
		{"merge key", "env: {set: {<<: {A: x}}}\n", []string{`1:13: womm does not accept the YAML merge key "<<"`}},

		{"number for text", "base: 1.0\n", []string{`1:7: "base" must be text, and YAML does not read 1.0 as text. Put it in quotes`}},
		{"boolean for text", "env: {set: {CI: true}}\n", []string{`1:17: "CI" must be text, and YAML does not read true as text. Put it in quotes`}},
		{"date for text", "base: 2026-01-01\n", []string{`1:7: "base" must be text, and YAML does not read 2026-01-01 as text`}},
		{"list for text", "base: [a]\n", []string{`1:7: "base" must be text, not a list`}},
		{"group for text", "base: {a: b}\n", []string{`1:7: "base" must be text, not a group of settings. If it is text with a colon in it, put all of it in quotes`}},
		{"command with a colon", "before:\n  - echo a: b\n", []string{`2:5: an item in "before" must be text, not a group of settings. If it is text`}},
		{"no value for text", "base:\nrepo: ~\n", []string{`1:6: "base" has no value. Give it a value, or remove it`, `2:7: "repo" has no value`}},
		{"blank text", "base: \" \"\n", []string{`1:7: "base" is blank`}},
		{"text for a list", inside + "needs: b\n", []string{`4:12: "needs" must be a list, in square brackets or with each item on its own line after "- ", not the text "b"`}},
		{"group for a list", "copy: {a: b}\n", []string{`1:7: "copy" must be a list, in square brackets or with each item on its own line after "- ", not a group of settings`}},
		{"no value for a list", "copy:\n", []string{`1:6: "copy" has no value`}},
		{"wrong items in a list", "copy: [1, [a], '', ~]\n", []string{`1:8: an item in "copy" must be text`, `1:11: an item in "copy" must be text, not a list`, `1:16: an item in "copy" is blank`, `1:20: an item in "copy" has no value`}},
		{"list for a group", "env: [A]\n", []string{`1:6: "env" must be a group of settings`}},
		{"list for variables", "env: {set: [A]}\n", []string{`1:12: "set" must be a group of settings`}},
		{"variable with no value", "env: {set: {A}}\n", []string{`1:14: "A" has no value`}},
		{"text for a check", "checks: [lint]\n", []string{`1:10: a check must be a group of settings`}},
		{"long text is shortened", "comment: " + strings.Repeat("a", 41) + "\n", []string{`1:10: "comment" must be a group of settings, each written as "name: value", not the text "` + strings.Repeat("a", 40) + `..."`}},
		{"text for a number", "parallel: four\n", []string{`1:11: "parallel" must be a whole number such as 1, in plain digits and without quotes, not the text "four"`}},
		{"quoted number", "version: \"1\"\n", []string{`1:10: "version" must be a whole number`}},
		{"fraction", "parallel: 1.5\n", []string{`1:11: "parallel" must be a whole number`}},
		{"negative number", "parallel: -1\n", []string{`1:11: "parallel" must be a whole number`}},
		{"other number spellings", "version: 0x1\nparallel: 01\n", []string{`1:10: "version" must be a whole number`, `2:11: "parallel" must be a whole number`}},
		{"huge number", "parallel: 99999999999999999999\n", []string{`1:11: "parallel" must be a whole number`}},
		{"number just too large", "parallel: 9223372036854775808\n", []string{`1:11: "parallel" is too large. Use a smaller number`}},
		{"yes for a boolean", inside + "advisory: yes\n", []string{`4:15: "advisory" must be true or false, in lowercase and without quotes, not the text "yes"`}},
		{"quoted boolean", inside + "advisory: \"true\"\n", []string{`4:15: "advisory" must be true or false`}},
		{"capitalised boolean", inside + "uses_git: True\n", []string{`4:15: "uses_git" must be true or false, in lowercase and without quotes, not True`}},
		{"unknown excerpts", "comment: {excerpts: some}\n", []string{`1:21: "excerpts" must be auto, always or never, not the text "some"`}},
		{"boolean excerpts", "comment: {excerpts: false}\n", []string{`1:21: "excerpts" must be auto, always or never, not false`}},
		{"list as a setting name", "[a]: b\n", []string{"1:1: expected the name of a setting here"}},
		{"blank setting name", "\"\": b\n", []string{"1:1: expected the name of a setting here"}},

		{"check with nothing in it", "checks:\n  - {}\n", []string{`2:5: a check must have a "name" setting. Add it`, `2:5: a check must have a "run" setting. Add it`}},
		{"check with nothing to run", "checks:\n  - name: a\n", []string{`2:5: a check must have a "run" setting`}},
		{"setup with nothing to run", "setup: {timeout: 1m}\n", []string{`1:8: "setup" must have a "run" setting`}},

		{"commented-out command", "checks:\n  - name: a\n    run: |\n      # pnpm test\n\n        # more\n", []string{`3:10: "run" ` + comments}},
		{"commented-out command in quotes", "checks:\n  - name: a\n    run: \"# pnpm test\"\n", []string{`3:10: "run" ` + comments}},
		{"commented-out setup", "setup: {run: ' # x'}\n", []string{`1:14: "run" ` + comments}},
		{"commented-out list entries", "before: ['# x']\nafter: ['# x']\nversions: ['# x']\n", []string{`1:10: an item in "before" ` + comments, `2:9: an item in "after" ` + comments, `3:12: an item in "versions" ` + comments}},

		{"command on two lines", "checks:\n  - name: a\n    run: echo done\n      pnpm test\n", []string{"3:10: " + joined}},
		{"text on two lines", "base: a\n  b\n", []string{"1:7: " + joined}},
		{"text on two lines with a gap", "base: a\n\n  b\n", []string{"1:7: " + joined}},
		{"advice for text on two lines", "base: a\n  b\n", []string{"1:7: " + joined + `. Put it all on one line. To keep the line breaks, write "|" here`}},
		{"list item on two lines", "copy: [a, b\n  c]\n", []string{"1:11: " + joined}},
		{"setting name on two lines", "{ba\n se: a}\n", []string{"1:2: " + joined}},

		{"indented settings and a broken second document", "  base: a\n---\n]\n", []string{"3:1: this is not valid YAML"}},
		{"indented settings and text after the document end", "  base: a\n...\n]\n", []string{"3:1: this is not valid YAML"}},
		{"long number is shortened", "base: " + strings.Repeat("1", 41) + "\n", []string{`1:7: "base" must be text, and YAML does not read ` + strings.Repeat("1", 40) + "... as text"}},
		{"long duration is shortened", "max_age: " + strings.Repeat("1", 41) + "\n", []string{`1:10: "max_age" has no unit, and ` + strings.Repeat("1", 40) + "... is too large a number for hours. Write a whole number and one unit (s, m or h), such as 90s, 20m or 24h"}},
		{"long unknown name is shortened", strings.Repeat("a", 41) + ": b\n", []string{`1:1: unknown setting "` + strings.Repeat("a", 40) + `..." in womm.yml`}},

		{"columns count characters", "copy: [é, !b]\n", []string{"1:11: " + tag}},
	}
	// No error is passed over in these.
	complete := []test{
		{"only comments", "# nothing\n", []string{"1:1: the file has no settings"}},
		{"text instead of settings", "hello\n", []string{`1:1: womm.yml must be a group of settings, each written as "name: value", not the text "hello"`}},
		{"unquoted wildcard and a space", "before:\n  - * x\n", []string{"2:5: " + alias}},
		{"next line character", "base: a\n# note\u0085repo: b\n", []string{"2:7: the character U+0085 is not allowed"}},
		{"newer version directive", "%YAML 1.2\n---\nbase: a\n", []string{"1:1: " + directive}},
		{"unclosed list at the end of the file", " [a", []string{`1:4: expected a comma or the end of the "[" opened on line 1, column 2`}},
		{"list opened at the end of the file", " [", []string{"1:3: this is not valid YAML"}},
		{"UTF-16", "\xff\xfeb\x00", []string{"1:1: the file is not valid UTF-8 text here"}},
		{
			"several problems in one run",
			"version: one\nchecks:\n  - name: a\n    need: [b]\n    timeout: 20\n    files: [!src/**]\nbase:\n",
			[]string{
				`1:10: "version" must be a whole number`,
				`3:5: a check must have a "run" setting`,
				`4:5: unknown setting "need"`,
				`5:14: "timeout" has no unit`,
				"6:13: " + tag,
				`7:6: "base" has no value`,
			},
		},
		{"empty file", "", []string{"1:1: the file has no settings. Add at least"}},
		{"only a document marker", "---\n", []string{"2:1: the file has no settings"}},
		{"list instead of settings", "- a\n", []string{"1:1: womm.yml must be a group of settings"}},
		{"unquoted exclusion with braces", inside + "files: [!src/{a,b}/**]\n", []string{"4:13: " + tag}},
		{"unquoted exclusion with two marks", inside + "files: [!a!b]\n", []string{"4:13: " + tag}},
		{"standard tag on the file", "!!map\nversion: 1\n", []string{"1:1: " + tag}},
		{"standard tag on an empty file", "!!null\n", []string{"1:1: " + tag}},
		{"unquoted wildcard", inside + "files: [**/*.go]\n", []string{"4:13: " + alias}},
		{"malformed anchor", "base: & a\n", []string{"1:7: " + anchor}},
		{"two byte order marks", "\ufeff\ufeffbase: a\n", []string{"1:1: there is a byte order mark (U+FEFF) here"}},
		{"byte order mark inside the file", "base: a\n# é\ufeff\n", []string{"2:4: there is a byte order mark (U+FEFF) here"}},
		{"line separator", inside + "# note\u2028    advisory: true\n", []string{"4:11: the character U+2028 is not allowed"}},
		{"paragraph separator", "# é\u2029base: a\n", []string{"1:4: the character U+2029 is not allowed"}},
		{"lone carriage return", "base: a\r\n# note\rrepo: b\n", []string{"2:7: there is a carriage return here with no line feed after it"}},
		{"carriage return at the end", "base: a\r", []string{"1:8: there is a carriage return here"}},
		{"noncharacters", "base: \ufffe\n", []string{"1:7: the character U+FFFE is not allowed"}},
		{"last noncharacter", "base: \uffff\n", []string{"1:7: the character U+FFFF is not allowed"}},
		{"position after a byte order mark", "\ufeffrequires: >=1.0.0\n", []string{`1:11: this starts with ">"`}},
		{"unreadable character after a byte order mark", "\ufeffa\x00\n", []string{"1:2: the character U+0000"}},
		{"version directive", "%YAML 1.1\n---\nbase: a\n", []string{"1:1: " + directive}},
		{"tag directive", "# note\n%TAG ! x\n---\nbase: a\n", []string{"2:1: " + directive}},
		{"other directive after a byte order mark", "\ufeff%FOO\n", []string{"1:1: " + directive}},
		{"file too large", strings.Repeat("#", 256<<10+1), []string{"1:1: the file is larger than 256 KiB"}},
		{"largest file", strings.Repeat("#", 256<<10), []string{"1:1: the file has no settings"}},
		{"tab after a value", "setup:\n  run: x\n\n\n\n\ttimeout: 5m\n", []string{"6:1: there is a tab here"}},
		{"tab after a list item", "checks:\n  - name: a\n\trun: x\n", []string{"3:1: there is a tab here"}},
		{"tab after a block of text", "setup:\n  run: |\n    x\n\ttimeout: 5m\n", []string{"4:1: there is a tab here"}},
		{"tab after a special character", "base: &\ta\n", []string{"1:7: " + anchor}},
		{"less indentation than the first setting", "  base: a\nrepo: b\n", []string{"2:1: this line is indented less than line 1, where the settings begin"}},
		{"text after closing quotes", "base: \"pnpm\" test\n", []string{`1:14: there is more text after the closing "`}},
		{"operator after closing quotes", "base: 'a' && b\n", []string{"1:11: there is more text after the closing '"}},
		{"text after a closing bracket", "base: [ -f x ] && y\n", []string{"1:16: there is more text after the closing ]"}},
		{"block mark after a closing bracket", "base: [ -f x ] || y\n", []string{"1:16: there is more text after the closing ]"}},
		{"no space after a check setting", "checks:\n  - name:a\n\n    run: x\n", []string{`2:9: there is no space after this colon, so YAML does not read "name" as a setting`}},
		{"no space after a top-level setting", "base:a\nrepo: b\n", []string{`1:5: there is no space after this colon`}},
		{"no space above a setting that follows at once", "checks:\n  - name:a\n    run: x\n", []string{`2:9: there is no space after this colon, so YAML does not read "name" as a setting`}},
		{"block of text above an unexpected colon", "before:\n  - |\n    foo:bar\n  - echo a: b: c\n", []string{"4:14: this colon is not expected here"}},
		{"list item above an unexpected colon", "before:\n  - foo:bar\n  - echo a: b: c\n", []string{"3:14: this colon is not expected here"}},
		{"command above an unexpected colon", "checks:\n  - name: a\n    run: |\n      make:all\n  - name: b: c\n", []string{"5:12: this colon is not expected here"}},
		{"variable above an unexpected colon", "env:\n  set:\n    A: |\n      x:y\nbase: a: b\n", []string{"5:8: this colon is not expected here"}},
		{"colon after quotes inside text", "base: echo \"a\": b\n", []string{"1:15: this colon is not expected here"}},
		{"comment touching closing quotes", "base: \"a\"# c\n", []string{`1:10: a comment needs a space before the "#"`}},
		{"comment touching a closing bracket", "copy: [a]# c\n", []string{`1:10: a comment needs a space before the "#"`}},
		{"comment above indented settings", "# c\n  base: a\nrepo: b\n", []string{"3:1: this line is indented less than line 2"}},
		{"address before an unexpected colon", "http://x\nrepo: b\n", []string{"2:5: this colon is not expected here"}},
		{"empty document before another", "---\n---\nbase: a\n", []string{"2:1: a second YAML document starts here"}},
		{"tab indentation", "env:\n\tset: {}\n", []string{"2:1: there is a tab here"}},
		{"unquoted requires", "requires: >=0.1.0\n", []string{`1:11: this starts with ">"`}},
		{"unquoted backtick", "before:\n  - `x`\n", []string{"2:5: a value cannot start with \"`\""}},
		{"colon in a command", "before:\n  - echo a: b: c\n", []string{"2:14: this colon is not expected here"}},
		{"unclosed list", "copy: [a, b\nbase: main\n", []string{`2:5: expected a comma or the end of the "[" opened on line 1, column 7`}},
		{"unclosed quotes", "base: \"main\n", []string{"1:7: this quoted text cannot be read"}},
		{"bad indentation", "checks:\n  - name: a\n   run: x\n", []string{"3:4: this is not valid YAML"}},
		{"endless nesting", strings.Repeat("[", 100_000), []string{"1:"}},
		{"not UTF-8", "base: a\nrepo: é\xff\n", []string{"2:8: the file is not valid UTF-8 text here"}},
		{"control character", "base: a\x00\n", []string{"1:8: the character U+0000 is not allowed"}},
	}

	for _, tt := range fragments {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertProblemsWith(t, runningVersion, tt.input, tt.want, "womm.yml must have a ")
		})
	}

	for _, tt := range complete {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, tt.input, tt.want)
		})
	}
}

func assertProblems(t *testing.T, input string, want []string) {
	t.Helper()

	assertProblemsWith(t, runningVersion, input, want)
}

func assertProblemsWith(t *testing.T, running, input string, want []string, ignored ...string) {
	t.Helper()

	config, err := Parse([]byte(input), running)
	if config != nil {
		t.Errorf("got a config as well as the error: %+v", config)
	}

	if _, ok := errors.AsType[*ParseError](err); !ok {
		t.Fatalf("got error %v, want a *ParseError", err)
	}

	got := slices.DeleteFunc(strings.Split(err.Error(), "\n"), func(line string) bool {
		return slices.ContainsFunc(ignored, func(text string) bool { return strings.Contains(line, text) })
	})
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%v", len(got), len(want), err)
	}

	for i := range want {
		if !strings.HasPrefix(got[i], "womm.yml:"+want[i]) {
			t.Errorf("problem %d:\ngot  %s\nwant womm.yml:%s...", i+1, got[i], want[i])
		}
	}
}

func TestParseDurations(t *testing.T) {
	t.Parallel()

	const (
		badForm = `1:10: "max_age" must be a whole number and one unit (s, m or h), such as 90s, 20m or 24h, not `
		zero    = `To never reuse a pass, write 0 on its own`
		tooLong = `1:10: "max_age" is too long. Write a shorter time`
	)

	accepted := map[string]time.Duration{
		"0":        0,
		`"0"`:      0,
		"1s":       time.Second,
		"90s":      90 * time.Second,
		"20m":      20 * time.Minute,
		"24h":      24 * time.Hour,
		"720h":     720 * time.Hour,
		`"20m"`:    20 * time.Minute,
		"2562047h": 2562047 * time.Hour,
	}
	for input, want := range accepted {
		t.Run("accepts "+input, func(t *testing.T) {
			t.Parallel()

			config, err := Parse([]byte("max_age: "+input+restOfFile), runningVersion)
			if err != nil {
				t.Fatal(err)
			}

			if config.MaxAge != want {
				t.Errorf("got %v, want %v", config.MaxAge, want)
			}
		})
	}

	rejected := map[string]string{
		"20":                    `1:10: "max_age" has no unit. Write 20s for seconds, 20m for minutes or 20h for hours`,
		"2562047":               `1:10: "max_age" has no unit. Write 2562047s for`,
		"2562048":               `1:10: "max_age" has no unit, and 2562048 is too large a number for hours. Write a whole number and one unit (s, m or h), such as 90s, 20m or 24h`,
		`"20"`:                  `1:10: "max_age" has no unit`,
		"0s":                    `1:10: "max_age" cannot be 0s. ` + zero,
		"00":                    `1:10: "max_age" cannot be 00. ` + zero,
		"1h30m":                 badForm + `the text "1h30m"`,
		"1.5h":                  badForm + `the text "1.5h"`,
		"1d":                    badForm + `the text "1d"`,
		"100ms":                 badForm,
		"20M":                   badForm,
		"20 m":                  badForm,
		"020m":                  badForm,
		"+20m":                  badForm,
		"-20m":                  badForm,
		"-1":                    badForm + "-1",
		"1_000s":                badForm,
		"20min":                 badForm,
		"m":                     badForm,
		"never":                 badForm,
		"1.5":                   badForm + "1.5",
		"true":                  badForm + "true",
		"[1h]":                  badForm + "a list",
		"":                      `1:9: "max_age" has no value`,
		`"20m\n"`:               badForm,
		"2562048h":              tooLong,
		"99999999999999999999h": tooLong,
	}
	for input, want := range rejected {
		t.Run("rejects "+input, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, "max_age: "+input+restOfFile, []string{want})
		})
	}
}

func TestParseJoinedLinesAdvice(t *testing.T) {
	t.Parallel()

	const want = "this unquoted text continues on the next line, and YAML would join the lines with spaces. Put it all on one line"

	for input, position := range map[string]string{
		"version: 1\n  2\nchecks: [{name: a, run: x}]\n": "1:10",
		"max_age: 1h\n  30m\n" + restOfFile:              "1:10",
		"comment: {enabled: true\n  x}\n" + restOfFile:   "1:20",
		"comment: {excerpts: auto\n  x}\n" + restOfFile:  "1:21",
		"copy: a\n  b\n" + restOfFile:                    "1:7",
	} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()

			_, err := Parse([]byte(input), runningVersion)
			if want := "womm.yml:" + position + ": " + want; err == nil || err.Error() != want {
				t.Errorf("got  %v\nwant %s", err, want)
			}
		})
	}
}

func TestParseTimeoutCannotBeZero(t *testing.T) {
	t.Parallel()

	for _, input := range []string{"0", "0s"} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()

			assertProblems(t, "setup: {run: x, timeout: "+input+"}"+restOfFile, []string{
				`1:26: "timeout" cannot be ` + input + ". Write a time longer than zero",
			})
		})
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(planExample(f)))

	for _, seed := range []string{
		"", "---\n", "a: 1\n---\nb: 2\n", "copy: &a [x]\nversions: *a\n", "copy: [!a, ! b, !!str c]\n",
		"env: {set: {<<: {A: x}}}\n", "? [a]\n: b\n", "requires: >=1\n", "max_age: 0\n", "base: \"\\q\"\n",
		" [", "  base: a\nrepo: b\n", "before:\n  - a\n    b\n", "base:a\nrepo: b\n", "before: ['# x']\n", "base: [a] b\n", "%YAML 1.2\n",
		"base: \xff\n", "\ufeffbase: a\r\n", "checks:\n  - name: a\n   run: b\n", "before:\n  - |\n    a\n",
		"version: 2\nrequires: '>=9.0.0'\n", "ports: [a, a]\n", "env: {set: {A: x}, inherit: [A, PATH]}\n", "copy: [../a, ./b, c/]\n",
		"checks: [{name: a, needs: [b, b, c]}, {name: b, needs: [a], advisory: true}, {name: a, needs: [a]}]\n",
		"checks: [{name: a, !!str needs: [b, c], needs: [b]}]\n", "setup: {run: x, cache: [a], files: ['!b']}\n",
		"version: 1\nsetup: {run: x, files: ['!!a', 'b**'], cache: ['c[', 'd/**/']}\nchecks: [{name: a, run: x, files: ['e\\', '[z-a]', '!f']}]\n",
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		config, err := Parse(data, runningVersion)
		if (config == nil) == (err == nil) {
			t.Fatalf("got config %v and error %v, want exactly one of them", config, err)
		}

		if err == nil {
			if !slices.ContainsFunc(config.Checks, func(check Check) bool { return !check.Advisory }) {
				t.Errorf("accepted a config with no blocking check: %+v", config)
			}

			assertPatternsCompile(t, config)

			return
		}

		var parseError *ParseError
		if !errors.As(err, &parseError) || len(parseError.Problems) == 0 {
			t.Fatalf("got error %#v, want a *ParseError with a problem in it", err)
		}

		for _, problem := range parseError.Problems {
			if problem.Line < 1 || problem.Column < 1 || problem.Message == "" || strings.ContainsAny(problem.Message, "\r\n") {
				t.Errorf("malformed problem %#v", problem)
			}
		}
	})
}

func TestLongestMaxAge(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]time.Duration{
		"checks: [{name: a, run: a}]":                                                           24 * time.Hour,
		"max_age: 0\nchecks: [{name: a, run: a}]":                                               0,
		"max_age: 2h\nchecks: [{name: a, run: a, max_age: 1h}]":                                 2 * time.Hour,
		"max_age: 2h\nchecks: [{name: a, run: a, max_age: 3h}, {name: b, run: b, max_age: 1h}]": 3 * time.Hour,
	} {
		config, err := Parse([]byte("version: 1\n"+text+"\n"), runningVersion)
		if err != nil {
			t.Fatal(err)
		}

		if got := config.LongestMaxAge(); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
}

func TestMaxAgeOf(t *testing.T) {
	t.Parallel()

	// The longer one of another check has no say.
	config := &Config{MaxAge: 2 * time.Hour, Checks: []Check{{Name: "other", MaxAge: new(9 * time.Hour)}}}
	for _, test := range []struct {
		own  *time.Duration
		want time.Duration
	}{{nil, 2 * time.Hour}, {new(time.Duration(0)), 0}, {new(3 * time.Hour), 3 * time.Hour}} {
		if got := config.MaxAgeOf(&Check{MaxAge: test.own}); got != test.want {
			t.Errorf("MaxAgeOf = %s, want %s", got, test.want)
		}
	}
}
