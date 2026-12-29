# Making the clean copy

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `Create` in `internal/cleancopy`, which checks a snapshot out into the folder that the note on [the folder of the clean copy](2026-12-28-clean-copy-folder.md) describes.

**The engine must not use it yet.** The first gap in the note on [the project's checkout settings](2026-12-28-clean-copy-settings.md) has to be closed in `internal/git`. The second search for Git LFS pointers is still missing, and without it a check can get files that the developer does not see. The record of what the checkout wrote comes with it.

What is said here about git was tried with 2.38.0, 2.43.0 and 2.56.1 on Linux, unless it says otherwise.

## The repository

- **A repository of its own,** not a linked worktree, which would write into the project's `.git`. It has no remote, no branch and no hooks, and HEAD is detached at the snapshot's commit.
- **Borrowed objects:** its alternates name the project's objects first and the store's second. The store borrows from the project too, so either alone would do for most projects. The order matters for a project that borrows itself, as after `git clone --shared`, because git follows only so many steps:

| The copy borrows from | Most steps between the project and its objects |
|---|---|
| The store | 4 |
| The store, then the project | 4 |
| The project, then the store | 5, which is also the most with which the store works |

- **A shallow project:** its `shallow` file is copied, or `git log` in the copy would fail. Each run makes the copy again, so it follows a project that is deepened. The project's own file is only read.
- **The top folder:** `git rev-parse --show-toplevel` in the copy prints the same path as `Path()`, which is the one for `WOMM_ROOT`. The two agree even when the cache folder is behind a link, and a test checks that.

## The checkout

- **`git update-ref --no-deref HEAD`, then `git read-tree -m -u`.** Not `git checkout`: with the object of one file missing, it left the file out, printed an error and exited with code 0, on all three versions. `read-tree` failed in every case that was tried, with files and folders whose objects were missing or empty.
- **womm looks for itself,** since git reports success for more than a complete checkout:
  - The index is compared with the commit. A commit whose folder holds its entries in the wrong order gets past every other step. git never writes one. womm stops with `ErrMalformedCommit`, and does the same when a path is in the commit twice, which it can also see on the disk.
  - Every path of the commit has to be on the disk as what it is in the commit: a file, a program, a link or a folder. No folder above it may be a link, because a check could write through that, even into the project. A filter can do all of this. Whether modes count is what git found out about the disk. Whether links count is that too, or the developer's `core.symlinks`.
  - HEAD has to be at the commit still, with no branch.
- **The content of files is not checked.** git does not compare a loose object with its name when it reads one. An object that holds other content than its name says, but is otherwise well formed, is checked out and reported as success. So is another version of a folder in place of the right one, which `snapshot.Store.Exact` accepts too. Checks would then run on files that are not the commit's. Objects that are missing, cut short, of the wrong type or impossible to unpack are all refused, so this needs an object that was written wrongly or changed on purpose. The pull request that records what the checkout wrote closes it, as said below.
- **The snapshot has to agree with itself.** `Create` refuses one without a kind, and one whose `Tree` is not the commit's own top folder, with `ErrSnapshot`. A fingerprint from the wrong folder could otherwise become a false pass.
- **`git status` is not asked,** because it need not be empty. A file that was committed with CRLF line endings under a `text` attribute shows as modified straight after a checkout.
- **Names that clash:** on a disk that ignores capitals, or takes two ways of writing an accent for one, two paths of a commit can become one file. Both paths then lead to the same inode number, and womm stops. This needs no list of rules for each file system. Two folders that become one are not noticed unless files in them clash too: every file is there, as in the developer's own checkout.

## Settings

- **womm's own commands** in the copy run none of the developer's hooks: `core.hooksPath` is `/dev/null`, and the two events that these commands cause are turned off for hooks from configuration files. The gap in git 2.54, which the note on the [snapshot store](2026-12-28-snapshot-store.md) describes, is here too. These settings are not written into the copy, where a check may install hooks of its own.
- **Everything else in the developer's global configuration applies,** filters and attributes included. What the project's own configuration says about how files are written is carried over, as the note on [the project's checkout settings](2026-12-28-clean-copy-settings.md) says.
- **An empty template,** so neither hooks nor sparse checkout patterns come from one.
- **Written into the copy:** `core.fsmonitor=false` and `maintenance.auto=false`. A git command of a check could otherwise leave a process behind that still writes to the copy while womm removes it.

## What a check can do to the project through git

Nothing was changed in the project or the store by `log`, `diff`, `stash`, `commit`, `fetch`, `prune`, `repack -a -d` with and without `-l`, `gc --prune=now` and others, run in the copy. The one exception is the time of an existing object file or pack in the project, which git may renew, as the note on the snapshot store explains. A test compares everything before and after. A partial clone works, but `log -p`, `diff HEAD~1`, `gc`, `repack` and `fsck` in the copy fail with an error when they need a file that the project would fetch. The copy never fetches it.

While the project itself ran `repack` or `gc --prune=now`, 60 copies were all made correctly. One `git fsck` in a copy failed, because it met a temporary pack of the project's.

The alternates file does tell a check where the project is, and womm is not a sandbox.

A check that makes commits needs a name and an address for git from the developer's global configuration. Those that are set only in the project are not in the copy.

## Errors

- **What womm can find out, it does.** After a failed checkout it takes the snapshot again. If the project has lost part of the commit since, the error is the one that `snapshot.Store.Exact` gives.
- **Everything else that stops git gives** `ErrCheckout`, with git's own words. A full disk, a filter that failed and a damaged file all give git's exit code 128, and only the wording tells them apart, which womm never reads. The advice covers the disk and the filter. Free space is not measured, because the number after a failure says little about the moment of the failure.
- **After any error, and after Ctrl-C,** the unfinished copy is removed. The context that stopped the checkout does not stop this removal, so a second signal has to end womm itself. If the removal fails too, both errors are shown. An error after the context has ended says only that womm was stopped, and why.
- **When git was stopped, or something that it started could not be,** `Create` returns `git.ErrStopped` or `git.ErrStillRunning` as `internal/git` gives it, and never `ErrCheckout` or advice about the project instead. If the context has ended too, its cause is there as well. The unfinished copy is removed also when something may still be running, since keeping it would help nobody. That does not stop the leftover. Every run uses the same path, so until it ends a leftover that writes by absolute path can make the folder again, or write into the next copy. With a real one, 9 of the 24 calls of `Create` that followed succeeded, and all 9 copies held its files. The other 15 could not remove what it kept writing. Two things narrow this. The engine records no pass after `git.ErrStillRunning`, and ends with exit code 4, or 130 if the run was interrupted. The parts of this package that are still to come compare every file with the commit and refuse extra paths. What stays open is an untracked file that the leftover writes after that, which no comparison of tracked files sees.
- **After a kill,** a later run removes the copy, but perhaps not the next one. A git command of the killed womm may still be running in the old copy, and it works with absolute paths. With a slow filter, 40 real kills were each followed by a new `Create`: 30 gave an exact copy, 9 failed with "unable to write new index file", and 1 could not remove the leftover. No copy was wrong. It works again once that git has ended.

## For the pull requests that follow

- **Every error from `Create` maps to exit code 4,** except when the run was interrupted, which the context tells.
- **Verifying the content** falls to the pull request that records what the checkout wrote, because it reads every file on the disk anyway:
  - It hashes the bytes of each file as git hashes a file, and compares the result with the commit's entry. Equal means verified.
  - Different is allowed only where git's own attributes say that the content is converted on checkout: a filter, line endings, `ident` or `working-tree-encoding`. Everywhere else it is an error.
  - It compares the target text of each link, which git never converts, and refuses a path on the disk that is not in the commit, a named pipe above all, since git waits on one. A filter can cause either.
  - It hashes the stored content of each folder object and compares it with its name. They are small.
  - What stays open is a wrong object for a file that is converted on checkout, since nothing says what the converted bytes should be. Hashing what `git cat-file` gives for just those files would narrow that to an object that changes in between.
- **Objects can still vanish during a run,** if the project is pruned. Files that are checked out stay as they are.
- **The `copy` files** should be listed in the copy's own `.git/info/exclude`. One that only the project's `info/exclude` or a global excludes file ignores would otherwise show in `git status` there, and a check's `git clean -fd` would remove it. That file does not exist in a new copy, since the template is empty. Its folder does if the project has an `info/attributes`.
- **`alternatesLine`** is written out both here and in `internal/snapshot`, until that package exports it. The pull request that does so removes the one here.

## What only macOS shows

Names that differ only in capitals or accents really clash only in the `test (macos-26-intel)` job. On Linux a hard link stands in for a clash. The test asks the disk which of the two it does, and fails on macOS if the disk keeps every pair apart, so a green job there means that a real clash was refused.
