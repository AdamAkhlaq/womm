package run_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/run"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
	"github.com/AdamAkhlaq/womm/internal/unsupported"
)

func TestChoose(t *testing.T) {
	t.Parallel()
	made.project.Do(func() { makeProject(t) })

	t.Run("a subject", chooseSubject)
	t.Run("an error", chooseError)
	t.Run("the working files", workingFiles)
	t.Run("an error of the working files", workingFilesError)
	t.Run("a check that is not there", unknownCheck)
	t.Run("HEAD moves", headMoves)
	t.Run("the project moves", projectMoves)
	t.Run("the fetch ends badly", fetchEndsBadly)
	t.Run("stopped", stopped)
	t.Run("not started", notStarted)
	t.Run("a merge result is tested", mergeResult)
	t.Run("git is still running", gitStillRuns)
	t.Run("marks and another error", marksHidesNoOtherError)
	t.Run("marks and requires", marksAndRequires)
	t.Run("marks and a stop", stoppedWithMarks)
}

func chooseSubject(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		head string
		base string
		gone bool
		// base is what the snapshot was merged into, and commit is what is tested.
		// Without a commit it is a new merge.
		wantCommit, wantBase string
		wantReason           base.Reason
		wantParallel         int
		wantChecks           string
	}{
		"exact on a detached HEAD": {
			head: made.commits["feature"], wantCommit: "feature", wantReason: base.ReasonDetached, wantParallel: 3, wantChecks: "unit",
		},
		"exact on the base branch": {
			head: onBranch("main"), wantCommit: "main", wantReason: base.ReasonOnBase, wantParallel: 1, wantChecks: "unit",
		},
		"exact with no base": {
			head: onBranch("feature"), base: "none", wantCommit: "feature", wantReason: base.ReasonNoBase, wantParallel: 3, wantChecks: "unit",
		},
		"merge into a fresh base": {
			head: onBranch("feature"), wantBase: "origin/main", wantParallel: 3, wantChecks: "unit from-base",
		},
		"the commit contains its base": {
			head: onBranch("feature"), base: "start", wantCommit: "feature", wantBase: "origin/start", wantParallel: 3, wantChecks: "unit",
		},
		"origin is gone": {
			head: onBranch("feature"), gone: true, wantCommit: "feature", wantBase: "main", wantParallel: 3, wantChecks: "unit",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := copyAt(t, test.head)
			if test.base != "" {
				p.options.Base = &test.base
			}

			if test.gone {
				p.withoutOrigin(t)
			}

			p.assertUnchanged(t, func() {
				subject, err := run.Choose(t.Context(), &p.options)
				if err != nil {
					t.Fatal(err)
				}

				assertSnapshot(t, subject, test.wantCommit, test.wantBase)

				if got := subject.Decision.Reason; got != test.wantReason {
					t.Errorf("the reason is %q, want %q", got, test.wantReason)
				}

				if (subject.StaleBase != nil) != test.gone {
					t.Errorf("the base is stale because of %v, and that origin is gone is %t", subject.StaleBase, test.gone)
				}

				if got := checks(subject.Config); subject.Config.Parallel == nil || *subject.Config.Parallel != test.wantParallel || got != test.wantChecks {
					t.Errorf("the config is %+v, want parallel %d and the checks %s", subject.Config, test.wantParallel, test.wantChecks)
				}

				// The first file asks for no version of womm.
				if got := subject.Config.RequiresUnchecked; got != (test.wantParallel == 3) {
					t.Errorf("RequiresUnchecked = %t with parallel %d", got, test.wantParallel)
				}

				assertUsable(t, subject, p)
				p.assertHeldUntilReleased(t, subject)
			})
		})
	}
}

func assertSnapshot(t *testing.T, subject *run.Subject, wantCommit, wantBase string) {
	t.Helper()

	got := subject.Snapshot
	if got.Base != made.commits[wantBase] {
		t.Errorf("the base is %q, want %q, which is %s", got.Base, made.commits[wantBase], wantBase)
	}

	if wantCommit != "" {
		if got.Kind != snapshot.Exact || got.Commit != made.commits[wantCommit] || !got.OwnFiles {
			t.Errorf("the snapshot is %+v, want exactly %s, which is %s", got, made.commits[wantCommit], wantCommit)
		}

		return
	}

	parents, err := subject.Store.Run(t.Context(), &git.Command{Args: []string{"rev-parse", got.Commit + "^1", got.Commit + "^2"}})
	if want := got.Base + "\n" + subject.Decision.Head.Commit + "\n"; err != nil || string(parents) != want {
		t.Errorf("the parents are %q, %v, want %q", parents, err, want)
	}

	if got.Kind != snapshot.Merged || got.OwnFiles {
		t.Errorf("the snapshot is %+v, want a merge result", got)
	}
}

func checks(settings *config.Config) string {
	names := make([]string, 0, len(settings.Checks))
	for i := range settings.Checks {
		names = append(names, settings.Checks[i].Name)
	}

	return strings.Join(names, " ")
}

// assertUsable checks what the making of the clean copy needs besides the
// snapshot.
func assertUsable(t *testing.T, subject *run.Subject, p *project) {
	t.Helper()

	if subject.Git == nil || subject.Project.Root != p.repo.Dir() {
		t.Errorf("git is %v and the project %+v, want the one at %s", subject.Git, subject.Project, p.repo.Dir())
	}

	if path, err := subject.Storage.LockPath(); err != nil || path != p.lockPath(t) {
		t.Errorf("the storage has the lock %q, %v, want that of the working folder", path, err)
	}
}

func (p *project) assertHeldUntilReleased(t *testing.T, subject *run.Subject) {
	t.Helper()

	// What a second Choose makes of that is in TestAttemptBesideAnother.
	if _, err := lock.Acquire(p.lockPath(t)); !isA[*lock.HeldError](err) {
		t.Errorf("the lock is not held: %v", err)
	}

	for range 2 {
		if err := subject.Release(); err != nil {
			t.Error(err)
		}
	}

	p.assertLockFree(t)
}

func chooseError(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		branch, base  string
		version       string
		change        func(p *project, t *testing.T)
		want          func(error) bool
		wantCode      int
		wantUnchecked bool
		wantText      []string
	}{
		"the base is no branch name": {branch: "feature", base: "origin/main", want: isA[*base.NameError], wantCode: 2},
		"origin lacks the base":      {branch: "feature", base: "missing", want: is(snapshot.ErrNoSuchBranch), wantCode: 2},
		"no base at all":             {branch: "feature", base: "missing", change: (*project).withoutOrigin, want: is(snapshot.ErrNoBase), wantCode: 4},
		"a conflict":                 {branch: "conflict", want: is(snapshot.ErrConflict), wantCode: 4},
		"no shared history":          {branch: "apart", want: is(snapshot.ErrNoSharedHistory), wantCode: 4},
		"a broken file at HEAD":      {branch: "broken", want: isA[*base.FileError], wantCode: 2, wantUnchecked: true},
		"a newer womm is needed at HEAD": {
			branch: "feature", version: "v1.0.0", want: isA[*base.FileError], wantCode: 2, wantText: []string{"9.0.0"},
		},
		"a newer womm is needed": {
			branch: "feature", base: "none", version: "v1.0.0", want: isA[*run.ConfigError], wantCode: 2, wantText: []string{"9.0.0"},
		},
		"a broken file": {
			branch: "broken", base: "none", want: isA[*config.ParseError], wantCode: 2, wantUnchecked: true,
			wantText: []string{"womm.yml in commit " + made.commits["broken"], "womm.yml:3:", "not from your working files"},
		},
		"no file": {
			branch: "early", base: "none", want: is(git.ErrFileNotInCommit), wantCode: 2,
			wantText: []string{"womm.yml in commit " + made.commits["early"], "Add it, commit it"},
		},
		"no file in the merge result": {
			branch: "early", base: "old", want: is(git.ErrFileNotInCommit), wantCode: 2,
			wantText: []string{"merging commit " + made.commits["early"] + " into its base " + made.commits["origin/old"], "--base none"},
		},
		"a link":              {branch: "link", base: "none", want: is(git.ErrNotRegularFile), wantCode: 2},
		"a large file":        {branch: "large", base: "none", want: isA[*config.ParseError], wantCode: 2},
		"a huge file":         {branch: "huge", base: "none", want: isA[*run.ConfigError], wantCode: 2, wantText: []string{"far too large"}},
		"a submodule":         {branch: "modules", base: "none", want: isA[*unsupported.ContentError], wantCode: 4, wantText: []string{"womm cannot test commit ", "library"}},
		"a submodule of base": {branch: "feature", base: "modules", want: isA[*unsupported.ContentError], wantCode: 4, wantUnchecked: true, wantText: []string{"womm cannot test commit ", "library"}},
		"a lost file":         {branch: "feature", base: "none", change: (*project).loseFile, want: is(snapshot.ErrIncompleteCommit), wantCode: 4},
		"a damaged file":      {branch: "feature", base: "none", change: (*project).damageFile, want: isA[*git.CommandError], wantCode: 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := copyAt(t, onBranch(test.branch))
			if test.base != "" {
				p.options.Base = &test.base
			}

			if test.version != "" {
				p.options.Version = test.version
			}

			if test.change != nil {
				test.change(p, t)
			}

			p.assertUnchanged(t, func() {
				subject, err := run.Choose(t.Context(), &p.options)
				if subject != nil || !test.want(err) || run.ExitCode(err) != test.wantCode {
					t.Fatalf("Choose = %v, %v (%T), with the exit code %d, want another error or %d", subject, err, err, run.ExitCode(err), test.wantCode)
				}

				if got := run.RequiresUnchecked(err); got != test.wantUnchecked {
					t.Errorf("RequiresUnchecked = %t, want %t", got, test.wantUnchecked)
				}

				for _, want := range test.wantText {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %v, want it to contain %q", err, want)
					}
				}
			})
			p.assertLockFree(t)
		})
	}
}

// The commit at HEAD, its womm.yml and its base do not matter to the working files.
func workingFiles(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		branch string
		change func(p *project, t *testing.T)
	}{
		"on a branch":                           {branch: "feature"},
		"on a detached HEAD":                    {branch: "conflict", change: (*project).detach},
		"a broken file at HEAD, origin is gone": {branch: "broken", change: (*project).withoutOrigin},
		"no file at HEAD, HEAD moves":           {branch: "early", change: (*project).moveHead},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := copyAt(t, onBranch(test.branch))
			if test.change != nil {
				test.change(p, t)
			}

			// The base would be refused if anything looked at it.
			p.options.WorkInProgress, p.options.Base, p.options.Only = true, new("origin/main"), []string{"working-folder"}

			subject, err := run.Choose(t.Context(), &p.options)
			if err != nil {
				t.Fatal(err)
			}

			head := made.commits[test.branch]
			if got := subject.Snapshot; got.Kind != snapshot.WorkInProgress || got.OwnFiles || got.Base != "" || got.Commit == head || subject.StaleBase != nil {
				t.Errorf("the snapshot is %+v", got)
			}

			if want := (base.Decision{Head: git.Head{Commit: head, Branch: subject.Decision.Head.Branch}}); *subject.Decision != want {
				t.Errorf("the decision is %+v, want nothing but HEAD at %s", subject.Decision, head)
			}

			if *subject.Config.Parallel != 99 || checks(subject.Config) != "working-folder" {
				t.Errorf("the config is %+v, want that of the working files", subject.Config)
			}

			p.assertHeldUntilReleased(t, subject)
		})
	}
}

func (p *project) detach(t *testing.T) {
	t.Helper()
	p.repo.Write(".git/HEAD", p.repo.Git("rev-parse", "HEAD")+"\n")
}

func workingFilesError(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		// content is that of womm.yml, and a link for "link" or no file if it is empty.
		content, only, branch string
		want                  func(error) bool
		wantCode              int
		wantText              string
	}{
		"an unknown check": {content: workFile, only: "unit", want: isA[*run.UnknownCheckError], wantCode: 2, wantText: "Its checks are: working-folder. Give `--only` one of these names"},
		"a broken file":    {content: "version: 1\ncheck: []\n", want: isA[*config.ParseError], wantCode: 2, wantText: "as it is in your working files:\nwomm.yml:"},
		"a huge file":      {content: strings.Repeat("#", largest+1), want: isA[*run.ConfigError], wantCode: 2, wantText: "your working files:\nthe file is far too large"},
		"no file":          {want: is(git.ErrFileNotInCommit), wantCode: 2, wantText: "your working files:\nthere is no such file, or git ignores it"},
		"a link":           {content: "link", want: is(git.ErrNotRegularFile), wantCode: 2, wantText: "your working files:\nit is not a regular file"},
		"no commit":        {content: workFile, branch: "none", want: is(git.ErrNoCommits), wantCode: 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := copyAt(t, onBranch(cmp.Or(test.branch, "feature")))
			p.options.WorkInProgress = true

			if test.only != "" {
				p.options.Only = []string{test.only}
			}

			path := filepath.Join(p.repo.Dir(), "womm.yml")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}

			switch test.content {
			case "":
			case "link":
				if err := os.Symlink("src/a.txt", path); err != nil {
					t.Fatal(err)
				}
			default:
				p.repo.Write("womm.yml", test.content)
			}

			subject, err := run.Choose(t.Context(), &p.options)
			if subject != nil || !test.want(err) || run.ExitCode(err) != test.wantCode || !strings.Contains(err.Error(), test.wantText) {
				t.Fatalf("Choose = %v, %v, with the exit code %d, want another error, %d or %q", subject, err, run.ExitCode(err), test.wantCode, test.wantText)
			}

			// The advice for a commit has both.
			if test.wantCode == 2 && (strings.Contains(err.Error(), "commit it") || strings.Contains(err.Error(), "from the commit")) {
				t.Errorf("error = %v, which asks for a commit", err)
			}

			p.assertLockFree(t)
		})
	}
}

func unknownCheck(t *testing.T) {
	t.Parallel()

	for _, names := range [][]string{{"unit", "e2e", "lint"}, {"e2e"}, {""}} {
		p := copyAt(t, onBranch("feature"))
		p.options.Base, p.options.Only = new("none"), names

		subject, err := run.Choose(t.Context(), &p.options)

		problem, ok := errors.AsType[*run.UnknownCheckError](err)
		if subject != nil || !ok || run.ExitCode(err) != 2 || !run.RequiresUnchecked(err) {
			t.Fatalf("%q: Choose = %v, %v (%T), with the exit code %d", names, subject, err, err, run.ExitCode(err))
		}

		text := fmt.Sprintf("no check named %q. Its checks are: unit. ", problem.Name)
		if first := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == "unit" })[0]; problem.Name != first || !strings.Contains(err.Error(), text) || !strings.HasSuffix(err.Error(), "so commit a check that you have just added") {
			t.Errorf("%q: error = %v, want it to contain %q", names, err, text)
		}

		p.assertLockFree(t)
	}
}

func is(target error) func(error) bool {
	return func(err error) bool { return errors.Is(err, target) }
}

func isA[E error](err error) bool {
	_, ok := errors.AsType[E](err)

	return ok
}

// moveHead makes HEAD lead to another branch just after womm has read it.
func (p *project) moveHead(t *testing.T) {
	t.Helper()

	// This is the first command after that.
	p.useStandIn(t, " --show-object-format ", "echo '"+onBranch("conflict")+"' >'"+filepath.Join(p.repo.Dir(), ".git", "HEAD")+"'")
}

func headMoves(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ base, wantCommit, wantBase string }{
		"exact": {base: "none", wantCommit: "feature"},
		"merge": {base: "main", wantBase: "origin/main"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := copyAt(t, onBranch("feature"))
			p.options.Base = &test.base
			p.moveHead(t)

			subject, err := run.Choose(t.Context(), &p.options)
			if err != nil {
				t.Fatal(err)
			}

			if moved := p.repo.Git("rev-parse", "HEAD"); moved != made.commits["conflict"] {
				t.Fatalf("HEAD is %s and has not moved", moved)
			}

			if want := (git.Head{Commit: made.commits["feature"], Branch: "feature"}); subject.Decision.Head != want {
				t.Errorf("HEAD was %+v, want %+v", subject.Decision.Head, want)
			}

			assertSnapshot(t, subject, test.wantCommit, test.wantBase)

			if *subject.Config.Parallel != 3 {
				t.Errorf("the config is %+v, want that of the first commit", subject.Config)
			}

			if err := subject.Release(); err != nil {
				t.Error(err)
			}
		})
	}
}

// The link that womm was started through leads to another repository when the base
// is fetched. That must not look like an origin that cannot be reached.
func projectMoves(t *testing.T) {
	t.Parallel()

	p, other := copyAt(t, onBranch("feature")), copyAt(t, onBranch("feature"))
	link := filepath.Join(gittest.TempDir(t), "link")

	if err := os.Symlink(p.repo.Dir(), link); err != nil {
		t.Fatal(err)
	}

	p.options.Dir = link
	p.useStandIn(t, " config --null --list ", "/bin/rm '"+link+"'; /bin/ln -s '"+other.repo.Dir()+"' '"+link+"'")

	subject, err := run.Choose(t.Context(), &p.options)
	if subject != nil || !errors.Is(err, git.ErrMoved) || run.ExitCode(err) != 4 {
		t.Errorf("Choose = %v, %v, want git.ErrMoved", subject, err)
	}

	p.assertLockFree(t)
}

// Processes that cannot be stopped would hold the test up for ten seconds, so the
// errors are made here. Each base is otherwise good.
func fetchEndsBadly(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		err, want error
	}{
		"something still runs": {err: fmt.Errorf("fetching: %w", git.ErrStillRunning), want: git.ErrStillRunning},
		"the project moved":    {err: fmt.Errorf("fetching: %w", git.ErrMoved), want: git.ErrMoved},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := copyAt(t, onBranch("feature"))
			fetch := func(*snapshot.Store, context.Context, string) (snapshot.Base, error) {
				return snapshot.Base{Commit: made.commits["main"]}, test.err
			}

			subject, err := run.ChooseFetching(t.Context(), &p.options, fetch)
			if subject != nil || !errors.Is(err, test.want) || run.ExitCode(err) != 4 {
				t.Errorf("Choose = %v, %v, with the exit code %d, want %v and 4", subject, err, run.ExitCode(err), test.want)
			}

			p.assertLockFree(t)
		})
	}
}

var errEnded = errors.New("ended by the test")

func stopped(t *testing.T) {
	t.Parallel()

	started := filepath.Join(gittest.TempDir(t), "started")
	if err := syscall.Mkfifo(started, 0o600); err != nil {
		t.Fatal(err)
	}

	// Every run uses the same storage, so that each trips over what an earlier one
	// left behind.
	p := copyAt(t, onBranch("feature"))
	p.options.Base = new(gittest.Branch)

	p.assertUnchanged(t, func() {
		for _, step := range []string{
			" version ", " --is-bare-repository ", " worktree list ", " --show-object-format ", " init ", " fetch ",
			" merge-tree ", " commit-tree ",
		} {
			p.stopAt(t, started, step, true)
		}

		// What comes after the snapshot is the same without a base, and starts less git.
		p.options.Base = new("none")

		for _, step := range []string{" cat-file -s ", " cat-file blob ", " --quiet --no-walk "} {
			p.stopAt(t, started, step, true)
		}

		p.stopAt(t, started, " cat-file blob ", false) // As the two below.

		p.options.Base = new(gittest.Branch)

		// These are the steps in which the context is passed on by different code. The
		// linter does not see one that is cut off from its cancellation.
		for _, step := range []string{" worktree list ", " fetch "} {
			p.stopAt(t, started, step, false)
		}

		p.options.Environ = p.repo.Environ()
		p.options.StopNow = nil

		subject, err := run.Choose(t.Context(), &p.options)
		if err != nil {
			t.Fatal(err)
		}

		assertSnapshot(t, subject, "", "origin/main")

		if subject.StaleBase != nil {
			t.Errorf("the base is stale: %v", subject.StaleBase)
		}

		if err := subject.Release(); err != nil {
			t.Error(err)
		}
	})
}

// waitFor waits until something is written to a pipe.
func waitFor(path string) error {
	pipe, err := os.Open(path) //nolint:gosec // The test chose this path.
	if err != nil {
		return err
	}
	defer func() { _ = pipe.Close() }()

	_, err = pipe.Read(make([]byte, 1))

	return err
}

// stopAt tells womm to stop while a git command runs.
func (p *project) stopAt(t *testing.T, started, step string, byChannel bool) {
	t.Helper()

	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	finished := filepath.Join(t.TempDir(), "finished")
	p.useStandIn(t, step, fmt.Sprintf("%s='%s' %s='%s' exec '%s'", startedVariable, started, finishedVariable, finished, program))

	stop := make(chan struct{})
	p.options.StopNow = stop

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)

	go func() {
		// If git never comes here, Choose succeeds and the test fails.
		if waitFor(started) != nil {
			return
		}

		if byChannel {
			close(stop)
		} else {
			cancel(errEnded)
		}
	}()

	subject, err := run.Choose(ctx, &p.options)
	if subject != nil || !errors.Is(err, git.ErrStopped) || run.ExitCode(err) != 130 {
		t.Fatalf("stopped at %q, by the channel: %t: Choose = %v, %v, want git.ErrStopped", step, byChannel, subject, err)
	}

	if _, unfinished := os.Lstat(finished); unfinished == nil {
		t.Fatalf("stopped at %q, by the channel: %t: git was left to finish", step, byChannel)
	}

	if errors.Is(err, errEnded) == byChannel {
		t.Errorf("stopped at %q, by the channel: %t: error = %v, want the context's cause if it ended", step, byChannel, err)
	}

	p.assertLockFree(t)

	left, err := filepath.Glob(filepath.Join(p.options.CacheDir, "womm", "v*", "*", "*", "git.new-*"))
	if err != nil || len(left) > 0 {
		t.Errorf("stopped at %q: %q was left behind, %v", step, left, err)
	}
}

// These runs do not come as far as the lock.
func notStarted(t *testing.T) {
	t.Parallel()

	p := copyAt(t, onBranch("feature"))
	outside := gittest.TempDir(t)
	ended, cancel := context.WithCancelCause(t.Context())
	cancel(errEnded)

	closed := make(chan struct{})
	close(closed)

	for name, test := range map[string]struct {
		ctx      context.Context //nolint:containedctx // It belongs to the case.
		change   func(options *run.Options)
		want     []error
		wantCode int
	}{
		"no git":        {change: func(o *run.Options) { o.Environ = nil }, want: []error{git.ErrNotInstalled}, wantCode: 4},
		"no repository": {change: func(o *run.Options) { o.Dir = outside }, want: []error{git.ErrNotRepository}, wantCode: 4},
		"no cache folder": {
			change: func(o *run.Options) { o.CacheDir = filepath.Join(p.repo.Dir(), "cache") }, want: []error{storage.ErrInsideProject}, wantCode: 4,
		},
		"no git, and the context has ended": {
			ctx: ended, change: func(o *run.Options) { o.Environ = nil }, want: []error{git.ErrStopped, errEnded, git.ErrNotInstalled}, wantCode: 130,
		},
		"no git, and the channel is closed": {
			change: func(o *run.Options) { o.Environ, o.StopNow = nil, closed }, want: []error{git.ErrStopped, git.ErrNotInstalled}, wantCode: 130,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			options := p.options
			test.change(&options)

			ctx := test.ctx
			if ctx == nil {
				ctx = t.Context()
			}

			subject, err := run.Choose(ctx, &options)
			if subject != nil || run.ExitCode(err) != test.wantCode || slices.ContainsFunc(test.want, func(want error) bool { return !errors.Is(err, want) }) {
				t.Errorf("Choose = %v, %v, with the exit code %d, want %v and %d", subject, err, run.ExitCode(err), test.want, test.wantCode)
			}
		})
	}
}

func TestExitCode(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		err  error
		want int
	}{
		{nil, 4},
		{errors.New("something new"), 4},
		{git.ErrStillRunning, 4},
		{git.ErrMoved, 4},
		{&git.CommandError{ExitCode: 1}, 4},
		{context.DeadlineExceeded, 4},
		{git.ErrStopped, 130},
		{context.Canceled, 130},
		{errors.Join(git.ErrStopped, git.ErrStillRunning), 130},
		{fmt.Errorf("%w: %w", snapshot.ErrNoSuchBranch, git.ErrStopped), 130},
		{errors.Join(&base.NameError{}, errors.New("the lock could not be released")), 2},
		{&base.FileError{Err: git.ErrNotRegularFile}, 2},
		{&base.RecordError{Err: &git.CommandError{ExitCode: 128}}, 2},
		{base.ErrNoBase, 2},
		{&run.UnknownCheckError{}, 2},
		{snapshot.ErrNotBranchName, 2},
		{snapshot.ErrNoSuchBranch, 2},
		{snapshot.ErrBranchNotCommit, 2},
	} {
		if got := run.ExitCode(test.err); got != test.want {
			t.Errorf("ExitCode(%v) = %d, want %d", test.err, got, test.want)
		}
	}
}
