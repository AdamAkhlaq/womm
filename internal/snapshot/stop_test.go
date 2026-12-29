package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// A real process that cannot be stopped would hold the test up for ten seconds,
// so the errors are made here.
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

		base, err := test.store.fallBack(ctx, limited, "main", test.err)

		for _, want := range test.want {
			if !errors.Is(err, want) || base != (Base{}) || strings.Count(err.Error(), want.Error()) != 1 {
				t.Errorf("%s: %+v, %v, want the error %v once and no base", name, base, err, want)
			}
		}

		if test.want == nil && (err != nil || base.Commit != last || !errors.Is(base.Stale, test.stale)) {
			t.Errorf("%s: %+v, %v, want %s, stale because %v", name, base, err, last, test.stale)
		}

		cancelLimited(nil)
		cancel(nil)
	}

	for _, err := range []error{running, stoppedGit} {
		if !interrupted(err) || !isFinal(err) {
			t.Errorf("%v is taken for an answer from git", err)
		}
	}

	if interrupted(failure) || isFinal(failure) || interrupted(nil) {
		t.Error("a failure is not taken for an answer from git")
	}

	if store.fetchLimit != time.Minute {
		t.Errorf("the limit is %s", store.fetchLimit)
	}
}
