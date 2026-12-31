package github

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestMain takes the machine's folders off PATH and its tokens out of the
// environment, so that nothing in these tests can start the real gh or read a real
// token. It also names a proxy where nobody listens, so that no request can reach the
// real GitHub. Under the name gh, the test binary is a stand-in for it.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "gh" {
		if err := reportAsGh(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		return
	}

	folder, err := onlyGit()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(folder)

	os.Exit(code)
}

// deadProxy is where requests to the real GitHub end.
const deadProxy = "http://127.0.0.1:1"

// onlyGit makes a folder with nothing but a git that calls the real one by its full
// path, leaves it alone on PATH, and sets the rest of the environment for TestMain.
func onlyGit() (folder string, err error) {
	program, err := exec.LookPath("git")
	if err != nil {
		return "", err
	}

	if folder, err = os.MkdirTemp("", "womm-github-test-"); err != nil {
		return "", err
	}

	script := "#!/bin/sh\nexec '" + program + "' \"$@\"\n"
	err = errors.Join(
		os.WriteFile(filepath.Join(folder, "git"), []byte(script), 0o700), //nolint:gosec // It has to be executable.
		os.Setenv("PATH", folder),
		os.Unsetenv("GH_TOKEN"), os.Unsetenv("GITHUB_TOKEN"), os.Unsetenv("WOMM_GITHUB_TOKEN"),
		os.Setenv("HTTPS_PROXY", deadProxy), os.Unsetenv("NO_PROXY"), os.Unsetenv("no_proxy"),
	)

	return folder, err
}

// reportAsGh writes down what a shell script cannot find out, because a shell
// corrects PWD when it starts.
func reportAsGh() error {
	// The system refuses this to the leader of a session, and not to the leader of
	// a mere process group.
	leadsSession := errors.Is(syscall.Setpgid(0, 0), syscall.EPERM)

	report := fmt.Sprintf("PWD=%s, leads a session: %t", os.Getenv("PWD"), leadsSession)
	if err := os.WriteFile(filepath.Join(filepath.Dir(os.Args[0]), "report"), []byte(report), 0o600); err != nil { //nolint:gosec // The test made this folder.
		return err
	}

	_, err := fmt.Println(madeUp)

	return err
}

// shownToken says what a token is without showing it.
func shownToken(token Token, want string) string {
	switch token.Reveal() {
	case "":
		return "no token"
	case want:
		return "the expected token"
	default:
		return "some other text"
	}
}

func TestOnlyStandInsAreOnPath(t *testing.T) {
	t.Parallel()

	if program := findGh(os.Environ()); program != "" {
		t.Errorf("a test can find %s", program)
	}

	entries, err := os.ReadDir(os.Getenv("PATH"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "git" {
		t.Errorf("PATH holds %v, %v, want only git", entries, err)
	}

	if strings.Contains(strings.Join(os.Environ(), "\n"), "GITHUB_TOKEN=") {
		t.Error("a test can see the machine's token")
	}
}
