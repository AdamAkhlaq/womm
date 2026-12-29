// Package engine runs the commands of a womm.yml in a folder that was prepared
// for them, and records what happened to each. It does not run the checks yet.
package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/AdamAkhlaq/womm/internal/command"
	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/runlog"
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
	Logs runlog.Run
	// StopNow, once closed, stops everything at once, after included. Cancel the
	// context of the run first. See command.Command for how to make it.
	StopNow <-chan struct{}
	// Progress, if set, receives a copy of a command's Result when the command is
	// about to start, as Running, and when it is over. It may turn out not to have
	// started after all, for want of its folder for example. Run never waits for
	// the receiver. A Result that finds the buffer full is dropped, and that is
	// never an error, so the Record is the only complete account. Nothing is lost
	// with room for two Results for each command that the config lists, checks
	// included. The channel must not be closed before Run returns.
	Progress chan<- Result
}

// Run runs the versions commands, setup, before and after. The checks are left
// NotStarted, so the verdict is never RunPassed. Run returns when the process group
// of every command is empty, or the Err of its Result says that it may not be. A
// process that left its group is for the project's after to stop.
//
// When ctx ends, the running commands are stopped, and after still runs if before
// had begun. The caller must look at ctx again before it acts on the record. Every
// field of in but Progress and StopNow must be set, or Run can panic.
func Run(ctx context.Context, in Input) *Record { //nolint:gocritic // a copy cannot change during the run
	return newRun(&in, command.Run).run(ctx)
}

type run struct {
	*Input

	execute func(context.Context, command.Command) command.Result
	record  *Record
	env     []string
	// cause is the command whose failure kept later ones from starting.
	cause runlog.Command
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

	return &run{Input: in, execute: execute, record: record, env: in.Env.Variables()}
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

	begun := r.prepare(ctx) && !r.interrupted(ctx)
	if begun {
		r.inOrder(ctx, record.Before, r.Config.Before, nil)
	}

	r.explain(ctx, record.Versions, record.Setup, record.Before, record.Checks)

	if begun {
		r.after(context.WithoutCancel(ctx))
	}

	r.explain(ctx, record.After)

	record.Interrupted = r.interrupted(ctx)
	record.Duration = time.Since(record.Started)

	return record
}

// prepare runs everything that comes before the before commands.
func (r *run) prepare(ctx context.Context) bool {
	if !r.inOrder(ctx, r.record.Versions, r.Config.Versions, r.keepOutput) {
		return false
	}

	if r.Config.Setup == nil {
		return true
	}

	r.one(ctx, &r.record.Setup[0], command.Command{Text: r.Config.Setup.Run, Dir: r.Root, Env: r.env, Timeout: r.Config.Setup.Timeout}, nil)

	return r.passed(&r.record.Setup[0])
}

// inOrder runs commands until one does not pass.
func (r *run) inOrder(ctx context.Context, results []Result, texts []string, finish finisher) bool {
	for i := range results {
		r.one(ctx, &results[i], r.short(texts[i]), finish)

		if !r.passed(&results[i]) {
			return false
		}
	}

	return true
}

// after runs every command, because each may clear up something of its own.
func (r *run) after(ctx context.Context) {
	for i := range r.record.After {
		r.one(ctx, &r.record.After[i], r.short(r.Config.After[i]), nil)
	}
}

func (r *run) short(text string) command.Command {
	return command.Command{Text: text, Dir: r.Root, Env: r.env, Timeout: shortTimeout}
}

func (r *run) passed(result *Result) bool {
	if result.State != Passed && result.State != Interrupted {
		r.cause = result.Command
	}

	return result.State == Passed
}

// finisher ends the work on a command that has ended, and can change its result.
type finisher func(context.Context, *Result)

// one runs a command and fills in its result. If set, finish is called before
// anybody is told that the command is over.
func (r *run) one(ctx context.Context, result *Result, c command.Command, finish finisher) { //nolint:gocritic // the copy is filled in here
	path, err := r.Logs.LogPath(result.Command)
	if err != nil {
		result.Err = err

		return
	}

	c.LogPath, c.StopNow = path, r.StopNow
	started := time.Now()

	if !r.interrupted(ctx) {
		announced := *result
		announced.State, announced.Started, announced.Log = Running, started, path
		r.tell(&announced)
	}

	ended := r.execute(ctx, c)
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
			}
		}
	}
}
