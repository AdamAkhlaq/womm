# Running commands

24 December 2026

These choices add to sections 6 and 7 of the [build plan](../plan.md) and apply to every command in `womm.yml`. None of them changes a decision in it. The code is `internal/command`.

## The shell

- **`/bin/sh -e -c -- <text>`.** The plan says `sh -c`. `-e` is added because, without it, a `run` of several lines reports only its last line, so a failing test on the first line would pass. GitHub Actions also runs its steps with `-e`. It applies to commands joined by `;` too. A line that may fail is written `command || true`.
- **`/bin/sh` by its full path,** not found through `PATH`, so a project's `PATH` cannot replace the shell.
- **`--`** keeps a command that starts with a dash from being read as an option of the shell.
- **Pipelines report their last command,** as the plan says and accepts: `pnpm test | tee log` passes when `tee` does. `pipefail` is not switched on where the local `sh` happens to have it, because the same `womm.yml` would then mean different things on different machines. The documentation must carry the warning, and the way round it, such as `bash -o pipefail -c '...'`.
- **`-e` has the usual gaps of a shell.** A failure in a condition, or before `&&`, does not stop the script.

## Files, input and environment

- **The environment is exactly the list given.** An empty list means an empty environment, never womm's own. The shell itself still sets `PWD` and a few others for the programs it starts.
- **The log file is appended to** and created readable only by its owner. The caller gives each run its own files. Appending also keeps later output in order when a command opens `/dev/stdout` again.
- **An empty command, or a path that is not absolute, is refused.** An empty command would succeed, and a relative path would lead into the folder womm was started in. So is a command with a NUL byte in it, which no program can be given.
- **A log path that holds something other than a regular file is refused** before it is opened. Opening a named pipe that nobody reads would wait for ever, before any timeout starts.
- **Files womm opens are never inherited,** because Go marks them so. A file that womm was itself handed by the program that started it is passed on, as with any program. Since 31 December 2026 this no longer holds for one that womm was handed as 3 to 82, when the command gets the [file of its run](2026-12-31-commands-of-a-killed-run.md) as 83. Go can put a file at a high number only by closing those in between. What a command finds then depends less on how womm was started.

## A session, not only a process group

Each command gets its own session, which is also a new process group. With only a group, the command keeps the terminal womm was started from, and one that asks for a password there is suspended until its timeout. In its own session it has no terminal, so opening `/dev/tty` fails at once. It also means that Ctrl-C and the closing of a terminal reach womm alone, and womm then stops the commands in order. If womm is killed outright, or ends in a panic, its commands keep running, as they would with a group.

## Stopping

- **The sequence** is SIGTERM to the group, up to 5 seconds for the group to become empty, then SIGKILL, repeated until the group is empty or 5 more seconds have passed.
- **Leftovers:** when the main process ends, whatever is left in its group is stopped by the same sequence. The result stays that of the main process, and the duration does not include the stopping.
- **The race:** each time womm sees a command end, it first asks whether the caller had cancelled or the timeout had passed. If so, that is the result, whatever the exit code. A command that exits 0 while being stopped is therefore never a pass. If both had happened, the result is cancelled. A cancellation that arrives after womm has seen the end, while leftovers are being stopped, does not change the result.
- **A process that womm may not stop,** such as one started with `sudo`, cannot be killed by an ordinary user. womm does not wait for it for ever. It returns an error beside the result, and the command does not pass, because that process could still be changing files.
- **A group that is not seen empty is an error,** whatever the reason. If the 5 seconds of SIGKILL pass and the group still has a member, the command does not pass, even when every signal was accepted.
- **Process numbers:** a group's number cannot be used again while the group has a member. A signal could reach a stranger only if the group emptied and the system handed the same number to a new group between two looks. womm looks every 5 milliseconds, but a busy or sleeping machine can stretch that without a limit. This is accepted.
- **A number that cannot be right is refused.** To the system, group 0 is the sender's own and -1 is every process it may signal, and 1 is the first process of the machine. The system also keeps only 32 bits, so a larger number would become another one, such as -1. womm sends nothing to a group number of 1 or less, above 2147483647 or equal to that of its own group. It returns an error at once that says it is a fault in womm, and the command does not pass, because nothing was stopped.
- **Processes that ended but were never cleared away** still count as members of their group. For a group with no other member, `kill` to the group returns success on Linux and `EPERM` on macOS, for signal 0, SIGTERM and SIGKILL alike. Once the parent has waited for the process, both return `ESRCH`. This was observed in CI on 28 December 2026, in the jobs `test (ubuntu-26.04)` and `test (macos-26-intel)`. These are also the answers for a process that is running and for one of another user, so womm cannot tell them apart and does not guess: the command does not pass.
- **Containers whose first process does not clear away orphans** are where this matters. There, a command that starts a background process and does not wait for it takes up to 10 seconds longer and then fails, although nothing is running any more. This false failure is accepted, because the opposite mistake would be a false pass. The error says what to do: start the container with a first process that does this, such as with Docker's `--init`, or leave no process behind. womm could later read the state of each member from the system and pass over those that have ended.
- **Stopping at once** cuts the wait for the group short. It has [a section of its own](#stopping-at-once).
- **`timeout` leaves the group.** GNU `timeout` is an ordinary command that makes a process group of its own. With `run: timeout 10m npm test`, womm's signal to the command's group reaches neither `timeout` nor what it started, and after womm's own timeout, or a cancellation, those processes keep running in the same session. This was seen with dash. A shell that replaces itself with the last command of a script, as bash can, keeps such a `timeout` in the group. Use womm's `timeout` setting instead, or `timeout --foreground`, which stays in the group.

## Stopping at once

Added on 28 December 2026. The plan says that a second signal stops at once. `Command.StopNow` is a channel that the caller closes to say so.

- **It cuts only the grace period.** The group still gets SIGTERM, and SIGKILL follows straight away or, when the group had been asked to end before, as soon as the channel is closed. womm still repeats SIGKILL until the group is empty or 5 seconds have passed, and still returns an error if it never is.
- **While the command runs,** it stops the command, and the result is cancelled. A caller that says "at once" means "stop", and ignoring the channel until the context has ended too would make a forgotten cancellation look like a hang.
- **Before the command starts,** it is cancelled and never starts, as with a context that has ended.
- **After a timeout or a cancellation,** the result stays what it was. A timeout that is being dealt with was a timeout, whatever made womm hurry.
- **When the command is seen to end,** the channel is asked about together with the context, and a closed one means cancelled, whatever the exit code and even if the timeout had passed too. Once womm has seen the end, and only leftovers are being stopped, closing it does not change the result, which can still be a pass. This is the same order as for a context.
- **A channel in the command, and not a second context.** Two contexts next to each other as arguments could be swapped without anything noticing, a nil context panics, and Go advises against keeping one in a struct. A nil channel is never ready, so a `Command` that does not set the field behaves as if it did not exist. Many commands can share one channel, and one that starts after it was closed sees it too.
- **It must be closed, never sent on.** A command that takes a value from the channel stops exactly as if the channel had been closed, so a value never lets the command that received it carry on. But only one command receives it. The others, and those that start later, learn nothing and carry on, and one of them can pass. A value left in a buffer stops whichever command looks first, perhaps one that had yet to start. The type lets this package only receive, but cannot keep the owner of the channel from sending. The `Done` channel of a context cannot be sent on, and cancelling twice is harmless where closing a channel twice panics. It is therefore the best one to pass.
- **That context must not come from the run's own.** Make it from `context.Background()`. One made with `context.WithCancel(runCtx)` ends when the run's context does, so the first signal would already stop every command at once, and no command of `after` would ever start. That is never a false pass, but it breaks the plan's promise that the first signal runs `after`.

## Timeouts and sleep

Go's timers use a clock that stands still while the machine sleeps, on macOS (`mach_absolute_time`) and on Linux (`CLOCK_MONOTONIC`). womm therefore also compares the wall clock, once a second and when the command ends, and the larger of the two times counts. A command that was running when the machine slept past its timeout is stopped within about a second of waking, and one that finishes first is still timed out.

A wall clock that is set forward can cause a timeout, which is a failure and never a false pass. One that is set back does not extend a timeout, but it can hide time spent asleep. The 5 seconds of the stop sequence do not count sleep.

## For the pull requests that follow

- **Ask `Passed`,** and never compare the exit code alone. It is -1 whenever the command did not end by itself.
- **An error beside any result** says that something may still be running, and must be shown. It is an `ErrStillRunning`, and then the run does not say that it left nothing: see [commands of a killed run](2026-12-31-commands-of-a-killed-run.md).
- **Cancelled posts nothing.** It means the run was interrupted, not that the check failed.
- **A second signal** closes the channel that every command of the run was given as `StopNow`, those of `after` included. A command of `after` that has not started by then does not run. If the channel is the `Done` of a context, make that context from `context.Background()` and not from the run's context, or the first signal already stops at once and `after` never runs.
- **`after` needs a context of its own,** because a cancelled context stops a command before it starts. A deadline on a context counts as a cancellation, so a timeout goes in `Timeout`.
- **Look at the context and the `StopNow` channel again** after `Run` returns, before recording or posting anything. A cancellation that arrives while leftovers are being stopped, which can take about 10 seconds, still returns a pass.
- **`internal/git` stops git in the same way,** with a few differences that the note on [stopping git](2026-12-28-stopping-git.md) gives. Its channel is an option of `git.Find`.
- **An orphan of a run that was killed outright** may still be running, and writing in the clean copy, when a later run starts there.
- **A check may leave the group,** with `setsid`, `timeout` or a daemon. womm does not look for it, as the plan says.

## Tests of this package

- **Nothing outlives the tests.** Commands have sessions of their own, so nothing would end them if the test binary died. A command that has to run until it is stopped therefore reads from a named pipe that only the test binary holds open for writing. The read ends when the test binary does, however that happens.
- **In a container whose first process does not clear away orphans,** the tests that leave a process behind fail after waiting for the full limit, for the reason given above. Where the first process does it only now and then, they pass but wait for it. Start such a container with an init process.
- **A test run that is killed, or that reaches Go's test timeout,** leaves a folder named `womm-command-test` and a number in the temporary folder, because nothing runs at such an end that could remove it. It holds only the named pipe and can be deleted once no test runs. A run whose tests merely fail removes it.
