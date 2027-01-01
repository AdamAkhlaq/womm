# The lock on a working folder

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/lock`, which locks a file whose path the caller gives. Where lock files live is not its business.

CI is the only evidence about macOS, on macOS 26 on an Intel machine. No other version of macOS, and no Apple silicon machine, has been tried. There are two kinds of evidence:

- **"Tested"** means that a test in the package checks it on macOS and Linux in every CI run.
- **"Probed once"** means that a temporary test, since removed, logged it a single time. It is in commit `2d1851f` of pull request 12, and its output is in the logs of the CI jobs 161694060104 (macOS) and 161694060305 (Linux). Nothing would notice if a later system behaved differently.

## The kind of lock

womm uses `flock(2)`, through Go's standard library. Two locks on one file exclude each other whether they come from two processes or from one, and the lock is gone when a killed holder has been waited for. Both are tested.

- **Open file description locks** (`F_OFD_SETLK`) were the closest alternative. The length of the locked range can carry the holder's process id, so the system itself would answer who holds the lock. This worked on both systems (probed once), and Apple documents these locks. It loses on simplicity: Go's `syscall` package has no constants for them, so womm would keep its own numbers for each system or add a dependency, and use a length to mean something it does not. All it adds is a better message.
- **POSIX record locks** (`F_SETLK`) were rejected as unsafe. They belong to the process, so two parts of one womm would not exclude each other, and closing any descriptor of the file drops the lock.

**The kind of lock must not change between versions of womm.** With an open file description lock held on a file, a `flock` lock on the same file was granted on Linux and refused on macOS (probed once). Only that order was tried, not an open file description lock while a `flock` lock is held. One order is enough for the rule: on Linux, a version that used `flock` could start in a folder where a version that used the other kind was running. A test on macOS alone might not show the mistake.

## Who holds the lock

The error names no process. `flock` does not say who holds a lock, and asking with `F_GETLK` gave no process id on either system: -1 on macOS and 0 on Linux (probed once). A process id written into the file could be wrong: after a crash the old one stays until the next holder has written its own, and by then the number may belong to another program.

The message gives an `lsof` command instead, which showed the holder on both systems (probed once). It lists every process that has the file open, so for an instant it can also show one that is only trying to take the lock. Some Linux systems do not have `lsof` installed.

womm writes nothing into a lock file and never reads or empties one. A later version may write to it without confusing this one.

## What the package promises

- **A lock file is never deleted.** The one exception is the [file of a run](2026-12-31-commands-of-a-killed-run.md), whose name is never used again. If one were deleted while held, the next run would make a new file at the same path and lock that, and two runs would hold "the" lock. The files are empty, so keeping them costs next to nothing.
- **The lock lasts until `Release` or the end of the process.** The descriptor is a bare number and not an `os.File`, because Go closes an `os.File` that nothing refers to any more. A caller that lost track of its lock would lose the lock itself in the middle of a run.
- **Commands that womm starts do not hold the lock.** The descriptor closes when a new program starts. A test kills the holder while its child lives on, and the lock is free (tested). Between the moment a process is created and the moment it runs its program, it does have a copy. `Release` therefore unlocks explicitly before it closes, which ends the lock whatever copies exist. If womm is killed in that moment, the lock ends when the new process runs its program, or fails to. Until then a new run is told that the lock is in use, which is wrong but safe: there are never two holders.
- **Taking a lock twice in one process** fails with the same `HeldError` as from another process.
- **Release can fail** in theory. The caller should report it as a warning: it says nothing about the checks, and the lock ends with the process. Until then the caller must treat the lock as still held.
- **Everything else is an error that is not `HeldError`,** and never a lock: a relative path, a missing or unwritable folder, a folder, symbolic link, named pipe or socket at the path, and a file system without locks. Only the last part of the path may not be a link, since folders above it often are, such as `/var` on macOS.
- **A new lock file has mode 0600.** The mode of an existing file is left as it is. Anyone who can open the file can lock it, so its folder must be private to the user.

## Network file systems

The promise is for a local disk. On a network file system the outcome depends on the server and on how the folder was mounted: two machines may not exclude each other, a lock may be lost when the connection is, and the lock of a machine that lost power may stay until the server gives up on it. None of this was tested. If the file system refuses locks, womm stops with an error. If it accepts them without honouring them, womm cannot tell.

## For the pull requests that follow

- **`womm clean`** must never delete a lock file, not even while holding its lock, nor a folder that contains one. It takes a folder's lock before removing anything else of that folder's, and `HeldError` means that a run is using it.
- **Lock files belong outside the versioned part of the storage,** at a path that every version of womm works out in the same way.
- **Exit codes:** the engine maps `HeldError` to 4, and every other error from `Acquire` to 4 as well, since womm could not run.
- **After a hard kill the lock is free, but commands of the dead run may still be running.** Each command has a process group of its own, so it survives womm. Removing the leftover copy is not enough: the new copy is made at the same path, and an old command that uses absolute paths can go on writing into it. Verifying the tracked files would not show a change to an untracked or ignored one, such as a build output, so a check could pass on files that the old command wrote. Before it uses the new copy, the engine must make sure that none is left, as the note on [commands of a killed run](2026-12-31-commands-of-a-killed-run.md) says.
- **An end-to-end test that kills womm** and then expects the lock to be free must first wait for the commands that womm was starting. Each may briefly hold a copy of the descriptor, and the test would otherwise fail now and then.
- **Before womm marks a commit** it asks `InPlace`, as the next section says. `ConfirmPass` in `internal/run` does that.

## Whether the lock file is still in its place

*Added on 31 December 2026.*

A lock is on a file and not on its path. If the file is taken away during a run, the next run makes a new one, locks that and starts, although the first goes on. Both then use the same clean copy, so neither can say what it tested. womm cannot prevent this, but the holder can find it out: `InPlace` compares the locked file with what its path leads to.

- **What could take the file away during a run:** a user who empties the cache folder by hand, a tool that cleans caches or old files, a restored backup or a synchronised folder that puts another file there, or a whole cache folder that is moved. **womm itself never does,** and `womm clean` must not either, as said above.
- **Only the same file counts.** Another one at the path, a link to the locked file, a folder and nothing at all are `ErrReplaced`. What the file holds, its mode and further names of it do not matter.
- **If womm cannot look, that is an error of its own** and never "in place". Whoever marks a commit refuses for either.
- **It says how things are now.** If the file was away and is back, which only a move can do, womm does not see that another run could have started in between. It is also only as good as the moment it is asked, so ask right before the commit is marked.
- **`Acquire` does not ask it.** A file that is taken away between opening and locking it gives a lock that excludes nobody. `InPlace` then says so when it is asked.
