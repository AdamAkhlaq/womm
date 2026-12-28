package git

import (
	"os"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestBare(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	bare := gittest.New(t, "--bare")
	repo.Git("push", "--quiet", "file://"+bare.Dir(), gittest.Branch)

	bare.Git("config", "womm.file", "file")
	bare.Git("config", "womm.both", "file")

	// Git reads this after every file.
	environ := append(bare.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=womm.both", "GIT_CONFIG_VALUE_0=environment")
	git := find(t, environ)
	repository := git.Bare(bare.Dir(), "womm.both=setting")

	if content, err := repository.ReadFile(t.Context(), commit, "a.txt"); err != nil || string(content) != "one\n" {
		t.Errorf("a.txt = %q, %v", content, err)
	}

	if entries, err := repository.Tree(t.Context(), commit); err != nil || len(entries) != 1 || entries[0].Path != "a.txt" {
		t.Errorf("the tree holds %+v, %v, want a.txt", entries, err)
	}

	// Git starts in the repository, where this file is.
	if _, err := repository.run(t.Context(), "hash-object", "HEAD"); err != nil {
		t.Error(err)
	}

	for name, want := range map[string]string{"womm.file": "file", "womm.both": "setting"} {
		if got, err := repository.run(t.Context(), "config", name); err != nil || withoutLineEnd(got) != want {
			t.Errorf("%s = %q, %v, want %q", name, got, err, want)
		}
	}

	// The settings belong to this repository alone.
	if got, err := git.Bare(bare.Dir()).run(t.Context(), "config", "womm.both"); err != nil || withoutLineEnd(got) != "environment" {
		t.Errorf("womm.both = %q, %v in a repository without settings", got, err)
	}
}

func TestBareStaysWithItsPath(t *testing.T) {
	t.Parallel()

	repo, _ := committed(t)
	missing := repo.Dir() + "/missing"

	if err := os.Mkdir(missing, 0o700); err != nil {
		t.Fatal(err)
	}

	// Git would find the repository around this folder if it looked for one.
	_, err := find(t, repo.Environ()).Bare(missing).run(t.Context(), "rev-parse", "HEAD")
	if !exitedWith(err, 128) || !strings.Contains(err.Error(), missing) {
		t.Errorf("error = %v, want one about %s", err, missing)
	}
}
