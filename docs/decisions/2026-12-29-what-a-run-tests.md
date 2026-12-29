# Deciding what a run tests

29 December 2026

These choices add to sections 5, 6 and 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/run`, which joins the parts of womm into a run. So far it covers steps 1 and 2 of section 7: from the folder womm was started in to a snapshot that can be copied. It makes no clean copy, runs no command of the project and prints nothing.

## The shape

`Choose` takes `Options` and returns a `Subject`. It finds git and the project, takes the lock of the working folder, reads HEAD, decides the base, records the snapshot, loads its `womm.yml` and checks that womm supports what is in it, in this order.

- **The lock is held until `Subject.Release`.** After an error there is no `Subject` and nothing is held. Before the lock, womm only reads, and makes its own folders.
- **HEAD is read once,** by `base.Resolve`. Everything after it uses the commit in the decision, so a checkout during the run changes nothing.
- **`womm.yml` comes from the snapshot's commit.** For a merge result that is the merged file, which can differ from the one at HEAD. The message says which of the two it was. A file above 1 MiB is refused before it is read. The limit of `config.Parse`, 256 KiB, holds below that.
- **The check for submodules and Git LFS files** looks in womm's own storage, because the project does not have a merge commit, and the base can bring either.
- **A `Subject` holds no result.** Nothing in it can be taken for a pass.

## Exit codes

`ExitCode` answers for any error, and the error's own text is the message.

| Error | Code |
|---|---|
| `git.ErrStopped` or a cancelled context, whatever else is in the error | 130 |
| `run.ConfigError`: the snapshot has no `womm.yml`, or one that is not a regular file, is too large or has problems | 2 |
| `base.NameError`, `base.FileError`, `base.RecordError`, `base.ErrNoBase`, `snapshot.ErrNotBranchName` | 2 |
| `snapshot.ErrNoSuchBranch`, `snapshot.ErrBranchNotCommit` | 2 |
| Everything else, such as `lock.HeldError`, `snapshot.ErrConflict`, `snapshot.ErrNoSharedHistory`, `snapshot.ErrNoBase`, `unsupported.ContentError` and any error that is not known here | 4 |

- **`ErrNoSuchBranch` and `ErrBranchNotCommit` are bad usage,** because `origin` answered and the base that was named is not there or leads to no commit. The way out is to name another one. `snapshot.ErrNoBase` is not, because the name may well be right and only the network is gone.
- **`git.ErrStillRunning` is exit code 4,** since womm could not do its work and nobody interrupted it. If womm was also told to stop, it is 130. `errors.Is` finds it in both cases, and it must be shown in both. Neither code posts anything.
- **No error at all is 4 too.** `ExitCode` is for runs that came to no result, and never says that checks passed or failed.
- **An interruption always wins.** `Choose` looks at the context and the channel once more at the very end. If womm was told to stop by then, there is no `Subject`, even if every step had succeeded, and the error is `git.ErrStopped` with the step's own error behind it. So a fetch that was stopped can never lead to a run on an older base, whatever the fetch itself returned. `FetchBase` now says so by itself, but the last look is still needed for the steps that do not run git, for a step that fails in the moment when womm is told to stop, and for a stop just after the last command.
- **`git.ErrMoved` is exit code 4 and never a stale base.** `FetchBase` takes it for a fetch that failed, so `Choose` looks for it in the reason. That look can go once `FetchBase` returns it as an error, which `Choose` already passes on. The project is then not the one that womm was started in, and the message says to go to its folder again.
- **`RequiresUnchecked`** says of an error what `Config.RequiresUnchecked` says of a config. It also knows about a file that was fine when a later step failed. It does not know about one at HEAD that parsed when the run then ended before the snapshot had a file, such as with a conflict, because `base.Decision` does not say so.

## For the pull requests that follow

- **The folder and the commands:** `Git`, `Project`, `Storage` and `Store` are the fields of `cleancopy.Source`, and `Snapshot` is what `cleancopy.Create` copies. The channel in `Options.StopNow` also goes to `engine.Input`. Call `Release` only when the copy is gone or is kept on purpose, and also after an error. After a failed `Release` the lock counts as held until the process ends. `cleancopy.Copy.Remove` needs a context that has not ended, because Ctrl-C has ended the run's own. `cleancopy.Create` still has to return what an optional filter printed when it failed, and the developer has to be warned of it. Errors of the clean copy and of `copy` files need no entry in `ExitCode`, because 4 is what they should give.
- **The command line** fills `Options`, and prints `Decision.Reason`, `Snapshot.Base`, `StaleBase` and `Snapshot.OwnFiles` in the summary. It quotes `Decision.Base`, says when `requires` was not checked, prints a failed `Release` as a warning, and passes all text through `report` in `internal/cli`.
- **Signals:** the first cancels the context, and the second closes `StopNow`. That channel must not come from the run's own context.
- **`--wip`** is a further field of `Options`. `take` then reads HEAD itself, does not call `base.Resolve`, and records a snapshot of a third kind.
- **`--only`, `--keep` and `--json`** change nothing here. They act on the `Config` and on what follows.
- **Passes** take the files from `Snapshot.Tree` and their folder from `Storage`.
- **Marking** needs a snapshot of the kind `Exact`, taken again just before, and compares the trees itself, without trusting `OwnFiles`. A method of `Subject` can also look whether the lock file is still in its place, which needs one on `lock.Lock` first.
- **`base.Resolve` reads the `womm.yml` at HEAD whole,** without a limit on its size. A limit belongs in `git.Repository.ReadFile`, for every caller.
