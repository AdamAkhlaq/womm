package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/runenv"
)

const madeUp = "made-up-token-0123456789"

// standIn makes a gh that runs a script, and returns its folder.
func standIn(t *testing.T, script string) string {
	t.Helper()

	folder := gittest.TempDir(t)

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(filepath.Join(folder, "gh"), []byte("#!/bin/sh\nPATH=/usr/bin:/bin\n"+script), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	return folder
}

// path is a PATH with nothing but a stand-in gh, so that no fault in womm can lead
// a test to the real one.
func path(folder string) string {
	return "PATH=" + folder
}

func read(t *testing.T, file string) string {
	t.Helper()

	content, err := os.ReadFile(file) //nolint:gosec // The test made this file.
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

func TestTokenFromGh(t *testing.T) {
	t.Parallel()

	const printed = "echo " + madeUp + "\n"

	for _, test := range []struct {
		name, script string
		// says is part of the error, or empty when the token is found.
		says string
	}{
		{"a token", printed, ""},
		{"no line end", "printf %s " + madeUp, ""},
		{"complaints beside it", "echo noise >&2\n" + printed, ""},
		{"something left behind", "exec 4<\"$0.fifo\"\n(read -r never <&4) &\n" + printed, ""},
		{"not logged in", "echo " + madeUp + " >&2; exit 1", `(exit status 1), so it is probably not logged in. Run "gh auth login" or set WOMM_GITHUB_TOKEN`},
		{"fails after a token", printed + "exit 4", "(exit status 4)"},
		{"killed", printed + "kill -9 $$", "(signal: killed)"},
		{"nothing", "", `printed nothing. Run "gh auth login" or set WOMM_GITHUB_TOKEN`},
		{"an empty line", "echo", "printed nothing"},
		{"two line ends", printed + "echo", "not a token"},
		{"two lines", printed + printed, "not a token"},
		{"a space after it", "echo '" + madeUp + " '", "not a token"},
		{"a sentence", "echo " + madeUp + " is it", "not a token"},
		{"a colour", `printf '\033[1m` + madeUp + `'`, "not a token"},
		{"another alphabet", "echo " + madeUp + "é", "not a token"},
		{"far too much", "yes " + madeUp + " | tr -d '\\n' | head -c 300000", "not a token"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			folder := standIn(t, test.script)
			if strings.Contains(test.script, ".fifo") {
				holdFifo(t, filepath.Join(folder, "gh.fifo"))
			}

			token, err := NewLogin([]string{path(folder)}).Token(t.Context())

			if test.says == "" {
				if err != nil || token.Reveal() != madeUp {
					t.Errorf("%s, %v, want the token", shownToken(token, madeUp), err)
				}

				return
			}

			if err == nil || !strings.Contains(err.Error(), test.says) || !strings.Contains(err.Error(), "WOMM_GITHUB_TOKEN") {
				t.Fatalf("%v, want %q", err, test.says)
			}

			if strings.Contains(err.Error(), madeUp) || token.Reveal() != "" {
				t.Errorf("%s: what gh printed came out", shownToken(token, madeUp))
			}
		})
	}
}

func TestAnswerIsCutShort(t *testing.T) {
	t.Parallel()

	var kept answer
	for range 3 {
		if count, err := kept.Write(make([]byte, longestToken)); count != longestToken || err != nil {
			t.Fatalf("%d, %v, want no complaint, which would end gh", count, err)
		}
	}

	if len(kept) <= longestToken || len(kept) > 2*longestToken {
		t.Errorf("%d bytes were kept", len(kept))
	}
}

// holdFifo makes a named pipe that gives a reader nothing until the test ends.
func holdFifo(t *testing.T, name string) {
	t.Helper()

	if err := syscall.Mkfifo(name, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := os.OpenFile(name, os.O_RDWR, 0) //nolint:gosec // The test made this pipe.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = held.Close() })
}

func TestNoGh(t *testing.T) {
	t.Parallel()

	empty := gittest.TempDir(t)

	notProgram := gittest.TempDir(t)
	if err := os.WriteFile(filepath.Join(notProgram, "gh"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, environ := range [][]string{nil, {"PATH="}, {"PATH=" + empty + ":" + notProgram}} {
		_, err := NewLogin(environ).Token(t.Context())
		if err == nil || !strings.Contains(err.Error(), "not installed or not on PATH") || !strings.Contains(err.Error(), "or set WOMM_GITHUB_TOKEN") {
			t.Errorf("%q: %v, want that gh is missing", environ, err)
		}
	}
}

func TestGhThatDoesNotStart(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	if err := os.WriteFile(filepath.Join(folder, "gh"), []byte("#!/does/not/exist\n"), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}

	_, err := NewLogin([]string{"PATH=" + folder}).Token(t.Context())
	if err == nil || !strings.Contains(err.Error(), "could not start the GitHub CLI") {
		t.Errorf("%v, want that gh does not start", err)
	}
}

// A relative entry would otherwise find a gh in the folder that womm runs in.
func TestRelativePathIsSkipped(t *testing.T) {
	project := standIn(t, "echo from-the-project")
	good := standIn(t, "echo "+madeUp)

	// Without its folder, a program is looked up on the PATH of this process.
	t.Setenv("PATH", project)
	t.Chdir(filepath.Dir(project))

	token, err := NewLogin([]string{"PATH=" + filepath.Base(project) + ":.::" + good}).Token(t.Context())
	if err != nil || token.Reveal() != madeUp {
		t.Errorf("%s, %v, want the token of the gh with a full path", shownToken(token, madeUp), err)
	}
}

func TestHowGhIsStarted(t *testing.T) {
	t.Parallel()

	folder := standIn(t, `here=${0%/*}
printf '%s\n' "$@" >"$here/args"
pwd >"$here/dir"
env >"$here/env"
ps -o pid= -o pgid= -p $$ >"$here/group"
if read -r line; then echo input >"$here/input"; fi
echo `+madeUp)

	environ := []string{
		path(folder), "HOME=/made/up", "GH_HOST=ghe.example", "GH_CONFIG_DIR=/made/up/gh", "XDG_CONFIG_HOME=/made/up/xdg",
		"GH_TOKEN=made-up-one", "GITHUB_TOKEN=made-up-two", "WOMM_GITHUB_TOKEN=", "GH_PROMPT_DISABLED=",
	}

	if _, err := NewLogin(environ).Token(t.Context()); err != nil {
		t.Fatal(err)
	}

	if args := read(t, filepath.Join(folder, "args")); args != "auth\ntoken\n--hostname\ngithub.com\n" {
		t.Errorf("arguments: %q", args)
	}

	if dir := read(t, filepath.Join(folder, "dir")); dir != "/\n" {
		t.Errorf("working folder: %q", dir)
	}

	if group := strings.Fields(read(t, filepath.Join(folder, "group"))); len(group) != 2 || group[0] != group[1] {
		t.Errorf("process and group: %q, want gh to lead a group", group)
	}

	if _, err := os.Stat(filepath.Join(folder, "input")); err == nil {
		t.Error("gh had something to read")
	}

	got := "\n" + read(t, filepath.Join(folder, "env"))
	for _, want := range []string{
		"HOME=/made/up", "GH_HOST=ghe.example", "GH_CONFIG_DIR=/made/up/gh", "XDG_CONFIG_HOME=/made/up/xdg",
		"GH_TOKEN=made-up-one", "GITHUB_TOKEN=made-up-two", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1",
	} {
		if !strings.Contains(got, "\n"+want+"\n") {
			t.Errorf("gh did not get %s", want)
		}
	}
}

func TestWhatGhIsGiven(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	folder := gittest.TempDir(t)
	if err = os.Symlink(self, filepath.Join(folder, "gh")); err != nil {
		t.Fatal(err)
	}

	token, err := NewLogin([]string{path(folder), "PWD=/made/up/project"}).Token(t.Context())
	if err != nil || token.Reveal() != madeUp {
		t.Fatalf("%s, %v, want the token", shownToken(token, madeUp), err)
	}

	if report := read(t, filepath.Join(folder, "report")); report != "PWD=/, leads a session: true" {
		t.Error(report)
	}
}

func TestTokenFromVariable(t *testing.T) {
	t.Parallel()

	folder := standIn(t, "echo ran >\"${0%/*}/ran\"; echo from-gh")

	for _, test := range []struct {
		name, value string
		ok          bool
	}{
		{"a token", madeUp, true},
		{"the longest", strings.Repeat("a", longestToken), true},
		{"too long", strings.Repeat("a", longestToken+1), false},
		{"a line end", madeUp + "\n", false},
		{"a space", madeUp + " x", false},
		{"only a space", " ", false},
		{"a control character", madeUp + "\x7f", false},
	} {
		token, err := NewLogin([]string{path(folder), "WOMM_GITHUB_TOKEN=old", "GH_TOKEN=other", "WOMM_GITHUB_TOKEN=" + test.value}).Token(t.Context())

		switch {
		case test.ok && (err != nil || token.Reveal() != test.value):
			t.Errorf("%s: %s, %v", test.name, shownToken(token, test.value), err)
		case !test.ok && (err == nil || !strings.Contains(err.Error(), "WOMM_GITHUB_TOKEN does not hold a token") || strings.Contains(err.Error(), madeUp) || token.Reveal() != ""):
			t.Errorf("%s: %s, want a refusal without the value", test.name, shownToken(token, test.value))
		}
	}

	if _, err := os.Stat(filepath.Join(folder, "ran")); err == nil {
		t.Error("gh was started although WOMM_GITHUB_TOKEN was set")
	}
}

func TestTokenIsReadOnce(t *testing.T) {
	t.Parallel()

	for _, end := range []string{"echo " + madeUp, "exit 1"} {
		folder := standIn(t, "echo ran >>\"${0%/*}/ran\"\n"+end)
		environ := []string{path(folder)}
		login := NewLogin(environ)
		environ[0] = "PATH="

		if _, err := os.Stat(filepath.Join(folder, "ran")); err == nil {
			t.Fatal("gh ran before anybody asked for the token")
		}

		var group sync.WaitGroup
		for range 5 {
			group.Go(func() {
				token, err := login.Token(t.Context())
				if (err == nil) != (end != "exit 1") || (token.Reveal() == madeUp) != (err == nil) {
					t.Errorf("%s: %s, %v", end, shownToken(token, madeUp), err)
				}
			})
		}

		group.Wait()

		if ran := read(t, filepath.Join(folder, "ran")); ran != "ran\n" {
			t.Errorf("%s: gh ran %d times", end, strings.Count(ran, "\n"))
		}
	}
}

// Both gh and what it started hold the pipe, so its end shows that both are gone.
func TestStopWhileGhRuns(t *testing.T) {
	t.Parallel()

	folder := standIn(t, `exec 3>"$0.held"
(read -r never <"$0.fifo") &
echo ready >&3
read -r never <"$0.fifo"
`)
	holdFifo(t, filepath.Join(folder, "gh.fifo"))

	name := filepath.Join(folder, "gh.held")
	if err := syscall.Mkfifo(name, 0o600); err != nil {
		t.Fatal(err)
	}

	cause := errors.New("made up reason")
	ctx, cancel := context.WithCancelCause(t.Context())
	login := NewLogin([]string{path(folder)})
	done := make(chan error, 1)

	go func() {
		_, err := login.Token(ctx)
		done <- err
	}()

	held, err := os.Open(name) //nolint:gosec // The test made this pipe.
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close() //nolint:errcheck // It is only read.

	ready := make([]byte, len("ready\n"))
	if _, err := io.ReadFull(held, ready); err != nil {
		t.Fatal(err)
	}

	cancel(cause)

	if err := <-done; !errors.Is(err, cause) || !strings.Contains(err.Error(), "was stopped") {
		t.Errorf("%v, want the reason for the stop", err)
	}

	if _, err := io.ReadAll(held); err != nil {
		t.Error(err)
	}
}

func TestGhTakesTooLong(t *testing.T) {
	t.Parallel()

	folder := standIn(t, "echo "+madeUp+"\nread -r never <\"$0.fifo\"")
	holdFifo(t, filepath.Join(folder, "gh.fifo"))

	// The limit passes before or while gh runs, and the answer is the same.
	for _, limit := range []time.Duration{time.Nanosecond, 50 * time.Millisecond} {
		token, err := newLogin([]string{path(folder)}, limit).Token(t.Context())
		if !errors.Is(err, errTooLong) || !strings.Contains(err.Error(), "set WOMM_GITHUB_TOKEN") || strings.Contains(err.Error(), madeUp) || token.Reveal() != "" {
			t.Errorf("%s: %v, want that gh took too long", limit, err)
		}
	}
}

// The caller can have less time for gh than womm gives it.
func TestGhHasNoMoreTime(t *testing.T) {
	t.Parallel()

	folder := standIn(t, "echo "+madeUp+"\nread -r never <\"$0.fifo\"")
	holdFifo(t, filepath.Join(folder, "gh.fifo"))

	for _, left := range []time.Duration{time.Nanosecond, 50 * time.Millisecond} {
		ctx, cancel := context.WithTimeout(t.Context(), left)
		_, err := NewLogin([]string{path(folder)}).Token(ctx)

		cancel()

		if want := `"gh auth token" gave no answer in the time that womm had for it: context deadline exceeded. See whether it waits for an answer from you, such as in a window of the system's password store, or set WOMM_GITHUB_TOKEN`; err == nil || err.Error() != want || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v, want %s", left, err, want)
		}
	}
}

func TestTokenIsNeverPrinted(t *testing.T) {
	t.Parallel()

	login := NewLogin([]string{"WOMM_GITHUB_TOKEN=" + madeUp, "GH_TOKEN=" + madeUp})

	token, err := login.Token(t.Context())
	if err != nil || token.Reveal() != madeUp {
		t.Fatalf("%s, %v", shownToken(token, madeUp), err)
	}

	values := []any{token, &token, login, struct{ T Token }{token}, struct{ t Token }{token}, []Token{token}, map[string]Token{"a": token}}
	inHex, inHexCapitals, inBytes := fmt.Sprintf("%x", madeUp), fmt.Sprintf("%X", madeUp), strings.Trim(fmt.Sprintf("%d", []byte(madeUp)), "[]")

	for _, value := range values {
		var printed []string

		for _, verb := range "vsqxXdTpeUcbot" {
			for _, flag := range []string{"", "+", "#", " ", "80"} {
				printed = append(printed, fmt.Sprintf("%"+flag+string(verb), value))
			}
		}

		encoded, err := json.Marshal(value)
		if err != nil {
			t.Errorf("%T cannot be written as JSON: %v", value, err)
		}

		for _, text := range append(printed, string(encoded)) {
			for _, form := range []string{madeUp, inHex, inHexCapitals, inBytes} {
				if strings.Contains(text, form) {
					t.Errorf("%T shows the token", value)
				}
			}
		}
	}

	if text := fmt.Sprint(token); text != "github.Token" {
		t.Errorf("a token prints as %q", text)
	}

	if (Token{}).Reveal() != "" {
		t.Error("a zero Token has a value")
	}
}

// The token that womm read goes nowhere by itself, and commands get none that the
// shell had.
func TestTokenIsNotPassedOn(t *testing.T) {
	t.Setenv("WOMM_GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", madeUp)

	t.Setenv("PATH", standIn(t, `echo "$GH_TOKEN-read"`))

	token, err := NewLogin(os.Environ()).Token(t.Context())
	if err != nil || token.Reveal() != madeUp+"-read" {
		t.Fatalf("%s, %v", shownToken(token, madeUp+"-read"), err)
	}

	if all := strings.Join(os.Environ(), "\n"); strings.Contains(all, token.Reveal()) {
		t.Error("the token is in womm's own environment")
	}

	environment, err := runenv.New(os.Environ(), config.Env{}, nil, runenv.Run{ID: "rabcdefghijkl", Root: "/made/up"})
	if err != nil {
		t.Fatal(err)
	}

	if all := strings.Join(environment.Variables(), "\n"); strings.Contains(all, madeUp) {
		t.Error("a command would get the token")
	}
}
