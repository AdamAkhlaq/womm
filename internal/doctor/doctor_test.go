package doctor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/storage"
	"github.com/AdamAkhlaq/womm/internal/survivors"
)

const good = "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}]\n"

var names = []string{"git", "project", "storage", "leftovers", "commit", "womm.yml", "base", "files", "repository"}

// patient is a project with nothing wrong, to begin with.
type patient struct {
	*Options

	repo  *gittest.Repo
	cache string
}

func newPatient(t *testing.T) *patient {
	t.Helper()

	p := &patient{repo: gittest.New(t), cache: gittest.TempDir(t)}
	p.repo.Git("remote", "add", "origin", "git@github.com:octo/app.git")
	p.commit(good)
	p.Options = &Options{
		Dir: p.repo.Dir(), Environ: p.repo.Environ(), Version: "v1.2.3",
		CacheDir: func() (string, error) { return p.cache, nil },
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

	if !slices.Equal(order, names) {
		t.Errorf("womm looked at %q, want %q", order, names)
	}

	return found
}

// assert checks one finding, that those which need it were skipped because of it, and that
// all others are fine.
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
			"project": p.repo.Dir(), "storage": filepath.Join(p.cache, "womm"), "leftovers": "nothing was found that a killed run left",
			"commit": "main @ " + commit, "womm.yml": "valid at HEAD, with 1 check", "base": `"main", from womm.yml, which is the current branch`,
			"files": "no submodules and no Git LFS files", "repository": "octo/app, from origin. womm did not ask GitHub about it",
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

	must(t, os.Remove(filepath.Join(p.repo.Dir(), "womm.yml")), os.Symlink("other", filepath.Join(p.repo.Dir(), "womm.yml")))
	p.repo.Commit("link")
	assert(t, p.look(t), "womm.yml", Problem, rest, "not a regular file")

	p.repo.Git("rm", "--quiet", "womm.yml")
	p.repo.Write("other", "")
	p.repo.Commit("none")
	assert(t, p.look(t), "womm.yml", Problem, rest, "has no womm.yml. Write one")

	p.repo.Write("womm.yml", good)
	assert(t, p.look(t), "womm.yml", Problem, rest, "but your working files do. Commit it")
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
	assert(t, p.look(t), "files", Problem, "", "Git LFS files (1)", `"image"`)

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
	assert(t, p.look(t), "repository", Problem, "", "no remote called origin", "--no-mark")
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
