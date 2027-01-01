package runenv

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
)

const (
	testID     = "rabcdefgh2345"
	testRoot   = "/cache/womm/copy"
	testCommit = "0123456789abcdef0123456789abcdef01234567"
)

// ownEntries are what every command gets when the config and the shell are
// empty.
var ownEntries = []string{"WOMM=1", "WOMM_ROOT=" + testRoot, "WOMM_RUN_ID=" + testID}

func testRun() Run {
	return Run{ID: testID, Root: testRoot}
}

func build(t *testing.T, shell []string, env config.Env) []string {
	t.Helper()

	environment, err := New(shell, env, nil, testRun())
	if err != nil {
		t.Fatal(err)
	}

	return environment.Variables()
}

// withOwn returns the entries and womm's own, sorted. No name in these tests is
// another one followed by a digit, so sorting whole entries sorts by name.
func withOwn(entries ...string) []string {
	return slices.Sorted(slices.Values(slices.Concat(ownEntries, entries)))
}

func assertEntries(t *testing.T, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestPlanExample(t *testing.T) {
	t.Parallel()

	settings, err := config.Parse([]byte(`version: 1
env:
  set: { CI: "true" }
  inherit: [NODE_ENV]
  inherit_untracked: [SSH_AUTH_SOCK, DOCKER_HOST]
ports: [app, db]
checks:
  - name: e2e
    run: PORT=$WOMM_PORT_APP pnpm e2e
`), "v1.0.0")
	if err != nil {
		t.Fatal(err)
	}

	shell := []string{
		"TERM=xterm",
		"SSH_AUTH_SOCK=/tmp/agent",
		"PATH=/usr/bin:/bin",
		"NODE_ENV=test",
		"HOME=/home/dev",
		"USER=dev",
		"SHELL=/bin/zsh",
		"TMPDIR=/tmp",
		"LANG=en_GB.UTF-8",
		"LC_TIME=C",
		"EDITOR=vi",
	}
	run := testRun()
	run.Ports = map[string]int{"db": 5001, "app": 5000}

	environment, err := New(shell, settings.Env, settings.Ports, run)
	if err != nil {
		t.Fatal(err)
	}

	assertEntries(t, environment.Variables(), []string{
		"CI=true",
		"HOME=/home/dev",
		"LANG=en_GB.UTF-8",
		"LC_TIME=C",
		"NODE_ENV=test",
		"PATH=/usr/bin:/bin",
		"SHELL=/bin/zsh",
		"SSH_AUTH_SOCK=/tmp/agent",
		"TERM=xterm",
		"TMPDIR=/tmp",
		"USER=dev",
		"WOMM=1",
		"WOMM_PORT_APP=5000",
		"WOMM_PORT_DB=5001",
		"WOMM_ROOT=/cache/womm/copy",
		"WOMM_RUN_ID=rabcdefgh2345",
	})
}

func TestVariables(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		shell []string
		env   config.Env
		want  []string
	}{
		"nothing is invented": {},
		"nothing else leaks": {
			shell: []string{
				"GH_TOKEN=x", "GITHUB_TOKEN=x", "WOMM_GITHUB_TOKEN=x", "WOMM=x", "WOMM_ROOT=x", "WOMM_RUN_ID=x",
				"WOMM_COMMIT=x", "WOMM_PORT_APP=x", "WOMM_REPO=x", "GIT_DIR=x", "GIT_AUTHOR_NAME=x", "GIT_CONFIG_COUNT=x", "CI=x",
				"AWS_SECRET_ACCESS_KEY=x", "PWD=x", "BASH_ENV=x", "ENV=x", "path=x", "Home=x", "PATHS=x", "MY_PATH=x",
				"LANGUAGE=x", " PATH=x", "PATH =x", "TMP=x",
			},
		},
		"every LC_ variable and no near miss": {
			shell: []string{"LC_ALL=a", "LC_CTYPE=b", "LC_SOMETHING_NEW=c", "LC_=d", "LCX=x", "LC=x", "lc_all=x", "XLC_ALL=x", "Lc_ALL=x"},
			want:  []string{"LC_ALL=a", "LC_CTYPE=b", "LC_SOMETHING_NEW=c", "LC_=d"},
		},
		"an LC_ name that is not valid": {
			shell: []string{"LC_X\nGH_TOKEN=x", "LC_A B=x", "LC_F%%=() { :; }", "LC_\xff=x", "LC_A-B=x", "LC_A.B=x"},
		},
		"unset is not empty": {
			shell: []string{"EMPTY=", "UNTRACKED_EMPTY=", "HOME=", "NO_EQUALS"},
			env: config.Env{
				Inherit:          []string{"EMPTY", "MISSING", "NO_EQUALS"},
				InheritUntracked: []string{"UNTRACKED_EMPTY", "UNTRACKED_MISSING"},
			},
			want: []string{"EMPTY=", "UNTRACKED_EMPTY=", "HOME="},
		},
		"tracked and untracked both pass": {
			shell: []string{"TRACKED=1", "UNTRACKED=2", "NEITHER=3"},
			env:   config.Env{Inherit: []string{"TRACKED"}, InheritUntracked: []string{"UNTRACKED"}},
			want:  []string{"TRACKED=1", "UNTRACKED=2"},
		},
		"set wins over the shell": {
			shell: []string{"CI=shell"},
			env:   config.Env{Set: map[string]string{"CI": "config"}},
			want:  []string{"CI=config"},
		},
		"set values are not changed": {
			env: config.Env{Set: map[string]string{
				"SPACES": "  a b ", "EQUALS": "a=b=", "LINES": "a\nGH_TOKEN=b\r\n", "NOTHING": "", "SHELLISH": "$HOME `x` \"'",
			}},
			want: []string{"SPACES=  a b ", "EQUALS=a=b=", "LINES=a\nGH_TOKEN=b\r\n", "NOTHING=", "SHELLISH=$HOME `x` \"'"},
		},
		"shell values are not changed": {
			shell: []string{"PATH=a=b=", "HOME= /home/a b\nGH_TOKEN=c", "KEPT=\xff\t"},
			env:   config.Env{Inherit: []string{"KEPT"}},
			want:  []string{"PATH=a=b=", "HOME= /home/a b\nGH_TOKEN=c", "KEPT=\xff\t"},
		},
		"the last duplicate counts": {
			shell: []string{"PATH=1", "TWICE=1", "HOME=1", "PATH=2", "TWICE=", "HOME"},
			env:   config.Env{Inherit: []string{"TWICE"}},
			want:  []string{"PATH=2", "TWICE=", "HOME=1"},
		},
		"malformed entries are ignored": {
			shell: []string{"", "=", "=x", "==x", "PATH", "LC_ALL", "USER=dev"},
			want:  []string{"USER=dev"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertEntries(t, build(t, test.shell, test.env), withOwn(test.want...))
		})
	}
}

// The process is started without os/exec, which would remove the duplicates
// that the test is about.
func TestShellEnvironmentIsReadAsShReadsIt(t *testing.T) {
	t.Parallel()

	shell := []string{"LANG=first", "LC_TEST", "=x", "USER=", "LANG=last"}

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if closeErr := reader.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})

	script := `printf '%s\n' "LANG=$LANG" "LC_TEST ${LC_TEST+is set}" "USER=${USER-not set}"`
	process, err := os.StartProcess("/bin/sh", []string{"sh", "-c", script}, &os.ProcAttr{
		Env:   shell,
		Files: []*os.File{nil, writer, os.Stderr},
	})

	if closeErr := writer.Close(); closeErr != nil {
		t.Error(closeErr)
	}

	if err != nil {
		t.Fatal(err)
	}

	output, err := io.ReadAll(reader)
	if err != nil {
		t.Error(err)
	}

	if state, err := process.Wait(); err != nil || !state.Success() {
		t.Errorf("sh ended with %v, %v", state, err)
	}

	if got, want := string(output), "LANG=last\nLC_TEST \nUSER=\n"; got != want {
		t.Errorf("sh saw %q, want %q", got, want)
	}

	assertEntries(t, build(t, shell, config.Env{}), withOwn("LANG=last", "USER="))
}

func TestCommitIsOnlyGivenWhenAskedFor(t *testing.T) {
	t.Parallel()

	environment, err := New([]string{"WOMM_COMMIT=shell", "USER=dev"}, config.Env{}, nil, testRun())
	if err != nil {
		t.Fatal(err)
	}

	for _, commit := range []string{testCommit, strings.Repeat("a", 64)} {
		with, err := environment.VariablesWithCommit(commit)
		if err != nil {
			t.Fatal(err)
		}

		assertEntries(t, with, withOwn("USER=dev", "WOMM_COMMIT="+commit))
		assertEntries(t, environment.Variables(), withOwn("USER=dev"))
	}

	for _, commit := range []string{"", "HEAD", testCommit[:39], testCommit + "0", testCommit + "\n", strings.ToUpper(testCommit)} {
		got, err := environment.VariablesWithCommit(commit)
		assertRefused(t, err, "is not the full hash of a commit")

		if got != nil {
			t.Errorf("%q: got %q with the error", commit, got)
		}
	}
}

func TestPorts(t *testing.T) {
	t.Parallel()

	run := testRun()
	run.Ports = map[string]int{"app": 1, "db_2": 65535, "github_token": 3000}

	environment, err := New(nil, config.Env{}, []string{"db_2", "github_token", "app"}, run)
	if err != nil {
		t.Fatal(err)
	}

	assertEntries(t, environment.Variables(), withOwn("WOMM_PORT_APP=1", "WOMM_PORT_DB_2=65535", "WOMM_PORT_GITHUB_TOKEN=3000"))
}

func TestRootIsPassedAsGiven(t *testing.T) {
	t.Parallel()

	const root = "/cache//womm/./other/../copy/"

	environment, err := New(nil, config.Env{}, nil, Run{ID: testID, Root: root})
	if err != nil {
		t.Fatal(err)
	}

	assertEntries(t, environment.Variables(), []string{"WOMM=1", "WOMM_ROOT=" + root, "WOMM_RUN_ID=" + testID})
}

// The fingerprint will rely on this split. A tracked variable among the
// untracked ones would let a pass be reused after its value changed.
func TestConfigGroupsAreKeptApart(t *testing.T) {
	t.Parallel()

	shell := []string{"TRACKED=1", "TRACKED_EMPTY=", "UNTRACKED=2", "UNTRACKED_EMPTY=", "CI=shell", "HOME=/h"}

	environment, err := New(shell, config.Env{
		Set:              map[string]string{"CI": "true", "NOTHING": ""},
		Inherit:          []string{"TRACKED", "TRACKED_EMPTY", "TRACKED_MISSING"},
		InheritUntracked: []string{"UNTRACKED", "UNTRACKED_EMPTY", "UNTRACKED_MISSING"},
	}, nil, testRun())
	if err != nil {
		t.Fatal(err)
	}

	if want := map[string]string{"CI": "true", "NOTHING": ""}; !maps.Equal(environment.set, want) {
		t.Errorf("set is %q, want %q", environment.set, want)
	}

	if want := []inherited{{"TRACKED", "1", true}, {"TRACKED_EMPTY", "", true}, {"TRACKED_MISSING", "", false}}; !slices.Equal(environment.tracked, want) {
		t.Errorf("tracked is %+v, want %+v", environment.tracked, want)
	}

	if want := []inherited{{"UNTRACKED", "2", true}, {"UNTRACKED_EMPTY", "", true}, {"UNTRACKED_MISSING", "", false}}; !slices.Equal(environment.untracked, want) {
		t.Errorf("untracked is %+v, want %+v", environment.untracked, want)
	}
}

// What a fingerprint covers must be what the commands got, so each value is compared
// with their list, and what is left of that list with what does not count.
func TestCounted(t *testing.T) {
	t.Parallel()

	shell := []string{"B=old", "B=new=1", "A=", "UNTRACKED=2", "CI=shell", "PATH=/bin", "LC_ALL=C", "OTHER=3", "b=lower"}

	environment, err := New(shell, config.Env{
		Set:              map[string]string{"NOTHING": "", "CI": "true"},
		Inherit:          []string{"MISSING", "b", "B", "A"},
		InheritUntracked: []string{"UNTRACKED", "UNTRACKED_MISSING"},
	}, []string{"web"}, Run{ID: testID, Root: testRoot, Ports: map[string]int{"web": 4000}})
	if err != nil {
		t.Fatal(err)
	}

	set, inherited := environment.Counted()

	if want := []Variable{{"CI", "true", true}, {"NOTHING", "", true}}; !slices.Equal(set, want) {
		t.Errorf("set is %+v, want %+v", set, want)
	}

	if want := []Variable{{"A", "", true}, {"B", "new=1", true}, {"MISSING", "", false}, {"b", "lower", true}}; !slices.Equal(inherited, want) {
		t.Errorf("inherited is %+v, want %+v", inherited, want)
	}

	left := environment.Variables()

	for _, variable := range slices.Concat(set, inherited) {
		before := len(left)
		left = slices.DeleteFunc(left, func(entry string) bool { return strings.HasPrefix(entry, variable.Name+"=") })

		if got := slices.Contains(environment.Variables(), variable.Name+"="+variable.Value); got != variable.IsSet || (len(left) < before) != variable.IsSet {
			t.Errorf("%+v is not what the commands get", variable)
		}
	}

	assertEntries(t, left, withOwn("LC_ALL=C", "PATH=/bin", "UNTRACKED=2", "WOMM_PORT_WEB=4000"))

	// A list that the caller changes is its own.
	set[0].Value = "changed"

	if again, _ := environment.Counted(); again[0].Value != "true" {
		t.Errorf("set is %+v after the caller changed its list", again)
	}
}

func TestInherited(t *testing.T) {
	t.Parallel()

	shell := []string{"B=old", "B=new=1", "A=", "UNTRACKED=2", "PATH=/bin", "OTHER=3", "SET=shell"}

	environment, err := New(shell, config.Env{
		Set:              map[string]string{"SET": "config"},
		Inherit:          []string{"MISSING", "B", "A"},
		InheritUntracked: []string{"UNTRACKED", "UNTRACKED_MISSING"},
	}, nil, Run{ID: testID, Root: testRoot})
	if err != nil {
		t.Fatal(err)
	}

	if got, want := environment.Inherited(), []Variable{{"B", "new=1", true}, {"A", "", true}, {"UNTRACKED", "2", true}}; !slices.Equal(got, want) {
		t.Errorf("Inherited() = %+v, want %+v", got, want)
	}
}

func TestReservedAndInvalidNamesAreRefused(t *testing.T) {
	t.Parallel()

	for problem, names := range map[string][]string{
		"never passes a GitHub token":  {"GH_TOKEN", "GITHUB_TOKEN", "WOMM_GITHUB_TOKEN"},
		"only womm may set":            {"WOMM", "WOMM_ROOT", "WOMM_COMMIT", "WOMM_NEW"},
		"always passes from the shell": {"PATH", "HOME", "USER", "SHELL", "TERM", "TMPDIR", "LANG", "LC_ALL", "LC_"},
		"which can make a check test something other than the clean copy, or not run at all": {
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_CONFIG", "GIT_DEFAULT_OBJECT_STORAGE_FORMAT",
			"GIT_DEFAULT_REF_FORMAT", "GIT_DEFAULT_REF_STORAGE_FORMAT", "GIT_DIR", "GIT_GRAFT_FILE",
			"GIT_IMPLICIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_NAMESPACE", "GIT_OBJECT_DIRECTORY", "GIT_OBJECT_STORAGE_FORMAT",
			"GIT_PREFIX", "GIT_REFERENCE_BACKEND", "GIT_REF_STORAGE_FORMAT", "GIT_REPLACE_REF_BASE", "GIT_SHALLOW_FILE",
			"GIT_WORK_TREE", "BASHOPTS", "BASH_COMPAT", "BASH_ENV", "CDPATH", "OLDPWD", "SHELLOPTS", "TMOUT", "ZDOTDIR",
		},
		// Joined to a value, the last of these would set GH_TOKEN.
		"is not a valid variable name": {"", "1A", "A-B", "A\n", "GH_TOKEN=x"},
	} {
		for _, name := range names {
			for _, env := range []config.Env{
				{Set: map[string]string{name: "secret"}},
				{Inherit: []string{"FINE", name}},
				{InheritUntracked: []string{"FINE", name}},
			} {
				environment, err := New([]string{name + "=secret"}, env, nil, testRun())
				assertRefused(t, err, problem)

				if environment != nil {
					t.Errorf("%+v: got an environment with the error", env)
				}

				if err != nil && strings.Contains(err.Error(), "secret") {
					t.Errorf("%+v: the error shows the value: %v", env, err)
				}
			}
		}
	}
}

func TestErrorDoesNotShowWhatFollowsAnEqualsSign(t *testing.T) {
	t.Parallel()

	_, err := New(nil, config.Env{Set: map[string]string{"API_KEY=hunter2=secret": "x"}}, nil, testRun())
	assertRefused(t, err, `"API_KEY" in env, shown only up to its first "=", is not a valid variable name`)
}

// The config package keeps its own copy of the rules. If they drifted apart, a
// config that womm accepts would stop the run with a fault. Trying every name
// written in either package means that one added to only one of them fails here,
// within the limits that namesInSource describes.
func TestConfigRefusesTheSameNames(t *testing.T) {
	t.Parallel()

	names := slices.Concat(namesInSource(t, "."), namesInSource(t, "../config"), withEachCharacter("A", "B"), []string{
		"LC_ALL", "LC_", "WOMM", "WOMM_X", "É", "AÉ", "GIT_AUTHOR_NAME", "LC", "LCX", "lc_all", "path", "gh_token",
		"WOMMX", "CI", "COLORTERM", "DISPLAY", "EDITOR", "LANGUAGE", "LOGNAME", "OLDPWD", "PWD", "SHLVL",
		"SSH_AUTH_SOCK", "TEMP", "TMP", "TZ", "XDG_CACHE_HOME",
	})

	for _, name := range names {
		one := []string{name}
		assertConfigAgrees(t, one, nil, nil, nil)
		assertConfigAgrees(t, nil, one, nil, nil)
		assertConfigAgrees(t, nil, nil, one, nil)
	}

	one, two := []string{"A"}, []string{"A", "A"}
	assertConfigAgrees(t, one, []string{"B"}, []string{"C"}, nil)
	assertConfigAgrees(t, one, one, nil, nil)
	assertConfigAgrees(t, one, nil, one, nil)
	assertConfigAgrees(t, nil, one, one, nil)
	assertConfigAgrees(t, nil, two, nil, nil)
	assertConfigAgrees(t, nil, nil, two, nil)
}

// namesInSource returns every word that could be the name of a variable in the
// strings of a package's code, tests left out. It finds a name in a list, in a
// longer text and in a pattern that spells it out. It does not see one that is
// put together from parts, such as "GIT_" + "DIR", or one that only a pattern
// such as "GIT_.*" matches.
func namesInSource(t *testing.T, dir string) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}

	words := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

	var names []string

	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}

		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}

		ast.Inspect(file, func(node ast.Node) bool {
			if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				if text, err := strconv.Unquote(literal.Value); err != nil {
					t.Error(err)
				} else {
					names = append(names, words.FindAllString(text, -1)...)
				}
			}

			return true
		})
	}

	for _, name := range slices.Concat(minimalVariables, tokenVariables, harmfulVariables) {
		if !slices.Contains(names, name) {
			t.Errorf("%s is not in the code in %s, so this search is broken or the name is missing there", name, dir)
		}
	}

	return names
}

func TestConfigRefusesTheSamePorts(t *testing.T) {
	t.Parallel()

	for _, name := range append(withEachCharacter("a", "b"), "app", "a_", "_a", "1a", "A", "aé") {
		assertConfigAgrees(t, nil, nil, nil, []string{name})
	}

	assertConfigAgrees(t, nil, nil, nil, []string{"app", "db"})
	assertConfigAgrees(t, nil, nil, nil, []string{"app", "app"})
}

// withEachCharacter returns names that hold each printable ASCII character at
// the start, in the middle and at the end.
func withEachCharacter(first, last string) []string {
	var names []string
	for char := ' '; char <= '~'; char++ {
		names = append(names, string(char)+last, first+string(char)+last, first+string(char))
	}

	return names
}

func assertConfigAgrees(t *testing.T, set, inherit, untracked, ports []string) {
	t.Helper()

	// JSON is also YAML. An empty list is left out.
	file, err := json.Marshal(map[string]any{
		"version": 1,
		"checks":  []any{map[string]string{"name": "a", "run": "b"}},
		"env": struct {
			Set              map[string]string `json:"set,omitempty"`
			Inherit          []string          `json:"inherit,omitempty"`
			InheritUntracked []string          `json:"inherit_untracked,omitempty"`
		}{asSet(set), inherit, untracked},
		"ports": append([]string{}, ports...),
	})
	if err != nil {
		t.Fatal(err)
	}

	run := testRun()
	run.Ports = map[string]int{}

	for i, port := range ports {
		run.Ports[port] = i + 1
	}

	_, configErr := config.Parse(file, "v1.0.0")

	_, ownErr := New(nil, config.Env{Set: asSet(set), Inherit: inherit, InheritUntracked: untracked}, ports, run)
	if (configErr == nil) != (ownErr == nil) {
		t.Errorf("%s: config says %v, runenv says %v", file, configErr, ownErr)
	}
}

func asSet(names []string) map[string]string {
	values := map[string]string{}
	for _, name := range names {
		values[name] = "x"
	}

	return values
}

func TestRepeatedNamesAreRefused(t *testing.T) {
	t.Parallel()

	set := map[string]string{"A": "1"}
	list := []string{"A"}

	for _, env := range []config.Env{
		{Set: set, Inherit: list},
		{Set: set, InheritUntracked: list},
		{Inherit: list, InheritUntracked: list},
		{Inherit: []string{"A", "A"}},
		{InheritUntracked: []string{"A", "A"}},
	} {
		_, err := New(nil, env, nil, testRun())
		assertRefused(t, err, "env names A more than once")
	}
}

func TestRunFactsAreRefused(t *testing.T) {
	t.Parallel()

	for problem, change := range map[string]func(run *Run) []string{
		`"" is not a run id`:               func(run *Run) []string { run.ID = ""; return nil },
		`"rabcdefgh234" is not a run id`:   func(run *Run) []string { run.ID = testID[:12]; return nil },
		`"Rabcdefgh2345" is not a run id`:  func(run *Run) []string { run.ID = "Rabcdefgh2345"; return nil },
		`path "" is not absolute`:          func(run *Run) []string { run.Root = ""; return nil },
		`path "copy" is not absolute`:      func(run *Run) []string { run.Root = "copy"; return nil },
		"no number was reserved":           func(*Run) []string { return []string{"app"} },
		`port "db", which is not in the`:   func(run *Run) []string { run.Ports = map[string]int{"app": 1, "db": 2}; return []string{"app"} },
		"number 0, which is not between":   func(run *Run) []string { run.Ports = map[string]int{"app": 0}; return []string{"app"} },
		"the number 65536, which is not":   func(run *Run) []string { run.Ports = map[string]int{"app": 65536}; return []string{"app"} },
		"app and db have the same number":  func(run *Run) []string { run.Ports = map[string]int{"app": 1, "db": 1}; return []string{"app", "db"} },
		"port app is listed more than":     func(run *Run) []string { run.Ports = map[string]int{"app": 1}; return []string{"app", "app"} },
		`"App" is not a valid port name`:   func(run *Run) []string { run.Ports = map[string]int{"App": 1}; return []string{"App"} },
		`"a=b" is not a valid port name`:   func(run *Run) []string { run.Ports = map[string]int{"a=b": 1}; return []string{"a=b"} },
		`"my-db" is not a valid port name`: func(run *Run) []string { run.Ports = map[string]int{"my-db": 1}; return []string{"my-db"} },
	} {
		run := testRun()
		ports := change(&run)

		_, err := New(nil, config.Env{}, ports, run)
		assertRefused(t, err, problem)
	}
}

func assertRefused(t *testing.T, err error, problem string) {
	t.Helper()

	refused, ok := errors.AsType[*InputError](err)
	if !ok {
		t.Errorf("got the error %v, want an InputError with %q", err, problem)

		return
	}

	if !strings.Contains(refused.Problem, problem) || !strings.Contains(refused.Error(), refused.Problem) ||
		!strings.Contains(refused.Error(), "please report it") {
		t.Errorf("got the error %q, want one with %q and what to do", refused, problem)
	}
}

func TestResultIsSortedByNameWhateverTheOrder(t *testing.T) {
	t.Parallel()

	shell := []string{"USER=dev", "A=1", "A1=2", "A_B=3", "LC_ALL=C", "HOME=/h"}
	env := config.Env{
		Set:              map[string]string{"Z": "z", "B": "b", "M": "m"},
		Inherit:          []string{"A_B", "A"},
		InheritUntracked: []string{"MISSING", "A1"},
	}
	ports := []string{"x", "app"}
	run := testRun()
	run.Ports = map[string]int{"app": 1, "x": 2}

	// Sorting whole entries would put A1=2 before A=1.
	want := []string{
		"A=1", "A1=2", "A_B=3", "B=b", "HOME=/h", "LC_ALL=C", "M=m", "USER=dev",
		"WOMM=1", "WOMM_PORT_APP=1", "WOMM_PORT_X=2", "WOMM_ROOT=" + testRoot, "WOMM_RUN_ID=" + testID, "Z=z",
	}

	for range 20 {
		for _, names := range [][]string{shell, env.Inherit, env.InheritUntracked, ports} {
			slices.Reverse(names)

			environment, err := New(shell, env, ports, run)
			if err != nil {
				t.Fatal(err)
			}

			assertEntries(t, environment.Variables(), want)
		}
	}
}

func TestInputsAndResultsAreIndependent(t *testing.T) {
	t.Parallel()

	shell := []string{"KEPT=1", "USER=dev", "USER=dev2", "BAD"}
	env := config.Env{Set: map[string]string{"CI": "true"}, Inherit: []string{"KEPT"}, InheritUntracked: []string{"OTHER"}}
	ports := []string{"db", "app"}
	run := testRun()
	run.Ports = map[string]int{"app": 1, "db": 2}

	shellBefore, portsBefore, numbersBefore := slices.Clone(shell), slices.Clone(ports), maps.Clone(run.Ports)
	envBefore := config.Env{Set: maps.Clone(env.Set), Inherit: slices.Clone(env.Inherit), InheritUntracked: slices.Clone(env.InheritUntracked)}

	environment, err := New(shell, env, ports, run)
	if err != nil {
		t.Fatal(err)
	}

	first := environment.Variables()
	want := slices.Clone(first)

	if _, err := environment.VariablesWithCommit(testCommit); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(shell, shellBefore) || !reflect.DeepEqual(env, envBefore) || !slices.Equal(ports, portsBefore) || !maps.Equal(run.Ports, numbersBefore) {
		t.Error("an argument was changed")
	}

	shell[0], env.Set["CI"], env.Set["NEW"], env.Inherit[0], run.Ports["app"], first[0] = "KEPT=9", "false", "x", "USER", 9, "CHANGED=1"

	assertEntries(t, environment.Variables(), want)
}
