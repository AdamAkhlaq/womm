package engine

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/AdamAkhlaq/womm/internal/schedule"
)

// ErrRestoreChanged is in the Err of setup when files of the commit were not as they
// were after a restore. Nobody can tell whether the restore did it or a versions
// command, so the same cache must never be restored any more.
var ErrRestoreChanged = errors.New("after the saved setup had been restored, files of the commit were not as they were")

// Cache keeps what setup made for a later run. Its methods are called at most once
// in a run, when nothing else runs in Root. As with Verify, each must return soon
// after its context ends, and hears nothing of StopNow.
type Cache interface {
	// Restore puts what an earlier setup made into Root. It gets the results of the
	// versions commands, which have all passed.
	//
	// An error means that Root may hold a part of it, so that nothing may run there
	// any more. Any other problem belongs in the answer, and must have left Root as
	// it was, because setup runs then.
	Restore(ctx context.Context, versions []Result) (Restored, error)
	// Save keeps what setup has made. It is called only when setup has just run and
	// passed, and Verify has found every file as it was. It says whether
	// something was kept. The reason says, for the user, why nothing was, if that is no
	// problem. The error is only a warning, in either case.
	Save(ctx context.Context) (saved bool, reason string, err error)
}

// Restored is the answer of Cache.Restore. The zero value means that setup runs.
type Restored struct {
	// Done means that everything was restored, so that setup does not run.
	Done bool
	// Reason says, for the user, why nothing was restored. It is no problem.
	Reason string
	// Warning is a problem to show, whether or not Done is set.
	Warning error
}

// CacheRecord is what the Cache said.
type CacheRecord struct {
	// NotRestored and NotSaved are its reasons.
	NotRestored string
	NotSaved    string
	// AskedToRestore and AskedToSave are set once it was asked, and Saved if it kept
	// what setup made. Whether something was restored is the State of setup.
	AskedToRestore bool
	AskedToSave    bool
	Saved          bool
	// Warnings must be shown, and do not affect the verdict.
	Warnings []error
	// Unusable means that Restore left a folder in which nothing may run, or one that
	// could not be verified, and that nothing ran there after versions. The Err of
	// setup says why. The caller can run the same config in a new folder and without a
	// restore. False says nothing about the folder if the run was interrupted.
	Unusable bool
}

func (c *CacheRecord) warn(err error) {
	if err != nil {
		c.Warnings = append(c.Warnings, err)
	}
}

// restore asks for what an earlier setup made, and reports whether setup is settled
// by that. If not, setup has to run.
func (r *run) restore(ctx context.Context) bool {
	if r.interrupted(ctx) {
		return false
	}

	result, started := &r.record.Setup[0], time.Now()

	announced := *result
	announced.State, announced.Started = Restoring, started
	r.tell(&announced)

	r.record.Cache.AskedToRestore = true
	verified := false
	answer, err := r.askRestore(ctx)
	r.record.Cache.NotRestored = answer.Reason
	r.record.Cache.warn(answer.Warning)

	switch {
	case err != nil:
		r.record.Cache.Unusable = true
	case !answer.Done:
		return false
	case !r.interrupted(ctx):
		verified, err = r.verifyRestored(ctx)
	}

	// Asked last, as for a command.
	switch result.Err = err; {
	case r.interrupted(ctx):
		result.State = Interrupted
	case verified:
		result.State, result.Started, result.Duration = SetupRestored, started, time.Since(started)
	}

	r.tell(result)

	return true
}

// verifyRestored makes sure that nothing runs on files that a restore changed. The
// project did nothing wrong then, so they are not in Record.Changed. If Verify only
// says that it was stopped, the files are not verified and there is no error.
func (r *run) verifyRestored(ctx context.Context) (verified bool, err error) {
	changed, verified, err := r.ask(ctx)

	switch {
	case len(changed) > 0:
		problem := fmt.Errorf("%w, so womm ran nothing on them:\n%s\nIf a `versions` command changes them, correct that command", ErrRestoreChanged, strings.Join(changed, "\n"))
		if err != nil {
			problem = fmt.Errorf("%w\nBesides that, not everything could be compared: %w", problem, err)
		}

		err = problem
	case err != nil:
		err = fmt.Errorf("womm restored the saved setup and could not find out whether the project's files are still as they were: %w", err)
	}

	r.record.Cache.Unusable = err != nil

	return verified, err
}

// finishSetup verifies the files as soon as setup has passed, so that a change is
// known to be its own, and then has what it made saved.
func (r *run) finishSetup(ctx context.Context, result *Result) {
	if result.State != Passed {
		return
	}

	r.clean = true
	halt := r.settle(ctx, result)
	// The before commands come next, and nobody has verified those.
	r.clean = false

	if halt {
		r.record.ChangedBefore = len(r.record.Changed) > 0

		return
	}

	if r.interrupted(ctx) {
		return
	}

	saving := *result
	saving.State = Saving
	r.tell(&saving)

	saved, reason, err := r.askSave(ctx)
	r.record.Cache.AskedToSave, r.record.Cache.Saved, r.record.Cache.NotSaved = true, saved, reason
	r.record.Cache.warn(err)
}

func (r *run) askRestore(ctx context.Context) (answer Restored, err error) {
	defer catch("the restore of the setup cache", &err)

	return r.Cache.Restore(ctx, slices.Clone(r.record.Versions))
}

func (r *run) askSave(ctx context.Context) (saved bool, reason string, err error) {
	defer catch("the save of the setup cache", &err)

	return r.Cache.Save(ctx)
}

// catch turns a panic into an error. It has to be deferred itself.
func catch(task string, err *error) { //nolint:gocritic // it changes the result of its caller
	if value := recover(); value != nil {
		*err = &schedule.PanicError{Task: task, Value: value, Stack: debug.Stack()}
	}
}
