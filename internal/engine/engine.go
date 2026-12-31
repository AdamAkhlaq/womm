// Package engine runs the commands of a womm.yml in a folder that was prepared
// for them, and records what happened to each.
package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

// shortTimeout is for the commands that have no timeout setting: those of
// versions, before and after.
const shortTimeout = 5 * time.Minute

// Input is what a run needs.
type Input struct {
	// Config comes from config.Parse and is only read.
	Config *config.Config
	// Root is the absolute path of the prepared folder. Env must have been made
	// for the same one, because WOMM_ROOT comes from there and is not compared.
	Root string
	Env  *runenv.Environment
	// Commit is the full hash of the commit that is tested. Only checks with
	// uses_git are told.
	Commit string
	Logs   runlog.Run
	// Only, if not empty, names checks of Config. Then only they and every check that
	// they need, directly or not, are run. The others are NotSelected from the start,
	// and the run never comes to RunPassed. If Config lacks one, nothing runs.
	Only []string
	// Verify compares the tracked files in Root with what was prepared, and returns
	// an entry for each that has changed. A list without entries, nil or not, means
	// that none has. An error means that it could not find out. Calls never overlap.
	// It must return soon after its context ends. Without it no check runs, and the
	// verdict is CouldNotRun.
	Verify func(ctx context.Context) (changed []cleancopy.Change, err error)
	// Untouched compares all that was prepared in Root with what is there now, and not
	// only the tracked files. It answers as Verify does, and is called once, when the
	// versions commands have passed and before anything else runs. If it finds a change
	// or cannot find out, nothing else runs, and Err is an ErrTouched. If it is nil,
	// nobody asks.
	Untouched func(ctx context.Context) (Touched, error)
	// Fingerprints makes the fingerprint of each check that is to run, or says why there
	// is none, by the name of the check. It gets these checks and the results of the
	// versions commands, and is called once, after Untouched and before setup. It must
	// return soon after its context ends. If Begin is set, a check without a fingerprint
	// stops the run. If this is nil, no check has one.
	Fingerprints func(ctx context.Context, checks []config.Check, versions []Result) map[string]CheckFingerprint
	// Begin deletes the old pass of a check that is to run. It is called for one after the
	// other, after Fingerprints and before setup. After an error, or if a check has no
	// fingerprint, nothing more runs, and Err is an ErrNotBegun. If it is nil, nothing is
	// deleted or saved.
	Begin func(check string, made *fingerprint.Check) (Attempt, error)
	// Cache, if set, is asked for what an earlier setup made, and to keep what this
	// one makes. The files are then verified once more, straight after either. It
	// does nothing if the config has no setup.
	Cache Cache
	// StopNow, once closed, stops every command at once, those of after included.
	// Cancel the context of the run first: Verify hears only that, so without it Run
	// waits until a verification has ended. See command.Command for how to make the
	// channel.
	StopNow <-chan struct{}
	// Alive is handed to every command, as command.Command.Alive says. Nil means that
	// the next run does not find what a killed womm left running.
	Alive *os.File
	// Progress, if set, receives a copy of a command's Result when the command is
	// about to start, as Running, and when it is over. It may turn out not to have
	// started after all, for want of its folder for example. Run never waits for
	// the receiver. A Result that finds the buffer full is dropped, and that is
	// never an error, so the Record is the only complete account. Nothing is lost
	// with room for two Results for each command that the config lists, checks
	// included, and two more with a Cache: setup is then also told as Restoring and
	// as Saving. The channel must not be closed before Run returns.
	Progress chan<- Result
}

// Run runs the versions commands, setup, before, the checks and after. It returns
// when the process group of every command is empty, or the Err of its Result says
// that it may not be. A process that left its group is for the project's after to
// stop. No goroutine is left either.
//
// When ctx ends, the running commands are stopped, and after still runs if before
// had begun. The caller must look at ctx again before it acts on the record. Every
// field of in but Untouched, Fingerprints, Begin, Cache, Progress, Alive and StopNow must
// be set, or Run can panic.
// A Verify that panics or is nil is an error in the Record, and so is an Untouched or
// a Cache that panics.
func Run(ctx context.Context, in Input) *Record { //nolint:gocritic // a copy cannot change during the run
	return newRun(&in, command.Run).run(ctx)
}

type run struct {
	*Input

	execute func(context.Context, command.Command) command.Result
	record  *Record
	env     []string
	// cause is the command that did not pass before the checks could begin.
	cause runlog.Command

	// verifying is held from the start of a verification until its answer has been
	// applied to the check that asked for it, and guards clean and what the record
	// says about the files.
	verifying sync.Mutex
	// clean says that the last verification found every file as it was. Once one has
	// not, there is no other, so it stays false.
	clean bool

	// attempts has one for each check that was begun, until it ends.
	attempts []Attempt
	// ending guards what the ends of attempts leave in the record and in notDiscarded.
	ending sync.Mutex
	// notDiscarded says which old passes may still be there.
	notDiscarded []error
}

func newRun(in *Input, execute func(context.Context, command.Command) command.Result) *run {
	setups := 0
	if in.Config.Setup != nil {
		setups = 1
	}

	record := &Record{
		Versions: results(len(in.Config.Versions), runlog.Versions),
		Setup:    results(setups, func(int) runlog.Command { return runlog.Setup() }),
		Before:   results(len(in.Config.Before), runlog.Before),
		Checks:   results(len(in.Config.Checks), func(n int) runlog.Command { return runlog.Check(in.Config.Checks[n-1].Name) }),
		After:    results(len(in.Config.After), runlog.After),
		Started:  time.Now(),
	}
	for i := range record.Checks {
		record.Checks[i].Advisory = in.Config.Checks[i].Advisory
	}

	if len(in.Only) > 0 {
		record.selectOnly(in.Config.Checks, in.Only)
	}

	return &run{Input: in, execute: execute, record: record, env: in.Env.Variables(), attempts: make([]Attempt, len(record.Checks))}
}

func results(count int, name func(n int) runlog.Command) []Result {
	list := make([]Result, count)
	for i := range list {
		list[i] = Result{Command: name(i + 1), State: NotStarted, ExitCode: -1}
	}

	return list
}

func (r *run) run(ctx context.Context) *Record {
	record := r.record
	if record.Err != nil {
		return record
	}

	// Only after a panic is there still one that is not over.
	defer r.endAll()

	begun := r.prepare(ctx) && !r.interrupted(ctx)
	if begun && r.inOrder(ctx, record.Before, r.Config.Before, nil) {
		r.verify(ctx)
		record.ChangedBefore = len(record.Changed) > 0

		if r.clean {
			r.checks(ctx)
		}
	}

	r.explain(ctx, record.Versions, record.Setup, record.Before, record.Checks)
	// Before after, which can take long.
	r.endAll()

	if begun {
		r.after(context.WithoutCancel(ctx))
	}

	r.explain(ctx, record.After)

	// By now every check that passed has a clean verification of its own.
	if r.clean && record.Err == nil && !r.interrupted(ctx) {
		changed, _, err := r.ask(ctx, r.Verify)
		record.ChangedAtEnd, record.Warning = changed, unverified(err)
	}

	// Not earlier, because it says nothing about the files.
	if len(r.notDiscarded) > 0 {
		record.Err = errors.Join(append([]error{record.Err}, r.notDiscarded...)...)
	}

	record.Interrupted = r.interrupted(ctx)
	record.Duration = time.Since(record.Started)

	return record
}

// prepare runs everything that comes before the before commands.
func (r *run) prepare(ctx context.Context) bool {
	if !r.inOrder(ctx, r.record.Versions, r.Config.Versions, r.keepOutput) {
		return false
	}

	if !r.untouched(ctx) {
		return false
	}

	r.fingerprints(ctx)

	if !r.begin(ctx) {
		return false
	}

	if r.Config.Setup == nil {
		return true
	}

	setup := &r.record.Setup[0]

	var finish finisher

	if r.Cache != nil {
		if r.restore(ctx) {
			return r.passed(setup)
		}

		finish = r.finishSetup
	}

	r.one(ctx, ctx, setup, command.Command{Text: r.Config.Setup.Run, Dir: r.Root, Env: r.env, Timeout: r.Config.Setup.Timeout}, finish)

	return r.passed(setup)
}

// ErrTouched is in Record.Err when womm did not find its folder as it had made it after
// the versions commands, or could not find out.
var ErrTouched = errors.New("after the `versions` commands")

// Touched is what Input.Untouched found.
type Touched struct {
	// Changes are those of the files of the commit, of the folder as a whole, or of what
	// git keeps in it.
	Changes []cleancopy.Change
	// CopyFile is the path of a `copy` file that is not as it was copied, or empty. If
	// there are Changes, nobody need have looked.
	CopyFile string
}

func (t *Touched) lines() []string {
	lines := cleancopy.Lines(t.Changes)
	if t.CopyFile != "" {
		lines = append(lines, fmt.Sprintf("the `copy` file %q is no longer as womm copied it", t.CopyFile))
	}

	return lines
}

// untouched makes sure that no versions command changed what the rest of the run uses,
// or what womm keeps of a run would stand for other files than those that it used. The
// project's checks say nothing about that, so it is in Record.Touched and not in Changed.
func (r *run) untouched(ctx context.Context) bool {
	if len(r.Config.Versions) == 0 || r.Untouched == nil || r.interrupted(ctx) {
		return true
	}

	_, clean, err := r.ask(ctx, func(ctx context.Context) (_ []cleancopy.Change, err error) {
		r.record.Touched, err = r.Untouched(ctx)

		return nil, err
	})
	lines := r.record.Touched.lines()

	switch {
	case len(lines) > 0:
		r.record.Err = fmt.Errorf("%w, the clean copy was no longer as womm had made it, so womm ran nothing else in it:\n%s\nCorrect the `versions` command that does this. It may change neither the files that are tested nor `copy` files, and nothing by which git answers in the clean copy, such as its index, tags, branches or settings", ErrTouched, strings.Join(lines, "\n"))
		if err != nil {
			r.record.Err = fmt.Errorf("%w\nBesides that, not everything could be compared: %w", r.record.Err, err)
		}
	case err != nil:
		r.record.Err = fmt.Errorf("%w, womm could not find out whether the clean copy was still as womm had made it, so womm ran nothing else in it. Make sure that no `versions` command changes files there, or what git keeps there, and run womm again: %w", ErrTouched, err)
	}

	return clean && len(lines) == 0 && !r.interrupted(ctx)
}

// inOrder runs commands until one does not pass.
func (r *run) inOrder(ctx context.Context, results []Result, texts []string, finish finisher) bool {
	for i := range results {
		r.one(ctx, ctx, &results[i], r.short(texts[i]), finish)

		if !r.passed(&results[i]) {
			return false
		}
	}

	return true
}

// after runs every command, because each may clear up something of its own.
func (r *run) after(ctx context.Context) {
	for i := range r.record.After {
		r.one(ctx, ctx, &r.record.After[i], r.short(r.Config.After[i]), nil)
	}
}

func (r *run) short(text string) command.Command {
	return command.Command{Text: text, Dir: r.Root, Env: r.env, Timeout: shortTimeout}
}

func (r *run) passed(result *Result) bool {
	if !result.State.good() && result.State != Interrupted {
		r.cause = result.Command
	}

	return result.State.good()
}

// finisher ends the work on a command that has ended, and can change its result.
type finisher func(context.Context, *Result)

// one runs a command until limit ends, and fills in its result. The context of the
// run is ctx, and only its end is an interruption. If set, finish is called before
// anybody is told that the command is over.
func (r *run) one(ctx, limit context.Context, result *Result, c command.Command, finish finisher) { //nolint:gocritic // the copy is filled in here
	path, err := r.Logs.LogPath(result.Command)
	if err != nil {
		result.Err = err

		return
	}

	c.LogPath, c.StopNow, c.Alive = path, r.StopNow, r.Alive
	started := time.Now()

	if !r.interrupted(limit) {
		announced := *result
		announced.State, announced.Started, announced.Log = Running, started, path
		r.tell(&announced)
	}

	ended := r.execute(limit, c)
	result.State = stateOf(ended)
	result.ExitCode, result.Signal, result.Err = ended.ExitCode, ended.Signal, ended.Err

	// A command that was cancelled before it started has no duration.
	if ended.Outcome != command.NotStarted && (ended.Outcome != command.Cancelled || ended.Duration > 0) {
		result.Started, result.Duration, result.Log = started, ended.Duration, path
	}

	if finish != nil {
		finish(ctx, result)
	}

	// Asked last, because a request to stop can come while leftovers are being
	// stopped or during finish, and neither has to show it.
	if result.State == Passed && r.interrupted(ctx) {
		result.State, result.Output = Interrupted, ""
	}

	r.tell(result)
}

func stateOf(ended command.Result) State {
	switch {
	case ended.Passed():
		return Passed
	case ended.Outcome == command.NotStarted:
		return NotStarted
	case ended.Outcome == command.TimedOut:
		return TimedOut
	case ended.Outcome == command.Cancelled:
		return Interrupted
	default:
		return Failed
	}
}

func (r *run) tell(result *Result) {
	select {
	case r.Progress <- *result:
	default:
	}
}

func (r *run) interrupted(ctx context.Context) bool {
	select {
	case <-r.StopNow:
		return true
	default:
		return ctx.Err() != nil
	}
}

// keepOutput keeps a hash, because the text has no limit. One of a part of the
// text is worth nothing, so a log that was not read to its end leaves none.
func (r *run) keepOutput(ctx context.Context, result *Result) {
	if result.State != Passed {
		return
	}

	hash := sha256.New()

	log, err := r.Logs.Open(result.Command)
	if err == nil {
		defer log.Close() //nolint:errcheck // it was only read

		for err == nil && !r.interrupted(ctx) {
			_, err = io.CopyN(hash, log, 1<<20)
		}
	}

	switch {
	case errors.Is(err, io.EOF):
		result.Output = hex.EncodeToString(hash.Sum(nil))
	case err == nil:
		result.State = Interrupted
	default:
		result.State = Failed
		result.Err = fmt.Errorf("what %s printed could not be read, and passes depend on it. Run womm again: %w", result.Command, err)
	}
}

// checks runs the checks. Verify has just found every file as it was.
func (r *run) checks(ctx context.Context) {
	results := r.record.Checks
	tasks := make([]schedule.Task, 0, len(results))
	index := func(name string) int { return indexOf(r.Config.Checks, name) }

	for i := range results {
		if check := &r.Config.Checks[i]; results[i].State != NotSelected {
			tasks = append(tasks, schedule.Task{Name: check.Name, Needs: check.Needs})
		}
	}

	parallel := defaultParallel(runtime.NumCPU())
	if r.Config.Parallel != nil {
		parallel = *r.Config.Parallel
	}

	outcomes, err := schedule.Run(ctx, tasks, schedule.Options{Limit: parallel}, func(limit context.Context, name string) schedule.Verdict {
		i := index(name)
		verdict := r.check(ctx, limit, i)
		r.end(i, verdict.Passed)

		return verdict
	})
	if err != nil {
		// Telling somebody may be what panicked, and after must still run.
		r.record.Err, r.Progress = errors.Join(r.record.Err, err), nil
	}

	needs := make(map[string]string, len(outcomes))

	for _, outcome := range outcomes {
		if outcome.State == schedule.Blocked {
			needs[outcome.Name] = outcome.Need
		}
	}

	for name, need := range needs {
		first := need
		for needs[first] != "" {
			first = needs[first]
		}

		result := &results[index(name)]
		if results[index(first)].State == Interrupted {
			// What the need would have come to is not known.
			result.State = Interrupted
		} else {
			result.State, result.By = Blocked, runlog.Check(need)
		}
	}
}

func indexOf(checks []config.Check, name string) int {
	return slices.IndexFunc(checks, func(check config.Check) bool { return check.Name == name })
}

func defaultParallel(cores int) int { return max(cores/2, 1) }

// check runs one check. The scheduler ends limit when nothing more is to run.
func (r *run) check(ctx, limit context.Context, i int) schedule.Verdict {
	check, result := &r.Config.Checks[i], &r.record.Checks[i]
	c := command.Command{Text: check.Run, Dir: filepath.Join(r.Root, check.Dir), Env: r.env, Timeout: check.Timeout}

	result.State, result.Err = r.lookAt(check.Dir)
	if result.Err == nil && check.UsesGit {
		c.Env, result.Err = r.Env.VariablesWithCommit(r.Commit)
	}

	if result.Err != nil {
		r.tell(result)

		return schedule.Verdict{}
	}

	halt := false

	r.one(ctx, limit, result, c, func(ctx context.Context, result *Result) { halt = r.settle(ctx, result) })

	return schedule.Verdict{Passed: result.State == Passed, Halt: halt}
}

// lookAt returns the state of a check that is to run in dir. One whose folder the
// project does not have has failed.
func (r *run) lookAt(dir string) (State, error) {
	root, err := os.OpenRoot(r.Root)
	if err != nil {
		return NotStarted, fmt.Errorf("the folder of the run could not be opened. Run womm again: %w", err)
	}
	defer root.Close() //nolint:errcheck // nothing is written through it

	info, err := root.Stat(filepath.Clean(dir))
	if err == nil && info.IsDir() {
		return NotStarted, nil
	}

	if err == nil {
		err = syscall.ENOTDIR
	}

	// Any other number is a fault of the machine. A path that leads out of the
	// folder has none.
	if number, found := errors.AsType[syscall.Errno](err); found && !slices.Contains([]syscall.Errno{syscall.ENOENT, syscall.ENOTDIR, syscall.ELOOP, syscall.ENAMETOOLONG}, number) {
		return NotStarted, fmt.Errorf("womm could not look at the check's dir %q. Run womm again: %w", dir, err)
	}

	return Failed, fmt.Errorf("the check's dir %q must be a folder inside the repository, and after setup and before it is not. Correct dir in womm.yml or add the folder, commit that unless you use --wip, and if there is a link on the way, make it relative: %w", dir, err)
}

// settle verifies the files after a check has ended, or setup, and reports whether
// to halt. It begins after the end of the command, so a clean answer covers all of it.
func (r *run) settle(ctx context.Context, result *Result) bool {
	r.verifying.Lock()
	defer r.verifying.Unlock()

	own := result.State
	if own == Passed || own == Interrupted {
		// This is what stands if the verification panics.
		result.State = Unverified
	}

	if r.clean {
		r.verify(ctx)
	}

	switch {
	case r.clean:
		result.State = own
	case result.State == Unverified && r.interrupted(ctx):
		result.State = Interrupted
	}

	return !r.clean
}

// verify asks whether the files are as they were, and keeps the answer. One that
// was not given, for whatever reason, is not clean.
func (r *run) verify(ctx context.Context) {
	r.clean = false

	if r.interrupted(ctx) {
		return
	}

	changed, clean, err := r.ask(ctx, r.Verify)
	r.record.Changed, r.clean, r.record.Err = changed, clean, unverified(err)
}

func unverified(err error) error {
	if err == nil {
		return nil
	}

	return fmt.Errorf("womm could not find out whether the project's files are still as they were. Run womm again: %w", err)
}

// ask calls Verify or Untouched, and says whether the answer is clean. When it is not,
// and err is nil too, files have changed or the run was interrupted.
func (r *run) ask(ctx context.Context, compare func(context.Context) ([]cleancopy.Change, error)) (changed []cleancopy.Change, clean bool, err error) {
	defer catch("the verification of the files", &err)

	changed, err = compare(ctx)

	switch {
	case err == nil:
		return changed, len(changed) == 0, nil
	case errors.Is(err, context.Cause(ctx)) && !errors.Is(err, git.ErrStillRunning):
		return changed, false, nil
	default:
		return changed, false, err
	}
}

// explain says why commands did not start, as far as that is not known yet.
func (r *run) explain(ctx context.Context, lists ...[]Result) {
	for _, results := range lists {
		for i := range results {
			switch result := &results[i]; {
			case result.State != NotStarted || result.Err != nil:
			case r.cause != runlog.Command{}:
				result.State, result.By = Blocked, r.cause
			case r.interrupted(ctx):
				result.State = Interrupted
			case errors.Is(r.record.Err, ErrNotBegun):
				// The record says why.
			case !r.clean:
				result.State = Unverified
			}
		}
	}
}
