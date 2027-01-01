// Package run joins the parts of womm into a run. Choose decides what is tested,
// and Test runs the commands of womm.yml in a clean copy of it.
package run

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/AdamAkhlaq/womm/internal/base"
	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/lock"
	"github.com/AdamAkhlaq/womm/internal/passes"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
	"github.com/AdamAkhlaq/womm/internal/storage"
	"github.com/AdamAkhlaq/womm/internal/survivors"
	"github.com/AdamAkhlaq/womm/internal/unsupported"
)

const (
	configFile = "womm.yml"

	// longestRead is in bytes, and far above what config.Parse accepts. It only
	// keeps womm from reading a huge file into memory.
	longestRead = 1 << 20
)

// Options say what a run was asked to do.
type Options struct {
	// Dir is the folder womm was started in.
	Dir string
	// Environ is womm's own environment, as os.Environ gives it.
	Environ []string
	// CacheDir is the user's cache folder, as storage.CacheDir gives it.
	CacheDir string
	// Base is the value of --base, or nil when it was not given.
	Base *string
	// WorkInProgress asks for the working files as they are, whether committed or
	// not. Base is not looked at then.
	WorkInProgress bool
	// Only has the values of --only. If there are any, only these checks are run, and
	// those that they need.
	Only []string
	// Marks says that the run is to post its result to GitHub. Choose then finds the
	// repository, without the network, and the caller of Test has to call End.
	Marks bool
	// Version is that of the running womm.
	Version string
	// StopNow stops git and every command at once when it is closed. Never send on
	// it. Nil means never. See git.StopNow for a channel that is good for this.
	StopNow <-chan struct{}
}

// Subject is what a run tests. Nothing has been tested yet, so it says nothing
// about any result.
type Subject struct {
	Git     *git.Git
	Project *git.Repository
	Storage *storage.Storage
	Store   *snapshot.Store
	// Decision holds HEAD as it was read, once, and why the commit is tested
	// exactly as it is, if so. It has nothing but HEAD for the working files, which
	// the kind of the Snapshot tells.
	Decision *base.Decision
	// Snapshot is what is tested. It names the base commit too. Whatever marks a
	// commit takes the snapshot again and never trusts OwnFiles, which is only for
	// telling the user.
	Snapshot snapshot.Snapshot
	// StaleBase is why the base could not be fetched, in words that can be
	// printed. The base is then the one that the project last fetched. It is nil
	// when the base is fresh or was not needed.
	StaleBase error
	// Config is the womm.yml of the snapshot.
	Config *config.Config
	// Repository is the one that Config, the environment or origin names. It is empty
	// without Options.Marks.
	Repository github.Repository

	caching *caching
	// passes is nil until Test needs it.
	passes *passes.Store
	// outcome is that of the last call of Test, or nil if there was none or it panicked.
	outcome *Outcome
	// entries are the files of the snapshot, once somebody has asked for them.
	entries  []git.TreeEntry
	lock     *lock.Lock
	released bool
	attempt  runlog.Attempt
	// going is what the next run finds if this one is killed. It is set before anything
	// runs at the same time as something else.
	going *survivors.Run
	// settled means that nothing which this run started is still running, as far as womm
	// knows, but for what a finished command left on purpose.
	settled bool
	// hidden is set while there is something to post about the last Test.
	hidden hidden
	// output is for the commands in the clean copy of hidden, while they run.
	output outputs
	// newCleaner is clean.New, and replaced in tests.
	newCleaner func(private clean.Private) (cleaner *clean.Cleaner, unreadable []string)

	// These are those of the Options.
	only     []string
	version  string
	environ  []string
	cacheDir string
	marks    bool
	stopNow  <-chan struct{}
}

// Choose locks the working folder and works out what a run in it tests. The lock
// is held until Release is called. When Choose returns an error, nothing is held
// and there is no Subject.
//
// ExitCode and RequiresUnchecked say more about an error. Whenever womm was told
// to stop before Choose returned, the error is git.ErrStopped, with the context's
// cause if the context ended.
func Choose(ctx context.Context, options *Options) (*Subject, error) {
	return chooseFetching(ctx, options, (*snapshot.Store).FetchBase)
}

// fetcher fetches a base as snapshot.Store.FetchBase does.
type fetcher func(store *snapshot.Store, ctx context.Context, name string) (snapshot.Base, error)

func chooseFetching(ctx context.Context, options *Options, fetch fetcher) (*Subject, error) {
	subject := &Subject{
		only: options.Only, version: options.Version, environ: options.Environ, cacheDir: options.CacheDir, marks: options.Marks, stopNow: options.StopNow,
		newCleaner: clean.New,
	}

	// Asked last of all, because some steps do not run git, and because a step can
	// fail for its own reason in the moment when womm is told to stop.
	err := interrupted(ctx, options.StopNow, subject.choose(ctx, options, fetch))
	subject.settled = !stillRuns(err)

	if err == nil {
		return subject, nil
	}

	// If this cannot be written down, nothing is left that womm logs could take for the
	// last run, and there is an error already.
	_ = subject.End(ExitCode(err))

	return nil, errors.Join(err, subject.Release())
}

// Release ends the lock on the working folder. Call it when the clean copy is
// gone, and nothing needs the passes of the run any more. Further calls do nothing and return the same result. Without a lock, as
// for a nil Subject, it does nothing.
//
// If something that the run started may still be running, or if Test panicked, the next
// run looks for that, as after a kill.
//
// An error is no more than a warning: it says nothing about the checks. The lock
// then counts as held until the process ends.
func (s *Subject) Release() error {
	if s == nil || s.lock == nil {
		return nil
	}

	s.released, s.hidden = true, nil

	if s.passes != nil {
		s.passes.Close()
	}

	var err error

	// Under the lock, so that no other run looks at the file meanwhile.
	if s.going != nil && s.settled {
		err = s.going.End()
	}

	return errors.Join(err, s.lock.Release())
}

func (s *Subject) choose(ctx context.Context, options *Options, fetch fetcher) error {
	if err := s.open(ctx, options); err != nil {
		return err
	}

	if err := s.take(ctx, options, fetch); err != nil {
		return err
	}

	var err error

	if s.Config, err = s.readConfig(ctx, options.Version); err != nil {
		return err
	}

	if err = s.confirmOnly(); err == nil {
		err = s.lookAtFiles(ctx)
	}

	if err == nil {
		err = s.checkSupported(ctx)
	}

	// Before anything runs, because a setting that is missing now is missing afterwards too.
	if err == nil && options.Marks {
		s.Repository, err = github.FindRepository(ctx, s.Config.Repo, options.Environ, s.Project)
	}

	if err != nil && s.Config.RequiresUnchecked {
		return &uncheckedError{err: err}
	}

	return err
}

// confirmOnly refuses names that no check has.
func (s *Subject) confirmOnly() error {
	checks := make([]string, len(s.Config.Checks))
	for i := range s.Config.Checks {
		checks[i] = s.Config.Checks[i].Name
	}

	unknown := slices.DeleteFunc(slices.Clone(s.only), func(name string) bool { return slices.Contains(checks, name) })
	if len(unknown) > 0 {
		return &UnknownCheckError{Name: unknown[0], Checks: checks, Kind: s.Snapshot.Kind}
	}

	return nil
}

// open finds the project, locks the working folder and makes sure that nothing of a
// killed run is still running there. Before the lock it only reads, and makes womm's own
// folders.
func (s *Subject) open(ctx context.Context, options *Options) error {
	var err error

	if s.Git, err = git.Find(ctx, options.Environ, git.StopNow(options.StopNow), git.Alive(s.alive)); err != nil {
		return err
	}

	if s.Project, err = s.Git.Discover(ctx, options.Dir); err != nil {
		return err
	}

	if s.Storage, err = storage.Open(options.CacheDir, s.Project); err != nil {
		return err
	}

	path, err := s.Storage.LockPath()
	if err != nil {
		return err
	}

	if s.lock, err = lock.Acquire(path); err != nil {
		return err
	}

	s.attempt.Began = time.Now()

	err = s.writeAttempt()
	if err != nil {
		return err
	}

	runs, err := s.Storage.RunsPath()
	if err != nil {
		return err
	}

	s.going, err = survivors.Begin(runs)

	return err
}

// writeAttempt writes down how far this run has come, for whoever asks for its logs.
func (s *Subject) writeAttempt() error {
	folder, err := s.Storage.LogsDir()
	if err != nil {
		return err
	}

	return s.attempt.Write(folder)
}

// End writes down that the run is over, and its exit code. With Options.Marks, whoever calls
// Test calls it before Release, when womm has posted all that it is going to post. Until then
// the run counts as one that is still going or was killed. Without the lock it does nothing.
// An error is no more than a warning.
func (s *Subject) End(code int) error {
	if s.lock == nil || s.released {
		return nil
	}

	s.attempt.Ended, s.attempt.ExitCode = time.Now(), code

	return s.writeAttempt()
}

// alive is the file for everything that the run starts, or nil before there is one.
func (s *Subject) alive() *os.File {
	if s.going == nil {
		return nil
	}

	return s.going.File()
}

// take reads HEAD, decides between the commit there and its merge result, unless
// the working files are asked for, and records the snapshot in womm's own storage.
func (s *Subject) take(ctx context.Context, options *Options, fetch fetcher) error {
	var err error

	if options.WorkInProgress {
		s.Decision = &base.Decision{}
		s.Decision.Head, err = s.Project.Head(ctx)
	} else {
		s.Decision, err = base.Resolve(ctx, s.Project, options.Base, options.Version)
	}

	if err != nil {
		return err
	}

	if s.Store, err = snapshot.Open(ctx, s.Git, s.Storage, s.Project); err != nil {
		return err
	}

	// Never the name HEAD, which may lead to another commit by now.
	commit := s.Decision.Head.Commit

	if options.WorkInProgress {
		s.Snapshot, err = s.Store.WorkInProgress(ctx, commit)

		return err
	}

	if s.Decision.Exact() {
		s.Snapshot, err = s.Store.Exact(ctx, commit)

		return err
	}

	tip, err := fetch(s.Store, ctx, s.Decision.Base)
	if err != nil {
		return err
	}

	s.StaleBase = tip.Stale
	s.Snapshot, err = s.Store.Merge(ctx, commit, tip.Commit)

	return err
}

// readConfig loads womm.yml from the snapshot.
func (s *Subject) readConfig(ctx context.Context, running string) (*config.Config, error) {
	content, err := s.Store.ReadFileUpTo(ctx, s.Snapshot.Commit, configFile, longestRead)
	if errors.Is(err, git.ErrFileTooLarge) {
		return nil, s.refused(errHuge)
	}

	for _, reason := range []error{git.ErrFileNotInCommit, git.ErrNotRegularFile} {
		if errors.Is(err, reason) {
			return nil, s.refused(reason)
		}
	}

	if err != nil {
		return nil, err
	}

	settings, err := config.Parse(content, running)
	if err != nil {
		return nil, s.refused(err)
	}

	return settings, nil
}

func (s *Subject) refused(err error) error {
	return &ConfigError{Head: s.Decision.Head.Commit, Snapshot: s.Snapshot, Err: err}
}

// checkSupported looks in womm's own storage, because the project does not have
// the commit of a merge result.
func (s *Subject) checkSupported(ctx context.Context) error {
	path, err := s.Storage.SnapshotsPath()
	if err != nil {
		return err
	}

	err = unsupported.Check(ctx, s.Git.Bare(path), s.Snapshot.Commit)
	if found, ok := errors.AsType[*unsupported.ContentError](err); ok && s.Snapshot.Kind == snapshot.WorkInProgress {
		found.Commit = ""
	}

	return err
}
