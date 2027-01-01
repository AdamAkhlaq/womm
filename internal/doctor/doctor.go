// Package doctor looks at the things that a run of womm depends on, and says what is
// wrong with them.
package doctor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/github"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

// Kind is what became of a look at something.
type Kind int

const (
	// Fine means that womm looked and found nothing wrong.
	Fine Kind = iota
	// Problem means that a run would go wrong, or could not mark a commit.
	Problem
	// Note is for something that is no fault, but that the user should know.
	Note
	// Unknown means that womm could not look. That is never to be taken for Fine.
	Unknown
	// Skipped means that womm did not look, because of an earlier finding.
	Skipped
)

// Finding is what womm has to say about one thing. The text can have several lines and
// hold what git printed, so make it visible before it is shown.
type Finding struct {
	Kind Kind
	Name string
	Text string
}

// Options say where to look.
type Options struct {
	// Dir is the folder womm was started in.
	Dir string
	// Environ is womm's own environment, as os.Environ gives it.
	Environ []string
	// CacheDir finds the user's cache folder, as storage.CacheDir does.
	CacheDir func() (string, error)
	// Version is that of the running womm.
	Version string
	// StopNow stops git at once when it is closed, as for a run. Nil means never.
	StopNow <-chan struct{}

	// limit takes the place of onlineLimit in a test.
	limit func(ctx context.Context) (context.Context, context.CancelFunc)
}

// examination keeps what each step finds out for those that follow.
type examination struct {
	*Options

	git     *git.Git
	project *git.Repository
	storage *storage.Storage
	head    git.Head
	config  *config.Config
	// exact is set once it is known that a run tests the commit and no merge result.
	exact bool

	// repository is as the project names it, and known as GitHub does.
	repository github.Repository
	known      github.KnownRepository
	login      *github.Login
	client     *github.Client
	account    string
}

type step struct {
	name string
	// needs has the steps without which this one cannot look.
	needs []string
	// look returns what is fine, or a *noteError, a *problemError or another error, which
	// means that it could not look.
	look func(ctx context.Context) (string, error)
}

// problemError is what a run would stumble over.
type problemError struct{ err error }

func (e *problemError) Error() string { return e.err.Error() }
func (e *problemError) Unwrap() error { return e.err }

// noteError is no error, but not simply fine either.
type noteError struct{ text string }

func (e *noteError) Error() string { return e.text }

// Look tells what it finds, one thing after the other. It changes nothing in the project
// and posts nothing: it asks GitHub about the account and the repository, and nobody else.
// It can make folders and a lock file in womm's own storage, as every command does.
//
// It returns an error only if it was stopped.
func Look(ctx context.Context, options *Options, tell func(Finding)) error {
	e := &examination{Options: options}

	// Why something cannot be used, for the steps that need it.
	because := map[string]string{}

	err := take(ctx, ctx, because, tell, []step{
		{"git", nil, e.findGit},
		{"project", []string{"git"}, e.findProject},
		{"storage", []string{"project"}, e.openStorage},
		{"leftovers", []string{"storage"}, e.lookForLeftovers},
		{"commit", []string{"project"}, e.readHead},
		{"womm.yml", []string{"commit"}, e.readConfig},
		{"base", []string{"womm.yml"}, e.findBase},
		{"files", []string{"commit"}, e.lookAtFiles},
		{"repository", []string{"womm.yml"}, e.findRepository},
	})
	if err != nil {
		return err
	}

	online, cancel := options.limitOnline(ctx)
	defer cancel()

	return take(ctx, online, because, tell, []step{
		{"login", nil, e.findLogin},
		{"account", []string{"login"}, e.findAccount},
		{"on GitHub", []string{"repository", "account"}, e.askForRepository},
		{"permission", []string{"on GitHub"}, e.judgePermission},
	})
}

// take goes through the steps. They end with limited, but only the end of ctx means that
// womm was told to stop.
func take(ctx, limited context.Context, because map[string]string, tell func(Finding), steps []step) error {
	for _, step := range steps {
		at := slices.IndexFunc(step.needs, func(need string) bool { return because[need] != "" })
		if at >= 0 {
			cause := because[step.needs[at]]
			because[step.name] = cause
			tell(Finding{Skipped, step.name, "not checked: see " + cause + " above"})

			continue
		}

		text, err := step.look(limited)
		if stopped := stopped(ctx, err); stopped != nil {
			return stopped
		}

		found := judge(step.name, text, err)
		if found.Kind == Problem || found.Kind == Unknown {
			because[step.name] = step.name
		}

		tell(found)
	}

	return nil
}

func judge(name, text string, err error) Finding {
	if problem, ok := errors.AsType[*problemError](err); ok {
		return Finding{Problem, name, problem.Error()}
	}

	if note, ok := errors.AsType[*noteError](err); ok {
		return Finding{Note, name, note.text}
	}

	if err != nil {
		return Finding{Unknown, name, "could not look: " + err.Error()}
	}

	return Finding{Fine, name, text}
}

// stopped returns why womm was told to stop, or nil if it was not. The error can be about
// something else, such as that the time for GitHub was over a moment before.
func stopped(ctx context.Context, err error) error {
	cause := context.Cause(ctx)

	switch {
	case cause == nil && !errors.Is(err, git.ErrStopped):
		return nil
	case cause == nil || errors.Is(err, cause):
		return err
	default:
		return errors.Join(err, cause)
	}
}

// problemIf says that an error is a problem if it is one of those given. Any other only
// says that womm could not look.
func problemIf(err error, known ...error) error {
	for _, each := range known {
		if errors.Is(err, each) {
			return &problemError{err}
		}
	}

	return err
}

func (e *examination) findGit(ctx context.Context) (string, error) {
	var err error

	e.git, err = git.Find(ctx, e.Environ, git.StopNow(e.StopNow))
	if _, ok := errors.AsType[*git.TooOldError](err); ok {
		return "", &problemError{err}
	}

	if err != nil {
		return "", problemIf(err, git.ErrNotInstalled)
	}

	return e.git.Version(), nil
}

func (e *examination) findProject(ctx context.Context) (string, error) {
	var err error

	e.project, err = e.git.Discover(ctx, e.Dir)
	if err != nil {
		return "", problemIf(err, git.ErrNotRepository, git.ErrBareRepository, git.ErrInsideGitDir, git.ErrOutsideWorkTree)
	}

	return e.project.Root, nil
}

// openStorage takes every error for a problem, because a run opens it in the same way.
func (e *examination) openStorage(context.Context) (string, error) {
	cacheDir, err := e.CacheDir()
	if err != nil {
		return "", &problemError{err}
	}

	if e.storage, err = storage.Open(cacheDir, e.project); err != nil {
		return "", &problemError{err}
	}

	if err := e.tryFolders(); err != nil {
		return "", &problemError{err}
	}

	return e.storage.Root() + ". womm looked at the folders that every run needs there, but not at what earlier runs left in them. It did not check that it may write in those for passes, ports and snapshots, which only some runs need", nil
}

// tryFolders looks at the folders in womm's storage that every run needs. Whether a run also
// writes in those for passes, ports and snapshots depends on the run, so not being able to is
// no problem here. If womm cannot write what it keeps of setup and of each check, it only warns.
func (e *examination) tryFolders() error {
	const (
		readEnter      = 5
		readWriteEnter = 7
	)

	logs, logsErr := e.storage.LogsDir()
	copyPath, copyErr := e.storage.CopyPath()
	snapshots, snapshotsErr := e.storage.SnapshotsPath()
	runs, runsErr := e.storage.RunsPath()
	_, passesErr := e.storage.PassesDir()
	_, portsErr := e.storage.PortsDir()

	if err := cmp.Or(logsErr, copyErr, snapshotsErr, runsErr, passesErr, portsErr); err != nil {
		return err
	}

	copies := filepath.Dir(copyPath)
	if info, err := os.Lstat(copies); err == nil && !info.IsDir() {
		return fmt.Errorf("%q: %w", copies, cleancopy.ErrLinkedFolder)
	}

	if info, err := os.Lstat(snapshots); err == nil && !info.IsDir() {
		return fmt.Errorf("%q is not a real folder, but womm keeps the project's snapshots here. When no womm is running, remove it, and womm will make a new one", snapshots)
	}

	needed := map[string]uint32{logs: readWriteEnter, copies: readWriteEnter, snapshots: readEnter, runs: readWriteEnter}

	// What is there already need not be made.
	for _, path := range []string{snapshots, runs} {
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			delete(needed, path)
			needed[filepath.Dir(path)] = readWriteEnter
		}
	}

	for _, folder := range slices.Sorted(maps.Keys(needed)) {
		// With the dot this fails for whatever is not a folder.
		if err := syscall.Access(folder+"/.", needed[folder]); err != nil {
			return fmt.Errorf("womm cannot use %q for its files: %w. Make sure that it is a folder and that you may read and change it, then try again", folder, err)
		}
	}

	return nil
}

func (e *examination) readHead(ctx context.Context) (string, error) {
	var err error

	e.head, err = e.project.Head(ctx)
	if err != nil {
		return "", problemIf(err, git.ErrNoCommits)
	}

	if e.head.Branch == "" {
		return e.commit() + " (HEAD is detached)", nil
	}

	return e.head.Branch + " @ " + e.commit(), nil
}

// commit is short, as a run shows it.
func (e *examination) commit() string {
	const short = 7

	return e.head.Commit[:min(short, len(e.head.Commit))]
}

// inWorkingFiles reports whether the project's own folder has a file, committed or not.
func (e *examination) inWorkingFiles(name string) bool {
	_, err := os.Lstat(filepath.Join(e.project.Root, name))

	return err == nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}

	return fmt.Sprintf("%d %ss", n, what)
}
