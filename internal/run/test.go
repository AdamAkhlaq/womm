package run

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/copyfiles"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/ports"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

// keptRuns is how many runs of a working folder keep their logs.
const keptRuns = 20

var (
	errNotLocked  = errors.New("womm tried to test a working folder that it has not locked. This is a mistake in womm. Please report it")
	errSecondStop = errors.New("it was told to stop at once")
)

// TestOptions say how a Subject is tested.
type TestOptions struct {
	// Keep leaves the clean copy in place once the commands have run.
	Keep bool
	// Progress is that of engine.Input, and can be nil. The commands can run twice,
	// so it needs twice the room.
	Progress chan<- engine.Result
}

// Test makes the clean copy, runs the commands of womm.yml in it and puts
// everything away again but the logs. It never returns nil.
//
// The caller holds the lock, and calls Release after Test, whatever Test returned
// and also when it panics. Calls must not overlap, and none may follow Release,
// even one that failed.
//
// To stop a run, cancel the context, and close Options.StopNow to stop it at once.
// The context comes first, because the comparison of the files hears nothing else.
// After either one alone the clean copy is still removed, and so is one that an
// earlier run left. After both, what is left of it stays until the next run in the
// same working folder.
func (s *Subject) Test(ctx context.Context, options *TestOptions) *Outcome {
	outcome := &Outcome{}
	outcome.warn(s.StaleBase)

	s.hidden = nil

	// It stays so if this panics.
	settled := s.settled
	s.settled, s.outcome = false, nil

	err := s.test(ctx, options, outcome)

	// Asked last of all, so that no result stands once womm was told to stop.
	err = interrupted(ctx, s.stopNow, err)

	// Whoever shows the outcome need not show why a run was interrupted.
	if outcome.oldCopy != nil && errors.Is(err, git.ErrStopped) {
		outcome.warnOfLeft(leftWithSecrets(outcome.oldCopy))
	}

	outcome.conclude(err)
	s.settled = settled && !outcome.leftRunning()

	if !s.marks {
		// Without any command there is an error already, as in Choose.
		if err := s.End(outcome.ExitCode()); outcome.Record != nil {
			outcome.warn(err)
		}
	}

	s.outcome = outcome

	return outcome
}

func (s *Subject) test(ctx context.Context, options *TestOptions, outcome *Outcome) error {
	if s.lock == nil || s.released {
		return errNotLocked
	}

	// Create claims the folder too, but only after it has read the project. What an
	// earlier run left there holds secrets, and has to go even if that fails.
	claimed, err := s.claim(ctx, outcome)
	if err != nil {
		return err
	}

	outcome.copyPath = claimed.Path()

	// Create makes a folder of its own, and only the copy from it knows which one that is.
	var made *prepared

	defer func() {
		switch {
		case made == nil:
			outcome.warnOfLeft(s.remove(ctx, claimed, false))
		case !options.Keep || outcome.Record == nil:
			outcome.warnOfLeft(s.remove(ctx, made.folder, true))
		default:
			outcome.Kept = lookAt(made.folder)
		}
	}()

	made, err = s.prepare(ctx, outcome)
	if err != nil {
		return err
	}

	reserved, err := s.reserve()
	if err != nil {
		return err
	}
	// Before the copy goes, because that can take long and be stopped.
	defer func() { outcome.warn(reserved.Release()) }()

	folder, err := s.Storage.PassesDir()
	if err != nil {
		return err
	}

	s.passes = passes.New(folder)
	first := &setupCache{subject: s, made: made}

	err = s.runIn(ctx, options, outcome, reserved, first)
	if err != nil {
		return err
	}

	started := outcome.Record.Started

	if !first.startsAfresh(ctx, outcome) {
		return nil
	}

	// This removes the copy that cannot be used.
	if made, err = s.prepare(ctx, outcome); err != nil {
		return err
	}

	if err = s.runIn(ctx, options, outcome, reserved, &setupCache{subject: s, made: made, afresh: true}); err == nil {
		outcome.Record.Started, outcome.Record.Duration = started, time.Since(started)
	}

	return err
}

// runIn runs the commands once in the clean copy that the cache is for, under an id and
// with logs of their own.
func (s *Subject) runIn(ctx context.Context, options *TestOptions, outcome *Outcome, reserved *ports.Reservation, cache *setupCache) error {
	folder := cache.made.folder
	input := engine.Input{
		Config: s.Config, Root: folder.Path(), Commit: s.Snapshot.Commit, Only: s.only,
		Verify: folder.Changes, Untouched: cache.made.untouched, StopNow: s.stopNow, Alive: s.alive(), Progress: options.Progress,
	}

	var err error

	if outcome.RunID, err = runenv.NewRunID(); err != nil {
		return err
	}

	input.Env, err = runenv.New(s.environ, s.Config.Env, s.Config.Ports, runenv.Run{ID: outcome.RunID, Root: input.Root, Ports: reserved.Ports()})
	if err != nil {
		return err
	}

	if input.Logs, err = s.startLogs(outcome); err != nil {
		return err
	}

	s.hidden = s.hide(cache.made, input.Env)
	s.output = s.keepOutputs(ctx, input.Logs)
	// Nothing is saved after this, and a cleaner can be large.
	defer func() { s.output = nil }()

	maker := &fingerprinter{subject: s, made: cache.made, env: input.Env}
	kept := s.newNotes()

	input.Fingerprints = maker.ofChecks
	input.Begin = s.noting(ctx, maker, kept)

	// Also after a panic, because it needs the lock.
	defer func() { outcome.warn(kept.wait()) }()

	if s.caching != nil {
		cache.env, input.Cache = input.Env, cache
	}

	outcome.Record = engine.Run(ctx, input)

	return nil
}

// prepared is a clean copy in which commands can run.
type prepared struct {
	folder *cleancopy.Copy
	// written is that of folder.
	written func(path string) (kind, hash string, known bool)
	// history is how much of it git shows in folder.
	history fingerprint.History
	copied  []copiedFile
	secrets secretFiles
}

// prepare makes the clean copy, with the copy files in it. After an error the caller
// removes what there is of it, and gets the folder for that if Create had made one.
func (s *Subject) prepare(ctx context.Context, outcome *Outcome) (*prepared, error) {
	source := &cleancopy.Source{Git: s.Git, Project: s.Project, Storage: s.Storage, Store: s.Store}

	folder, err := cleancopy.Create(ctx, source, s.Snapshot)
	if err != nil {
		return nil, err
	}

	outcome.warnOfPrinted(folder.Warning())

	made := &prepared{folder: folder, written: folder.Written, history: fingerprint.WholeHistory()}
	if shallow, found := folder.Shallow(); found {
		made.history = fingerprint.ShallowHistory(shallow)
	}

	files, err := copyfiles.Copy(ctx, s.Project, s.Config.Copy, folder.Path())
	if err != nil {
		return made, err
	}

	made.copied, made.secrets = hashed(files), keepSecret(files)

	if err := hideFromGit(folder.Path(), s.Config.Copy); err != nil {
		return made, err
	}

	return made, folder.KeepExclude(ctx)
}

func (s *Subject) reserve() (*ports.Reservation, error) {
	dir, err := s.Storage.PortsDir()
	if err != nil {
		return nil, err
	}

	return ports.Reserve(dir, s.Config.Ports)
}

func (s *Subject) startLogs(outcome *Outcome) (runlog.Run, error) {
	dir, err := s.Storage.LogsDir()
	if err != nil {
		return runlog.Run{}, err
	}

	// The id comes before the folder, or womm logs could find the folder and take it for
	// one of an earlier run.
	before := s.attempt.RunID
	s.attempt.RunID = outcome.RunID

	var logs runlog.Run

	if err = s.writeAttempt(); err == nil {
		logs, err = runlog.Start(dir, outcome.RunID)
	}

	if err != nil {
		s.attempt.RunID = before

		return runlog.Run{}, err
	}

	outcome.warn(logs.Prune(keptRuns))

	return logs, nil
}

// claim makes the folder of the copy, and removes what an earlier run left there
// even if womm is told to stop meanwhile.
func (s *Subject) claim(ctx context.Context, outcome *Outcome) (*cleancopy.Copy, error) {
	path, err := s.Storage.CopyPath()
	if err != nil {
		return nil, err
	}

	removal, cancel := untilSecondStop(ctx, s.stopNow)
	defer cancel(nil)

	claimed, err := cleancopy.Claim(removal, s.Storage)
	if err != nil && isThere(path) {
		outcome.oldCopy = err
	}

	return claimed, err
}

// isThere reports whether anything is at the path, and is true if that is unknown.
func isThere(path string) bool {
	_, err := os.Lstat(path)

	return !errors.Is(err, fs.ErrNotExist)
}

// remove deletes the copy, also after the stop that ended the run. The error says whose
// the rest is, if the copy knows its folder.
func (s *Subject) remove(ctx context.Context, folder *cleancopy.Copy, known bool) error {
	removal, cancel := untilSecondStop(ctx, s.stopNow)
	defer cancel(nil)

	err := folder.Remove(removal)
	if err == nil {
		return nil
	}

	found := &Kept{Is: cleancopy.Same}
	if known {
		found = lookAt(folder)
	}

	secrets := len(s.Config.Copy) > 0

	switch {
	case found.Err != nil:
		err = fmt.Errorf("%w.\nBesides that, %w", err, found.Err)
	case found.Is != cleancopy.Same:
		now := "something that womm did not make"
		if found.Is == cleancopy.Gone {
			now = "nothing"
		}

		err = fmt.Errorf("%w.\nIn the place of the clean copy there is now %s, so something moved or removed the copy. womm does not remove one that was moved", err, now)
		if secrets {
			err = fmt.Errorf("%w, which still holds the `copy` files. Look for it and delete it", err)
		}

		return err
	}

	if secrets {
		err = leftWithSecrets(err)
	}

	return err
}

func lookAt(folder *cleancopy.Copy) *Kept {
	is, err := folder.Identity()

	return &Kept{Path: folder.Path(), Is: is, Err: err}
}

func leftWithSecrets(err error) error {
	return fmt.Errorf("%w. What is left can include the `copy` files and any secrets in them", err)
}

// untilSecondStop returns a context that ends once ctx has ended and the channel
// is closed, in whatever order, or when cancel is called, which the caller does.
func untilSecondStop(ctx context.Context, stopNow <-chan struct{}) (removal context.Context, cancel context.CancelCauseFunc) {
	removal, cancel = context.WithCancelCause(context.WithoutCancel(ctx))

	// Both can be over already, and then nothing more is to be deleted.
	select {
	case <-stopNow:
		if ctx.Err() != nil {
			cancel(errSecondStop)
		}
	default:
	}

	go func() {
		for _, stop := range []<-chan struct{}{stopNow, ctx.Done()} {
			select {
			case <-stop:
			case <-removal.Done():
				return
			}
		}

		cancel(errSecondStop)
	}()

	return removal, cancel
}

// hideFromGit lists files in the exclude file of the copy, or git would show and
// clean away those that only the project's own exclude file or the developer's
// names. Create has made sure that .git holds no link.
func hideFromGit(root string, files []string) error {
	if len(files) == 0 {
		return nil
	}

	var lines strings.Builder

	escape := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`, ` `, `\ `)
	for _, file := range files {
		lines.WriteString("\n/" + escape.Replace(file))
	}

	top, err := os.OpenRoot(root)
	if err != nil {
		return cannotHide(err)
	}
	defer func() { _ = top.Close() }()

	if err = top.MkdirAll(".git/info", 0o700); err != nil {
		return cannotHide(err)
	}

	// A filter may have made the file.
	list, err := top.OpenFile(".git/info/exclude", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return cannotHide(err)
	}

	_, err = list.WriteString(lines.String() + "\n")
	if err = errors.Join(err, list.Close()); err != nil {
		return cannotHide(err)
	}

	return nil
}

func cannotHide(err error) error {
	return fmt.Errorf("womm could not list the `copy` files in the exclude file of its clean copy: %w. Make sure that the disk is not full and that nothing in the project, such as a filter, keeps womm from changing its copy, then try again", err)
}
