# Marking from the command line

1 January 2027

These choices add to sections 5 and 9 of the [build plan](../plan.md) and to the note on the [order of marking](2027-01-01-order-of-marking.md), which has the order itself and its one exception to the plan. With them, `womm` without a flag marks the commit. Then it puts the result into its comment on the pull requests of that commit, in the [order](2027-01-01-order-of-commenting.md) that has a note of its own.

## Which runs

- **With `--wip`, `--only` or `--no-mark` nothing has changed.** womm makes no client for GitHub, asks for no login, and a project without a repository on GitHub runs as before.
- **Without them the repository has to be known before anything runs.** If neither `womm.yml` nor `WOMM_REPO` nor `origin` names one, womm ends with exit code 2.
- **The login is asked for only after the checks,** as the plan says, and only if there is something to post. A missing one therefore shows at the end, with exit code 3 and the way to log in. The passes of the run are saved by then.
- **Behind its base** womm marks nothing, and the summary says why, also after a failure. It asks GitHub only for the sake of the comment. Without a login that is a warning, and not exit code 3, because the run owes no mark. In `--json`, `account` and `repository` are then those of the comment, also if there is no pull request.
- **With `comment.enabled: false`** womm never looks for a pull request.

## The end of a run

1. The results of the checks are printed.
2. womm says who posts to which repository, and posts the status and then the comments.
3. The final exit code goes into `last-attempt`, and the lock is given up.
4. The messages and the verdict come last, and "LGTM" with them. With exit code 3 the line has no "LGTM", because nobody may take that run for done.

**All printing stays on the side.** A terminal that takes nothing holds up neither the posting nor a stop.

**If womm is killed while it posts,** nothing looks finished: `womm logs` says that the run is still going or was killed. GitHub has the status or it does not, and since womm posts no `pending`, nothing is stuck there. The passes are saved, so the next run has them, and it posts again.

**womm gives the posting no time limit of its own.** `marking.Post` has one, and a second one around it would read as the first. The client is for this run alone, and after a time that was over nothing else may use it.

**A panic while womm posts is not caught.** To turn an unknown fault into an exit code would be worse than a loud end. Only one while womm writes the text of the comment is, because then there is something better to do: the comment says that the result is missing, and the user hears of the mark. What the others leave is what a kill leaves, and less than one during the checks: the clean copy with its secrets is gone by then and no command runs. The lock ends with the process, `womm logs` shows a run that was killed, and the next run looks for leftovers as always.

## Words

- **"Marked" stands for a tick that GitHub has confirmed,** and for nothing else. A failure is "now shows as failed".
- **A tick that contradicts the run is in capitals** in the last lines, with the account that posted it. A script finds the same text in `warnings`.
- **What GitHub sent is cut to 100 characters and kept on one line,** and made visible like all other text.
- **The description of the status** has numbers and words of womm's own, and no name from the project, because on a public repository anybody can read it. Only a run that passed is called that. If womm finds no better reason for a failure, it is "the run failed".

## The comment

- **The summary names the pull requests whose comment GitHub has confirmed,** also if it is a new one, or says that the commit has none.
- **All that went wrong is a warning,** with the number of the pull request. The exit code is about the checks and the mark. After a stop it is 130, also if the mark was done.
- **If womm gives up at one pull request,** because a next one would fail too, it names those it did not try after the reason.
- **If not every comment is as it should be,** womm adds that an earlier one may still show another result. It cannot know whether there is one.
- **In `--json`, `pull_requests` has the same numbers as the summary.** If GitHub confirmed none, it is an empty list. But it is `null` if womm did not come to look for any, or if the repository has more open pull requests than womm looks through, because there can then be one that womm did not see. A warning says so, unless there was to be no comment.
- **After a stop behind the base,** a comment that is out counts as a result that reached GitHub. So womm does not say that no result counts.
- **The token goes to the cleaner too,** in case a check printed it. Besides the header of a request that is its only use, and a test guards both.
- **Logs that cannot be found or read** cost the comment only its output.

## Tests stay away from GitHub

`gittest.Environ` gives every womm that a test starts a made-up token and, in place of an address, a text that womm cannot read as one. So it makes no client and asks nobody. At first it was an address where nothing answers, and womm tried that again for about half a minute. A test in `internal/github` allows `NewClient` in two places of womm, the marker and `womm doctor`, which only reads, and in one helper of the tests, which uses the stand-in.
