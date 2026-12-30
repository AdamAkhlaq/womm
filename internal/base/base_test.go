package base

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const (
	running    = "v0.1.0"
	restOfFile = "version: 1\nchecks: [{name: a, run: b}]\n"
)

func discover(t *testing.T, repo *gittest.Repo) *git.Repository {
	t.Helper()

	return discoverWith(t, repo, repo.Environ())
}

func discoverWith(t *testing.T, repo *gittest.Repo, environ []string) *git.Repository {
	t.Helper()

	program, err := git.Find(t.Context(), environ)
	if err != nil {
		t.Fatal(err)
	}

	repository, err := program.Discover(t.Context(), repo.Dir())
	if err != nil {
		t.Fatal(err)
	}

	return repository
}

// onFeature returns a clone on the branch "feature", whose origin has the
// default branch "main", and the commit at its HEAD. A womm.yml of "" is not
// committed.
func onFeature(t *testing.T, file string) (clone *gittest.Repo, commit string) {
	t.Helper()

	origin := gittest.New(t)
	origin.Write("a.txt", "one\n")
	origin.Commit("first")

	clone = origin.Clone()
	clone.Checkout("feature")

	if file != "" {
		clone.Write(configFile, file)
	}

	commit = clone.Commit("second")

	return clone, commit
}

func setting(base string) string {
	return "base: " + base + "\n" + restOfFile
}

func assertDecision(t *testing.T, repo *gittest.Repo, flag *string, want *Decision) {
	t.Helper()

	got, err := Resolve(t.Context(), discover(t, repo), flag, running)
	if err != nil {
		t.Fatal(err)
	}

	if *got != *want {
		t.Errorf("got  %+v\nwant %+v", *got, *want)
	}

	if exact := want.Reason != ""; got.Exact() != exact {
		t.Errorf("Exact() = %t, want %t", got.Exact(), exact)
	}
}

// refusal returns the error that Resolve gives, and fails the test if there is
// none.
func refusal(t *testing.T, repo *gittest.Repo, flag *string) error {
	t.Helper()

	decision, err := Resolve(t.Context(), discover(t, repo), flag, running)
	if err == nil {
		t.Fatalf("got %+v, want an error", *decision)
	}

	if decision != nil {
		t.Errorf("got a decision with the error: %+v", *decision)
	}

	return err
}

func assertMessage(t *testing.T, err error, want string) {
	t.Helper()

	if err.Error() != want {
		t.Errorf("got  %s\nwant %s", err, want)
	}
}

func TestResolveOnBranch(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, file string
		flag       *string
		base       string
		source     Source
		reason     Reason
	}{
		{name: "recorded default", base: "main", source: SourceRecorded},
		{name: "recorded default when the file sets no base", file: restOfFile, base: "main", source: SourceRecorded},
		{name: "file over recorded default", file: setting("develop"), base: "develop", source: SourceFile},
		{name: "flag over file", file: setting("develop"), flag: new("release/1.x"), base: "release/1.x", source: SourceFlag},
		{name: "flag over recorded default", flag: new("develop"), base: "develop", source: SourceFlag},
		{name: "flag over a file that cannot be used", file: "nonsense: 1\n", flag: new("develop"), base: "develop", source: SourceFlag},
		{name: "none in the file", file: setting("none"), source: SourceFile, reason: ReasonNoBase},
		{name: "none in the flag", flag: new("none"), source: SourceFlag, reason: ReasonNoBase},
		{name: "none in the flag over a branch in the file", file: setting("develop"), flag: new("none"), source: SourceFlag, reason: ReasonNoBase},
		{name: "branch in the flag over none in the file", file: setting("none"), flag: new("main"), base: "main", source: SourceFlag},
		{name: "on the base from the file", file: setting("feature"), base: "feature", source: SourceFile, reason: ReasonOnBase},
		{name: "on the base from the flag", flag: new("feature"), base: "feature", source: SourceFlag, reason: ReasonOnBase},
		{name: "other capitals are another branch", flag: new("Feature"), base: "Feature", source: SourceFlag},
		{name: "a longer name is another branch", flag: new("feature/a"), base: "feature/a", source: SourceFlag},
		{name: "a branch in a folder named after another remote", flag: new("upstream/main"), base: "upstream/main", source: SourceFlag},
		{name: "a branch that does not exist here", flag: new("headless-\u00e9@b"), base: "headless-\u00e9@b", source: SourceFlag},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo, commit := onFeature(t, test.file)
			assertDecision(t, repo, test.flag, &Decision{
				Head: git.Head{Commit: commit, Branch: "feature"}, Base: test.base, Source: test.source, Reason: test.reason,
			})
		})
	}
}

// A local branch with the base's name is the base, even when its commits are not
// those of origin.
func TestResolveOnBaseThatDiffersFromOrigin(t *testing.T) {
	t.Parallel()

	repo, _ := onFeature(t, "")
	repo.Git("checkout", "--quiet", "main")

	assertDecision(t, repo, nil, &Decision{
		Head: git.Head{Commit: repo.Commit("only here"), Branch: "main"}, Base: "main", Source: SourceRecorded, Reason: ReasonOnBase,
	})
}

func TestResolveReadsCommittedFile(t *testing.T) {
	t.Parallel()

	repo, commit := onFeature(t, setting("develop"))
	repo.Write(configFile, setting("changed-since"))
	repo.Git("add", configFile)

	assertDecision(t, repo, nil, &Decision{
		Head: git.Head{Commit: commit, Branch: "feature"}, Base: "develop", Source: SourceFile,
	})
}

// A branch may be called none. Only a person who writes none means no base.
func TestResolveRecordedBranchNamedNone(t *testing.T) {
	t.Parallel()

	repo, commit := onFeature(t, "")
	repo.Git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/none")

	assertDecision(t, repo, nil, &Decision{
		Head: git.Head{Commit: commit, Branch: "feature"}, Base: "none", Source: SourceRecorded,
	})
}

func TestResolveDetached(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, file string
		flag       *string
		base       string
		source     Source
	}{
		{name: "nothing known"},
		{name: "a file that cannot be used", file: "nonsense: 1\n"},
		{name: "a base in the file", file: setting("develop")},
		{name: "a branch in the flag", flag: new("develop"), base: "develop", source: SourceFlag},
		{name: "none in the flag", flag: new("none"), source: SourceFlag},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo := gittest.New(t)
			if test.file != "" {
				repo.Write(configFile, test.file)
			}

			commit := repo.Commit("first")
			repo.Git("checkout", "--quiet", "--detach")

			assertDecision(t, repo, test.flag, &Decision{
				Head: git.Head{Commit: commit}, Base: test.base, Source: test.source, Reason: ReasonDetached,
			})
		})
	}
}

func TestResolveRefusesFlag(t *testing.T) {
	t.Parallel()

	const (
		notAccepted = "git does not accept it as the name of a branch"
		onlyName    = `Write only the branch's name, such as "main"`
	)

	branch, _ := onFeature(t, "")
	detached, _ := onFeature(t, "")
	detached.Git("checkout", "--quiet", "--detach")

	for _, test := range []struct{ flag, problem, advice string }{
		{"", notAccepted, onlyName},
		{" ", notAccepted, onlyName},
		{"-x", notAccepted, onlyName},
		{"--branch", notAccepted, onlyName},
		{"a b", notAccepted, onlyName},
		{"a..b", notAccepted, onlyName},
		{"a.lock", notAccepted, onlyName},
		{"/main", notAccepted, onlyName},
		{"a:b", notAccepted, onlyName},
		{"main~1", notAccepted, onlyName},
		{"main\n", notAccepted, onlyName},
		{"a\x00b", notAccepted, onlyName},
		{"@", notAccepted, onlyName},
		{"HEAD", notAccepted, onlyName},
		{"@{-1}", notAccepted, onlyName},
		{"None", `"none" is written in lowercase`, `Write "none" to test the commit exactly as it is, or the name of a branch`},
		{"refs/heads/release/1", `a base is named without "refs/heads/"`, `Did you mean "release/1"?`},
		{"refs/remotes/origin/main", `a base is named without "refs/remotes/origin/"`, `Did you mean "main"?`},
		{"origin/main", `a base is named without "origin/"`, `Did you mean "main"?`},
		{"heads/main", `a base is named without "heads/"`, `Did you mean "main"?`},
		{"remotes/origin/main", `a base is named without "remotes/origin/"`, `Did you mean "main"?`},
		{"heads/", notAccepted, onlyName},
		{"origin/heads/main", `a base is named without "origin/"`, onlyName},
		{"origin/none", `a base is named without "origin/"`, onlyName},
		{"refs/heads/-x", `a base is named without "refs/heads/"`, onlyName},
		{"refs/heads/refs/heads/a", `a base is named without "refs/heads/"`, onlyName},
		{"refs/tags/v1", `a base is named without "refs/"`, onlyName},
	} {
		t.Run(test.flag, func(t *testing.T) {
			t.Parallel()

			for _, repo := range []*gittest.Repo{branch, detached} {
				err := refusal(t, repo, &test.flag)
				assertMessage(t, err, fmt.Sprintf("%q, from --base, cannot be the base: %s. %s", test.flag, test.problem, test.advice))

				if refused, ok := errors.AsType[*NameError](err); !ok || refused.Name != test.flag || refused.Source != SourceFlag {
					t.Errorf("error is %#v, want a NameError about the flag", err)
				}
			}
		})
	}
}

func TestResolveRefusesNameInFile(t *testing.T) {
	t.Parallel()

	repo, _ := onFeature(t, setting("origin/main"))

	assertMessage(t, refusal(t, repo, nil), `"origin/main", from womm.yml, cannot be the base: a base is named without "origin/". Correct it in womm.yml and commit the file, or give the base with --base. Did you mean "main"?`)
}

func TestResolveRefusesRecordedName(t *testing.T) {
	t.Parallel()

	repo, _ := onFeature(t, "")
	repo.Git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/-x")

	assertMessage(t, refusal(t, repo, nil), `"-x", from the default branch recorded for origin, cannot be the base: git does not accept it as the name of a branch. Set "base" in womm.yml and commit the file, or give the base with --base`)
}

func TestResolveRefusesUnusableFile(t *testing.T) {
	t.Parallel()

	const ending = "\nwomm reads it from the commit and not from your working files, so commit any correction, or give the base with --base"

	t.Run("does not parse", func(t *testing.T) {
		t.Parallel()

		repo, commit := onFeature(t, setting("develop")+"nonsense: 1\n")
		_, problem := config.Parse([]byte(setting("develop")+"nonsense: 1\n"), running)

		err := refusal(t, repo, nil)
		assertMessage(t, err, `womm could not read "base" from womm.yml in commit `+commit+":\n"+problem.Error()+ending)

		if _, ok := errors.AsType[*config.ParseError](err); !ok {
			t.Errorf("error is %#v, want it to hold a ParseError", err)
		}

		if failure, ok := errors.AsType[*FileError](err); !ok || failure.Commit != commit {
			t.Errorf("error is %#v, want a FileError about %s", err, commit)
		}
	})

	t.Run("asks for a newer womm", func(t *testing.T) {
		t.Parallel()

		file := "requires: '>=9.0.0'\n" + setting("develop")
		repo, commit := onFeature(t, file)
		_, problem := config.Parse([]byte(file), running)

		assertMessage(t, refusal(t, repo, nil), `womm could not read "base" from womm.yml in commit `+commit+":\n"+problem.Error()+ending)
	})

	t.Run("symbolic link", func(t *testing.T) {
		t.Parallel()

		repo, _ := onFeature(t, "")
		repo.Write("real.yml", setting("develop"))

		if err := os.Symlink("real.yml", filepath.Join(repo.Dir(), configFile)); err != nil {
			t.Fatal(err)
		}

		commit := repo.Commit("link")

		err := refusal(t, repo, nil)
		assertMessage(t, err, `womm could not read "base" from womm.yml in commit `+commit+":\n"+git.ErrNotRegularFile.Error()+ending)

		if !errors.Is(err, git.ErrNotRegularFile) {
			t.Errorf("error is %#v, want it to hold ErrNotRegularFile", err)
		}
	})
}

func TestResolveWithHugeFile(t *testing.T) {
	t.Parallel()

	const limit = 1 << 20

	start := setting("develop") + "#"
	repo, _ := onFeature(t, start+strings.Repeat("x", limit-len(start)))

	if _, ok := errors.AsType[*config.ParseError](refusal(t, repo, nil)); !ok {
		t.Error("a file of the largest size was not read")
	}

	repo.Write(configFile, start+strings.Repeat("x", limit-len(start)+1))
	commit := repo.Commit("one byte more")

	// The second line is what internal/run says of such a file.
	assertMessage(t, refusal(t, repo, nil), `womm could not read "base" from womm.yml in commit `+commit+`:
the file is far too large to be a womm.yml. Check that it is the right file, correct it and try again
womm reads it from the commit and not from your working files, so commit any correction, or give the base with --base`)

	if _, ok := errors.AsType[*FileError](refusal(t, repo, nil)); !ok {
		t.Error("want a FileError")
	}
}

func TestResolveNoBase(t *testing.T) {
	t.Parallel()

	noOrigin := gittest.New(t)
	noOrigin.Commit("first")

	notRecorded, _ := onFeature(t, restOfFile)
	notRecorded.Git("remote", "set-head", "origin", "--delete")

	for name, repo := range map[string]*gittest.Repo{"no origin": noOrigin, "not recorded": notRecorded} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := refusal(t, repo, nil)
			if !errors.Is(err, ErrNoBase) {
				t.Errorf("error is %#v, want ErrNoBase", err)
			}

			for _, advice := range []string{`"base: main"`, "commit it", "--base none", "`git fetch origin` and then `git remote set-head origin --auto`"} {
				if !strings.Contains(err.Error(), advice) {
					t.Errorf("the message does not mention %s: %s", advice, err)
				}
			}
		})
	}
}

func TestResolveOnBaseWithNoOrigin(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)
	repo.Write(configFile, setting("main"))
	commit := repo.Commit("first")

	assertDecision(t, repo, nil, &Decision{
		Head: git.Head{Commit: commit, Branch: gittest.Branch}, Base: "main", Source: SourceFile, Reason: ReasonOnBase,
	})
}

func TestResolveNoCommits(t *testing.T) {
	t.Parallel()

	repo := gittest.New(t)

	for _, flag := range []*string{nil, new("none"), new("main")} {
		if err := refusal(t, repo, flag); !errors.Is(err, git.ErrNoCommits) {
			t.Errorf("error is %#v, want ErrNoCommits", err)
		}
	}
}

func TestResolveReportsGitFailure(t *testing.T) {
	t.Parallel()

	origin := gittest.New(t)
	origin.Write(configFile, setting("develop"))
	origin.Commit("first")

	// The clone lacks the content of womm.yml and may not fetch it.
	clone := origin.Clone("--no-checkout", "--filter=blob:none")

	decision, err := Resolve(t.Context(), discover(t, clone), nil, running)
	if _, ok := errors.AsType[*git.CommandError](err); !ok {
		t.Errorf("got %+v, %v, want git's own error", decision, err)
	}
}

// HEAD is moved, and womm.yml with it, just before each of the git commands that
// Resolve runs, in turn. Whatever the moment, the decision must be one that was
// right before the move or after it.
func TestResolveReadsHeadOnce(t *testing.T) {
	t.Parallel()

	origin := gittest.New(t)
	first := origin.Commit("first")

	for branch, base := range map[string]string{"feature": "develop", "other": "elsewhere"} {
		origin.Git("checkout", "--quiet", "-b", branch, first)
		origin.Write(configFile, setting(base))
		origin.Commit(branch)
	}

	detached := Decision{Head: git.Head{Commit: first}, Reason: ReasonDetached}
	feature := Decision{Head: git.Head{Commit: origin.Git("rev-parse", "feature"), Branch: "feature"}, Base: "develop", Source: SourceFile}
	other := Decision{Head: git.Head{Commit: origin.Git("rev-parse", "other"), Branch: "other"}, Base: "elsewhere", Source: SourceFile}

	toDetached := []string{"update-ref", "--no-deref", "HEAD", first}
	toFeature := []string{"symbolic-ref", "HEAD", "refs/heads/feature"}
	toOther := []string{"symbolic-ref", "HEAD", "refs/heads/other"}

	for _, move := range []struct {
		name          string
		start, during []string
		before, after Decision
	}{
		{"from detached to a branch", toDetached, toFeature, detached, feature},
		{"from a branch to detached", toFeature, toDetached, feature, detached},
		{"from a branch to another", toFeature, toOther, feature, other},
	} {
		t.Run(move.name, func(t *testing.T) {
			t.Parallel()

			repo := origin.Clone()

			for _, head := range []git.Head{feature.Head, other.Head} {
				repo.Git("update-ref", "refs/heads/"+head.Branch, head.Commit)
			}

			const enough = 20
			for command := 1; command <= enough; command++ {
				repo.Git(move.start...)

				got, err := Resolve(t.Context(), scripted(t, repo, command, `"$program" `+strings.Join(move.during, " ")+" || exit 99\n"), nil, running)
				if err != nil {
					t.Fatalf("moved before command %d: %v", command, err)
				}

				if *got != move.before && *got != move.after {
					t.Errorf("moved before command %d: got %+v\nwant %+v\nor   %+v", command, *got, move.before, move.after)
				}

				// Resolve ran fewer commands than this, so every one has had its turn.
				if repo.Git("rev-parse", "HEAD") == move.before.Head.Commit {
					if command == 1 {
						t.Error("HEAD was never moved, so this test shows nothing")
					}

					return
				}
			}

			t.Errorf("Resolve ran %d commands or more", enough)
		})
	}
}

// scripted returns the repository with a git that runs a piece of shell script
// when it is started for the given time from now, counted from 1. The script
// finds the real git in $program.
func scripted(t *testing.T, repo *gittest.Repo, start int, body string) *git.Repository {
	t.Helper()

	program, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	folder := gittest.TempDir(t)
	count := filepath.Join(folder, "count")

	// Finding the repository takes commands too, and they come before the file.
	writeScript(t, filepath.Join(folder, "git"), fmt.Sprintf(`program='%s'
if [ -e '%s' ]; then
printf x >> '%s'
if [ $(wc -c < '%s') -eq %d ]; then
%sfi
fi
exec "$program" "$@"
`, program, count, count, count, start, body))

	repository := discoverWith(t, repo, append(repo.Environ(), "PATH="+folder+string(os.PathListSeparator)+os.Getenv("PATH")))

	if err := os.WriteFile(count, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	return repository
}

// A failure of git says nothing about the name, so it neither refuses nor
// accepts it.
func TestResolveReportsFailedNameCheck(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, flag string
		// command is the one that fails.
		command int
	}{
		{"the name", "develop", 1},
		{"the name to suggest", "origin/main", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			repo, _ := onFeature(t, "")

			decision, err := Resolve(t.Context(), scripted(t, repo, test.command, "exit 3\n"), &test.flag, running)
			if failure, ok := errors.AsType[*git.CommandError](err); !ok || failure.ExitCode != 3 {
				t.Errorf("got %+v, %v, want git's own error", decision, err)
			}
		})
	}
}

// Whichever git command is running when the context ends, the error says so.
func TestResolveStopped(t *testing.T) {
	t.Parallel()

	for name, flag := range map[string]*string{"no flag": nil, "flag": new("develop"), "mistaken flag": new("origin/main")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, _ := onFeature(t, restOfFile)

			const enough = 20
			for command := 1; command <= enough; command++ {
				if reached := assertStopped(t, repo, flag, command); !reached {
					if command < 3 {
						t.Errorf("Resolve never ran command %d", command)
					}

					return
				}
			}

			t.Errorf("Resolve ran %d commands or more", enough)
		})
	}
}

// assertStopped ends the context during one of the commands that Resolve runs,
// counted from 1. It returns false when Resolve runs fewer.
func assertStopped(t *testing.T, repo *gittest.Repo, flag *string, command int) (reached bool) {
	t.Helper()

	started, release := pipe(t), pipe(t)
	repository := scripted(t, repo, command, fmt.Sprintf("echo started > '%s'\nexec cat '%s'\n", started.Name(), release.Name()))

	reason := errors.New("the test stopped it")
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)

	waiting, result := make(chan error, 1), make(chan error, 1)

	go func() {
		_, err := started.Read(make([]byte, 1))
		waiting <- err
	}()

	go func() {
		_, err := Resolve(ctx, repository, flag, running)
		result <- err
	}()

	select {
	case err := <-waiting:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-result:
		t.Logf("Resolve ended before command %d with: %v", command, err)

		// On macOS a read from a named pipe holds a thread that closing the pipe
		// does not free, so it has to be given something to read.
		if _, err := started.WriteString("over\n"); err != nil {
			t.Fatal(err)
		}

		if err := <-waiting; err != nil {
			t.Error(err)
		}

		return false
	}

	cancel(reason)

	if err := <-result; !errors.Is(err, reason) {
		t.Errorf("stopped during command %d: error is %v, want it to wrap the cause", command, err)
	}

	return true
}

// pipe makes a named pipe that is open at both ends, so that opening it never
// waits.
func pipe(t *testing.T) *os.File {
	t.Helper()

	path := filepath.Join(gittest.TempDir(t), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // The test made this path.
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = file.Close() })

	return file
}

// The branch is there, but its record is not one that git can read.
func TestResolveReportsDamagedRecord(t *testing.T) {
	t.Parallel()

	repo, commit := onFeature(t, "")
	repo.Write(".git/refs/remotes/origin/HEAD", "damaged\n")

	err := refusal(t, repo, nil)

	damaged, ok := errors.AsType[*RecordError](err)
	if !ok {
		t.Fatalf("error is %#v, want a RecordError", err)
	}

	assertMessage(t, err, `womm could not read the default branch recorded for origin, and needs it because the last commit has no womm.yml that sets "base":`+
		"\n"+damaged.Err.Error()+"\n"+`To go on without that record, set "base" in womm.yml and commit the file, or give the base with --base`)

	assertDecision(t, repo, new("develop"), &Decision{
		Head: git.Head{Commit: commit, Branch: "feature"}, Base: "develop", Source: SourceFlag,
	})
}

func TestResolveLongName(t *testing.T) {
	t.Parallel()

	const problem = `, from --base, cannot be the base: it is too long for the name of a branch. Write only the branch's name, such as "main"`

	repo, commit := onFeature(t, "")
	longest := strings.Repeat("a/", maxName/2-1) + "bb"

	assertDecision(t, repo, &longest, &Decision{
		Head: git.Head{Commit: commit, Branch: "feature"}, Base: longest, Source: SourceFlag,
	})

	// The last is longer than any argument of a program may be.
	for _, name := range []string{longest + "b", strings.Repeat("a/", 1<<20) + "b"} {
		assertMessage(t, refusal(t, repo, &name), `"`+strings.Repeat("a/", 50)+`"...`+problem)
	}
}

// However often a prefix is repeated, git is asked about two names at most.
func TestResolveRepeatedPrefix(t *testing.T) {
	t.Parallel()

	repo, _ := onFeature(t, "")
	flag := strings.Repeat("origin/", 20) + "main"

	_, err := Resolve(t.Context(), scripted(t, repo, 3, "exit 3\n"), &flag, running)
	if _, ok := errors.AsType[*NameError](err); !ok {
		t.Errorf("error is %v, want a NameError", err)
	}
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()

	// A process forked by another test while the file is open for writing would
	// hold it open too, and Linux refuses to run a file in that state.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil { //nolint:gosec // It has to be executable.
		t.Fatal(err)
	}
}

func TestResolveInLinkedWorktree(t *testing.T) {
	t.Parallel()

	repo, commit := onFeature(t, setting("feature"))
	worktree := repo.AddWorktree("other")
	worktree.Write(configFile, setting("develop"))
	second := worktree.Commit("third")

	assertDecision(t, worktree, nil, &Decision{
		Head: git.Head{Commit: second, Branch: "other"}, Base: "develop", Source: SourceFile,
	})
	assertDecision(t, repo, nil, &Decision{
		Head: git.Head{Commit: commit, Branch: "feature"}, Base: "feature", Source: SourceFile, Reason: ReasonOnBase,
	})
}

func TestResolveChangesNothing(t *testing.T) {
	t.Parallel()

	clone, _ := onFeature(t, restOfFile)
	worktree := clone.AddWorktree("other")

	for _, repo := range []*gittest.Repo{clone, worktree} {
		repo.MakeIndexStale("a.txt")
	}

	for _, repo := range []*gittest.Repo{clone, worktree} {
		repository := discover(t, repo)

		// The clone holds the git directory of the worktree too.
		gittest.AssertUnchanged(t, clone.Dir(), func() {
			gittest.AssertUnchanged(t, worktree.Dir(), func() {
				for _, flag := range []*string{nil, new("develop"), new("none"), new("a b"), new("@{-1}")} {
					_, err := Resolve(t.Context(), repository, flag, running)
					if _, refused := errors.AsType[*NameError](err); err != nil && !refused {
						t.Error(err)
					}
				}
			})
		})
	}
}
