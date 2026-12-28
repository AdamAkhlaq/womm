# Stopping git

28 December 2026

These choices add to sections 3 and 7 of the [build plan](../plan.md) and to the note on [git plumbing](2026-12-24-git-plumbing.md). None of them changes a decision in the plan. They describe how `internal/git` stops git and what git started. The way `internal/command` stops a project's commands is in the note on [running commands](2026-12-24-process-runner.md), and this follows it wherever git gives no reason to differ.

## Stopping at once

- **The plan says** that a second signal stops at once. `git.StopNow` gives a channel for that, which the caller closes. Nil means never.
- **An option of `Find`,** and not a field of each `Command`. A run then says it once, and a new git command cannot forget it. It covers `git version`, which `Find` itself runs, and every `Repository` from `Discover` and `Bare`. It cannot be changed later, when some repositories would have been made with the old value.
- **It cuts only the grace period.** The group still gets SIGTERM, and SIGKILL follows straight away or, when git had been asked to end before, as soon as the channel is closed.
- **A command that has not started never does.**
- **It must be closed, never sent on.** A command that takes a value stops as if the channel had been closed, but only one command receives it.

## What `Run` returns

- **`ErrStopped`** whenever the context had ended or the channel was closed by the time womm saw git end, or before git started. This holds whatever git's exit code. A git that cleans up and exits 0 while it is being stopped is therefore never a success. If the context had ended, the error wraps its cause too, also when both had happened.
- **Once womm has seen git end by itself,** a request to stop that comes later does not change the result. It only shortens the wait for what git left behind.
- **`ErrStillRunning`** when the group was not seen empty 5 seconds after the first SIGKILL. It can come together with `ErrStopped`. It is never a `CommandError` as well, even if git failed: callers read answers from exit codes, such as 1 for "no such setting", and would then drop the error. Git's own message is in the text.
- **SIGKILL is repeated** until the group is empty, because a process can start another one while the group is being killed.

## What the system answers

`kill` to a group answers `ESRCH` only when the group is empty, so that is the only answer that means "gone". For a group that holds only processes that have ended and were not waited for, Linux answers with success and macOS with `EPERM`. For one that holds only processes of another user, both answer `EPERM` to an ordinary user. womm used to take any error for "gone". `EPERM` now counts as "still there" on both. A test makes a group with nothing but an ended process, and so checks the real answer on each system that it runs on. A process of another user cannot be made without that user's rights, so there the answer is made up in the test.

In a container whose first process does not clear away orphans, stopping git can therefore take up to 10 seconds and end with `ErrStillRunning`, although nothing runs any more. The error says so. `internal/command` accepts the same.

## What git leaves behind when it ends by itself

Some of what git starts is the developer's and is meant to live on. Looked at with git 2.38.0, 2.43.0 and 2.56.1 on Linux:

| Program | Leaves git's process group? | How this is known |
|---|---|---|
| `git credential-cache--daemon` | No | Seen with all three versions. The source has no call to `setsid` for it |
| A shared ssh connection (`ControlPersist`) | The connection itself does. Its `ProxyCommand` stays | Seen with OpenSSH 9.6 |
| `git fsmonitor--daemon` | Yes, but womm turns it off | Seen with 2.56.1, which calls `setsid` |
| `git gc` and `git maintenance` in the background | Yes | Read in the source of 2.56.1, `daemonize` in `setup.c` |

Nothing was run on macOS. The source of git makes the same calls there, so the table should hold.

The programs that stay in the group need a remote. A command without `Network` is refused every transport, so git asks for no credentials and starts no ssh. That is where the line is drawn:

- **Without `Network`,** whatever is left in the group is stopped, with the same grace period. These are the commands that run filters, such as a checkout. A filter that leaves a process behind could otherwise write into the clean copy after `Run` has returned.
- **With `Network`,** what is left is not touched. Stopping it would empty the developer's credential cache, or cut a shared ssh connection that goes through a proxy command. Principle 3 of the plan forbids that. Such a command runs git and the developer's own ssh and credential helpers, and not the project's programs.
- **When womm stops git,** the whole group is stopped in both cases, as before. A credential cache which that very command started then goes too, since womm cannot tell it from a program that is still writing. One that was running before is in another group and is never touched.

What git printed is taken when git ends, before anything is stopped, so a leftover adds nothing to it.

## For the pull requests that follow

- **Which channel:** give `git.Find` the same channel as every command's `StopNow`. The `Done` channel of a context is the best one, if that context is made from `context.Background()` and not from the run's own. With one made from the run's context, the first signal would already stop at once.
- **Cancel the run's context first,** then close the channel. Code that looks at `ctx.Err()` to tell a stop from a failure then sees both. Code that has only the error should ask for `ErrStopped`. A fetch that was stopped must not count as one that failed, or womm would go on with an older base.
- **Clearing up after the run,** if it needs git, needs a context that has not ended. Once the channel is closed, a git that was given it starts nothing more.
- **`ErrStillRunning`** means that something may still be writing where git was at work. Do not use what the command made, record no pass, show the error, and exit with code 4, or 130 when the run was interrupted. Do not remove the clean copy then, because the process could write into it again. The next run removes it.
- **Never check out files in a command with `Network`.** Fetch first, then check out in a second command. `git clone` and `git pull` do both.
- **`git credential` commands** need `Network` if they are ever used, because without it the credential cache that they start is stopped.
- **A git that was killed** cannot clean up. It can leave lock files and unfinished packs. In the clean copy they go with the copy. In womm's own storage a lock on a reference would make later commands fail, so whatever writes references there must cope with it.
- **A program that leaves the group,** such as a filter that calls `setsid`, is not looked for, as with the project's commands.
- **Sharing the code** that stops a group with `internal/command` would be a refactor, so it is not done here. The two differ in their errors only.
