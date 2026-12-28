# The lock on a working folder

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/lock`, which locks a file whose path the caller gives. Where lock files live is not its business.

Statements about macOS marked "seen in CI" were observed on macOS 26 on an Intel machine, either by the package's tests or by a probe that is no longer in the code. No other version of macOS, and no Apple silicon machine, has been tried.

## The kind of lock

womm uses `flock(2)`, through Go's standard library. Two locks on one file exclude each other whether they come from two processes or from one, and the lock is gone when a killed holder has been waited for. Both were seen in CI on macOS and on Linux.

- **Open file description locks** (`F_OFD_SETLK`) were the closest alternative. The length of the locked range can carry the holder's process id, so the system itself would answer who holds the lock. This works on both systems, also seen in CI, and Apple documents these locks. It loses on simplicity: Go's `syscall` package has no constants for them, so womm would keep its own numbers for each system or add a dependency, and use a length to mean something it does not. All it adds is a better message.
- **POSIX record locks** (`F_SETLK`) were rejected as unsafe. They belong to the process, so two parts of one womm would not exclude each other, and closing any descriptor of the file drops the lock.

**The kind of lock can never change.** On Linux a `flock` lock and an open file description lock on one file do not see each other, so two versions of womm that used different kinds could run in one folder at once. macOS does make them exclude each other, seen in CI, so a test there would not show the mistake.

## Who holds the lock

The error names no process. `flock` does not say who holds a lock, and asking with `F_GETLK` gives no process id on either system (seen in CI). A process id written into the file could be wrong: after a crash the old one stays until the next holder has written its own, and by then the number may belong to another program.

The message gives an `lsof` command instead, which showed the holder on both systems in CI. It lists every process that has the file open, so for an instant it can also show one that is only trying to take the lock. Some Linux systems do not have `lsof` installed.

womm writes nothing into a lock file and never reads or empties one. A later version may write to it without confusing this one.

## What the package promises

- **A lock file is never deleted.** If one were deleted while held, the next run would make a new file at the same path and lock that, and two runs would hold "the" lock. The holder cannot notice. The files are empty, so keeping them costs next to nothing.
- **The lock lasts until `Release` or the end of the process.** The descriptor is a bare number and not an `os.File`, because Go closes an `os.File` that nothing refers to any more. A caller that lost track of its lock would lose the lock itself in the middle of a run.
- **Commands that womm starts do not hold the lock.** The descriptor closes when a new program starts. A test kills the holder while its child lives on, and the lock is free (seen in CI on macOS too). Between the moment a process is created and the moment it runs its program, it does have a copy. `Release` therefore unlocks explicitly before it closes, which ends the lock whatever copies exist. If womm is killed in that moment, the lock ends when the new process runs its program, or fails to.
- **Taking a lock twice in one process** fails with the same `HeldError` as from another process.
- **Release can fail** in theory. The caller should report it as a warning: it says nothing about the checks, and the lock ends with the process. Until then the caller must treat the lock as still held.
- **Everything else is an error that is not `HeldError`,** and never a lock: a relative path, a missing or unwritable folder, a folder, symbolic link or named pipe at the path, and a file system without locks. Only the last part of the path may not be a link, since folders above it often are, such as `/var` on macOS.
- **A new lock file has mode 0600.** The mode of an existing file is left as it is. Anyone who can open the file can lock it, so its folder must be private to the user.

## Network file systems

The promise is for a local disk. On a network file system the outcome depends on the server and on how the folder was mounted: two machines may not exclude each other, a lock may be lost when the connection is, and the lock of a machine that lost power may stay until the server gives up on it. None of this was tested. If the file system refuses locks, womm stops with an error. If it accepts them without honouring them, womm cannot tell.

## For the pull requests that follow

- **`womm clean`** must never delete a lock file, not even while holding its lock, nor a folder that contains one. It takes a folder's lock before removing anything else of that folder's, and `HeldError` means that a run is using it.
- **Lock files belong outside the versioned part of the storage,** at a path that every version of womm works out in the same way.
- **Exit codes:** the engine maps `HeldError` to 4, and every other error from `Acquire` to 4 as well, since womm could not run.
- **After a hard kill the lock is free, but commands of the dead run may still be running.** Holding the lock does not show that the clean copy is unused. The next run must allow for that when it removes the leftover copy.
- **A user who empties the cache directory by hand during a run** also deletes its lock file, and a second run can then start. womm cannot prevent this.
