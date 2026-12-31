# Removing old passes

30 December 2026

These choices add to sections 7 and 8 of the [build plan](../plan.md) and to the note on the [pass store](2026-12-30-pass-store.md). None of them changes a decision in the plan. They describe what `internal/passes` has for the end of a run and for `womm clean`: `RemoveExpired`, `RemoveUnused`, `Usage` and `Close`. A run calls the first and the last. Nothing calls the other two yet.

## What removing can and cannot do

**Removing a file never makes a pass.** Whoever tidies up only takes away: a pass, the mark of an attempt, or an empty folder. So at worst a check runs again, or a run cannot save its pass. That holds whatever goes wrong with the locks below. They are there so that nobody loses something that is in use, and not to keep passes true.

One thing had to change for this. A folder can be removed with its old pass still in it as far as the disk knows, and then be made again by an attempt. After a power loss the old folder could be back in place of the new one, and with it a pass from before a failure. So `Begin` and `Discard` now sync `passes/` too, and not only the folder of the fingerprint. That is one more sync for each, and whoever tidies up needs none.

## What is in use

**A run holds a shared lock on the folder of each fingerprint that it uses.** `Begin` takes it before it makes its mark, and `Find` before it reads. The lock lasts until the attempt ends. For a pass that was found or saved it lasts until `Close`, because the run reads it again before it marks a commit. Several runs can hold it at once.

**Whoever tidies up needs the lock alone,** and does not wait for it. If any run has it, the folder stays as it is. If it gets the lock, no run is using the folder, so every mark in it was left by a run that was killed. The kernel ends a lock with its process, however that ends. So nothing depends on the age of a mark or on a process id, and a check may run for days.

- **A lock on the working folder would not do,** because all worktrees of a project share the store and each has a lock of its own.
- **`Begin` after the folder was removed:** no mark can be made in a removed folder. `Begin` then makes the folder again. If another run was quicker, `Begin` finds another folder than the one that it had looked at, and it looks again.
- **`Begin` and `Find` wait for somebody who is tidying up,** which takes well below a millisecond for each folder. They try for about a second. If that womm was stopped in the middle, with Ctrl-Z for example, they go on without the lock. Then the run can lose its pass, and no more.
- **Another run's `Begin`** still deletes a pass that is in use, as the plan says. A lock is no protection from that and must not be.

## Expired passes

- **`RemoveExpired` takes a limit from the caller,** the longest `max_age` in the config. The store cannot know it. Another worktree can have a config with a longer one. Its pass can then go too early, unless a run is using it, and its check runs again.
- **A pass that is younger than the limit is never removed.** Its age is counted as `Find` counts it, from the start of the run, and one that is exactly as old as the limit goes, as `Find` refuses it. So with the longest `max_age` as the limit, nothing that `Find` would return for this config is removed.
- **It first looks at when something changed last in the folder of a fingerprint.** That is never before the start of the run that saved the pass, so if the folder is younger than the limit it is left alone without being opened. That makes it cheap. A pass can stay a little longer than it has to, which does no harm.
- **A clock that was set back:** a pass or a folder from the future stays, because the clock may be wrong now and right later. `Find` does not use such a pass until then. If the clock is never that late again, only `womm clean` removes it. A clock that is far ahead makes every pass look too old, and then they go.
- **A record that cannot be used** goes too, but only once its folder is as old as the limit. It may be from another version of womm that runs in turn with this one. If it went at once, the two would remove each other's passes in every run. A damaged one does no harm in the meantime, because `Find` refuses it, and `Begin` deletes it.
- **After about a second it stops,** and the next run does the rest. That is no error and there is no warning. A project that nobody tested for a while can have thousands of old passes, and until they were gone the run would hold the lock on its folder and show nothing. The second is counted from the first folder, so a disk that is slow to list them does not use it up. It does not matter which passes go first, because one that is too old is never used. This was added on 31 December 2026. Old passes behind very many young ones were left out: a run looks at 200,000 to 280,000 young folders in its second, so with 1,000,000 of them it hardly gets to the old ones, which then only take up disk space. `RemoveUnused` has no such limit, because `womm clean` is asked to remove everything.
- **A failed result** of an advisory check expires like a pass.
- **What killed runs left** goes in the same way, with the folder. So the folders of old fingerprints no longer pile up.

## For `womm clean`

- **`RemoveUnused` removes all that no run is using,** whatever its age, and returns how many folders were left because a run uses them.
- **`Usage` returns the room on the disk,** counted in blocks as the disk gives it, and the number of results.
- **All three stop when their context ends,** after the folder that they are at, and the error says so. `Usage` returns what it has counted by then. They do not follow each other's work: a pass that is saved meanwhile may be counted or not.

## What stays, whatever its name is

Only this is ever removed: in a real folder whose name is a fingerprint, a file called `pass`, files whose names are exactly those of a mark, and then the folder if it is empty. A link is neither followed nor removed, and neither is a folder, a pipe or any other file. The folder is removed with a call that can remove nothing but an empty folder, so it does not matter if something else has taken its place.

`passes/` itself stays, and may be a link.

## What it costs

On the Linux machine where this was written, with 10,000 fingerprints: 0.04 seconds for `RemoveExpired` when nothing is old, several seconds when all 10,000 go at once and nothing stops it, and 0.25 seconds for `Usage`. With the limit of a second, a run removed about 4,000 to 5,000 there, so 10,000 are gone after a few runs. With 100,000 old ones a run took 1.05 seconds instead of 32, and it takes many runs until they are gone. How many depends on the machine. An open file is needed for each check that is running, reused or saved, until `Close`.

## What the callers owe

The engine:

- **It uses one `Store` for the whole run,** and calls `Close` after the commit is marked, or when the run ends without that. A process that ends does the same.
- **It calls `RemoveExpired` at the end of a run,** when the result is known, with the system clock and the longest `max_age` of the config. The note on [saving passes](2026-12-31-saving-passes.md#old-passes) says when exactly. It is not for `--dry-run`. With `max_age: 0` at the top and for every check, all results go that no run is using.
- **An error is a warning,** and changes neither the result nor the exit code. No pass that is too old is used because it was not removed, and the next run tries again.

`womm clean`:

- **It asks `Usage`, then `RemoveUnused`, then `Usage` again** if it wants to say how much was freed. It does not need the lock of any working folder for this.
- **An error means that it could not do all that was asked,** which is exit code 4 in the plan. One folder that cannot be removed does not keep the others from it.
