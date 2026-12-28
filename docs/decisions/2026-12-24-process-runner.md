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
- **An empty command, or a path that is not absolute, is refused.** An empty command would succeed, and a relative path would lead into the folder womm was started in.
- **Files womm opens are never inherited,** because Go marks them so. A file that womm was itself handed by the program that started it is passed on, as with any program.

## A session, not only a process group

Each command gets its own session, which is also a new process group. With only a group, the command keeps the terminal womm was started from, and one that asks for a password there is suspended until its timeout. In its own session it has no terminal, so opening `/dev/tty` fails at once. It also means that Ctrl-C and the closing of a terminal reach womm alone, and womm then stops the commands in order. If womm is killed outright, its commands keep running, as they would with a group.

## Stopping

- **The sequence** is SIGTERM to the group, up to 5 seconds for the group to become empty, then SIGKILL, repeated until the group is empty or 5 more seconds have passed.
- **Leftovers:** when the main process ends, whatever is left in its group is stopped by the same sequence. The result stays that of the main process, and the duration does not include the stopping.
- **The race:** each time womm sees a command end, it first asks whether the caller had cancelled or the timeout had passed. If so, that is the result, whatever the exit code. A command that exits 0 while being stopped is therefore never a pass. If both had happened, the result is cancelled. A cancellation that arrives after womm has seen the end, while leftovers are being stopped, does not change the result.
- **A process that womm may not stop,** such as one started with `sudo`, cannot be killed by an ordinary user. womm does not wait for it for ever. It returns an error beside the result, and the command does not pass, because that process could still be changing files.
- **Process numbers:** a group's number cannot be used again while the group has a member. A signal could reach a stranger only if the group emptied and the system handed the same number to a new group within the few milliseconds between two looks. This is accepted.
- **Containers with no init process** may never clear away orphaned processes that have ended. A command that leaves one there takes up to 10 seconds longer, and its result is not affected.

## Timeouts and sleep

Go's timers use a clock that stands still while the machine sleeps, on macOS (`mach_absolute_time`) and on Linux (`CLOCK_MONOTONIC`). womm therefore also compares the wall clock, once a second and when the command ends, and the larger of the two times counts. A command that was running when the machine slept past its timeout is stopped within about a second of waking, and one that finishes first is still timed out.

A wall clock that is set forward can cause a timeout, which is a failure and never a false pass. One that is set back does not extend a timeout, but it can hide time spent asleep. The 5 seconds of the stop sequence do not count sleep.

## For the pull requests that follow

- **Ask `Passed`,** and never compare the exit code alone. It is -1 whenever the command did not end by itself.
- **An error beside any result** says that something may still be running, and must be shown.
- **Cancelled posts nothing.** It means the run was interrupted, not that the check failed.
- **`after` needs a context of its own,** because a cancelled context stops a command before it starts. A deadline on a context counts as a cancellation, so a timeout goes in `Timeout`.
- **A second signal** must stop at once, and this package has no way to cut the grace period short. The signal handling owes that.
- **A check may leave the group,** with `setsid` or a daemon. womm does not look for it, as the plan says.
