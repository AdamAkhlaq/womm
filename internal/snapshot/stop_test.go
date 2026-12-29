package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
)

var errEnded = errors.New("ended by the test")

// openedToStop returns a project's store whose git stops when the channel is
// closed.
func openedToStop(t *testing.T, repo *gittest.Repo, cacheDir string, stop <-chan struct{}, environ ...string) (*opening, *Store) {
	t.Helper()

	run, err := prepare(t.Context(), append(repo.Environ(), environ...), cacheDir, repo.Dir(), git.StopNow(stop))
	if err != nil {
		t.Fatal(err)
	}

	store := run.opened(t)

	return run, store
}

const (
	byChannel = 1 << iota
	byContext
	// channelFirst is for both, which otherwise come in the other order.
	channelFirst
)

// tell tells womm to stop, in the given way.
func tell(by int, stop chan struct{}, cancel context.CancelCauseFunc) {
	if by&channelFirst != 0 {
		close(stop)
	}

	if by&byContext != 0 {
		cancel(errEnded)
	}

	if by&byChannel != 0 && by&channelFirst == 0 {
		close(stop)
	}
}

func TestFetchBaseThatIsStoppedIsNoBase(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	origin, project := cloned(t)
	next := addFile(origin, "next")
	cacheDir := t.TempDir()

	// Every case uses this store, and none of them may leave anything in it.
	prepared(t, project, cacheDir).opened(t)

	pipe := filepath.Join(t.TempDir(), "pipe")
	makePipe(t, pipe)

	// This waits for the test to read the pipe, and then to be stopped. It ends by
	// itself in case the test does not live to do that.
	fake := script(t, "git", "[ -n \"$WOMM_TEST_AT\" ] && case \" $* \" in *\"$WOMM_TEST_AT\"*) echo started >'"+pipe+"'; exec /bin/sleep 30 ;; esac\nexec '"+installed+"' \"$@\"\n")

	for _, test := range []struct {
		// at is the command that runs when womm is told to stop. Without one that
		// happens before the fetch.
		at, name string
		by       int
	}{
		{at: "", by: byChannel},
		{at: "", by: byContext},
		{at: " check-ref-format ", by: byChannel},
		{at: " refs/remotes/origin/main^", by: byChannel},
		{at: " remote.origin.url ", by: byChannel},
		{at: " config --null --list ", by: byChannel},
		{at: " " + baseRefs, by: byChannel},
		{at: " init ", by: byChannel},
		{at: " HEAD^", by: byChannel},
		{at: " fetch ", by: byChannel},
		{at: " fetch ", by: byContext},
		{at: " fetch ", by: byContext | byChannel},
		{at: " fetch ", by: byChannel | channelFirst | byContext},
		{at: " ls-remote ", by: byChannel, name: "missing"},
		// The fetch has just ended.
		{at: " " + tipRef + "^", by: byChannel},
		{at: " --missing=print ", by: byChannel},
		{at: " update-ref ", by: byChannel},
	} {
		name := test.name
		if name == "" {
			name = "main"
		}

		what := fmt.Sprintf("at %q, by %b", test.at, test.by)
		stop := make(chan struct{})
		run, store := openedToStop(t, project, cacheDir, stop, "PATH="+filepath.Dir(fake), "WOMM_TEST_AT="+test.at)
		ctx, cancel := context.WithCancelCause(t.Context())

		if test.at == "" {
			tell(test.by, stop, cancel)
		} else {
			go func() {
				// If git never comes here, the fetch succeeds and the test fails.
				if content, err := os.ReadFile(pipe); err == nil && string(content) == "started\n" { //nolint:gosec // The test chose this path.
					tell(test.by, stop, cancel)
				}
			}()
		}

		base, err := store.FetchBase(ctx, name)
		if !errors.Is(err, git.ErrStopped) || base != (Base{}) {
			t.Fatalf("%s: FetchBase = %+v, %v, want git.ErrStopped and no base", what, base, err)
		}

		// When the channel comes first, git can have ended before the context.
		if caused := errors.Is(err, errEnded); test.by&channelFirst == 0 && caused != (test.by&byContext != 0) {
			t.Errorf("%s: error = %v, which gives the context's cause: %t", what, err, caused)
		}

		if strings.Contains(err.Error(), "origin did not send") || strings.Count(err.Error(), errEnded.Error()) > 1 {
			t.Errorf("%s: error = %v, which speaks of the limit or repeats itself", what, err)
		}

		cancel(nil)
		assertOnlyStore(t, run.snapshots)
	}

	store := prepared(t, project, cacheDir).opened(t)
	if got := references(t, store); got != "" {
		t.Errorf("the store has the references %q, want none", got)
	}

	assertFresh(t, store, "main", next)
}

// The errors are made here, because most of these need two things to happen at
// the same moment.
func TestWhatFollowsFromFailedFetch(t *testing.T) {
	t.Parallel()

	_, project := cloned(t)
	last := project.Git("rev-parse", "HEAD")
	stop := make(chan struct{})
	_, stoppedStore := openedToStop(t, project, t.TempDir(), stop)

	close(stop)

	store := opened(t, project)
	failure := errors.New("the fetch failed")
	limit := errors.New("the limit passed")
	running := fmt.Errorf("git: %w", git.ErrStillRunning)
	stoppedGit := fmt.Errorf("git: %w", git.ErrStopped)
	moved := fmt.Errorf("git: %w", git.ErrMoved)

	for name, test := range map[string]struct {
		store        *Store
		err          error
		ended, limit bool
		// Without any of these the base is the older one, for the reason stale.
		want  []error
		stale error
	}{
		"failed":                               {store: store, err: failure, stale: failure},
		"failed when the limit passed":         {store: store, err: failure, limit: true, stale: limit},
		"stopped by the limit":                 {store: store, err: stoppedGit, limit: true, stale: limit},
		"stopped by the channel":               {store: store, err: stoppedGit, want: []error{git.ErrStopped}},
		"failed when the context ended":        {store: store, err: failure, ended: true, want: []error{git.ErrStopped, errEnded}},
		"no branch when the context ended":     {store: store, err: ErrNoSuchBranch, ended: true, want: []error{git.ErrStopped, errEnded}},
		"limit and context":                    {store: store, err: stoppedGit, limit: true, ended: true, want: []error{git.ErrStopped, errEnded}},
		"failed when the channel was closed":   {store: stoppedStore, err: failure, want: []error{git.ErrStopped}},
		"limit when the channel was closed":    {store: stoppedStore, err: stoppedGit, limit: true, want: []error{git.ErrStopped}},
		"still running":                        {store: store, err: running, want: []error{git.ErrStillRunning}},
		"still running after the limit":        {store: store, err: errors.Join(stoppedGit, running), limit: true, want: []error{git.ErrStillRunning}},
		"still running when the context ended": {store: store, err: errors.Join(stoppedGit, running), ended: true, want: []error{git.ErrStillRunning, git.ErrStopped, errEnded}},
		"still running, with the cause":        {store: store, err: errors.Join(fmt.Errorf("git: %w (%w)", git.ErrStopped, errEnded), running), ended: true, want: []error{git.ErrStillRunning, git.ErrStopped, errEnded}},
		"moved":                                {store: store, err: moved, want: []error{git.ErrMoved}},
		"moved when the limit passed":          {store: store, err: moved, limit: true, want: []error{git.ErrMoved}},
		"moved when the context ended":         {store: store, err: moved, ended: true, want: []error{git.ErrStopped, errEnded}},
		"no such branch":                       {store: store, err: ErrNoSuchBranch, want: []error{ErrNoSuchBranch}},
		"a branch without a commit":            {store: store, err: ErrBranchNotCommit, want: []error{ErrBranchNotCommit}},
	} {
		ctx, cancel := context.WithCancelCause(t.Context())
		limited, cancelLimited := context.WithCancelCause(ctx)

		if test.limit {
			cancelLimited(limit)
		}

		if test.ended {
			cancel(errEnded)
		}

		if isGit := errors.Is(test.err, git.ErrStopped) || errors.Is(test.err, git.ErrStillRunning) || errors.Is(test.err, git.ErrMoved); isGit {
			test.err = explain(test.err, nil)
		}

		base, err := test.store.fallBack(ctx, limited, "main", test.err)

		for _, want := range test.want {
			if !errors.Is(err, want) || base != (Base{}) || strings.Count(err.Error(), want.Error()) != 1 {
				t.Errorf("%s: %+v, %v, want the error %v once and no base", name, base, err, want)
			}
		}

		if errors.Is(err, git.ErrStopped) && !errors.Is(err, git.ErrStillRunning) && strings.Contains(err.Error(), "git: ") {
			t.Errorf("%s: error = %v, which names a git command", name, err)
		}

		if test.want == nil && (err != nil || base.Commit != last || !errors.Is(base.Stale, test.stale)) {
			t.Errorf("%s: %+v, %v, want %s, stale because %v", name, base, err, last, test.stale)
		}

		cancelLimited(nil)
		cancel(nil)
	}

	for _, err := range []error{running, stoppedGit, moved} {
		if explained := explain(err, nil); !isNoAnswer(explained) || !isFinal(explained) {
			t.Errorf("%v is taken for an answer from git", err)
		}
	}

	answer := explain(&git.CommandError{ExitCode: 1, Stderr: "no"}, nil)
	if isNoAnswer(answer) || isFinal(answer) || isNoAnswer(nil) {
		t.Error("a failure is not taken for an answer from git")
	}

	if store.fetchLimit != time.Minute {
		t.Errorf("the limit is %s", store.fetchLimit)
	}
}

// Something is really left in git's process group here, which takes the ten
// seconds that internal/git allows it. So all fetches go on at once, and in one
// test, which leaves the other processors to other tests.
func TestFetchBaseAfterWhichSomethingStillRuns(t *testing.T) {
	t.Parallel()

	installed, lookErr := exec.LookPath("git")
	self, selfErr := os.Executable()

	if err := errors.Join(lookErr, selfErr); err != nil {
		t.Fatal(err)
	}

	origin, project := cloned(t)
	addFile(origin, "next")
	write(t, filepath.Join(origin.Dir(), ".git", "refs", "heads", "folder"), origin.Git("rev-parse", "HEAD^{tree}")+"\n")

	held := filepath.Join(t.TempDir(), "held")
	openPipe(t, held)

	started := filepath.Join(t.TempDir(), "started")
	makePipe(t, started)

	// This happens once in each fetch, so a second attempt would succeed. The
	// helper has left the group when the reading ends. Git never stops what a
	// fetch leaves behind, so the command that asks origin has to be stopped.
	fake := script(t, "git", `case " $* " in *"$WOMM_TEST_AT"*) if mkdir "$WOMM_TEST_ONCE" 2>/dev/null; then
	(`+leaveVariable+`='`+held+`' '`+self+`' </dev/null 2>/dev/null &) | read -r left || exit 1
	case " $* " in *" ls-remote "*) echo started >'`+started+`'; exec /bin/sleep 30 ;; esac
fi ;; esac
exec '`+installed+`' "$@"
`)

	var group sync.WaitGroup

	for at, name := range map[string]string{
		" refs/remotes/origin/main^": "main",
		" --quiet " + baseRefs:       "main",
		" HEAD^":                     "main",
		" " + tipRef + "^":           "folder",
		" --missing=print ":          "main",
		" update-ref ":               "main",
		" ls-remote ":                "missing",
	} {
		stop := make(chan struct{})
		_, store := openedToStop(t, project, t.TempDir(), stop,
			"PATH="+filepath.Dir(fake)+":/usr/bin:/bin", "WOMM_TEST_AT="+at, "WOMM_TEST_ONCE="+filepath.Join(t.TempDir(), "once"))

		if at == " ls-remote " {
			go func() {
				if content, err := os.ReadFile(started); err == nil && string(content) == "started\n" { //nolint:gosec // The test chose this path.
					close(stop)
				}
			}()
		}

		group.Go(func() {
			if base, err := store.FetchBase(t.Context(), name); !errors.Is(err, git.ErrStillRunning) || base != (Base{}) {
				t.Errorf("at %q: FetchBase = %+v, %v, want git.ErrStillRunning and no base", at, base, err)
			}
		})
	}

	group.Wait()
}

func TestFetchBaseWhenProjectMoves(t *testing.T) {
	t.Parallel()

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		// turn is the command that finds the link turned to another repository when
		// it ends, and back the one that turns it back. Without a command to turn it,
		// that happens before the fetch.
		turn, back string
		// gone is for an origin that does not answer.
		gone bool
	}{
		"before":                     {},
		"at the project's copy":      {turn: " refs/remotes/origin/main^"},
		"at the address":             {turn: " remote.origin.url "},
		"at the settings, and back":  {turn: " config --null --list ", back: " " + baseRefs},
		"at HEAD, and back":          {turn: " HEAD^", back: " fetch "},
		"after the fetch has failed": {turn: " ls-remote ", gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			other, _ := committed(t)
			addFile(origin, "next")

			if test.gone {
				project.Git("config", "remote.origin.url", origin.Dir()+"-moved")
			}

			link := filepath.Join(gittest.TempDir(t), "link")
			if err := os.Symlink(project.Dir(), link); err != nil {
				t.Fatal(err)
			}

			turn := func(command, folder string) string {
				return "[ -n \"" + command + "\" ] && case \" $* \" in *'" + command + "'*) ln -sfn '" + folder + "' '" + link + "' ;; esac\n"
			}
			fake := script(t, "git", turn(test.back, project.Dir())+turn(test.turn, other.Dir())+"exec '"+installed+"' \"$@\"\n")

			run, err := prepare(t.Context(), append(project.Environ(), "PATH="+filepath.Dir(fake)+":/usr/bin:/bin"), t.TempDir(), link)
			if err != nil {
				t.Fatal(err)
			}

			store := run.opened(t)

			if test.turn == "" {
				if turnErr := errors.Join(os.Remove(link), os.Symlink(other.Dir(), link)); turnErr != nil {
					t.Fatal(turnErr)
				}
			}

			base, err := store.FetchBase(t.Context(), "main")
			if !errors.Is(err, git.ErrMoved) || errors.Is(err, git.ErrStopped) || errors.Is(err, ErrNoBase) || base != (Base{}) {
				t.Errorf("FetchBase = %+v, %v, want only git.ErrMoved and no base", base, err)
			}
		})
	}
}
