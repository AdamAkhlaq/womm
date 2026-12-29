# The merge result

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `Store.Merge` in `internal/snapshot`, which takes the full hashes of the commit at HEAD and of the base, and gives what the base would contain after merging the commit into it. It works in the [snapshot store](2026-12-28-snapshot-store.md).

## What is returned

| Situation | `Kind` | `Commit` |
|---|---|---|
| The commit contains the base, or is the base | `Exact` | The commit itself |
| The base contains the commit | `Merged` | The base itself |
| Each has something of its own | `Merged` | A new merge commit, base first |

- **No merge commit where git would make none.** The plan calls the merge result a merge commit. Where one side contains the other there is nothing to merge, a check with `uses_git` is better served by the history that is really there, and nothing is written.
- **A branch with nothing of its own** gives the base commit, but never as `Exact`: only the commit at HEAD may be marked, and that is not what was tested.
- **`Base`** is the base that was given. `Exact` leaves it empty.
- **`OwnFiles`** says whether the files are those of the commit that was given. It can be true for a `Merged` snapshot, when the base already has the same changes. Section 4 of the plan says that a branch behind its base is not marked, and this does not change that. The milestone that marks commits must compare the trees itself and not trust the flag.

## Conflicts

`git merge-tree --write-tree` writes a tree with conflict marks in its files even when there are conflicts. womm accepts a tree only when git exits with 0 and prints one full hash and nothing else. Exit code 1, or any name after the hash, is `ErrConflict`. Anything else is another error. The error lists at most 10 paths of at most 100 characters each, quoted. Where a file meets a folder, git names the file with `~` and the commit's hash behind it. When git cannot tell where a folder was moved, it names no file. A submodule changed on both sides is a conflict, because its commits are not in the store.

## No shared history, and what is missing

- **`ErrNoSharedHistory`** covers histories that never met, and a shallow project where the walk reaches a commit that is not there. The store does not see the project's `shallow` file, and it is not passed on: git would then take the edge of the clone for the start of history. A shallow clone works when it reaches one commit further back than the common ancestor.
- **Telling them apart:** `git merge-base` in 2.38 and 2.43 gives the same exit code when nothing is shared and when a commit is missing. After a failure womm walks both histories, which fails only in the second case. In a project that is not shallow that is `ErrUnreadable`.
- **Both commits are checked as `Exact` does,** and so is the merge commit, so what is returned can be checked out.
- **The top folder of every common ancestor is read first.** When it is missing, git 2.38.0 and 2.43.0 print an error, take it for an empty folder and exit with 0 and a wrong tree. 2.56.1 fails. When there are several common ancestors, git merges those first, so womm also looks at their common ancestors, and so on.
- **Missing files of an ancestor** are not looked for beforehand, because in a partial clone most merges do not need them. Git fails when it does need one, and womm then gives `ErrIncompleteCommit`. It looks only at the direct common ancestors for that: when something below the top folder of an older one is missing, the merge is refused with `ErrUnreadable`, whose advice is `git fsck` and not to fetch again. Nothing is fetched, as for every command without `Network`.

## Independent of the developer's settings

The rule is that the result has the same files as `git merge --no-ff --no-edit` in a new clone with git's default configuration. The tests compare the two for every clean case.

- **None of the developer's, the project's or the system's settings are read** for the merge and the commit, neither from files nor from the environment. Git still reads the `config` file of the store and looks for `info/attributes` there, and both are womm's own. That covers renames and their limits, `merge.directoryRenames`, `merge.renormalize`, `merge.default`, `diff.algorithm`, filters and merge drivers, and settings that a later git adds. Pinning each with `-c` would need a list that is never complete.
- **No program runs.** A driver that `.gitattributes` names is not defined, so git merges as text, as it does in a new clone. Text conversion and external diff play no part in a merge.
- **Attributes files outside the repository are not read:** `core.attributesFile`, the one in the home folder, the system's, and the project's `.git/info/attributes`.
- **`.gitattributes` files are read from the base,** where `git merge` would read them. In a bare repository `merge-tree` reads none, and `--attr-source` and `attr.tree` are not in 2.38. womm therefore copies them from the base commit into a temporary folder, next to the store, and names that as the working tree. So `merge=union` works, and `-merge` gives a conflict. Links are left out, as git does. No path can lead out of the folder.
- **Not verified:** whether GitHub gives the same files, for `merge=union` in particular. That is item 4 in section 15 of the plan.

## The merge commit

- **Author and committer** are `womm <womm@womm.invalid>`. `git commit-tree` never signs.
- **It is deterministic.** The date is the later of the two commits' dates, in UTC, and the message names both. The same commits and files give the same hash, so a second run can reuse the pass of a `uses_git` check and stores nothing new. A fixed date would make the commit older than its parents, which misleads git when it walks the history.

## What is written where

- **Everything new goes to the store.** In the project only modification times of object files can change, as the snapshot store note allows. `merge-tree` alone does that, and only when a file or folder that it had to put together is one that the project has. That was seen when both sides had made the same change or the same rename, for a merge into a renamed folder, and for some conflicts. Without a merge there is none.
- **No reference** names the merge commit, since nothing prunes the store. `womm clean` must not remove the store while a run in any worktree uses it: the clean copy borrows the merge commit and its files until it is removed.
- **Stopping** gives the context's cause and `git.ErrStopped`, also when it comes while womm finds out why a merge failed. That and `git.ErrStillRunning` are never replaced by an error about the project. Objects without a commit can stay behind. They are harmless, because a later run asks git again. A hard kill can also leave a `git.new-` folder.
- **No command here lists references,** as the note on [fetching the base](2026-12-28-base-fetch.md) asks.

## Known costs

Both are accepted for now, end by themselves and can be stopped. They were measured on a loaded machine.

- **One git process for each attributes file of the base:** 2.7 seconds for 500 files and 14 for 3,000, where `merge-tree` itself took 13 ms. One `git cat-file --batch` would cure it.
- **One or more for each pair of common ancestors:** 14.3 seconds for 60 common ancestors, and 5.0 for two branches that were merged into each other 400 times.

## For the pull requests that follow

- **The engine** maps `ErrConflict`, `ErrNoSharedHistory` and the errors of `Exact` to exit code 4. It checks for submodules and Git LFS, and loads `womm.yml`, from the snapshot's `Commit` and not from HEAD, because the base can bring either. It shows the base commit and whether it was stale, and takes the snapshot again before marking.
- **Known gap:** in a clone made with `--depth=1`, which holds one branch only, `FetchBase` itself fails when the base has a commit that the branch lacks, before any merge. Its advice, `git fetch origin`, is not enough there. It should suggest `git fetch --unshallow origin`.

The tests of this package passed with git 2.38.0, 2.43.0 and 2.56.1.
