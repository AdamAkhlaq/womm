# The order in which womm marks a commit

1 January 2027

These choices add to section 9 of the [build plan](../plan.md) and to the notes on the [womm status of a commit](2026-12-31-womm-status-of-a-commit.md) and on [whether a commit may be marked](2026-12-31-marking-a-commit.md). One of them is an [exception to two sentences of the plan](#stopped-and-marked-all-the-same). They describe `internal/marking`, which posts what a run came to. The [command line](2027-01-01-marking-from-the-command-line.md) calls it.

## One way to a tick

**`marking.Post` is the only place that asks for a tick.** A test in `internal/github` walks through the whole repository and allows the name `Pass` in no other place, neither as a call nor in an interface, and it names whoever calls `marking.Post`. So there is one piece of code to read to know when a commit gets its tick.

**The command line only puts the result into words.** It hands over what the run came to, and gets back what became of the mark, why, and the exit code.

## The order

1. A branch behind its base is not marked, and GitHub is not asked for anything. The exit code is 0 or 1, as for the checks.
2. A commit that is named by SHA-256 is refused before any request, because GitHub has none.
3. womm asks for the account of the token, then for the repository that the project names.
4. It says which account posts to which repository. It does not wait for an answer, because nobody may be there to give one.
5. It asks for the repository again. If the name now leads to another one, by its id, it posts nothing: what it said would not be true. It does not look for an older tick then either, because it does not know which of the two to ask.
6. After exit code 0 it posts a tick, and before every try it asks the run whether its passes still count. After exit code 1 it posts a failure, and asks the run nothing.
7. If a failure could not be posted, it looks whether the commit still has a tick, by whatever account. Such a tick contradicts this run, so the command line has to say so. A `pending` or `error` status is no tick. If womm cannot find out, it has to say that.

## The exit code

| What happened | After a pass | After a failure |
| --- | --- | --- |
| GitHub has the status | 0 | 1 |
| Behind the base, so no mark | 0 | 1 |
| Anything else | 3 | 1 |
| womm was told to stop | 130 | 130 |

**If the run says no, its words count,** and not what GitHub said to an earlier try. Whether GitHub may have the status all the same stands beside it.

## Stopped, and marked all the same

**A run that was told to stop can end with exit code 130 and a marked commit.** That is an exception to two sentences of the plan. Section 5 says: "Codes 2, 4 and 130 never post anything to GitHub." Section 9 says: "Nothing is posted for an interrupted run, a config error, or a run that could not start (exit codes 130, 2 and 4)". What holds instead:

- **A stop before anything is posted** posts nothing, as the plan says.
- **A request that posts and is under way is finished,** and no other begins. If GitHub confirms the tick or the failure, womm says both: that it was stopped, and that the commit is marked. If GitHub's answer is lost, or a second signal ends the wait for it, womm says that only GitHub knows.

The reason is that nobody can take back a request that GitHub may already have. To cut it off would only leave open whether the commit is marked. And a tick that GitHub confirmed is true whatever the exit code, because the checks had passed and womm had read the passes again just before. This was decided in review, and the maintainer was told.

Codes 2 and 4 still never post anything.

## Time

**All of it may take three minutes,** with the time that it takes to get the token. Each request has a limit of its own, but many requests could add up to far more, and the run holds its lock meanwhile. A request that posts and is under way at the end is still finished, which its own limit ends.

**A time that is over is not a stop.** To Go both are an ended context. womm looks at its own stop to tell the two apart. So a slow GitHub gives exit code 3 or 1 and "GitHub did not answer in time", and never 130, and a stop never reads as if GitHub could not be reached.

**After a second signal womm does not wait for GitHub.** Only a confirmation that is under way is told to stop and waited for, because it reads the passes, and the run gives back its lock and its passes next. None can begin later. If a request that posts may be under way, the result says that GitHub may have the status.

## What the caller owes

- It calls `Post` while the run holds its lock and its passes, and only for a run that ended with exit code 0 or 1 and is to mark its commit: not with `--wip`, `--only` or `--no-mark`.
- It makes one client for a run. After a time that was over it does not use that client again, because the client keeps the first error about the account.
- The names of the account and the repository, and the creator and description of an older status, are as GitHub sent them. Before they are shown they are cut and made visible.

## What this does not promise

- Between the last confirmation and the moment when GitHub has the tick, a pass can still go. A tick says that the checks passed when womm asked.
- If a list from GitHub is late, womm can miss a tick that a colleague posted a moment ago.
