# Marking from the command line

1 January 2027

These choices add to sections 5 and 9 of the [build plan](../plan.md) and to the note on the [order of marking](2027-01-01-order-of-marking.md), which has the order itself and its one exception to the plan. With them, `womm` without a flag marks the commit. It does not write a comment on the pull request yet, and says so.

## Which runs

- **With `--wip`, `--only` or `--no-mark` nothing has changed.** womm makes no client for GitHub, asks for no login, and a project without a repository on GitHub runs as before.
- **Without them the repository has to be known before anything runs.** If neither `womm.yml` nor `WOMM_REPO` nor `origin` names one, womm ends with exit code 2.
- **The login is asked for only after the checks,** as the plan says, and only if there is something to post. A missing one therefore shows at the end, with exit code 3 and the way to log in. The passes of the run are saved by then.
- **Behind its base** womm asks GitHub nothing, and the summary says why there is no mark, also after a failure.

## The end of a run

1. The results of the checks are printed.
2. womm says who posts to which repository, and posts.
3. The final exit code goes into `last-attempt`, and the lock is given up.
4. The messages and the verdict come last, and "LGTM" with them. With exit code 3 the line has no "LGTM", because nobody may take that run for done.

**All printing stays on the side.** A terminal that takes nothing holds up neither the posting nor a stop.

**If womm is killed while it posts,** nothing looks finished: `womm logs` says that the run is still going or was killed. GitHub has the status or it does not, and since womm posts no `pending`, nothing is stuck there. The passes are saved, so the next run has them, and it posts again.

**womm gives the posting no time limit of its own.** `marking.Post` has one, and a second one around it would read as the first. The client is for this run alone, and after a time that was over nothing else may use it.

**A panic while womm posts is not caught.** To turn an unknown fault into an exit code would be worse than a loud end. What it leaves is what a kill leaves, and less than one during the checks: the clean copy with its secrets is gone by then and no command runs. The lock ends with the process, `womm logs` shows a run that was killed, and the next run looks for leftovers as always.

## Words

- **"Marked" stands for a tick that GitHub has confirmed,** and for nothing else. A failure is "now shows as failed".
- **A tick that contradicts the run is in capitals** in the last lines, with the account that posted it. A script finds the same text in `warnings`.
- **What GitHub sent is cut to 100 characters and kept on one line,** and made visible like all other text.
- **The description of the status** has numbers and words of womm's own, and no name from the project, because on a public repository anybody can read it. Only a run that passed is called that. If womm finds no better reason for a failure, it is "the run failed".

## Tests stay away from GitHub

`gittest.Environ` gives every womm that a test starts a made-up token and an address where nothing answers. A test in `internal/github` allows `NewClient` in two places of womm, the marker and `womm doctor`, which only reads, and in one helper of the tests, which uses the stand-in.
