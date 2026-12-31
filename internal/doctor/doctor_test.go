package doctor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/githubtest"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/storage"
	"github.com/AdamAkhlaq/womm/internal/survivors"
)

const good = "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}]\n"

// names has all that needs no network. After it womm looks at online.
var names = []string{"git", "project", "storage", "leftovers", "commit", "womm.yml", "base", "files", "repository"}

// patient is a project with nothing wrong, to begin with.
type patient struct {
	*Options

	repo   *gittest.Repo
	cache  string
	server *githubtest.Server
}

func newPatient(t *testing.T) *patient {
	t.Helper()

	p := &patient{repo: gittest.New(t), cache: gittest.TempDir(t), server: newServer(t)}
	p.repo.Git("remote", "add", "origin", "git@github.com:octo/app.git")
	p.commit(good)
	p.Options = &Options{
		Dir: p.repo.Dir(), Environ: p.server.Alone(t, p.repo.Environ(), ""), Version: "v1.2.3",
		CacheDir: func() (string, error) { return p.cache, nil },
		limit:    noTime,
	}

	return p
}

func (p *patient) commit(config string) {
	p.repo.Write("womm.yml", config)
	p.repo.Commit("change")
}

func (p *patient) storage(t *testing.T) *storage.Storage {
	t.Helper()

	program, err := git.Find(t.Context(), p.Environ)
	must(t, err)
	project, err := program.Discover(t.Context(), p.Dir)
	must(t, err)
	store, err := storage.Open(p.cache, project)
	must(t, err)

	return store
}

func must(t *testing.T, errs ...error) {
	t.Helper()

	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func (p *patient) look(t *testing.T) map[string]Finding {
	t.Helper()

	found := map[string]Finding{}
	order := []string{}

	must(t, Look(t.Context(), p.Options, func(finding Finding) {
		found[finding.Name] = finding
		order = append(order, finding.Name)
	}))

	if want := slices.Concat(names, online); !slices.Equal(order, want) {
		t.Errorf("womm looked at %q, want %q", order, want)
	}

	return found
}

// assert checks one finding, that those which need it were skipped because of it, and that
// all others are fine. It leaves out online.
func assert(t *testing.T, found map[string]Finding, name string, kind Kind, skipped string, texts ...string) {
	t.Helper()

	for _, each := range names {
		got := found[each]

		switch {
		case each == name:
			if got.Kind != kind {
				t.Errorf("%s: kind %d (%q), want %d", each, got.Kind, got.Text, kind)
			}

			if strings.HasPrefix(got.Text, "could not look: ") != (kind == Unknown) {
				t.Errorf("%s of kind %d: %q", each, kind, got.Text)
			}

			for _, text := range texts {
				if !strings.Contains(got.Text, text) {
					t.Errorf("%s: %q has no %q", each, got.Text, text)
				}
			}
		case slices.Contains(strings.Fields(skipped), each):
			if got.Kind != Skipped || got.Text != "not checked: see "+name+" above" {
				t.Errorf("%s: %+v, want that it was skipped because of %s", each, got, name)
			}
		case got.Kind != Fine:
			t.Errorf("%s: %+v, want that it is fine", each, got)
		}
	}
}

func TestHealthy(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	commit := p.repo.Git("rev-parse", "HEAD")[:7]

	gittest.AssertUnchanged(t, p.repo.Dir(), func() {
		found := p.look(t)
		assert(t, found, "", Fine, "")

		for name, want := range map[string]string{
			"project": p.repo.Dir(), "storage": filepath.Join(p.cache, "womm") + ". womm looked at the folders that every run needs there, but not at what earlier runs left in them. It did not check that it may write in those for passes, ports and snapshots, which only some runs need", "leftovers": "nothing was found that a killed run left",
			"commit": "main @ " + commit, "womm.yml": "valid at HEAD, with 1 check", "base": `"main", from womm.yml, which is the current branch`,
			"files": "no submodules and no Git LFS files at HEAD", "repository": "octo/app, from origin",
		} {
			if found[name].Text != want {
				t.Errorf("%s: %q, want %q", name, found[name].Text, want)
			}
		}

		if !strings.HasPrefix(found["git"].Text, "2.") {
			t.Errorf("git: %q", found["git"].Text)
		}
	})
}

func TestGit(t *testing.T) {
	t.Parallel()

	const rest = "project storage leftovers commit womm.yml base files repository"

	for name, test := range map[string]struct {
		script, want string
		kind         Kind
	}{
		"none":       {"", "Install git", Problem},
		"too old":    {"echo git version 2.37.9", "2.37.9 is too old", Problem},
		"unreadable": {"echo git version x", "could not read a version", Unknown},
		"failing":    {"exit 3", "exit code 3", Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newPatient(t)
			folder := gittest.TempDir(t)

			if test.script != "" {
				writeProgram(t, filepath.Join(folder, "git"), test.script)
			}

			p.Environ = append(p.Environ, "PATH="+folder)
			assert(t, p.look(t), "git", test.kind, rest, test.want)
		})
	}
}

// writeProgram lets another process write the program. If this one did, a program that
// another test starts meanwhile could still have it open, and Linux would not run it.
func writeProgram(t *testing.T, path, script string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `cat > "$1" && chmod 700 "$1"`, "sh", path) //nolint:gosec // The test chose the path.
	cmd.Stdin = strings.NewReader("#!/bin/sh\n" + script + "\n")
	must(t, cmd.Run())
}

// failGitFor puts a git in front of the real one that fails for some arguments.
func (p *patient) failGitFor(t *testing.T, pattern string) {
	t.Helper()

	program, err := exec.LookPath("git")
	must(t, err)

	folder := gittest.TempDir(t)
	writeProgram(t, filepath.Join(folder, "git"), `case "$*" in `+pattern+`) exit 9 ;; esac; exec '`+program+`' "$@"`)

	p.Environ = append(p.Environ, "PATH="+folder)
}

func TestProject(t *testing.T) {
	t.Parallel()

	const rest = "storage leftovers commit womm.yml base files repository"

	p := newPatient(t)
	p.Dir = gittest.TempDir(t)
	assert(t, p.look(t), "project", Problem, rest, "not in a git repository")

	p.Dir = filepath.Join(p.repo.Dir(), ".git")
	assert(t, p.look(t), "project", Problem, rest, "git directory")

	p.Dir = gittest.New(t, "--bare").Dir()
	assert(t, p.look(t), "project", Problem, rest, "bare repository")

	p.Dir = p.repo.Dir()
	p.repo.Git("config", "core.worktree", gittest.TempDir(t))
	assert(t, p.look(t), "project", Problem, rest, "core.worktree")

	p.Dir = filepath.Join(p.repo.Dir(), "missing")
	assert(t, p.look(t), "project", Unknown, rest)
}

func TestStorage(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	must(t, os.WriteFile(filepath.Join(p.cache, "womm"), nil, 0o600))
	assert(t, p.look(t), "storage", Problem, "leftovers", "not a folder")

	p.CacheDir = func() (string, error) { return "", storage.ErrNoCacheDir }
	assert(t, p.look(t), "storage", Problem, "leftovers", "Set HOME")
}

// What a run needs in its storage is looked at too, and not only the folder of all of it.
func TestInsideStorage(t *testing.T) {
	t.Parallel()

	folder := func(path string, err error) (string, error) { return filepath.Dir(path), err }

	for name, test := range map[string]struct {
		place func(s *storage.Storage) (string, error)
		link  bool
		want  string
	}{
		"version":          {func(s *storage.Storage) (string, error) { return filepath.Join(s.Root(), "v1"), nil }, false, "not a directory"},
		"copies":           {func(s *storage.Storage) (string, error) { return folder(s.CopyPath()) }, false, "not a directory"},
		"linked copies":    {func(s *storage.Storage) (string, error) { return folder(s.CopyPath()) }, true, "link"},
		"snapshots":        {(*storage.Storage).SnapshotsPath, false, "not a real folder"},
		"linked snapshots": {(*storage.Storage).SnapshotsPath, true, "not a real folder"},
		"files of runs":    {func(s *storage.Storage) (string, error) { return folder(s.RunsPath()) }, false, "not a directory"},
		"those of here":    {(*storage.Storage).RunsPath, false, "not a directory"},
		"passes":           {(*storage.Storage).PassesDir, false, "not a directory"},
		"reserved ports":   {(*storage.Storage).PortsDir, false, "not a directory"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newPatient(t)
			path, err := test.place(p.storage(t))
			must(t, err, os.RemoveAll(path))

			if test.link {
				must(t, os.Symlink(gittest.TempDir(t), path))
			} else {
				must(t, os.WriteFile(path, nil, 0o600))
			}

			assert(t, p.look(t), "storage", Problem, "leftovers", path, test.want)
		})
	}
}

func TestStorageThatCannotBeChanged(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	store := p.storage(t)
	logs, logsErr := store.LogsDir()
	passes, passesErr := store.PassesDir()
	copies, copyErr := store.CopyPath()
	runs, runsErr := store.RunsPath()
	snapshots, snapshotsErr := store.SnapshotsPath()
	must(t, logsErr, passesErr, copyErr, runsErr, snapshotsErr)

	change := func(path string, mode os.FileMode) { must(t, os.Chmod(path, mode)) }

	change(logs, 0o500)
	t.Cleanup(func() { _ = os.Chmod(logs, 0o700) }) //nolint:gosec // It is a folder.

	if syscall.Access(logs, 2) == nil {
		t.Skip("this user may write everywhere")
	}

	assert(t, p.look(t), "storage", Problem, "leftovers", logs, "permission denied")
	change(logs, 0o700)

	// These hold what is only made if it is missing.
	for made, folder := range map[string]string{filepath.Dir(copies): "", runs: filepath.Dir(runs), snapshots: filepath.Dir(snapshots)} {
		if folder == "" {
			folder = made
		}

		change(folder, 0o500)
		assert(t, p.look(t), "storage", Problem, "leftovers", folder, "permission denied")
		change(folder, 0o700)
	}

	must(t, os.Mkdir(snapshots, 0o700), os.Mkdir(runs, 0o700))

	// Every run makes a file here.
	change(runs, 0o500)
	assert(t, p.look(t), "storage", Problem, "leftovers", runs, "permission denied")
	change(runs, 0o700)

	// Not every run changes something in these.
	for _, folder := range []string{passes, snapshots, filepath.Dir(snapshots), filepath.Dir(runs)} {
		change(folder, 0o500)
		assert(t, p.look(t), "", Fine, "")
		change(folder, 0o700)
	}
}

func TestLeftovers(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	store := p.storage(t)
	path, err := store.LockPath()
	must(t, err)
	runs, err := store.RunsPath()
	must(t, err)

	// As long as something has the file of a run open, that run left something.
	run, err := survivors.Begin(runs)
	must(t, err)
	assert(t, p.look(t), "leftovers", Problem, "", "something that it started is still running", runs, "lsof")

	// With a run that goes on, womm does not even look.
	held, err := lock.Acquire(path)
	must(t, err)

	found := p.look(t)
	assert(t, found, "leftovers", Note, "", "a run that is going on, so womm did not look")
	must(t, held.Release(), run.End())
	assert(t, p.look(t), "", Fine, "")

	must(t, os.Rename(runs, runs+"-away"), os.Symlink(runs+"-away", runs))
	assert(t, p.look(t), "leftovers", Unknown, "", "it is a link")

	// Whatever it found, the lock is given back.
	held, err = lock.Acquire(path)
	must(t, err, held.Release())

	must(t, os.Remove(path), os.Mkdir(path, 0o700))
	assert(t, p.look(t), "leftovers", Unknown, "", "There is a folder in its place")
}

func TestCommit(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	p.repo.Git("checkout", "--quiet", "--orphan", "empty")
	assert(t, p.look(t), "commit", Problem, "womm.yml base files repository", "no commits yet")

	p.repo.Git("checkout", "--quiet", "--force", "--detach", "main")

	found := p.look(t)
	assert(t, found, "", Fine, "")

	if got := found["commit"].Text + found["base"].Text; !strings.HasSuffix(found["commit"].Text, " (HEAD is detached)") || !strings.Contains(got, "none is needed") {
		t.Errorf("for a detached HEAD womm says %q", got)
	}
}

func TestConfig(t *testing.T) {
	t.Parallel()

	const (
		rest  = "base repository"
		asked = "version: 1\nrequires: \">=2.0.0\"\nbase: main\nchecks: [{name: unit, run: 'true'}, {name: lint, run: 'true'}]\n"
	)

	p := newPatient(t)
	p.commit("version: 1\nchecks: []\nodd: 1\n")
	assert(t, p.look(t), "womm.yml", Problem, rest, "odd", "3:1", "so commit any correction")

	p.commit(asked)
	assert(t, p.look(t), "womm.yml", Problem, rest, "2.0.0")

	p.Version = "(devel)"
	assert(t, p.look(t), "womm.yml", Note, "", "valid at HEAD, with 2 checks. This development build")

	p.commit(asked + "odd: 1\n")
	assert(t, p.look(t), "womm.yml", Problem, rest, "odd", "This development build")

	p.commit(strings.Repeat("#", longestRead+1))
	assert(t, p.look(t), "womm.yml", Problem, rest, "far too large")

	p.Version = "v1.2.3"
	p.commit(good + strings.Repeat("#", 2048))
	assert(t, p.look(t), "", Fine, "")

	// The version counts for the base too.
	p.commit(strings.Replace(asked, "2.0.0", "1.0.0", 1))
	assert(t, p.look(t), "", Fine, "")
	p.commit(strings.Replace(strings.Replace(asked, "2.0.0", "1.0.0", 1), "base: main\n", "", 1))
	assert(t, p.look(t), "base", Problem, "", `Set "base" in womm.yml`)

	must(t, os.Remove(filepath.Join(p.repo.Dir(), "womm.yml")), os.Symlink("other", filepath.Join(p.repo.Dir(), "womm.yml")))
	p.repo.Commit("link")
	assert(t, p.look(t), "womm.yml", Problem, rest, "not a regular file")

	p.repo.Git("rm", "--quiet", "womm.yml")
	p.repo.Write("other", "")
	p.repo.Commit("none")
	assert(t, p.look(t), "womm.yml", Problem, rest, "has no womm.yml. Write one")

	p.repo.Write("womm.yml", good)
	assert(t, p.look(t), "womm.yml", Problem, rest, "but your working files do. Commit it")

	p.repo.Git("checkout", "--quiet", "--detach")

	found := p.look(t)
	assert(t, found, "womm.yml", Problem, rest, "Commit it")

	if text := found["womm.yml"].Text; strings.Contains(text, "branch") {
		t.Errorf("HEAD is detached, and womm says %q", text)
	}
}

// branch goes on with a branch from here, which the project last fetched as main.
func (p *patient) branch() {
	p.repo.Git("update-ref", "refs/remotes/origin/main", "HEAD")
	p.repo.Git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	p.repo.Checkout("feature")
	p.repo.Write("other", "of the branch\n")
	p.repo.Commit("branch")
}

// changeBase changes what the project last fetched of main.
func (p *patient) changeBase(change func()) {
	p.repo.Git("checkout", "--quiet", "--detach", "refs/remotes/origin/main")
	change()
	p.repo.Commit("on the base")
	p.repo.Git("update-ref", "refs/remotes/origin/main", "HEAD")
	p.repo.Git("checkout", "--quiet", "feature")
}

func TestConfigOnlyOnTheBase(t *testing.T) {
	t.Parallel()

	const rest = "base repository"

	p := newPatient(t)
	p.repo.Git("rm", "--quiet", "womm.yml")
	p.repo.Write("other", "")
	p.repo.Commit("none")
	p.branch()
	assert(t, p.look(t), "womm.yml", Problem, rest, "has no womm.yml. Write one", `from the base "main" either, as far as this project has fetched it`, "`git fetch origin`", "update the branch from the base")

	p.changeBase(func() { p.repo.Write("womm.yml", good+"repo: octo/other\n") })

	found := p.look(t)
	assert(t, found, "womm.yml", Note, "", `not at HEAD, but the base "main", as last fetched, has one: valid, with 1 check`)

	if !strings.HasPrefix(found["repository"].Text, "octo/other") || !strings.Contains(found["base"].Text, `"main", from the default branch`) {
		t.Errorf("womm did not go by the file of the base: %+v", found)
	}

	// Nothing is merged on the base itself, even if it is behind.
	p.repo.Git("checkout", "--quiet", "main")
	assert(t, p.look(t), "womm.yml", Problem, rest, "has no womm.yml. Write one")
	p.repo.Git("checkout", "--quiet", "feature")

	fetched := p.repo.Git("rev-parse", "refs/remotes/origin/main")
	p.repo.Git("update-ref", "-d", "refs/remotes/origin/main")
	assert(t, p.look(t), "womm.yml", Problem, rest, "has no womm.yml. Write one")
	p.repo.Git("update-ref", "refs/remotes/origin/main", fetched)

	p.changeBase(func() {
		p.repo.Write("womm.yml", "version: 1\nrequires: \">=1.0.0\"\nchecks: [{name: unit, run: 'true'}]\n")
	})

	p.Version = "(devel)"
	assert(t, p.look(t), "womm.yml", Note, "", "not at HEAD", "This development build")

	p.changeBase(func() { p.repo.Write("womm.yml", good+"odd: 1\n") })
	assert(t, p.look(t), "womm.yml", Problem, rest, "odd", `the base "main"`, "Correct it there")

	// A merge does not bring back what the branch removed.
	p = newPatient(t)
	p.branch()
	p.repo.Git("rm", "--quiet", "womm.yml")
	p.repo.Commit("removed")
	assert(t, p.look(t), "womm.yml", Problem, rest, "has no womm.yml. Write one")

	// Nor is there a merge result without a common commit.
	p.repo.Git("checkout", "--quiet", "--orphan", "alone")
	p.repo.Commit("alone")
	assert(t, p.look(t), "womm.yml", Problem, rest, "has no womm.yml. Write one")
}

func TestBaseThatNoRunCanGet(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	p.commit(good + "repo: octo/app\n")
	p.branch()

	if text := p.look(t)["base"].Text; text != `"main", from womm.yml. womm did not ask origin whether it is still there, and did not try to merge it` {
		t.Errorf("base: %q", text)
	}

	p.repo.Git("update-ref", "-d", "refs/remotes/origin/main")
	assert(t, p.look(t), "", Fine, "")

	p.repo.Git("config", "--unset", "remote.origin.url")
	p.repo.Git("remote", "add", "upstream", "git@github.com:octo/app.git")
	assert(t, p.look(t), "base", Problem, "", `"main", from womm.yml, cannot be fetched`, "git remote rename", "--base none")

	p.repo.Git("update-ref", "refs/remotes/origin/main", "main")
	assert(t, p.look(t), "base", Note, "", "a run uses the base as it was last fetched", "did not try to merge")

	p.failGitFor(t, "*refs/remotes/origin/main^*")
	assert(t, p.look(t), "base", Unknown, "", "exit code 9")
}

func TestBase(t *testing.T) {
	t.Parallel()

	const without = "version: 1\nchecks: [{name: unit, run: 'true'}]\n"

	p := newPatient(t)
	p.commit(without)
	assert(t, p.look(t), "base", Problem, "", `Set "base" in womm.yml`)

	p.commit(without + "base: missing\n")
	assert(t, p.look(t), "base", Fine, "", `"missing", from womm.yml. womm did not ask origin`)

	p.commit(without + "base: none\n")
	assert(t, p.look(t), "base", Fine, "", "none, from womm.yml")

	// Git accepts such a name, and womm does not.
	p.commit(without)
	p.repo.Git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/-x")
	assert(t, p.look(t), "base", Problem, "", "cannot be the base")

	p.repo.Write(".git/refs/remotes/origin/HEAD", "damaged\n")
	assert(t, p.look(t), "base", Problem, "", "could not read the default branch recorded for origin")
}

func TestFiles(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	p.repo.Write("image", "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("0", 64)+"\nsize 1\n")
	p.repo.Commit("pointer")
	found := p.look(t)
	assert(t, found, "files", Problem, "", "Git LFS files (1)", `"image"`)

	if text := found["files"].Text; strings.Contains(text, "This is about HEAD") {
		t.Errorf("nothing is merged on the base itself, and womm says %q", text)
	}

	p.branch()
	assert(t, p.look(t), "files", Problem, "", "This is about HEAD. If a run merges the base", "can still pass")

	p.repo.Write("image", "whole on the branch\n")
	p.repo.Commit("whole")

	const want = "no submodules and no Git LFS files at HEAD. If a run merges the base, the merge result decides, and womm did not try the merge"
	if text := p.look(t)["files"].Text; text != want {
		t.Errorf("files: %q, want %q", text, want)
	}

	p.repo.Git("checkout", "--quiet", "main")
	p.repo.Write("image", "whole\n")
	p.repo.Commit("whole")

	blob := p.repo.Git("rev-parse", "HEAD:image")
	must(t, os.Remove(filepath.Join(p.repo.Dir(), ".git", "objects", blob[:2], blob[2:])))
	assert(t, p.look(t), "files", Unknown, "", "could not look for submodules")
}

func TestRepository(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	p.Environ = append(p.Environ, "WOMM_REPO=octo/other")
	assert(t, p.look(t), "repository", Fine, "", "octo/other, from WOMM_REPO")

	p.commit(good + "repo: octo/third\n")
	assert(t, p.look(t), "repository", Fine, "", `octo/third, from "repo" in womm.yml`)

	p = newPatient(t)
	p.repo.Git("remote", "remove", "origin")
	assert(t, p.look(t), "repository", Problem, "", "no remote called origin", "--no-mark", "but not without what else a run needs")

	// If git fails, that is no answer, and so never fine.
	p.failGitFor(t, "*remote.origin.url* | *get-url*")
	assert(t, p.look(t), "repository", Unknown, "", "exit code 9")

	p.commit(good + "repo: octo/app\n")
	p.branch()
	assert(t, p.look(t), "base", Unknown, "", "exit code 9")
}

// Neither a token nor a password in an address is ever shown.
func TestNoSecrets(t *testing.T) {
	t.Parallel()

	marker := func(kind string) string { return "made-up-" + kind + "-7Qx" }
	token, password := marker("token"), marker("password")

	all := func(p *patient) string {
		p.Environ = append(p.Environ, "WOMM_GITHUB_TOKEN="+token, "GH_TOKEN="+token, "GITHUB_TOKEN="+token)

		var text strings.Builder

		for _, finding := range p.look(t) {
			text.WriteString(finding.Text + "\n")
		}

		return text.String()
	}

	for name, change := range map[string]func(p *patient){
		"origin": func(p *patient) {
			p.repo.Git("remote", "set-url", "origin", "https://user:"+password+"@github.com/octo/app.git")
		},
		"elsewhere": func(p *patient) {
			p.repo.Git("remote", "set-url", "origin", "https://"+password+"@example.com/octo/app.git")
		},
		"the variable": func(p *patient) {
			p.Environ = append(p.Environ, "WOMM_REPO=https://user:"+password+"@github.com/octo/app")
		},
		"womm.yml": func(p *patient) { p.commit(good + "repo: https://user:" + password + "@github.com/octo/app\n") },
	} {
		p := newPatient(t)
		change(p)

		if text := all(p); strings.Contains(text, token) || strings.Contains(text, password) || !strings.Contains(text, "octo/app") {
			t.Errorf("%s: a secret, or not the address, is in %q", name, text)
		}
	}
}

func TestStopped(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	reason := errors.New("test signal")

	for want := range 3 {
		ctx, stop := context.WithCancelCause(t.Context())
		found := 0

		if want == 0 {
			stop(reason)
		}

		err := Look(ctx, p.Options, func(Finding) {
			found++

			if found == want {
				stop(reason)
			}
		})
		if !errors.Is(err, reason) || found != want {
			t.Errorf("after %d findings Look = %v, want %d and %v", found, err, want, reason)
		}
	}
}

func TestStopNow(t *testing.T) {
	t.Parallel()

	p := newPatient(t)
	stopNow := make(chan struct{})
	close(stopNow)
	p.StopNow = stopNow

	if err := Look(t.Context(), p.Options, func(Finding) {}); !errors.Is(err, git.ErrStopped) {
		t.Errorf("Look = %v", err)
	}
}

// A stop between two git commands leaves its reason only in the context.
func TestStoppedKeepsBoth(t *testing.T) {
	t.Parallel()

	ctx, stop := context.WithCancelCause(t.Context())
	reason, failure := errors.New("test signal"), errors.New("test failure")

	if err := stopped(ctx, failure); err != nil {
		t.Errorf("without a stop: %v", err)
	}

	stop(reason)

	if err := stopped(ctx, failure); !errors.Is(err, reason) || !errors.Is(err, failure) {
		t.Errorf("after a stop: %v", err)
	}
}
