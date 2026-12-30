# What git keeps in the clean copy

30 December 2026

These choices add to the notes on [the content of the clean copy](2026-12-29-clean-copy-content.md) and on [`versions` commands that change something](2026-12-30-versions-change-nothing.md). They do not change a decision in the plan.

## What went wrong

After the `versions` commands womm compared the files of the commit, and not what git keeps about them. `echo good > src/a; git add src/a; git show HEAD:src/a > src/a` puts the file back and leaves another one in the index. A setup that reads `git show :src/a` then used what the commit does not hold, the checks passed, and with `setup.cache` the next run passed too. `git tag` did the same to a setup that asks `git describe`.

## What womm asks now

- **`Copy.GitChanges` says what in `.git` is not as `Create` left it.** `Changes` and `Verify` stay as they were, because a check may stage a file. It is for the moment after the `versions` commands, after `Changes` has found nothing.
- **Everything in `.git` counts unless womm knows that it cannot matter.** `Create` remembers each file there by its hash. A list of what git may read would grow with git, and git takes nearly any file there for a reference if somebody names it. So a file of another tool in `.git` is a change too, which costs a run with a clear message and never a false pass.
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

**`git lfs version` and `git lfs env` are no change.** `git lfs track` is one: it writes a setting and four hooks. Which other commands of Git LFS do so was not looked at.

## What is left out

- **Objects, packs and what git derives from them,** such as `objects/info/commit-graph` and `info/refs`. An object is named by its content, so a new one cannot change what a name means. It can only be there or not, and make a shortened name a character longer. An object that somebody writes by hand under a wrong name is not noticed.
- **The index's own form and times:** its version, a split index, the cache for untracked files, and what it remembers of a conflict that is resolved. `git status` and `git update-index --refresh` write these. By a time that differs git looks at the file again, and only plumbing such as `git diff-files` can call an unchanged file changed, as after anything that touches the file. An index written by hand whose stored folder names contradict its entries is not noticed.
- **The mark of `git update-index --fsmonitor-valid`.** It counts only with `core.fsmonitor`, which the clean copy's own settings turn off.
- **`packed-refs` without a reference in it,** `gc.log`, `gc.pid`, the folder `info`, and empty folders for references and logs. `git gc` makes or removes these.
- **A log of HEAD that still says only that womm set it to the commit,** or nothing at all. `git gc` writes the line anew with a tab at its end, and takes it out if the developer keeps no logs.
- **`.git/lfs`,** where Git LFS keeps content by its hash, and which `git lfs env` makes.
- **The mark for unchanged files if the developer sets `core.ignoreStat`.** git then puts it on every file that it writes, `Create`'s checkout included.
- **Everything outside `.git`:** the developer's global configuration, and new files in the working tree, such as a `.gitattributes` that the commit does not have.

## How it looks

- **womm compares the files in `.git` first, and asks git about the index only if they are the same.** A changed setting could mislead git, and it would wait for ever on a named pipe. Two commands tell the rest: `git diff-index --cached` and `git ls-files -v`. Neither writes anything or runs a hook or filter.
- **`--ignore-submodules=none`** is needed because the project's `.gitmodules` can tell git to hide a submodule that differs. **`--ita-invisible-in-index`** is needed for an empty file that is only intended to be added, whose entry is otherwise the same.
- **An index that git cannot read, or a `.git` that changes while womm looks,** is an error and not a list. A stop is one too, with its cause.

## What it costs

With 50,000 files it took 20 to 31 milliseconds in seven tries with each of git 2.38.0, 2.43.0 and 2.56.1, where the comparison of the files beside it took 220 to 640. An empty index, with 50,004 entries in the answer, took up to 140. `Create` takes about half a millisecond more.
