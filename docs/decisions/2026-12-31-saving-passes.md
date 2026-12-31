# Saving passes

31 December 2026

These choices add to section 8 of the [build plan](../plan.md) and follow the note on the [pass store](2026-12-30-pass-store.md). None of them changes a decision in the plan. They describe when a run deletes and saves the passes of its checks. Nothing looks for a pass yet, so every check still runs.

## When the old pass goes

- **Every check that a run is to run loses its old pass before setup,** as soon as the fingerprints are made. Today that is every selected check. So the pass is also gone when setup or `before` fails, when a check that it needs fails, and when womm is stopped or killed before it comes to the check.
- **If one cannot be deleted, nothing more runs,** `after` included, and the exit code is 4. Otherwise a check could fail while its old pass stays. The checks whose pass was already deleted have none then.
- **A check without a fingerprint** has no pass to delete, and gets none.
- **If womm begins again** in a second clean copy, because a saved setup could not be used, the attempts of the first time end without a pass and new ones begin.

## When a pass is saved

**As soon as the check is over, and not at the end of the run.** The engine compares the tracked files after each check has ended, and only a clean answer lets the check count as passed. After that it looks once more whether womm was stopped, and then the pass is saved. This is the plan's condition: "the clean copy's tracked files matched the snapshot when the check finished".

The comparison at the end of the run would be the other choice. It is not made after a stop, so the checks that had finished would lose their passes, and the plan says that they keep them. A pass that is already saved also survives a second signal and a kill.

- **Side by side:** if a check changes a tracked file, it gets no pass, and neither does any check whose own comparison comes after the change. One whose comparison was clean keeps its pass.
- **If only `after` changes a tracked file,** or fails, the passes stay. By the plan it changes "neither the passes, the tick nor the exit code".
- **An advisory check** that exits with 0 has a pass like any other. One that fails is not recorded. The plan wants its result kept together with its cleaned output, and neither the output nor anything that would read it exists yet.
- **Every other end deletes the pass once more,** as the pass store asks: a failure, a timeout, a check that was blocked or never reached, a stop, a panic. For checks that never started it happens before `after`, which can take minutes. A killed womm does none of that. Its checks have no pass, because it deleted them at the start.

**No kind of run is kept from saving.** `--no-mark`, `--keep` and `--only` make no difference to what a check depends on, and `--only` touches only the checks that it runs.

## What is in it

- **The tree and the commit are those of the snapshot,** which is what was tested. For a merge result that is the merge that womm made, with the base commit beside it. With `--wip` it is the commit that womm made of the working files, which is not in the project, without a base.
- **`Started`** is taken from the system clock just before the command starts, and the duration is the command's own.

## What a user sees

- **Checks that cannot have a pass** are named in one warning after the run, also in `warnings` of `--json`: "womm cannot save the result of these checks for a later run, so they always run:", and a line for each reason with the checks that it is about. A project whose `versions` commands leave something in the clean copy gets it in every run. After a stop it is not shown.
- **A pass that could not be saved** is a warning. The result of the run stands.
- **An old pass that could not be deleted when its check had not passed** is an error, because another run may have saved one meanwhile. The exit code is 1 if something failed anyway, 130 after a stop and otherwise 4.
- **A pass that another run took away** is not mentioned. The result of this run stands, and the check runs again the next time.

## What it costs

A run of 100 checks that do nothing took 0.24 seconds without the passes and 0.31 seconds with them, on the Linux machine where this was written. Each check waits for the disk three times: twice when its old pass goes and once when the new one is saved. On a disk that is slow to confirm that, it takes longer. It was not measured on macOS.

## For the pull requests that follow

- **`Subject.Release` closes the store.** Marking a commit comes between `Test` and `Release`, while the passes are still held.
- **Commands of a killed run** can still be alive when the next run makes its clean copy at the same path, as the note on [what a run tests](2026-12-29-what-a-run-tests.md#for-the-pull-requests-that-follow) says. They could change files there that no comparison covers. That has to be settled before any check is skipped because of a pass.
- **Old passes** are not removed yet. The note on [pass expiry](2026-12-30-pass-expiry.md) says who calls what.
