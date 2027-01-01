# When a commit may be marked

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "The tick". None of them changes a decision in the plan. `Subject.ConfirmPass` in `internal/run` decides whether a commit may be marked as passed. Since 1 January 2027 `internal/marking` [calls it](2027-01-01-order-of-marking.md).

## The conditions

`ConfirmPass` holds the conditions of the plan in the order that they have there, with one of its own before them and two after them. The first that does not hold ends the matter.

| The plan's words | What womm looks at |
|---|---|
| | The run holds the lock on its folder and its passes, and `Test` has come to a result |
| "the tested snapshot is exactly the commit's own files" | The snapshot is of the kind `Exact`, and of the commit that `HEAD` named when the run began. womm takes the snapshot of that commit again and compares the trees |
| "at least one blocking check exists" | `womm.yml` of the snapshot has one |
| "every blocking check holds a valid pass for that snapshot" | Each has a fingerprint from this run, and the store has a pass under it that is younger than `max_age` |
| "each of those passes has just been read again from the store" | The files are read in the same call |
| "nothing blocking failed in this run" | The verdict on the whole run is "passed", and the run ended without an error |
| | The lock file is still in its place |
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

The one about `max_age` follows the plan to the letter, and it is the careful reading: it can only refuse a mark. Whether a pass that the run itself has just saved should count at any age is still open. Only `passCounts` and its advice would change, and nothing has to be remembered: for a check that has passed in this run, womm would look for the pass at any age and compare when it started with the start in the result. The run holds its passes, so no other womm removes them meanwhile, and once another run has begun the check there is none.

## Errors

- **Each says what to do next,** so the caller shows it as it is and adds nothing.
- **"Run womm again" stands only where that can help.** With `max_age: 0` it never does, and neither if this run has already gone on for longer than `max_age` since the check started. Then the advice is a longer `max_age`. For a check that `--only` left out, it is to run womm without `--only`.
- **`ErrPassGone`** is in the error if only a pass is missing or cannot be read. The text names each such check, says why its pass does not count, and gives its `max_age`. The run itself has passed or failed as before.
- **After any other error** there is no mark either. If womm was told to stop, the error is a `git.ErrStopped`.

## For the pull request that calls it

- **It is asked only after a run whose exit code is 0.** After any other there is nothing to mark, and `Test` can have ended before there was a result, such as when the folder for the logs cannot be used (4) or womm is stopped at once (130). `ConfirmPass` would then report a fault in womm that is none.
- **It is asked before every try,** as [the plan's words](../plan.md) "just been read again" need, because womm can wait between two tries. It starts git a few times.
- **It comes before `RemoveExpired` and `Release`.** After `Release` it always refuses.
- **Its last look is at the lock file.** Added on 1 January 2027. If the file at the path is no longer the one that is locked, for example because somebody emptied womm's cache folder, another run may have begun beside this one in the same clean copy. So womm does not mark, and neither if it cannot find out. This comes after the passes are read, and again before every try, so that little can happen between it and the request. A file that was away and came back in between goes unnoticed, as the note on the [folder lock](2026-12-28-folder-lock.md) says.
- **A failure is posted without that look,** because nobody asks `ConfirmPass` then. It can only refuse a merge, never allow one.
- **It says nothing about marking a failure.** That has fewer conditions, and they are not here.
