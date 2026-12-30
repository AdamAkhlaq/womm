# What git keeps in the clean copy

30 December 2026

These choices add to the notes on [the content of the clean copy](2026-12-29-clean-copy-content.md) and on [`versions` commands that change something](2026-12-30-versions-change-nothing.md). They do not change a decision in the plan.

## What went wrong

After the `versions` commands womm compared the files of the commit, and not what git keeps about them. `echo good > src/a; git add src/a; git show HEAD:src/a > src/a` puts the file back and leaves another one in the index. A setup that reads `git show :src/a` then used what the commit does not hold, the checks passed, and with `setup.cache` the next run passed too. `git tag` did the same to a setup that asks `git describe`.

## What womm asks now

- **`Copy.GitChanges` says what in `.git` is not as `Create` left it.** `Changes` and `Verify` stay as they were, because a check may stage a file. It is for the moment after the `versions` commands, after `Changes` has found nothing.
- **Everything in `.git` counts unless "What is left out" names it.** `Create` remembers each file there by its hash. A list of what git may read would grow with git. So a file of another tool in `.git` is a change too, which costs a run with a clear message.
- **A reference counts wherever it is.** git takes nearly any file in `.git` for one if somebody names it: after `git update-ref lfs/x HEAD~1`, `git rev-parse lfs/x` answers. So womm looks at the first bytes of each file that is left out, and lists it if it begins with `ref:` or with 40 hexadecimal digits. That is more than the three versions of git accept. A link is a change in any case.
- **The index has to meet three conditions:** its paths are those of the commit and no others, each has the mode and the object of the commit and is in no conflict, and no entry has a mark. `git ls-files --stage -v` shows all of that but the mark of `git add --intent-to-add`. It makes no difference which command made an entry.
- **The answer is a list of `Change`,** in the order of the paths, and `Lines` shows it. There are three new kinds:
  - `added`: something in `.git` that was not there. A folder has one entry. A reference has the path that it would have as a file, also when git has packed it, and its log has no entry of its own.
  - `other_index_entry`: a path of the commit that the index lacks or has in another way, or one that only the index has.
  - `index_mark`: the index tells git not to look at the file.
- **The caller** calls `KeepExclude` once, after it has listed the `copy` files in `.git/info/exclude` and before any command. Without that the list is a change.

## What is covered

| What | How a command changes it |
|---|---|
| The index: each path, its content, mode and stage | `git add`, `git rm --cached`, `git update-index`, a merge |
| Marks in the index | `git add --intent-to-add`, `git update-index --assume-unchanged` or `--skip-worktree` |
| HEAD, and its log | `git switch` or `git checkout`, also there and back |
| Branches, tags, stashes, notes, replaced objects and any other reference, packed or not | `git branch`, `git tag`, `git stash`, `git notes`, `git replace`, `git fetch` |
| `ORIG_HEAD`, `FETCH_HEAD`, `MERGE_HEAD` and the like, and the state of a merge or rebase | `git reset`, `git fetch`, `git merge` |
| `config` and `config.worktree` | `git config`, `git sparse-checkout`, `git submodule init` |
| `info/attributes`, `info/exclude`, `info/grafts`, `info/sparse-checkout` | by hand, `git sparse-checkout` |
| Hooks | by hand, `git init` with a template, and Git LFS |
| `shallow`, `commondir` and `objects/info/alternates` | `git fetch --depth`, by hand |
| Other worktrees, and repositories of submodules | `git worktree add`, `git submodule update` |
| Lock files that are left behind | a git that was killed |
| A link or a named pipe anywhere in `.git` | by hand |

**`git config` and `git tag` are refused, and so are `git reset` and `git stash`.** Each changes what a later git command answers. `git reset` leaves `ORIG_HEAD` even if it moves nothing.

**`git lfs version` and `git lfs env` are no change.** Most others are, also those that only read: `git lfs status`, `ls-files`, `fetch`, `pull`, `checkout` and `migrate info` each write a setting into the copy's `.git/config`, and `track` and `fsck` four hooks as well. A project that wants `git lfs ls-files` among its `versions` cannot have it there.

**`git gc` and `git prune` are a change in a shallow clone that has other branches.** The copy starts with the project's `shallow` file, and these commands take out the lines that only the other branches need. Everywhere else they are no change.

## What is left out

- **Objects, packs and what git derives from them,** such as `objects/info/commit-graph` and `info/refs`. An object is named by its content, so a new one cannot change what a name means. It can only be there or not, and make a shortened name longer or ambiguous. An object that somebody writes by hand under a wrong name is not noticed.
- **Two lists of git's own files that begin with a hash,** `commit-graph-chain` and `multi-pack-index-chain`, as long as the last file that they name is there. `git commit-graph write --split` and `git multi-pack-index write --incremental` make them. `git rev-parse` prints that hash if somebody gives it the path of the list, but it names no object.
- **The index's own form and times:** its version, a split index, the cache for untracked files, and what it remembers of a conflict that is resolved. `git status` and `git update-index --refresh` write these. By a time that differs git looks at the file again, and only plumbing such as `git diff-files` can call an unchanged file changed, as after anything that touches the file. An index written by hand whose stored folder names contradict its entries is not noticed.
- **The mark of `git update-index --fsmonitor-valid`.** It counts only with `core.fsmonitor`, which the clean copy's own settings turn off.
- **`packed-refs` without a reference in it,** `gc.log`, `gc.pid`, the folder `info`, and empty folders for references and logs. `git gc` makes or removes these.
- **A log of HEAD that still says only that womm set it to the commit,** or nothing at all. `git gc` writes the line anew with a tab at its end, and takes it out if the developer keeps no logs.
- **`.git/lfs`,** where Git LFS keeps content by its hash, and which `git lfs env` makes.
- **The mark for unchanged files if the developer sets `core.ignoreStat`.** git then puts it on every file that it writes, `Create`'s checkout included.
- **A file that womm may not read** and that is left out by its name. git, which runs as the same user, gets no answer from it either.
- **Everything outside `.git`:** the developer's global configuration, and new files in the working tree, such as a `.gitattributes` that the commit does not have.

## How it looks

- **womm compares the files in `.git` first, and asks git about the index only if they are the same.** A changed setting could mislead git, and it would wait for ever on a named pipe. `git ls-files --stage -v` is compared with the list of files that `Create` checked out.
- **`git diff-index --cached --ita-invisible-in-index`** finds the one thing that `ls-files` does not show: an empty file of the commit that was taken out of the index and is only intended to be added again. Its entry is otherwise the same, but `git commit` leaves the file out. That command alone would not do, because it hides such a path if the commit does not have it. It would also hide a submodule that differs if the project's `.gitmodules` says so.
- **Neither command writes anything or runs a hook or filter,** with one exception: if the developer sets `core.splitIndex`, git renews the time of `.git/sharedindex.*`.
- **An index that git cannot read, or a `.git` that changes while womm looks,** is an error and not a list. A stop is one too, with its cause.

## What it costs

With 50,000 files it took 52 to 118 milliseconds in seven tries with each of git 2.38.0, 2.43.0 and 2.56.1, where the comparison of the files beside it took 300 to 810 on the same machine, which other programs used too. An empty index, with 50,004 entries in the answer, took up to 150. `Create` takes about half a millisecond more.
