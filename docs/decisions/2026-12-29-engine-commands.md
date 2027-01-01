# Running a config's commands

29 December 2026

These choices add to sections 3, 5, 6, 7 and 8 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/engine`, which runs the commands of a config in a folder that the caller has prepared, and records what happened.

## What runs after a failure

- **`after` runs once `before` has begun,** even if the first `before` command fails, because that command may have started a container by then. Section 6 of the plan says that it "always runs if `before` started". When the config has no `before`, that step still begins, and `after` runs. It does not run when a `versions` command or setup failed, when setup changed files and there is a setup cache, or when the run was interrupted before that step. If the interruption comes in the instant before the first `before` command starts, `after` can still run with nothing to clear up, which does no harm.
- **Every `after` command runs,** also when an earlier one failed, because each may clear up something else. In the steps before the checks the first failure is the last command. The other checks go on when one fails, except those that need it.
- **A failed `after` does not change the verdict.** Section 14 of the plan lists it among what must not block a tick: "A warning. Passes, tick and exit code are unaffected".
- **`versions` commands may take 5 minutes** each. The plan gives them no timeout, and none may run for ever, so they have that of `before` and `after`.

## Verifying the files

The caller gives `Verify`, which compares the tracked files with what was prepared. It returns entries of the type `cleancopy.Change`, and the `Record` keeps them as they are, so whoever shows them never has to read a line. The engine uses that type and has none of its own: a second one would hold the same fields and need a conversion that can go wrong. It needs `cleancopy` for the type and for the lines in its errors, and still knows nothing about how a copy is made.

- **When:** straight after the `versions` commands, where [more is compared](2026-12-30-versions-change-nothing.md), straight after setup if there is a [setup cache](#the-setup-cache), once after `before` and before the first check, each time a check has ended and before anybody is told its result, and once after `after`. A check that is blocked, whose `dir` cannot be used or whose commit is not a full hash asks for none. One that `internal/command` could not start does, for example when something else is at the path of its log.
- **The order:** a verification begins after the end of the check that asks for it, and no two overlap. The next check to end waits its turn. So a clean answer covers the whole of the check that asked, and a check passes only with one. Another check may start meanwhile and change a file that `Verify` has read already. That check has not ended, so its own verification, or that of any check that ends before it, still finds the change.
- **What stays unnoticed** is a file that was changed and put back between two verifications.
- **After an answer that is not clean** there is no other one, and nothing passes any more: not the check that asked, nor one that is running, has ended and waits its turn, or starts in the gap before the scheduler hears of it. The scheduler starts nothing more and the running checks are stopped. Checks that had passed stay so. One that failed by itself keeps its exit code, and the others are "unverified", also those that never ran.
- **A change before the first check,** and after the `versions` commands, must come from setup or `before`. No check starts, and the run has failed.
- **A change found only after `after`** is a warning, and so is an error there. Section 8 of the plan asks that the files matched when the check finished, and each check that passed has its own clean answer by then. This verification is left out when an earlier one was not clean, or the run was interrupted or failed inside womm.
- **An error is not a clean answer.** The checks stop in the same way, but the exit code is 4 and not 1, unless a check has failed or files were seen to change. A panic in `Verify` is such an error, and so is a missing `Verify`: womm calls it before the first check, and no check starts.

## Needs, folders and advisory checks

- **An advisory check that exits with another code than 0 has failed,** so an advisory check that needs it does not run. This answers the open question in the note on the [scheduler](2026-12-28-scheduler.md) with the plan's own rule for needs.
- **A check that waits for an interrupted one is interrupted too.** What the need would have come to is not known.
- **A `dir` that is missing, is no folder or leads out of the copy through a link** is a failed check with exit code 1, since the project is wrong. So is one behind an absolute link that stays inside, because `os.Root` refuses every absolute link. The engine looks through `os.Root` just before the check starts, because setup and `before` can make the folder. If the machine will not let it look, for example with too many open files, the check could not be started. This is no protection against a check, which can go to any folder by itself.
- **The commit is a field of `Input`,** and not a second list of variables made by the caller, so that one place decides that only checks with `uses_git` are told.

## The verdict

- **An interruption comes first,** because exit code 130 posts nothing. Then comes a failure that womm saw, and then anything that womm could not find out.
- **A failed `versions` command** gives exit code 4, as section 7 says, also when it timed out.
- **A command that womm could not start,** for example because the disk is full, gives exit code 4 and not 1. womm does not know that anything is wrong with the project, and exit code 1 says so on GitHub.
- **An advisory check never counts.** If it changes files after every blocking check has passed, the run passes and the record names the files. If it does so earlier, the blocking checks that had not passed never will, and the run fails. If womm cannot verify the files after it, the exit code is 4, because womm itself failed. That is so also when every blocking check already has its own clean answer, as the maintainer decided on 29 December 2026.
- **A panic** that the scheduler caught gives exit code 4, and `after` still runs. The engine then tells nobody anything more, because telling may be what panicked.
- **A pass during an interruption is none.** Nothing is recorded as passed unless the run was not being stopped when the last step for that command had ended. A request to stop that comes while a command's leftovers are being stopped does not show in what `internal/command` returns, and another can come while the output is hashed. So the engine looks last of all, just before it tells anybody the result.

## The setup cache

`Input.Cache` is an interface with two methods, `Restore` and `Save`. The engine does not know `internal/setupcache`. It needs a place inside the run because the key of a cache covers the output of the `versions` commands. Without a `Cache`, or without setup in the config, a run and its record are as they were before.

**Restoring** comes when every `versions` command has passed, in place of `setup.run`. `Restore` gets their results. There are three answers:

- **Restored.** The files are verified at once. If they are as they were, setup is `SetupRestored`, which is neither "passed" nor a missing setup, and counts like a pass for what follows and for the verdict. There is no save.
- **Not restored.** Setup runs. The answer can carry a reason, which is no problem, or a warning, or both. The folder must be as it was.
- **An error.** The folder may hold a part of a cache, and nothing more runs in it. Setup is "not started" with this error, untouched, in its `Err`, everything after it is blocked by setup, and the exit code is 4. `CacheRecord.Unusable` says so. `after` does not run, because `before` had not begun. A panic counts as this error too.

An error means the worst, and a harmless problem has to be named as one. A caller that forgets the difference then ends a run for nothing. The other way round, setup would run on half a cache, and a check could pass on what that gives.

**A restore that changed files of the commit** is treated as such an error, and a line for each is in the `Err` of setup. It is not in `Record.Changed`, and the exit code is 4 and not 1, because the project did nothing wrong. The engine does not go on with `setup.run`, since the folder is no longer what was prepared. The caller can do so in a new one. Ending the run is not enough: the cache is still there, so the next run would restore it and stop in the same way. The caller therefore has to make sure that it is never restored again. What `internal/run` does is in [its own note](2026-12-29-what-a-run-tests.md#the-setup-cache). The error gives no advice, because `internal/run` begins again by itself. It blames the restore, because the files were compared just before it if there is any [`versions` command](2026-12-30-versions-change-nothing.md). If the files cannot be verified after a restore, the exit code is 4 as well, and `Unusable` is set too, because nobody knows whether anything may run in that folder. If the run is stopped during this verification, setup counts as interrupted. `Unusable` is then set only if `Verify` still found changes, or failed for a reason of its own. So after an interruption, `Unusable` being false says nothing about the folder.

**Saving** comes after `setup.run` has passed and a verification straight after it was clean, before the first `before` command. So "at once" in step 6 of the plan means after that verification.

- **Why there is one more verification:** the cache holds none of the project's files. If setup changed one, this run would fail, but the next would restore the cache, find the files as committed and pass. The verification after `before` comes too late, because `before` may have changed what is to be saved.
- **What it costs:** one more reading of every tracked file in a run with a cache, whether setup ran or was restored. For 50,000 files the note on the [content of the clean copy](2026-12-29-clean-copy-content.md) measured 0.7 to 1.0 seconds.
- **If setup changed files,** setup is "unverified" and all that follows is blocked by it. The run has failed with `ChangedBefore`, and the record says that it was setup and not `before`. If womm could not find out, the exit code is 4. Nothing is saved in either case, nor after a failed or interrupted setup.
- **Adding `setup.cache` can make a run fail that passed before.** Say setup runs `npm install`, which changes `package-lock.json`, and `before` runs `git checkout package-lock.json`. Without a cache the first verification comes after `before`, finds nothing changed, and the run passes. With a cache it comes straight after setup, and the run fails with exit code 1. That is meant: a cache must never be saved from such a copy. The way out is a setup that leaves tracked files alone, for example with `npm ci`.
- **A save never changes the verdict.** Its error or panic is a warning, and what it did not save has a reason. `Save` says itself whether something was saved, because it can save and still warn, for example that an older cache could not be removed. `Record.Cache` keeps that, and whether each method was asked at all.
- **An interruption during a restore or a save** is one of setup, so setup counts as interrupted. `after` does not run then, as after any interruption before the `before` step. Both methods hear only the context, like `Verify`.

**Progress** tells setup as `Restoring` before a restore, and as `Saving` before a save. Its last result comes when the save is over.

## A partial run

Added on 30 December 2026. `Input.Only` names the checks that `womm --only` was given. They and every check that they need, directly or not, are selected. All other steps run as in a full run.

- **The selection is made before anything runs,** and not between `versions` and setup, where this note first put it together with reuse. It depends on nothing that a command prints. If it were made later, a run whose `versions` command failed or that was stopped early would have a record that looks like that of a full run, with every check "blocked".
- **A check that is left out is "not selected"** from the start to the end. It is not started, has no log and is never told as progress. The checks that are selected keep their order and run as many at once as in a full run.
- **`Record.Only` says that a run was partial,** with the names that were given. It is set also when every check was selected, because the user did not ask for the whole project then either. Whatever reads a record, such as the store of passes or marking, asks `len(record.Only) > 0`.
- **A partial run never comes to `RunPassed`.** Its verdict is `SelectedPassed`, with exit code 0. So code that marks on `RunPassed` cannot mark a partial run by forgetting to ask. A record with a blocking check that is "not selected" and without `Only` contradicts itself, and its verdict is `CouldNotRun`. If only advisory checks are "not selected" there, it can still be `RunPassed`, as advisory checks never change that verdict.
- **Every other verdict** is reached as in a full run, from the selected checks alone.
- **If only advisory checks are selected,** none can fail the run, as always. But no blocking check is there to show that files changed, so any change fails the run, also one that the advisory check made. And if such a check could not be started, the exit code is 4 and not 0.
- **The setup cache** is used as in a full run, and either may restore what the other saved. Setup is the same whatever is selected, so the names are not in the key. A partial run saves nothing that is less certain, because setup, the verification after it and the save all come before the first check. A cache that cannot be used goes, and the partial run begins again with the same checks.
- **The passes of the selected checks** are saved, as the plan says. That came after this note, with the one on [saving passes](2026-12-31-saving-passes.md).
- **A name that no check has** is refused by `internal/run`. Should one reach the engine all the same, nothing runs, and `Record.Err` says so.

## What is kept

- **Of a `versions` command's output, its SHA-256.** That is bounded and exact. A text cut short could make two outputs look the same, and the whole text is in the log. The log has no size limit, so the hashing ends when the run is stopped. If the log cannot be read, the command has failed.
- **A command's duration** is the one that `internal/command` measures. It counts time that the machine spent asleep, so a command that timed out for that reason does not look as if it had stopped early.
- **Progress goes to a channel,** and a result that finds it full is dropped. The engine never waits for a reader, and the record is the only complete account.

## For the pull requests that follow

- **Before calling `Run`,** the caller makes sure that no command of a killed run is left, sets `Alive`, prepares the folder, makes the environment for that same folder and starts the logs. Afterwards it looks at the context again before it marks anything, and shows every `Err`, whatever the state beside it: a process may still be running.
- **Passes** are [saved](2026-12-31-saving-passes.md) after the last look for an interruption, and not where a check settles, because that look can still take the pass away.
- **For milestone 3,** the record should also say whether a check's own verification was clean. An advisory check that exited with code 3, and one that did so after changing files, now both read "failed".
- **Signals:** the first cancels the context, and the second closes `StopNow`. `Verify` hears only the first. The summary and `womm --json` read the `Record`.
- **Reuse of passes** goes between `versions` and setup, as a function in `Input` that is given the hashes. It adds the state "reused", and is asked only about the checks that are still "not started", so never about one that is "not selected". The state is there, and nothing sets it yet: a "reused" check has the record of its pass in `Result.Reused`, and without one, or with one of a check that did not pass, it never counts. Nothing of what a [partial run](#a-partial-run) is has to change for that.
