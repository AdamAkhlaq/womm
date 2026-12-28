# Scheduler

28 December 2026

These choices add to sections 6 and 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/schedule`, which decides when each check of a run starts. It knows only names, needs and a limit: running a command, verifying the clean copy and recording passes belong to the engine that calls it. The note says "task" where the engine will say "check".

## How a run ends for each task

- **Four states:** a task `Passed` or `Failed` if it ran, is `Blocked` if a task it needs failed or was itself blocked, and is `NotStarted` if the run was halted or cancelled first. The zero value of a verdict is "did not pass", so a forgotten field can never be read as a pass.
- **A blocked task names one need:** the first in its own `needs` list that failed or was blocked. In a chain that is the nearest one and not the origin. It is worked out after the last task has ended, so it does not depend on which of several needs failed first.
- **Blocked wins over not started.** When a run is halted and a running task then fails, the tasks that need it are blocked by it, even if they also need a task that was not started. A task whose needs all passed or were not started is not started.
- **Advisory checks** get no special treatment. A need that did not pass blocks its dependants, whether it is advisory or not. For the scheduler, "passed" means only that the tasks which need this one may start.

## Order

- **Whenever a place is free, the first task in the given order whose needs have all passed starts.** With a limit of 1 the order is therefore the same whenever the verdicts are the same. With a higher limit it also depends on which task ends first.
- **`OnStart`** is called for each task as it starts, one call at a time and in order. When the run is halted or cancelled at that moment, the task may never reach the run function, and it then ends as `NotStarted` although it was announced. The run function cannot show that order: tasks that start together call it on goroutines of their own, and the operating system decides which one gets to print first. A finish needs no such call, because the run function knows when it is done.
- **The limit** may be any positive number and nothing is sized by it. Zero and negative numbers are errors.

## Halting and cancelling

- **A verdict can ask to halt.** From then on nothing starts, the context of the running tasks is cancelled, and `Run` waits for all of them. Cancelling the context given to `Run` does the same.
- **The exact guarantee:** the scheduler checks the context immediately before each start. A verdict that asks to halt cancels that context on the task's own goroutine, before the scheduler receives it, so no other task that ends at the same moment can cause a start in between. The task's own goroutine checks the context again immediately before it calls the run function, because `OnStart` and the start of a goroutine both take time. If the context is cancelled by then, the run function is not called.
- **What remains** is a cancellation between that last check and the first instruction of the run function. It cannot be told apart from a cancellation just after the task began, and it has the same effect: the task is running and its context is cancelled. The run function must therefore pass its context to the command it starts.
- **Verdicts are reported as they were given,** also after a halt. A task that ran to its end although it was cancelled can be `Passed`. The scheduler cannot know whether that pass still means anything, and the engine can.
- **Being halted or cancelled is not an error.** The states say what did not run.

## When something is wrong

- **A panic in the run function** counts as a failure of its task and halts the run. `Run` waits for the other tasks and then returns the outcomes with a `PanicError`, which holds the first panic and its stack trace. It is not passed on as a panic, so that the engine can still run `after` and remove the clean copy before it exits with code 4, an internal error. A run function that ends its goroutine with `runtime.Goexit` is treated in the same way. A panic on another goroutine that the run function started cannot be caught by anyone and ends womm.
- **A panic in `OnStart`** happens on the caller's own goroutine and goes on to the caller, after the running tasks have been cancelled and have ended.
- **Invalid input** is an `InputError` before anything runs: an unknown need, a task that needs itself, a cycle, a name used twice, a limit below 1, or no run function. A valid `womm.yml` cannot lead to any of them, so the message calls it a bug in womm. A need listed twice is harmless and accepted. So is an empty name, which is a name like any other here. A nil context is a mistake in the code that calls `Run` and panics before anything runs, as it does elsewhere in Go.
- **No tasks** is not an error and gives no outcomes. The engine decides what a run with nothing to run means.
- **A run function that never returns** keeps `Run` from returning. Leaving the task running would be worse. Timeouts and stopping belong to the code that runs the command.

## For the pull requests that follow

- **Verify inside the run function,** before it returns. Tasks that need this one start as soon as it has returned a pass. If the clean copy has changed, return a failure that asks to halt.
- **Never record a pass from the state alone.** After a halt for a changed clean copy, the engine must itself fail every check that was running since the last clean verification, whatever state it has here. After a signal, a check that was stopped is not a pass either.
- **Remember that the copy is dirty.** Between the moment a verification fails and the moment the run function returns the halt, the scheduler knows nothing, and another check can pass and let one that needs it start. The engine must keep a flag of its own, under its own lock, that is set when a verification fails and never cleared, and record no pass once it is set, also for checks that start later. An engine that only failed the checks running at the moment of detection would miss those.
- **Blocked after a signal:** a check stopped by Ctrl-C did not pass, so the checks that need it are `Blocked` by it. Before the engine prints that a check did not run because another failed, it must see whether that other one was interrupted.
- **An open question for the engine:** what to tell the scheduler when an advisory check exits with a code other than 0. The answer matters only to other advisory checks that need it: with "failed" they are blocked, with "passed" they run. The plan says that a check whose need failed does not run, and that an advisory check is recorded whatever its exit code, but not how the two meet. Under either answer, a timeout, a signal and a changed clean copy are "did not pass": "whatever its exit code" covers only a command that ended by itself.
- **`OnStart` holds up every other start** until it returns, so it should do no more than print or send.
- **Planning** may give the scheduler only some of the checks, but must include every check that those need. A missing one is an `InputError`. The plan's rule that a check that must run makes every check it needs run too gives such a set.
- **Tests of parallel code** can use the standard library's `testing/synctest`, as this package does. It waits until every goroutine is blocked, without any sleep, and fails a test that leaves one behind.
