# Saving passes

31 December 2026

These choices add to section 8 of the [build plan](../plan.md) and follow the note on the [pass store](2026-12-30-pass-store.md). None of them changes a decision in the plan. They describe when a run deletes and saves the passes of its checks. A run looks for passes only [before it marks a commit](2026-12-31-marking-a-commit.md) and not before its checks, so every check still runs.

## When the old pass goes

- **Every check that a run is to run loses its old pass before setup,** as soon as the fingerprints are made. Today that is every selected check. So the pass is also gone when setup or `before` fails, when a check that it needs fails, and when womm is stopped or killed before it comes to the check.
- **If one cannot be deleted, nothing more runs,** `after` included, and the exit code is 4. Otherwise a check could fail while its old pass stays. The checks whose pass was already deleted have none then.
- **If a `versions` command left something in the clean copy,** no fingerprint covers what the checks can depend on, so nothing may be saved. A pass from an earlier run, in which nothing was left, can still be there. If the check failed now and that pass stayed, a later run would find it. So womm makes the fingerprint that the check would have without the leftover, deletes the pass under it at the start and at the end, and saves none. Such a project runs as before and never has a pass.
- **If womm could not make a fingerprint at all,** it does not know which pass to delete. Then nothing more runs, `after` included, and the exit code is 4, as when a pass cannot be deleted. That is a decision of 31 December 2026 and replaces the earlier one, that nothing about fingerprints stops a run. The reason is the first principle, never a false pass: the check could fail, and its old pass would still be found. It happens when womm cannot look through the clean copy, for example with too many open files, and after a fault in womm. No pass has been deleted by then.
- **A check that needs such a check** is covered by the same two rules, because its fingerprint has that of the other in it.
- **After a stop between two deletions** the checks that come later keep their passes. They did not run.
- **If womm begins again** in a second clean copy, because a saved setup could not be used, the attempts of the first time end without a pass and new ones begin.

## When a pass is saved

**As soon as the check is over, and not at the end of the run.** The engine compares the tracked files after each check has ended, and only a clean answer lets the check count as passed. After that it looks once more whether womm was stopped, and then the pass is saved. This is the plan's condition: "the clean copy's tracked files matched the snapshot when the check finished".

The comparison at the end of the run would be the other choice. It is not made after a stop, so the checks that had finished would lose their passes, and the plan says that they keep them. A pass that is already saved also survives a second signal and a kill.

- **Side by side:** if a check changes a tracked file, it gets no pass, and neither does any check whose own comparison comes after the change. One whose comparison was clean keeps its pass.
- **If only `after` changes a tracked file,** or fails, the passes stay. By the plan it changes "neither the passes, the tick nor the exit code".
- **An advisory check** that exits with 0 has a pass like any other. Its record has its [cleaned output](2027-01-01-output-of-advisory-checks.md) too. One that fails is not recorded, because nothing would read that yet.
- **Every other end deletes the pass once more,** as the pass store asks: a failure, a timeout, a check that was blocked or never reached, a stop, a panic. For checks that never started it happens before `after`, which can take minutes. A killed womm does none of that. Its checks have no pass, because it deleted them at the start.

**No kind of run is kept from saving.** `--no-mark`, `--keep` and `--only` make no difference to what a check depends on, and `--only` touches only the checks that it runs.

**Two checks with the same fingerprint,** such as two that have the same command and files, share one pass. If womm is stopped while one of them still runs, the pass of the other, which had finished, goes too.

## What is in it

- **The tree and the commit are those of the snapshot,** which is what was tested. For a merge result that is the merge that womm made, with the base commit beside it. With `--wip` it is the commit that womm made of the working files, which is not in the project, without a base.
- **`Started`** is taken from the system clock just before the command starts, and the duration is the command's own.

## Old passes

At its end a run removes the passes of the project that are [too old](2026-12-30-pass-expiry.md#expired-passes) for every check. `Subject.RemoveExpired` does it, and `internal/cli` calls it.

- **When:** after the result is known and before `Subject.Release`, so while the run still holds its own passes and the lock on the folder. womm waits for nothing that is printed until the lock is given up, since a reader that takes nothing would otherwise keep it from the next run. The header, the [results](2026-12-31-results-before-the-end.md) and the line that says where womm posts can be out before that, and the verdict comes after it. Since 1 January 2027 a run that marks its commit does so before this.
- **The limit is the longest `max_age` that stands anywhere in `womm.yml`,** at the top or at a check, also at one that `--only` left out. So a run with `--only` takes no pass away that the next whole run could use. A value at the top counts even if every check has its own.
- **With `max_age: 0` everywhere,** the passes of this run stay until the next one, because this run is using them.
- **Every run does it that came to its checks,** whatever became of them. After a stop it does nothing, and a stop in the middle ends it. The exit code is then 130, as for any stop before womm has let go of the folder.
- **An error is a warning,** in `warnings` of `--json` too. No pass that is too old is reused because it is still there.
- **The summary comes later by the time that this takes:** 0.04 seconds with 10,000 passes of which none is old. Without a limit it would be several seconds if all 10,000 go at once. So womm [stops after about a second](2026-12-30-pass-expiry.md#expired-passes), and the next run does the rest.

## What a user sees

- **Checks that cannot have a pass** because of a leftover are named in one warning after the run, also in `warnings` of `--json`: "womm cannot save the result of these checks for a later run, so they always run:", and a line for each reason with the checks that it is about. A project whose `versions` commands always leave something gets it in every run. After a stop it is not shown.
- **A run that could not make a fingerprint** ends with an error that names the first such check and says why there is none.
- **A pass that could not be saved** is a warning that names the check. The result of the run stands.
- **An old pass that could not be deleted when its check had not passed** is an error, because another run may have saved one meanwhile. The exit code is 1 if something failed anyway, 130 after a stop and otherwise 4.
- **A pass that another run took away** is not mentioned if the run does not mark its commit. The result of this run stands, and the check runs again the next time. A run that is to mark has [no mark](2026-12-31-marking-a-commit.md#errors) then, says why and ends with exit code 3.

## What it costs

A run of 100 checks that do nothing took 0.24 seconds without the passes and 0.31 seconds with them, on the Linux machine where this was written. Each check waits for the disk three times: twice when its old pass goes and once when the new one is saved. On a disk that is slow to confirm that, it takes longer. It was not measured on macOS.

**Each check holds one open file** from the deletion of its pass until it is over. So a run of 600 checks needs a hard limit on open files above 600, which `ulimit -Hn` shows. With a lower one no check is started, and the exit code is 4.

## For the pull requests that follow

- **`Subject.Release` closes the store.** Marking a commit comes between `Test` and `RemoveExpired`, while the passes are still held.
- **Commands of a killed run** could change files in the clean copy of the next one that no comparison covers. The next run therefore looks for them before it makes its copy, and stops if it finds any. The note on [commands of a killed run](2026-12-31-commands-of-a-killed-run.md#what-is-not-found) says which ones it does not find.
- **`womm --dry-run`** removes no old passes.
