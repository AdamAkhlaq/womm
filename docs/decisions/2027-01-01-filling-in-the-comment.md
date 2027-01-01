# From a finished run to the text of its comment

1 January 2027

These choices add to section 9 of the [build plan](../plan.md), "The pull request comment", and follow the notes on [the text of the comment](2026-12-31-comment-text.md), [the secrets of a run](2026-12-31-secrets-of-a-run.md) and [the order of marking](2027-01-01-order-of-marking.md). None of them changes a decision in the plan. They describe `internal/report`, which takes a run, what became of its mark, its logs and its cleaner, and returns the text. It asks nobody and posts nothing. The [command line](2027-01-01-marking-from-the-command-line.md) calls it.

## Which runs have a comment

- **Only a run with exit code 0 or 1** that tested a commit or a merge result, with every check selected. For any other run `report.Text` returns an error and no text. So `--only`, `--wip`, a stop and a run without a result are refused here too, and not only by the command line.
- **After a stop there is no comment,** also if GitHub confirmed the mark just before. The exception in the note on the order of marking is for a request that is under way already, and not for a new one.
- **With `comment.enabled: false`** nobody asks for the text. That is for the code that posts it.

## The mark

- **"Marked" stands only for a mark that GitHub has confirmed.** All else has the reason from `internal/marking`, cleaned and cut like any text from outside.
- **If a commit could not be marked, the comment blames nobody.** womm itself can be the one that refuses, without having asked GitHub. The reason after it says who and why. For the same reason it says that a pass "does not count any more", and not that it is gone: it can be too old, or `max_age` can be 0.
- **If GitHub may have the mark although womm gave up,** the comment says that it is not known, whatever the reason was not to try again. "Not marked" could be wrong then.
- **An older tick that contradicts the run** is a warning in the comment, with the account that posted it. Both can be seen on GitHub anyway. Whoever reads only the tick would take the commit for passed.
- **The reason for a missing mark can name a path.** The home folder and the clean copy are shortened in it. If womm's cache folder is outside the home folder, its path is shown in full. By the plan that is no secret, and the output of a check can name any path too.
- **That the repository has another name on GitHub** is only said in the terminal. It is for the developer to correct, and the comment is in the right repository.

## The rows

- **Every command goes to `internal/comment`,** which leaves out `versions`, `before` and `after` commands that passed. So it can compare all of them with what the run came to, and refuses a comment that contradicts itself.
- **A setup that was restored** is shown as passed and reused, with `-` for its time. womm does not know how long the saved one took, or when it ran. The time that it took to restore it would read as if it were that.
- **A check that could not be started,** because the project has no such folder as its `dir`, has failed and says so. It has `-` for its time and no output. The first line and the status count it as failed, because it is why the run failed.
- **The reason why a command went wrong beyond its exit code** and the warnings of the run stay in the terminal. They are about the developer's machine.

- **The first line fits the description of the status.** It counts the blocking checks that ran and failed and those that could not be started, and not those that womm did not come to start. If none failed and files changed, it says that, because no check is to blame. If setup or a `before` command failed, it says how many checks did not start, and the row of that command says why.

## The output

- **Only the logs of which something is shown are read,** and none if all output is left out. So with `comment.excerpts: never`, and with `auto` and a file that cannot be cleaned, no output is in memory.
- **Of each log the end is read,** at most 1,048,576 characters and whole lines only, so a line with a secret is never cut in the middle. All together may have 64 MiB, and the last one that is read may go over that. Only logs of rows that the comment shows are read. The output of blocking checks that failed comes first, then that of other commands that failed, and then that of advisory checks, of which those that failed come first. What is beyond that is left out, and the comment says so.
- **A log that is not there any more** is given as "womm did not keep it". **One that cannot be read** costs only its own output: the comment says that womm could not read it, and the terminal says why. The error itself is not posted, because it is about the developer's disk.

## For the pull request that posts it

- It has both the description of the status and the first line of the comment. So it owes a test with made-up runs that the two never contradict each other, in the count or in the cause. `internal/cli` has it.
- It asks for the account itself. A commit behind its base has a comment but no mark, and `internal/marking` asks nobody then.
- It must not call `(*Subject).Cleaner` before the limit on large `copy` files is in `internal/clean`. It is there now.
- It shows the warnings and the error of `report.Text`. If there is an error, an older comment may still say that the run passed.
