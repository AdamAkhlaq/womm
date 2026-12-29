# Running a config's commands

29 December 2026

These choices add to sections 3, 5, 6, 7 and 8 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/engine`, which runs the commands of a config in a folder that the caller has prepared, and records what happened.

## What runs after a failure

- **`after` runs once `before` has begun,** even if the first `before` command fails, because that command may have started a container by then. Section 6 of the plan says that it "always runs if `before` started". When the config has no `before`, that step still begins, and `after` runs. It does not run when a `versions` command or setup failed, or when the run was interrupted before that step. If the interruption comes in the instant before the first `before` command starts, `after` can still run with nothing to clear up, which does no harm.
- **Every `after` command runs,** also when an earlier one failed, because each may clear up something else. In the steps before the checks the first failure is the last command. The other checks go on when one fails, except those that need it.
- **A failed `after` does not change the verdict.** Section 14 of the plan lists it among what must not block a tick: "A warning. Passes, tick and exit code are unaffected".
- **`versions` commands may take 5 minutes** each. The plan gives them no timeout, and none may run for ever, so they have that of `before` and `after`.

## Verifying the files

The caller gives `Verify`, which compares the tracked files with what was prepared.

- **When:** once after `before` and before the first check, each time a check has ended and before anybody is told its result, and once after `after`. A check that is blocked, whose `dir` cannot be used or whose commit is not a full hash asks for none. One that `internal/command` could not start does, for example when something else is at the path of its log.
- **The order:** a verification begins after the end of the check that asks for it, and no two overlap. The next check to end waits its turn. So a clean answer covers the whole of the check that asked, and a check passes only with one. Another check may start meanwhile and change a file that `Verify` has read already. That check has not ended, so its own verification, or that of any check that ends before it, still finds the change.
- **What stays unnoticed** is a file that was changed and put back between two verifications.
- **After an answer that is not clean** there is no other one, and nothing passes any more: not the check that asked, nor one that is running, has ended and waits its turn, or starts in the gap before the scheduler hears of it. The scheduler starts nothing more and the running checks are stopped. Checks that had passed stay so. One that failed by itself keeps its exit code, and the others are "unverified", also those that never ran.
- **A change before the first check** must come from setup or `before`. No check starts, and the run has failed.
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
- **A command that womm could not start,** for example because the disk is full, gives exit code 4 and not 1. womm does not know that anything is wrong with the project, and exit code 1 will say so on GitHub.
- **An advisory check never counts.** If it changes files after every blocking check has passed, the run passes and the record names the files. If it does so earlier, the blocking checks that had not passed never will, and the run fails. If womm cannot verify the files after it, the exit code is 4, because womm itself failed. That is on purpose for now, also when every blocking check already has its own clean answer. Whether it should be a warning, by the letter of section 6 of the plan, is a question for the maintainer.
- **A panic** that the scheduler caught gives exit code 4, and `after` still runs. The engine then tells nobody anything more, because telling may be what panicked.
- **A pass during an interruption is none.** Nothing is recorded as passed unless the run was not being stopped when the last step for that command had ended. A request to stop that comes while a command's leftovers are being stopped does not show in what `internal/command` returns, and another can come while the output is hashed. So the engine looks last of all, just before it tells anybody the result.

## What is kept

- **Of a `versions` command's output, its SHA-256.** That is bounded and exact. A text cut short could make two outputs look the same, and the whole text is in the log. The log has no size limit, so the hashing ends when the run is stopped. If the log cannot be read, the command has failed.
- **A command's duration** is the one that `internal/command` measures. It counts time that the machine spent asleep, so a command that timed out for that reason does not look as if it had stopped early.
- **Progress goes to a channel,** and a result that finds it full is dropped. The engine never waits for a reader, and the record is the only complete account.

## For the pull requests that follow

- **Before calling `Run`,** the caller settles commands that survived a killed run, prepares the folder, makes the environment for that same folder and starts the logs. Afterwards it looks at the context again before it marks anything, and shows every `Err`, whatever the state beside it: a process may still be running.
- **Passes** are saved after the last look for an interruption, and not where a check settles, because that look can still take the pass away.
- **For milestone 3,** the record should also say whether a check's own verification was clean. An advisory check that exited with code 3, and one that did so after changing files, now both read "failed".
- **Signals:** the first cancels the context, and the second closes `StopNow`. `Verify` hears only the first. The summary and `womm --json` read the `Record`.
- **The setup cache** goes around `setup.run` in `prepare`, and is saved before `before` starts.
- **Planning,** and with it `--only` and reuse, goes between `versions` and setup, as a function in `Input` that is given the hashes. It adds the states "reused" and "not selected".
