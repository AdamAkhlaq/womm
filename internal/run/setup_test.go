package run

import (
	"crypto/sha256"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/copyfiles"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/pattern"
	"github.com/AdamAkhlaq/womm/internal/runenv"
)

// tree has one path of each kind that git knows.
func tree() []git.TreeEntry {
	id := func(digit string) string { return strings.Repeat(digit, 40) }

	return []git.TreeEntry{
		{Mode: "100644", Type: git.TypeBlob, Hash: id("1"), Path: "a.lock"},
		{Mode: "100755", Type: git.TypeBlob, Hash: id("2"), Path: "bin/install"},
		{Mode: "160000", Type: git.TypeCommit, Hash: id("3"), Path: "library"},
		{Mode: "120000", Type: git.TypeBlob, Hash: id("4"), Path: "link.lock"},
		{Mode: "100644", Type: git.TypeBlob, Hash: id("5"), Path: "womm.yml"},
	}
}

func TestSetupFiles(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		files []string
		// want has the places in tree. Without any there is an error with the text.
		want []int
		err  string
	}{
		"each kind":          {files: []string{"*.lock", "bin", "library"}, want: []int{0, 1, 2, 3}},
		"with an exclusion":  {files: []string{"*.lock", "!link.lock"}, want: []int{0}},
		"all but womm.yml":   {files: []string{"**"}, want: []int{0, 1, 2, 3}},
		"womm.yml by name":   {files: []string{"womm.yml"}, want: []int{4}},
		"one entry too many": {files: []string{"*.lock", "yarn.lcok"}, err: `"yarn.lcok"`},
		"nothing is left":    {files: []string{"*.lock", "!*.lock"}, err: "`setup.files`"},
		"no entry":           {err: "`setup.files`"},
		"only like womm.yml": {files: []string{"womm.*"}, err: "womm.yml"},
		"other capitals":     {files: []string{"A.lock"}, err: `"A.lock"`},
		"a fault in womm":    {files: []string{"a//["}, err: "fault in womm"},
	} {
		s := &Subject{Config: &config.Config{Setup: &config.Setup{Files: test.files}}, Decision: &base.Decision{}}

		var want fingerprint.Files
		for _, place := range test.want {
			entry := tree()[place]
			want = append(want, fingerprint.File{Path: entry.Path, Mode: entry.Mode, Hash: entry.Hash})
		}

		got, err := s.setupFiles(tree())
		if err != nil {
			err = s.refusedFiles([]error{nil, err})
		}

		if !slices.Equal(got, want) || (err == nil) != (test.err == "") {
			t.Errorf("%s: setupFiles = %v, %v, want %v", name, got, err, want)
		}

		if err == nil {
			continue
		}

		code := ExitUsage
		if test.err == "fault in womm" {
			code = ExitCouldNotRun
		}

		_, refused := errors.AsType[*pattern.SelectError](err)
		if !strings.Contains(err.Error(), test.err) || ExitCode(err) != code || refused != (code == ExitUsage) {
			t.Errorf("%s: %v, with the exit code %d, want %q and %d", name, err, ExitCode(err), test.err, code)
		}
	}
}

// sources are what setupInput gets, as they are before anything is put together.
type sources struct {
	config   *config.Config
	tree     []git.TreeEntry
	versions []engine.Result
	shell    []string
	run      runenv.Run
	copied   []copyfiles.File
	// written has git's hash of each file in the clean copy, by its path.
	written map[string]string
	// kinds says what each file is there.
	kinds map[string]string
}

func someSources() *sources {
	return &sources{
		config: &config.Config{
			Versions: []string{"node --version", "npm --version"},
			Setup:    &config.Setup{Run: "npm ci", Files: []string{"*.lock"}, Cache: []string{"node_modules"}},
			Env:      config.Env{Set: map[string]string{"CI": "1"}, Inherit: []string{"REGION", "MIRROR"}, InheritUntracked: []string{"SEEN"}},
			Checks:   []config.Check{{Name: "unit", Run: "npm test"}},
			Copy:     []string{".env"},
		},
		tree:     tree(),
		versions: []engine.Result{{Output: strings.Repeat("a", 64)}, {Output: strings.Repeat("b", 64)}},
		shell:    []string{"REGION=eu", "SEEN=1", "PATH=/bin", "OTHER=1"},
		run:      runenv.Run{ID: "rabcdefgh2345", Root: "/copy"},
		copied:   []copyfiles.File{{Path: ".env", Content: []byte("A=1")}},
		written:  map[string]string{"a.lock": strings.Repeat("1", 40), "link.lock": strings.Repeat("4", 40)},
		kinds:    map[string]string{"a.lock": "file", "b.lock": "executable", "link.lock": "link"},
	}
}

func (s *sources) input() (*fingerprint.SetupInput, error) {
	subject := &Subject{Config: s.config, Decision: &base.Decision{}}

	files, err := subject.setupFiles(s.tree)
	if err != nil {
		return nil, err
	}

	files, err = withContent(files, func(path string) (string, string, bool) {
		hash, known := s.written[path]

		return s.kinds[path], hash, known
	})
	if err != nil {
		return nil, err
	}

	env, err := runenv.New(s.shell, s.config.Env, nil, s.run)
	if err != nil {
		return nil, err
	}

	return setupInput(s.config, files, s.versions, env, hashed(s.copied))
}

func (s *sources) setup(t *testing.T) *fingerprint.Setup {
	t.Helper()

	input, err := s.input()
	if err != nil {
		t.Fatal(err)
	}

	setup, err := fingerprint.OfSetup(input)
	if err != nil {
		t.Fatal(err)
	}

	return &setup
}

// Each source is changed alone. The part that it belongs to changes, and no other.
func TestSetupInput(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(*sources)
		// want is the part that changes, or empty for none.
		want string
	}{
		"nothing":                    {change: func(*sources) {}},
		"setup.run":                  {func(s *sources) { s.config.Setup.Run += " " }, "definition"},
		"setup.files, as text":       {func(s *sources) { s.config.Setup.Files = []string{"*.lock", "a.lock"} }, "definition"},
		"setup.cache":                {func(s *sources) { s.config.Setup.Cache = append(s.config.Setup.Cache, "dist") }, "definition"},
		"the content of a file":      {func(s *sources) { s.tree[0].Hash = strings.Repeat("9", 40) }, "files"},
		"other line endings":         {func(s *sources) { s.written["a.lock"] = strings.Repeat("9", 40) }, "files"},
		"a file for a link":          {func(s *sources) { s.kinds["link.lock"] = "file" }, "files"},
		"the mode of a file":         {func(s *sources) { s.tree[0].Mode = "100755" }, "files"},
		"another file":               {func(s *sources) { s.tree[1].Path, s.written["b.lock"] = "b.lock", strings.Repeat("2", 40) }, "files"},
		"an output":                  {func(s *sources) { s.versions[1].Output = strings.Repeat("c", 64) }, "versions"},
		"a versions command":         {func(s *sources) { s.config.Versions[0] = "node -v" }, "versions"},
		"env.set":                    {func(s *sources) { s.config.Env.Set["CI"] = "" }, "environment"},
		"a variable, changed":        {func(s *sources) { s.shell[0] = "REGION=us" }, "environment"},
		"a variable, emptied":        {func(s *sources) { s.shell[0] = "REGION=" }, "environment"},
		"a variable, unset":          {func(s *sources) { s.shell[0] = "X=" }, "environment"},
		"a variable, set to nothing": {func(s *sources) { s.shell = append(s.shell, "MIRROR=") }, "environment"},
		"the content of a copy file": {func(s *sources) { s.copied[0].Content = nil }, "copied"},
		"the path of a copy file":    {func(s *sources) { s.copied[0].Path = ".envrc" }, "copied"},
		"a copy file that can run":   {func(s *sources) { s.copied[0].Executable = true }, "copied"},

		"an untracked variable":   {change: func(s *sources) { s.shell[1] = "SEEN=2" }},
		"a variable nobody named": {change: func(s *sources) { s.shell[3] = "OTHER=2" }},
		"PATH":                    {change: func(s *sources) { s.shell[2] = "PATH=/usr/bin" }},
		"the order of inherit":    {change: func(s *sources) { slices.Reverse(s.config.Env.Inherit) }},
		"a file not listed":       {change: func(s *sources) { s.tree[1].Hash = strings.Repeat("9", 40) }},
		"womm.yml":                {change: func(s *sources) { s.tree[4].Hash = strings.Repeat("9", 40) }},
		"the timeout":             {change: func(s *sources) { s.config.Setup.Timeout = 1 }},
		"a check":                 {change: func(s *sources) { s.config.Checks[0].Advisory = true }},
		"the run":                 {change: func(s *sources) { s.run = runenv.Run{ID: "rzzzzzzzzzzzz", Root: "/other"} }},
		"how long an output took": {change: func(s *sources) { s.versions[0].Duration = 1 }},
	} {
		changed := someSources()
		test.change(changed)

		before, after := parts(someSources().setup(t)), parts(changed.setup(t))
		for part := range before {
			if differs := before[part] != after[part]; differs != (part == test.want || part == "fingerprint" && test.want != "") {
				t.Errorf("%s: %s changed: %t", name, part, differs)
			}
		}
	}
}

func parts(setup *fingerprint.Setup) map[string]fingerprint.Fingerprint {
	return map[string]fingerprint.Fingerprint{
		"fingerprint": setup.Fingerprint, "definition": setup.Definition, "files": setup.Files, "versions": setup.Versions,
		"machine": setup.Machine, "environment": setup.Environment, "copied": setup.Copied,
	}
}

func TestSetupInputOfThisMachine(t *testing.T) {
	t.Parallel()

	sources := someSources()

	input, err := sources.input()
	if want := (fingerprint.Machine{OS: runtime.GOOS, Arch: runtime.GOARCH}); err != nil || input.Machine != want {
		t.Errorf("setupInput = %+v, %v, want %+v", input, err, want)
	}

	// Each command has its own output, and none has that of another.
	want := fingerprint.Versions{{Command: "node --version", Output: sources.versions[0].Output}, {Command: "npm --version", Output: sources.versions[1].Output}}
	if !slices.Equal(input.Versions, want) {
		t.Errorf("the versions are %v, want %v", input.Versions, want)
	}

	missing := someSources()
	missing.versions = missing.versions[1:]

	if _, err := missing.input(); err == nil || ExitCode(err) != ExitCouldNotRun {
		t.Errorf("without one output: %v, want an error", err)
	}

	missing.versions = nil

	if _, err := missing.input(); err == nil {
		t.Error("without any output there is an input")
	}
}

func TestWithContent(t *testing.T) {
	t.Parallel()

	files := fingerprint.Files{{Path: "a", Mode: "100644", Hash: "1"}, {Path: "module", Mode: "160000", Hash: "2"}}
	before := slices.Clone(files)

	got, err := withContent(files, func(path string) (string, string, bool) {
		return map[string]string{"a": "link"}[path], map[string]string{"a": "3"}[path], true
	})
	if want := (fingerprint.Files{{Path: "a", Mode: "100644", Hash: "1", Kind: "link", Written: "3"}, before[1]}); err != nil || !slices.Equal(got, want) {
		t.Errorf("withContent = %v, %v, want %v", got, err, want)
	}

	if !slices.Equal(files, before) {
		t.Errorf("the files of the caller became %v", files)
	}

	got, err = withContent(files, func(path string) (string, string, bool) { return "", "", path == "a" })
	if got != nil || err == nil || ExitCode(err) != ExitCouldNotRun || !strings.Contains(err.Error(), `"module"`) || !strings.Contains(err.Error(), "please report it") {
		t.Errorf("withContent = %v, %v, want an error that names the module", got, err)
	}
}

func TestHashed(t *testing.T) {
	t.Parallel()

	got := hashed([]copyfiles.File{{Path: "a", Content: []byte("one")}, {Path: "b"}})
	if len(got) != 2 || got[0].Path != "a" || got[0].sum != sha256.Sum256([]byte("one")) || got[1].Path != "b" || got[1].sum != sha256.Sum256(nil) {
		t.Errorf("hashed = %v", got)
	}
}
