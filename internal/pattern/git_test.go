package pattern

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitIgnored returns the paths git ignores, for each .gitignore on its own.
// Each one goes in a folder of its own, so that one git process answers for
// thousands of them.
func gitIgnored(tb testing.TB, ignoreFiles, paths []string) []map[string]bool {
	tb.Helper()

	root := tb.TempDir()

	var input bytes.Buffer

	for i, content := range ignoreFiles {
		folder := fmt.Sprintf("case%d", i)
		if err := os.Mkdir(filepath.Join(root, folder), 0o750); err != nil {
			tb.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(root, folder, ".gitignore"), []byte(content), 0o600); err != nil {
			tb.Fatal(err)
		}

		for _, path := range paths {
			input.WriteString(folder + "/" + path + "\x00")
		}
	}

	// An empty template keeps out an info/exclude file installed with git.
	runGit(tb, root, nil, "init", "--quiet", "--template=")

	// git init turns ignorecase on where the file system ignores case.
	output := runGit(tb, root, &input, "-c", "core.ignorecase=false", "-c", "core.excludesFile="+os.DevNull, "check-ignore", "--no-index", "--stdin", "-z")

	ignored := make([]map[string]bool, len(ignoreFiles))
	for i := range ignored {
		ignored[i] = map[string]bool{}
	}

	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\x00"), "\x00") {
		if line == "" {
			continue
		}

		folder, path, _ := strings.Cut(line, "/")

		var index int
		if _, err := fmt.Sscanf(folder, "case%d", &index); err != nil {
			tb.Fatal(err)
		}

		ignored[index][path] = true
	}

	return ignored
}

// runGit keeps out every setting of the developer and the system, a global
// ignore file above all, so that the answers depend on the test alone.
func runGit(tb testing.TB, folder string, input *bytes.Buffer, args ...string) string {
	tb.Helper()

	command := exec.CommandContext(tb.Context(), "git", args...) //nolint:gosec // Every argument is written in this file.
	command.Dir = folder

	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GIT_") {
			command.Env = append(command.Env, variable)
		}
	}

	home := tb.TempDir()
	command.Env = append(command.Env,
		"HOME="+home,
		"XDG_CONFIG_HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
	)

	if input != nil {
		command.Stdin = input
	}

	var stderr bytes.Buffer

	command.Stderr = &stderr

	output, err := command.Output()

	// check-ignore exits with 1 when it ignores none of the paths.
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 && args[0] == "-c" {
		return string(output)
	}

	if err != nil {
		tb.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}

	return string(output)
}

func TestGitIgnoresTheDevelopersSettings(t *testing.T) {
	const ignoreAll = "*\n"

	tests := []struct {
		name string
		// file is where the ignore file goes, below the folder that the
		// variables point into.
		file      string
		variables func(folder string) map[string]string
	}{
		{"XDG_CONFIG_HOME", "git/ignore", func(folder string) map[string]string {
			return map[string]string{"XDG_CONFIG_HOME": folder}
		}},
		{"HOME", ".config/git/ignore", func(folder string) map[string]string {
			return map[string]string{"HOME": folder, "XDG_CONFIG_HOME": ""}
		}},
		{"settings in variables", "ignore", func(folder string) map[string]string {
			return map[string]string{
				"GIT_CONFIG_COUNT":   "1",
				"GIT_CONFIG_KEY_0":   "core.excludesFile",
				"GIT_CONFIG_VALUE_0": filepath.Join(folder, "ignore"),
			}
		}},
		{"template", "info/exclude", func(folder string) map[string]string {
			return map[string]string{"GIT_TEMPLATE_DIR": folder}
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			folder := t.TempDir()
			file := filepath.Join(folder, filepath.FromSlash(test.file))

			if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(file, []byte(ignoreAll), 0o600); err != nil {
				t.Fatal(err)
			}

			for name, value := range test.variables(folder) {
				t.Setenv(name, value)
			}

			ignored := gitIgnored(t, []string{"/a\n"}, []string{"a", "b"})[0]
			if !ignored["a"] || ignored["b"] {
				t.Errorf("git ignored %v, want only a", ignored)
			}
		})
	}
}

// gitPaths are ASCII only, because git's "?" and "[...]" match a byte where
// womm's match a character. TestDifferencesFromGit covers that.
var gitPaths = []string{
	"a", "b", "ab", "aab", "abc", "A", "-", "!a", "#a", "*", "a*b", "a?b", "[a]", "a]", `a\b`, "a b", "a ", " a", "a\nb", "{a,b}",
	".a", ".a/b", "a/b", "a/a", "b/a", "a/.a", "a/b/a", "a/b/c", "a/a/b", "b/a/b", "a/b/a/b", "a/c/b/c", "ab/a", "ab/a/b",
	"src/a.go", "src/a.b.go", "src/x/a.go", "src/x/y/a.go", "x/src/a.go", "src", "src.go", "Src/a.go", "src/a.go/b", "srcs/a.go",
	"package.json", "a/package.json", "node_modules/a", "a/node_modules/b/c", "a/node_modules",
	"...", "a/...", "a-b", "a.b", "a5b", "z", "]", "^", "\\", "a/b/c/d/e/f",
}

func checkAgainstGit(t *testing.T, patterns []string) {
	t.Helper()

	ignoreFiles := make([]string, len(patterns))
	for i, text := range patterns {
		ignoreFiles[i] = "/" + text + "\n"
	}

	for i, ignored := range gitIgnored(t, ignoreFiles, gitPaths) {
		list := compile(t, patterns[i])

		for _, path := range gitPaths {
			if got := list.Match(path); got != ignored[path] {
				t.Errorf("%q against %q = %t, git says %t", patterns[i], path, got, ignored[path])
			}
		}
	}
}

func TestAgreesWithGit(t *testing.T) {
	t.Parallel()

	checkAgainstGit(t, []string{
		"a", "a/", "a/**", "a/*", "a/b", "a/b/", "a/**/b", "a/**/**/b", "a/**/**", "**", "**/a", "**/a/", "**/a/b", "**/a/**", "**/*", "**/*/", "**/**/a/**/b",
		"*", "*/", "*/a", "*/*", "*/*/", "*b", "a*", "a*b", "*a*b*", "?", "a?b", "a??", ".*", ".a", ".?", "*.go", "src/**/*.go", "src/*.go", "src/**/a.go", "src", "src/",
		"package.json", "**/package.json", "**/node_modules", "**/node_modules/", "*/node_modules/**",
		"[ab]", "[a-c]", "[!a]", "[^a]", "[!a-z]*", "[]]", "[]a]", "[!]a]", "[a-]", "[-a]", "[a-c-z]", "[]-a]", "[--9]", `[\]]`, `[\\]`, `[\a-\c]`, `[a\-c]`, "[!-a]", "a[+-9]b", "a[!x]b", "[[]a]", "[a^!]",
		`\!a`, "#a", `\#a`, `\*`, `a\*b`, `a\?b`, `\[a]`, `\[a\]`, "a]", `a\\b`, `\a`, `a\b`, "a b", `a\ `, " a", "{a,b}", "...", "A", "Src/**", `*\**`, `\\`,
	})
}

func TestAgreesWithGitOnGeneratedPatterns(t *testing.T) {
	t.Parallel()

	pieces := []string{"a", "b", "c", "a", "b", "/", "/", "/", "*", "*", "?", "**/", "/**", "/**/", "[ab]", "[!a]", "[a-c]", "[", "]", "-", "!", `\`, `\*`, ".", "src", ".go", " "}
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // The patterns must be the same on every run.

	var patterns []string

	for len(patterns) < 3000 {
		var text strings.Builder
		for range 1 + random.IntN(7) {
			text.WriteString(pieces[random.IntN(len(pieces))])
		}

		if _, err := Compile([]string{text.String()}); err == nil && text.String()[0] != '!' {
			patterns = append(patterns, text.String())
		}
	}

	checkAgainstGit(t, patterns)
}

// Every difference listed in the decision note that changes which files match
// is shown here from both sides, so the note cannot drift from either.
func TestDifferencesFromGit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		patterns []string
		path     string
		git      bool
		womm     bool
	}{
		{"a pattern with no slash is anchored", []string{"a"}, "b/a", true, false},
		{"a file under an excluded folder can be included again", []string{"/a", "!/a/b"}, "a/b", true, false},
		{"excluding a folder excludes what earlier patterns match in it", []string{"/a/*.go", "!/a"}, "a/x.go", true, false},
		{"a leading # is not a comment", []string{"#a"}, "#a", false, true},
		{"? matches a character, not a byte", []string{"/?"}, "é", false, true},
		{"[...] matches a character, not a byte", []string{"/[é]"}, "é", false, true},
		{"part of a character does not match", []string{"/\xc3*"}, "é", true, false},
	}

	ignoreFiles := make([]string, len(tests))
	paths := make([]string, len(tests))

	for i, test := range tests {
		ignoreFiles[i] = strings.Join(test.patterns, "\n") + "\n"
		paths[i] = test.path
	}

	ignored := gitIgnored(t, ignoreFiles, paths)

	for i, test := range tests {
		patterns := make([]string, len(test.patterns))
		for j, text := range test.patterns {
			body, exclude := strings.CutPrefix(text, "!")
			patterns[j] = strings.TrimPrefix(body, "/")

			if exclude {
				patterns[j] = "!" + patterns[j]
			}
		}

		if got := ignored[i][test.path]; got != test.git {
			t.Errorf("%s: git = %t, want %t", test.name, got, test.git)
		}

		if got := compile(t, patterns...).Match(test.path); got != test.womm {
			t.Errorf("%s: womm = %t, want %t", test.name, got, test.womm)
		}
	}
}
