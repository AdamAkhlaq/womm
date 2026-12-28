# Making the clean copy

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `Create` in `internal/cleancopy`, which checks a snapshot out into the folder that the note on [the folder of the clean copy](2026-12-28-clean-copy-folder.md) describes.

**The engine must not use it yet.** Two things are still missing, and each can give a check files that the developer does not see: the settings and attributes that only the project has, and the second search for Git LFS pointers. The record of what the checkout wrote comes with the second.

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
- **womm looks for itself.** Whatever git reports, the index is compared with the commit, and then every path of the commit has to be on the disk, a file where a file belongs. A filter that deletes another file shows why: git reports success.
- **`git status` is not asked,** because it need not be empty. A file that was committed with CRLF line endings under a `text` attribute shows as modified straight after a checkout.
- **Names that clash:** on a disk that ignores capitals, or takes two ways of writing an accent for one, two paths of a commit can become one file. Both paths then lead to the same inode number, and womm stops. This needs no list of rules for each file system. Two folders that become one are not noticed unless files in them clash too: every file is there, as in the developer's own checkout.

## Settings

- **womm's own commands** in the copy run none of the developer's hooks: `core.hooksPath` is `/dev/null`, and the two events that these commands cause are turned off for hooks from configuration files. The gap in git 2.54, which the note on the [snapshot store](2026-12-28-snapshot-store.md) describes, is here too. These settings are not written into the copy, where a check may install hooks of its own.
- **Everything else in the developer's global configuration applies,** filters and attributes included, as in any checkout.
- **An empty template,** so neither hooks nor sparse checkout patterns come from one.
- **Written into the copy:** `core.fsmonitor=false` and `maintenance.auto=false`. A git command of a check could otherwise leave a process behind that still writes to the copy while womm removes it.
- **Nothing of the project's own configuration is copied yet.**

## What a check can do to the project through git

Nothing was changed in the project or the store by `log`, `diff`, `stash`, `commit`, `fetch`, `prune`, `repack -a -d` with and without `-l`, `gc --prune=now` and others, run in the copy. The one exception is the time of an existing object file or pack in the project, which git may renew, as the note on the snapshot store explains. A test compares everything before and after. The alternates file does tell a check where the project is, and womm is not a sandbox.

A check that makes commits needs a name and an address for git from the developer's global configuration. Those that are set only in the project are not in the copy.

## Errors

- **What womm can find out, it does.** After a failed checkout it takes the snapshot again. If the project has lost part of the commit since, the error is the one that `snapshot.Store.Exact` gives.
- **For everything else there is one error,** `ErrCheckout`, with git's own words. A full disk, a filter that failed and a damaged file all give git's exit code 128, and only the wording tells them apart, which womm never reads. The advice covers the disk and the filter. Free space is not measured, because the number after a failure says little about the moment of the failure.
- **After any error, and after Ctrl-C,** the unfinished copy is removed. The context that stopped the checkout does not stop this removal, so a second signal has to end womm itself. If the removal fails too, both errors are shown. After a kill, the next run removes it.

## For the pull requests that follow

- **Every error from `Create` maps to exit code 4,** except when the run was interrupted, which the context tells.
- **Objects can still vanish during a run,** if the project is pruned. Files that are checked out stay as they are.
- **The project's own filters** are not known in the copy. When they are carried over, a required filter that cannot run stops the checkout as `ErrCheckout`. One with `required=true` and no command does not: git leaves the stored bytes and exits with code 0. The pull request that carries them must look for that.
- **The `copy` files** should be listed in the copy's own `.git/info/exclude`. One that only the project's `info/exclude` or a global excludes file ignores would otherwise show in `git status` there, and a check's `git clean -fd` would remove it. That file does not exist in a new copy, since the template is empty.
- **`alternatesLine`** is written out both here and in `internal/snapshot`, until that package exports it.

## What only macOS shows

Names that differ only in capitals or accents really clash only in the `test (macos-26-intel)` job. On Linux a hard link stands in for a clash. The test asks the disk which of the two it does, and logs the answer.
