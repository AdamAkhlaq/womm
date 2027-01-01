# The order in which womm writes its comment

1 January 2027

These choices add to section 9 of the [build plan](../plan.md), "The pull request comment", and follow the notes on [the order of marking](2027-01-01-order-of-marking.md), [posting the comment](2026-12-31-posting-the-comment.md) and [the pull requests of a commit](2026-12-31-pull-requests-of-a-commit.md). One of them extends an [exception to two sentences of the plan](#stopped-and-time-over), and one adds [a text that the plan does not have](#if-there-is-no-text). They describe `marking.Comment`, which the [command line](2027-01-01-marking-from-the-command-line.md) calls after `marking.Post`.

## The order

1. womm asks for the account of the token. After a mark the client knows it already.
2. It asks for the repository, unless it knows that from the mark.
3. It looks for the open pull requests whose last commit is that of the run. If there are none, it ends here. So nothing is cleaned for nobody, and "Posting to" never stands over a run that posts nothing.
4. It writes the text, once for all of them.
5. Behind its base nothing was marked, so nobody has said yet who posts where. womm says it now.
6. It asks for the repository again. If the name now leads to another one, by its id, it writes no comment.
7. It writes the comment on each pull request.

**`marking.Comment` is the only place that asks for a comment.** The test in `internal/github` that guards the tick also guards the names `Comment` and `Reveal`, which gives out the token, and `post` in `internal/marking`, which would take a made-up run for the real one.

## When it is not tried

- **After a bad token, a rate limit or a GitHub that cannot be reached,** a comment has no better chance. What counts is the last error, also if the mark is unknown, and also if it came from the look for an older tick. A time that was over counts as a GitHub that cannot be reached.
- **Without an account or a repository.** So not after a login that failed, and not if the name led to two repositories.
- **For a commit that is named by SHA-256,** because GitHub has none.
- **After a stop.**

But for a stop, womm says which of these it was, beside the reason why there is no mark.

Not being allowed to mark is none of these. A token can be allowed to write a comment all the same.

**If one comment fails, the others are still tried,** unless it failed for one of the first three reasons. womm names those that it did not try. No comment that fails changes the exit code.

## Stopped, and time over

- **After the first signal** a request that writes is finished, and no other begins. The run ends with exit code 130 and says which comments are done. That is the exception in the note on the order of marking, for the same reasons: nobody can take back a request that GitHub may already have. It is about the same sentences of the plan: "Codes 2, 4 and 130 never post anything to GitHub" in section 5, and "Nothing is posted for an interrupted run, a config error, or a run that could not start (exit codes 130, 2 and 4)" in section 9.
- **After a second signal** womm waits for nobody. It says that GitHub may have the comment that was under way.
- **All comments together have three minutes of their own,** which begin after the mark. So a slow mark takes nothing from them. A request that writes and is under way at the end is still finished. They do not bound `Prepare`, which is womm's own code and for which womm waits: to make a cleaner took 20 seconds for 10 MiB of lines such as `KEY=value`.
- **The run keeps its lock until the comments are done.** Otherwise a later run could write its comment first, and this one would put an older result over it.
- **The text can take longer than anybody wants to wait,** and hears of no stop. So womm leaves it behind when it was told to stop or the time is over. What needs the run's secrets is done before, by `Prepare`, for which womm waits. What is left behind has its own copy of them, and touches nothing that the run lets go of.

## If there is no text

If the text cannot be written, which is always a fault in womm and can be a panic, an older comment could go on saying "passed" about the same commit. So womm puts this in its place, or adds it if there is no comment:

> **womm: the result could not be written here**
>
> womm tested `3f9c2ab…` or its merge with the base branch, and could not write its comment about that. This is a fault in womm and says nothing about the result. Whoever ran womm can see the result in the terminal.
>
> If this comment showed a result before, that result is out of date.

It has the full name of the commit and nothing else from outside. This was decided in review, and the maintainer was told.

## What can be missed

- **A project whose `origin` is a fork** gets its comment only on pull requests into that fork, and not on the one into the original repository. The mark is in the fork too. `WOMM_REPO` or `womm.yml` can name the other one.
- **A name that changes hands after the second look.** The comment then goes to the pull request with the same number in the other repository. A status is safer there, because the other repository needs the same commit. For a comment any pull request with that number is enough, and the time in which this can happen lasts up to three minutes.
- **If womm did not try or GitHub did not take the comment,** an older one stays as it was. The command line has to say so.

## What the caller owes

- It calls `Comment` once, after `Post`, with the same client and the same job, while the run holds its lock. With `comment.enabled: false`, `--wip`, `--only` or `--no-mark` it does not call it.
- It shows every error, and says so if not all pull requests could be listed.
- It calls `(*Subject).Cleaner` in `Prepare` and not in what that returns. The test in this package does as `internal/report` does, and the real one owes the same test.
