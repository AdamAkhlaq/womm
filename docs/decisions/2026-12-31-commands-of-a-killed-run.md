# Commands of a killed run

31 December 2026

These choices add to section 7 of the [build plan](../plan.md). They describe `internal/survivors`, which finds what a killed run left running before the next run makes its clean copy. The problem is in the note on [the folder of the clean copy](2026-12-28-clean-copy-folder.md#commands-that-survive-a-hard-kill): an old command can write into the new copy, because both have the same path, and a check can pass on what it wrote. One sentence of the plan is affected, and [has its own section](#what-the-plan-says-about-before).

`internal/run` calls it in every run, and [a section below](#in-a-run) says when.

## The design

- **Each run has a file of its own,** `runs/<folder id>/run-` and 26 random letters and digits, in womm's storage. The run locks it with `flock`, as the [lock on the working folder](2026-12-28-folder-lock.md) does, and hands the open file to the programs that it starts. All of them share one lock, and the system keeps it until the last of them has closed the file or ended, whatever its group or session.
- **The file is the record.** Nothing is written into it. A run that ends removes its file, and one that is killed cannot. The next run holds the lock of the working folder, so every file that it finds is from a run that did not end properly.
- **The next run tries each lock without waiting.** If one is held, womm stops with a `StillRunningError` before it makes or removes a clean copy. Free files are removed, and the run makes its own.
- **womm stops nothing and sends no signal.** A number read from the disk could belong to another program by now.
- **What a finished run left on purpose does not matter,** such as a build daemon. `End` removes the file and ends the lock for everybody who has it. Either would do.
- **A run that could not stop something does not call `End`.** The next run then finds it, as after a kill.
- **There is no gap when a command starts.** A new process has the file from the first moment, so a kill at any point leaves either a held lock or nothing that runs. A kill between making the file and locking it leaves a free file, and no command had been started.
- **After a power loss** every file is free, and nothing blocks.

The other options in that note are worse. A process group and a start time on the disk would have to be written before the command does any work, are read differently on each system, and lead to signals to a number. A supervisor for each command can be killed together with womm.

## The names and the folder

- **A name is never used twice.** It has 130 random bits. So removing a file is safe here, and nobody can hold a lock on another file with the same path.
- **The place and the names never change.** They are outside `v1`, because all versions of womm share the clean copy. A version that used others would not see what this one left.
- **Only files with exactly such a name are looked at or removed.** Anything else in the folder is left alone and does not matter.
- **Links are not followed.** `runs` and the folder in it must be real folders. If a link or anything else that is not a file has the name of a run, womm stops and says to remove it.
- **A storage that is full or can only be read** ends the run with an error, since womm could not note that the run goes on.

## Who has the lock

A program can close a file that it inherits, and some use low numbers for their own. So the callers hand the file on as descriptor 83. This was tried on 31 December 2026 on Linux only, with a stand-in for womm that killed itself:

| Has the lock | as 3 | as 83 |
|---|---|---|
| `sh`, `bash`, `make -j4`, `setsid`, `nohup`, an alias of git, `os.system` in Python | yes | yes |
| What node and `npm run` start | no | yes |
| `sh` after `exec 3>file` | no | yes |
| What perl, ruby, `go run` and git's filters start | not tried | yes |
| What `subprocess` in Python, `ProcessBuilder` in Java and `sudo` start | no | no |

The last row matters less than it seems, because the program itself keeps the file while it waits for what it started. That was seen for Python and `sudo`, and not tried for Java.

## What is not found

**A free lock means that nothing was found, and not that nothing is running.** These get away:

- **What was started by a program that closes its files, once that program has ended.** A Python script that starts a server and ends is one. The lock was free while the server ran.
- **Containers.** They are started by Docker's own service and never have the file.
- **Daemons that close their files,** as many do on purpose. Gradle's probably does, which was not tried.
- **What is running when the user empties womm's cache folder** during a run that is killed later. The run's file is gone, and the next run has nothing to look for.
- **What was started by a program that ends the lock itself,** as `flock -u 83` does. All that have the file share one lock, so it ends for them all.
- **Anything that a finished run left** outside its process group. The plan leaves that to the project's `after`.

## Looking only

`Look` is for `womm doctor`. It finds what `Begin` would and gives the same error, but makes, changes and removes nothing.

- **It takes a shared lock** on each file for a moment, and gives it back at once. A run's own lock refuses that, and two that look at the same time do not find each other.
- **The caller holds the lock of the working folder,** as for `Begin`. Without it, a run that goes on would look like one that was killed, and a new run could be refused because of the look. If that lock is held already, a run is going on and nothing is wrong.
- **A missing folder** means that there is nothing to find. Anything that keeps womm from looking is an error, never "nothing found".

## The message

It says that womm runs nothing until what is left has ended, to stop it or wait for it, and how to see it. `Begin` and `Look` give the same one.

- **On Linux** womm names up to ten processes with their numbers. It looks in `/proc` for those that have the lock itself, so a backup that only reads the file is not among them. The open files of another user's processes are hidden there, and `/proc` can be missing. So the message always gives the command too: `lsof`, and `fuser -v` for systems without it.
- **On macOS** there is no such list, so the message names no process. It gives the `lsof` command alone. `lsof` was seen to work there, as the note on the lock says. The option `-v` of `fuser` is from Linux, and whether macOS has it could not be confirmed.
- **`sudo`** is suggested in case nothing is shown.

## Handing it to git

- **`git.Alive`** is an option of `git.Find`, as `StopNow` is, so no git command can forget it. It holds for everything that comes from that `Git`, repositories included. Git gets the file as descriptor 83 and hands it on to filters and to aliases.
- **It takes a function,** which womm asks each time that git starts. The file belongs to a working folder, and only git can find that. Until then the function returns nil, and git starts without the file. Those first commands only read.
- **A command with `Network`** does not get it. It may leave a credential cache or an ssh connection behind on purpose, and it writes only into womm's own repository.
- **Files that womm itself was handed as 3 to 83** do not reach git with this option. Go can put a file at 83 only by closing the numbers in between, and it is done for `Network` too. Otherwise a womm that was started by a command of another run would pass that run's file on to a credential cache, which would then keep it for as long as it lives.
- **A closed file** is an error, and git does not start.
- **A low limit on open files** stops git from starting, already for the `git version` with which `Find` begins, and with `Network` as well. The error names the limit and advises at least 256.

## What the plan says about `before`

Section 7 of the plan says that the next run after a hard kill removes the leftover copy, and that a project's `before` should be written to clear leftovers. If `before` started a server that left its process group and has the file, the next run now stops before its own `before` could clear that server, and the user has to stop it. Containers are not affected. Whether that is wanted has been asked, and the plan's sentence stays as it is until then. For now the commands of `before` have the file, like all others. This package does not depend on the answer: a caller that does not want the commands of `before` to count does not give them the file.

## What only CI shows

Nothing was tried by hand on macOS. The tests run there, with real kills of a stand-in for womm. They cover a waiting command, a shell whose parent has ended, and a program in a session of its own. Apple documents that a copy made by starting a process refers to the same lock. The table and descriptor 83 were not tried there.

## Handing it to commands

- **`Command.Alive`** is the file, and the command gets it as descriptor 83. Without it nothing changes. Whoever makes the command decides, so it can be left out for some.
- **A file that was closed before** is an error, and nothing starts. Go would start the command without it and say nothing.
- **Files that womm itself was handed as 3 to 82** do not reach such a command, as the note on [running commands](2026-12-24-process-runner.md) says.
- **A low limit on open files** stops the command from starting. Go needs a few numbers above 83 for a moment: a hard limit of 86 was too low on Linux, and 87 was enough. How many it needs is Go's affair, so womm compares with no number. When a start fails for this reason, the error names the limit and advises a hard limit of at least 256. A soft limit does not matter, because Go raises it to the hard one for itself. So the error does not suggest `ulimit -n 256`, which only root may do once the hard limit is lower.
- **A womm that was started by such a command** has inherited the file, and so has a shell in between. If the first womm is killed, the second one and that shell are among what is still running, and they may be the user's own terminal session. womm does not close the file at its start, because it really was started by that run, and closing it could hide something else that is left.
- **`ErrStillRunning`** says that something of the command may still run: womm refused to signal the group because its number could not be right, the group was not seen empty after womm had killed it, or the main process did not end when it was killed. The run then does not call `End`. In a container whose first process does not clear away orphans it can also come from processes that have ended. Those hold no file, so the next run is not stopped by them.

## In a run

- **`Begin` comes right after the lock on the working folder,** before anything is made or removed at the path of the clean copy. After an error the run ends with exit code 4, and the old copy stays as it was.
- **Git gets the file from then on,** through the one `Git` that the run has. What git did before that only read.
- **The engine gives it to every command** in the one place that starts them, those of `versions`, `before` and `after` included.
- **`End` comes in `Subject.Release`,** when every command and every git has returned and the clean copy is gone, or stays because of `--keep`. It comes just before the lock is given up. An error is a warning.
- **`End` is left out** if a `git.ErrStillRunning` or a `command.ErrStillRunning` is anywhere in what the run says: its error, a warning, the reason why a check has no fingerprint, or the result of any command. One is enough, also in a run that was stopped, and `Choose` goes by the same rule when it fails. It is also left out after a panic, since nobody knows then what is left. A panic while womm saves a pass does not count, because saving starts no program. If nothing was, the next run finds a free file and removes it.
- **If womm is started by a check of another run** and both are killed, what the inner womm had started does not count for the outer run. It has the file of the inner run only.

## For the pull requests that follow

- **Whatever starts git or a command in a run** does so before `Subject.Release`, and leaves an error that says that something is still running where `Outcome` has it. After `Release` the file is closed, and git from the run's `Git` does not start.
- **`womm clean`** takes the lock of the working folder and calls `Begin`. After a `StillRunningError` it leaves that folder's copy and caches alone and says so. Otherwise it calls `End` when it is done. It never removes a file in `runs` itself.
- **`womm doctor`** takes the lock of the working folder and calls `Look`. `storage.RunsPath` and that lock can still make folders and a lock file in womm's own storage, as for every command.
