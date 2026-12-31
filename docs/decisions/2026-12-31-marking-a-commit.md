# When a commit may be marked

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "The tick". None of them changes a decision in the plan. `Subject.ConfirmPass` in `internal/run` decides whether a commit may be marked as passed. Nothing calls it yet.

## The conditions

`ConfirmPass` holds the conditions of the plan in the order that they have there, and one of its own before and after them. The first that does not hold ends the matter.

| The plan's words | What womm looks at |
|---|---|
| | The run holds the lock on its folder and its passes, and `Test` has come to a result |
| "the tested snapshot is exactly the commit's own files" | The snapshot is of the kind `Exact`, and of the commit that `HEAD` named when the run began. womm takes the snapshot of that commit again and compares the trees |
| "at least one blocking check exists" | `womm.yml` of the snapshot has one |
| "every blocking check holds a valid pass for that snapshot" | Each has a fingerprint from this run, and the store has a pass under it that is younger than `max_age` |
| "each of those passes has just been read again from the store" | The files are read in the same call |
| "nothing blocking failed in this run" | The verdict on the whole run is "passed", and the run ended without an error |
| | womm has not been told to stop |

- **The conditions overlap on purpose.** A run with a failed check normally has no pass for it either. Each is still held for itself, and has tests in which it alone is not met.
- **The caller names the commit.** It has to be the one that was tested. So a mistake in the caller, or a `HEAD` that has moved since, cannot mark another one.
- **There is no way to hand in an outcome.** `Subject` keeps that of the last `Test` itself, and none after a panic.
- **`OwnFiles` has no say.** It can be true for a branch behind its base, if the merge changes no file, and for `--wip` without changes. Neither is marked.
- **The verdict of a run with `--only` is never "passed",** also if it names every check. `ConfirmPass` does not know about `--no-mark`. Whoever calls it must not do so then.

## Every pass is read, also those of this run

The plan says "every blocking check holds a valid pass" and makes no difference between a pass that was reused and one that this run has just saved. So womm reads both again. That has these effects:

- **Another run can take a pass away.** If the same check on the same files has begun or failed elsewhere since, this run does not mark.
- **A pass that could not be saved means no mark,** also if all checks passed. That is so with a full disk, and always for a project whose `versions` commands [leave something in the clean copy](2026-12-31-saving-passes.md#when-the-old-pass-goes), because it never has a pass.
- **Two checks with the same command and files share one pass,** also if one of them is advisory. If another run begins the advisory one, the blocking one has no pass either.
- **`max_age` holds for a pass of this run too.** So a check with `max_age: 0`, or one that takes longer than its `max_age`, never leads to a mark.

The one about `max_age` follows the plan to the letter, and it is the careful reading: it can only refuse a mark. Whether a pass that the run itself has just saved should count at any age is still open. Only `passCounts` would change, besides remembering what the run saved.

## Errors

- **`ErrPassGone`** is in the error if only a pass is missing or cannot be read. The text names each such check, says why its pass does not count, and gives its `max_age`. The run itself has passed or failed as before.
- **After any other error** there is no mark either. If womm was told to stop, the error is a `git.ErrStopped`.

## For the pull request that calls it

- **It is asked before every try,** as [the plan's words](../plan.md) "just been read again" need, because womm can wait between two tries. It starts git a few times.
- **It comes before `RemoveExpired` and `Release`.** After `Release` it always refuses.
- **It still does not look whether the lock file is in its place.** That needs a question in `internal/lock` first, which is a pull request of its own.
- **It says nothing about marking a failure.** That has fewer conditions, and they are not here.
