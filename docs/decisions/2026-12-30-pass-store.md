# Pass store

30 December 2026

These choices add to section 8 of the [build plan](../plan.md) and follow the notes on the [check fingerprint](2026-12-30-check-fingerprint.md) and the [storage layout](2026-12-28-storage-layout.md). None of them changes a decision in the plan. They describe `internal/passes`, which saves, finds and deletes the results of checks. A run saves and deletes passes. Since 1 January 2027 it looks for them [before it marks a commit](2026-12-31-marking-a-commit.md), but it skips no check because of one yet.

Every doubt is settled by the first principle, never a false pass. When the store is not sure, there is no pass and the check runs.

## How a pass is kept

- **The key is the fingerprint alone,** as the plan has it: a check that is about to run deletes "every saved pass for that check's fingerprint". With the name in the key, a check that is renamed, fails, and gets its old name back would find the pass from before the failure. Two checks with one fingerprint are the same check under two names, so each may use the pass of the other.
- **Each fingerprint has a folder in `passes/`,** named by its 64 characters. So no name of a check has a part in a path. It holds one file, `pass`, and while the check runs also an empty file `run-` with a random end, its mark. Only `pass` is ever read, so there is never more than one pass to delete.
- **The name in a record is for people.** It is the name under which the check ran, and nothing compares it. A caller that shows it has to expect another name than the one in the config.
- **A record** has what the plan lists, and whether the check passed. It is JSON on one line, and before it, on a line of its own, the SHA-256 of that JSON. The hash is there because a damaged disk can turn one date or commit into another that looks as good. It does not protect against somebody who changes the file on purpose, who could do so with any file in womm's folder.
- **When it started** is what the age is measured from. The time at which it ended would make a long check look younger than it is.
- **Its own format version** is 2. It is raised with every change to a record. The plan's pass format version is that of the fingerprint. After a change of that one, a record is not found at all.
- **An advisory check's output** is in it since version 2, as the note on the [output of advisory checks](2027-01-01-output-of-advisory-checks.md) says. No record may be larger than 1 MiB.

## Finding one

`Find` returns a record only if all of this holds. Otherwise it returns a reason in words for the user and no error, and the check runs.

- It is a file, and not a link, a folder or a pipe, and has at most 1 MiB.
- The hash is right, the version is that of this womm, and the text is to the last byte what womm would write for what it says. So there is no unknown, missing or repeated field and nothing after it, and none of the eight fingerprints is zero.
- The fingerprint in it is the one that was asked for.
- It says that the check passed. A failed result of an advisory check is saved too, and a check that is not advisory can have the same fingerprint.
- It did not start after now, not even by a moment, and it started less than `max_age` before now. With `max_age: 0` there is never one.

**An error** means that the folder itself cannot be read, for example because a file is in its place. That is not the same as having no pass, so the caller hears of it. A folder that is missing is no error, because then there is no pass.

**The clock:** when it is set back, passes from before are dated in the future until it has caught up, so their checks run. What the store cannot notice is a clock that was wrong and still gives a possible age. A pass that was made while the clock was ten hours ahead is refused for those ten hours and then counts for up to ten hours too long. The same is true when the clock is set back by less than the age of the pass. Nothing that is kept over a restart could tell.

## Deleting, and who may save

The plan says that a pass always means "the most recent run of this check on these inputs passed". Deleting before a run is not enough for that when two runs of the same check overlap, in two folders or as two equal checks in one config:

1. Run B deletes the pass and starts the check.
2. Run A deletes the pass and starts it too.
3. B passes and saves, and A fails, in either order.

There is a pass, although a run that went on at the same time failed. Deleting once more when A ends without a pass helps only if B has saved by then. So a run can also lose the right to save:

- **`Begin` deletes the pass and takes the right to save from every attempt that began earlier.** It returns an `Attempt`, and only that can save. So nothing can be saved without a deletion before it.
- **`Discard` ends an attempt without a pass.** It deletes the pass and takes the right to save from every other attempt, so also from one that began later. It is for every end but a pass: a failure, a timeout, a blocked check, an interruption. An interruption says nothing about the check, but one rule is safer than two, and it costs only a run.
- **`Save` writes the record into the mark of its own attempt and renames that to `pass`.** If the attempt has lost the right, the mark is gone, and the writing or the renaming fails. `Save` then says that nothing was saved, which is no error. The mark is never made again for a pass.
- **`Save` of a failed result,** which only an advisory check has, first does what `Discard` does.

So a pass is there only if its attempt was the last to begin, and no attempt that was still running when it began has ended without a pass.

**One hole is left:** a run that is killed, or loses power, after its check has failed and before `Discard` leaves the pass of an attempt that began later. Nobody has recorded that failure anywhere. If the killed run was the last to begin, there is no pass, since `Begin` took the right from the others.

**Two equal checks in one config** share a record. When both run, the one that begins last can save. If either ends without a pass, there is no pass, and both run again next time. If one has a longer `max_age`, it may reuse a pass that the other finds too old. The other then deletes that pass and runs, and marking reads the pass again and finds the new one or none.

`Begin` makes a mark of its own. Then it lists the folder, removes the marks of all others, then the pass, and syncs the folder and `passes/`. `Discard` does the same without a mark, so it also works on a full disk. The order is what makes it right, without any lock:

- **A save meanwhile:** if its mark is removed first, the renaming fails. If the renaming comes first, the pass is there before the other comes to remove it. Either way there is no pass from an earlier attempt when `Begin` or `Discard` returns, and none can come after that.
- **Two attempts that begin at once:** each makes its mark before it lists, so at least one sees that of the other. One of them can save, or neither. Neither costs one more run.
- **An attempt that begins while another ends without a pass** may keep its right or lose it. It started after that failure was known, so its pass may stand.
- **Two saves:** only one attempt can have a mark once both have begun, so there is at most one.
- **Finding during any of this:** a renaming is one step, so there is a whole record or none. `Find` can return a pass that is deleted a moment later. That is why the plan reads every pass again before a commit is marked.
- **A folder of its own for each fingerprint** keeps the list short. A list that is read in several steps while others delete from the folder could leave out a file on some disks.

This relies on what one system call does at once, and on nothing that a process remembers, so it is the same for goroutines and for processes. It holds for one computer, not for a cache folder on a network disk that two share.

**The folder of a fingerprint must be a real folder,** because womm deletes what it finds there. A link in its place is an error of each call, wherever it leads, and nothing is read, made or deleted behind it. Each call looks again, so that also holds for a link that is put there between two calls of one attempt. `passes/` itself may be a link, for a person who keeps womm's folder on another disk.

**What it costs:** of runs on the same inputs that overlap, only the last to begin is saved. If the earlier one passes, a later run cannot reuse that.

## Errors and power loss

- **After an error of `Begin` the check must not run,** since its old pass may still be there, or may come back. That includes a failed sync. A second try syncs again, even if there is nothing left to delete, because another womm may have deleted the pass and been killed before its own sync. Some systems report a failed sync only once, so a second try can succeed although the disk still has the old pass. A disk that does so is broken, and womm has shown the first error.
- **What is no pass and cannot be deleted does not stop a check.** That is only a folder with something in it. Then nothing can be saved there, and each `Save` says so.
- **After an error of `Discard`, or of `Save` with a failed result,** a pass of another attempt may still be there or come back. The caller has to say so.
- **After an error of `Save` with a pass there is no pass** from this attempt. The check's result still stands for the run that made it.
- **A power loss during a save** can lose the pass, or leave the mark behind. The record is on the disk before it gets its name, and a folder is not synced after a save, because a lost pass only costs a run.

## What the callers owe

The engine:

- **It calls `Begin` as soon as it decides that a check will run,** before anything of it starts, also when a need of the check then fails. It keeps the attempt until the result is known, and ends each one with `Save` or `Discard`.
- **It calls `Save` only when a pass may be recorded** as the plan lists it, after its last look for an interruption, and `Discard` otherwise, as soon as it knows. For an advisory check it also saves a failure, with `Passed` false, once something reads that. Until then the engine [discards it](2026-12-31-saving-passes.md).
- **It measures `Started` with the system clock** just before the command starts.
- **An error of `Begin`** ends the check as something that womm could not do, not as a failure of the project. One of `Save` with a pass is a warning. One of `Discard`, or of `Save` with a failed result, has to be shown as an error of womm, whatever the check did.

Marking a commit:

- **It calls `Find` again for the pass of every blocking check,** with the time of that moment, whether the run reused the pass or saved it. Without a record there is no tick. The note on [marking a commit](2026-12-31-marking-a-commit.md) settles that.
- **A check that this run itself ran** can lack a pass, because the same check has begun or failed elsewhere since. The run then does not mark on its own result.

`womm clean` and the removal of old passes:

- **They have [a note of their own](2026-12-30-pass-expiry.md),** which settles what stood here. `Begin` tries again when the folder of a fingerprint is removed just then. Whoever removes an old pass need not sync, because `Begin` and `Discard` now sync `passes/` as well.
