# The snapshot of the working files

29 December 2026

These choices add to section 7 of the [build plan](../plan.md) and to the notes on the [snapshot store](2026-12-28-snapshot-store.md) and the [merge result](2026-12-28-merge-result.md). None of them changes a decision in the plan. They describe `Store.WorkInProgress` in `internal/snapshot`, which records the working files as they are for `womm --wip`. What is said about git was tried with 2.38.0, 2.43.0 and 2.56.1 on Linux.

## How it is taken

1. HEAD's commit is checked as for an exact run.
2. The project's index is copied into a new folder of womm's own.
3. `git ls-files -v --stage` reads the copy, and `git update-index` changes a few marks in it, described below. `git config --list` names the filters, and `git ls-files --others --deleted` looks for what cannot be read.
4. `git add --all --sparse` runs in the project with the copy as its index and the store as the place for new objects. `git ls-files --others --modified` then looks whether the files are still those.
5. `git write-tree` and `git commit-tree` run in the store, and the result is checked as for an exact run, so it can be checked out.

**The tree is the one that `git add --all && git write-tree` gives** in another copy of the same working files. Tests compare the two, with SHA-1 and SHA-256, in a main and in a linked worktree. Everything follows from that: the disk wins over what is staged, a tracked file that is also ignored is kept, untracked files are taken unless some ignore rule covers them, and an empty folder, a named pipe or a socket that is not tracked is left out. The exceptions are listed in the next two sections.

## Where the disk wins over what git was told

- **Files marked with `--assume-unchanged`** lose the mark in the copy, so git looks at them. `git add` alone would keep the old content. `core.ignoreStat` is set to false, with which git gives no such mark to what it takes in. Otherwise the second look would pass over those files.
- **Files marked with `--skip-worktree`** lose the mark if there is something on the disk at their path. That covers the habit of hiding local changes with this mark, and a file that is there although a sparse checkout leaves it out.
- **A file with that mark that is not on the disk stays as the index has it,** normally as HEAD has it. In a sparse checkout most files are like that, and they are not deletions. Neither `git add` nor `git ls-files` looks at them, so womm itself looks at the end whether each file with this mark is still there, or still not there, as it was at the start.
- **`core.trustctime` and `core.checkStat`** are set to git's defaults. The other values make git miss some changes.
- **An index with an unfinished merge** is accepted, and the content on the disk is taken. A developer who has resolved a conflict wants to test that before `git add`. A file that still has conflict marks goes in with them, as the checks would see it in the working folder. The commit has HEAD as its only parent all the same.
- **`core.ignoreCase` is set to false where the disk is certain to tell capitals apart.** With `true` there, for example in settings copied from a Mac, git takes a new file `A` for the tracked `a` and leaves it out without a word, and a file renamed only by case would be refused every time. womm asks the disk of the working files, and writes nothing there: the top folder always has `.git`, and if `.GIT` is not there, or is another file, the disk tells them apart. If there is no `.git`, or both are the same file, the setting stays as it is. Rules in `.gitignore` and `.gitattributes` then tell capitals apart too, so a file that only the wrong setting made git ignore goes into the snapshot.
- **Not covered:** a folder further down on a disk of another kind than the top one, and a disk that ignores capitals although the setting is false, where womm does what git does. `core.fileMode=false` and `core.symlinks=false` are followed, because they describe the disk. A change that leaves size, times and file number as they were cannot be seen.

## Submodules and other repositories

- **A submodule stays at the commit that the index names,** which is HEAD's unless another one was staged. If its folder is on the disk, the copy marks it with `--skip-worktree`, so git does not look inside, where `git add` would take the commit that is checked out there and run `git status`. One whose folder was deleted counts as deleted. While a merge has left a submodule open, git accepts no mark for it and reads its HEAD. `internal/unsupported` refuses the snapshot in every case but the deleted one.
- **An untracked folder that is a repository of its own is refused** with `ErrNestedRepository`, which names it. Git would record a submodule that nobody asked for, without its files. To leave it out silently would let checks pass or fail for a reason that the developer cannot see. This includes a linked worktree of the project inside its own folder. If git ignores the folder, nothing is refused. A repository without a commit stops git itself, whose words name the folder. If the folder's `.git` cannot be read, git does not see a repository there, and its files go into the snapshot as plain ones.

## Nothing is written to the project

- **`GIT_INDEX_FILE` names the copy** in every command that reads the working files, and `GIT_OBJECT_DIRECTORY` the store. So the project's index is never refreshed and `index.lock` never taken. Only the modification times of object files can change, as the note on the snapshot store allows.
- **The copy starts from the project's index and not from HEAD's tree.** The index holds what git remembers of each file, so files that have not changed are not read again. It also says which files are tracked, and holds the marks above. Without an index in the project, git starts with an empty one, as it does there.
- **The copy keeps the index's modification time.** Git reads a file again if it is not older than the index, because a change in the same moment may not show. With a later time on the copy such a change would be missed.
- **A copy is never torn.** Git writes a new index beside the old one and renames it into place, so the file that womm has opened stays as it was. A program that writes into the index in place is not covered.
- **`core.splitIndex`** keeps most of the index in a second file, whose time git renews at every read. So womm copies both parts into an empty repository of its own and has git join them there. New indexes are never split, since git would put the second part into the project.
- **A split index that has lost its larger part is refused** with `ErrLostIndex`. From 2.40 on, `index.skipHash`, which `feature.manyFiles` turns on, makes git name that part with zeros, and git then reads the index without it and without an error. Tracked files that are ignored would be missing from the snapshot. womm asks `git rev-parse --shared-index-path` and looks for that name. `core.splitIndex` is set to the word `keep` for this question, which git takes as if nothing were set: with `false` it does not name the lost part, and with `true` it names one for an index that is not split. The error gives the two commands that repair it. `git reset` alone does not.
- **Not covered:** a changed byte inside an index that still makes sense. Git does not notice it either.
- **Off:** the file system monitor, the untracked cache and hooks. One hook, `post-index-change`, would otherwise run.

## Filters

- **The developer's clean filters run,** on files that git has to read, with the project's settings and attributes. They make the snapshot hold contents as git stores them. They end when the context ends.
- **What a filter gets:** the developer's environment, without the GitHub tokens in `GH_TOKEN`, `GITHUB_TOKEN` and `WOMM_GITHUB_TOKEN`, which are set to nothing. A filter is a program of the project, and womm gives those no token, as section 6 of the plan says for commands. It also gets the variables that womm sets for git: `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` with the copy, `GIT_OBJECT_DIRECTORY` with the store, `GIT_CONFIG_PARAMETERS` with womm's settings, `GIT_ADVICE` with 0, and the ones in the note on [git plumbing](2026-12-24-git-plumbing.md) that stop questions, fetches and optional locks. A git that the filter starts therefore adds to the copy and the store and not to the project. The developer's own `GIT_AUTHOR_*` and `GIT_COMMITTER_*` are not passed on, as in every git command of womm, and git puts its own program folder in front of `PATH`. A filter that means harm needs none of this: it runs with the developer's rights, and womm is not a sandbox (section 11).
- **A filter that fails stops the snapshot** with `ErrNotTakenIn` and git's words, which name the file and the filter, whether the project calls it required or not. Without `required`, `git add` stores the raw content and succeeds, and the checks would test content that no commit has. A filter program (`filter.<name>.process`) that ends before it answers makes 2.43.0 say only that the remote end hung up, without the file.
- **No setting can turn that off.** womm gives `filter.<name>.required` on git's command line, through `--config-env`, for every filter with a clean command or a program. That wins over the files, `GIT_CONFIG_PARAMETERS` and `GIT_CONFIG_COUNT`, and allows an equals sign in the name, which `-c` does not. The variable that holds the value, `WOMM_FILTER_REQUIRED`, reaches the filters too.
- **A filter without a clean command is left alone,** such as one that only has `filter.<name>.smudge`. Git would take it for one that fails. This does not go for a program: one set as `filter.<name>.process` that can only smudge counts as failed too, and git does not name the program then. The error says to let it answer for clean, or to set it as `filter.<name>.smudge` instead. womm stops there even if git itself would store the file unfiltered.
- **Secrets in a filter are not hidden.** What womm hides in git's words about origin it does not hide here. The command of a filter that fails is printed in full, with any token in it, and so is what the filter prints. An address loses its user name and password but not its query. The developer's own `git add` shows the same.
- **Not covered:** a filter that is defined in the settings between womm's look at them and `git add`. If it fails and is not required, its files go in as they are on the disk.
- **Git LFS never runs.** Its clean filter writes to `.git/lfs`, and an untracked file reaches it like any other. In its place womm sets a filter that leaves a mark and fails, so git stops at the first such file, and the error is `ErrLFSFile`. That needs no order of calls from the engine. It holds for the filter called `lfs`, the name that `git lfs install` gives, and also where git-lfs is not installed.
- **Pointers that are in the index already** and need not be read go into the snapshot. The engine's call of `internal/unsupported` refuses those. A file that is as new as the index is read again, so an unchanged Git LFS file can give `ErrLFSFile` too.

## What cannot be read

**Anything that womm or git cannot read is an error that names it,** `ErrNotTakenIn`, and never left out. `git add` stops at a file that it cannot open. But for a folder it prints a warning, leaves out what is new there, keeps the old content of the rest and succeeds. The same goes for a file in a folder that it may list and not enter, and for `.gitignore`, whose rules then do not count.

- **womm does not go by what `git add` prints,** where such a line stands among the words of filters and a warning about line endings for each file. `git ls-files --others --deleted --exclude-standard` looks at the same folders and files, runs no filter and says nothing about line endings. Anything it prints on standard error stops the snapshot, unless `ls-files --stage` just before printed exactly the same, as with a setting that git calls outdated.
- **Git's hints are off,** with `GIT_ADVICE=0`, because `git ls-files` prints them on standard error too. In 2.56.1 there is one about a sparse index, which came after a conflict that was resolved and not yet added, when a folder that is left out held ignored files. The variable covers hints that later versions add. 2.38.0 and 2.43.0 do not know it, and `git ls-files` gave no hint there.
- **A file that is removed while git reads it,** such as a temporary one, can give `ErrNotTakenIn` and not `ErrFilesChanged`. Only git's words tell the two apart, and a filter can print the same ones, so the error gives the advice for both.
- **A folder that git ignores is not looked at,** and may be unreadable.
- **A `.gitattributes` file** that cannot be read gets no attributes from git, only a warning. But unless git ignores it, it is a working file too. Taking away the right to read it changes its times, so `git add` reads it again and stops.
- **Some projects are refused although `git status` succeeds,** with git's words in the error. The likeliest has a `.gitignore` that is a symbolic link: git does not follow it, ignores its rules and warns every time. The others are a home folder that cannot be entered, where git looks for the global ignore file, a global `trace2.*Target` setting that writes to standard error, and, with 2.38.0 and 2.43.0 only, a missing alternate object folder together with a `.gitignore` that a sparse checkout leaves out and git reads from the index.
- **Not covered:** attributes files that are not taken into the snapshot, for which git only prints a warning: those outside the working files, such as `info/attributes`, and a `.gitattributes` that is itself ignored, for example through `info/exclude`. If one cannot be read, its filters do not run and the contents are stored as they are on the disk, as `git add` in the developer's shell would do. A folder that becomes unreadable between the look and `git add` is found by the second look, if it still is then.

## The commit

- **When the files are those of HEAD, the snapshot is HEAD itself,** so checks that use git see the real history. The kind is still `WorkInProgress`, and `OwnFiles` is true. Nothing may mark a commit through this kind.
- **Otherwise it is a commit on top of HEAD,** made as the merge commit is: never signed, by `womm <womm@womm.invalid>`, without the developer's settings, and with HEAD's date. So the same files on the same HEAD give the same commit.

## What it promises

- **The files are the same before and after `git add`,** as far as git can see. The second look compares the disk with womm's index, and a file that changed, appeared or went away gives `ErrFilesChanged` with its name. The files marked with `--skip-worktree` are compared with how they were before `git add`, only as to whether they are there. It is an error of its own and not `ErrNotTakenIn`, because git took everything in and there is nothing to correct: the developer waits, or ignores the file, and tries again. womm does not try again itself, since a program that keeps writing would make it go on for ever.
- **Not covered:** a file that changes and is back as it was before the second look, one that changes after it, and a change that leaves size and times as they were. On a disk that keeps times only to two seconds, such as FAT, the last kind is likelier. Git reads a file again that is not older than the index, but the index is on the disk of womm's storage, so a change should be missed only if the project is on such a disk and womm's storage is not. That was not tried. A rule added to `.git/info/exclude` meanwhile leaves a file in the snapshot that is now ignored, which does no harm. A clean filter that gives something else each time can cause this error for a file that has only just been written.
- **A tracked file that has become a named pipe, a socket or a device** stops git at once, with `ErrNotTakenIn`. A named pipe called `.gitignore` or `.gitattributes` makes every git command that looks at the folder wait, `git status` too. womm does not look for one, and the wait ends with the context.
- **`git.ErrStopped`, `git.ErrStillRunning` and `git.ErrMoved`** can be found in the error with `errors.Is`.

## Cost

Measured on the development container with 50,000 tracked files, on 2.43.0 and 2.56.1. With no change or a few, `git status` took 0.05 to 0.1 seconds, and the snapshot 0.5 to 0.7 with the objects packed and 0.5 to 1.0 with each in a file of its own. It renewed no time in the project. With 1,000 files that had a new time and the old content it took as long, and renewed the time of the one pack. Without an index in the project, when git reads every file, it took 0.7 to 0.9 seconds and renewed the pack too.

The look for what cannot be read came later and is not in these figures. Measured alone on 2.43.0 it took about as long as `git status`. The snapshot also walks HEAD and the result to see that nothing is missing, which `git status` does not. A file whose time changed and whose content did not is written again, which renews the time of its object. With objects in files of their own that is one file each.

The second look and the two small questions, about the split index and the filters, came later too. With the same number of files the look took about as long as `git status`, 0.08 to 0.15 seconds on a busy machine, and the questions 0.01 to 0.03. The look at each file marked with `--skip-worktree` starts no git.

A new file of 700 MiB took 12 MiB of memory, and one of 400 MiB took 404 MiB. Git streams a file only from `core.bigFileThreshold` on, 512 MiB by default, and only if no filter applies to it.

## For the pull requests that follow

- **The engine** reads HEAD with `Repository.Head` and gives its commit to `WorkInProgress`, without a base. It then calls `internal/unsupported` on the snapshot's commit, as for the other kinds.
- **`womm clean`** owes two things. A run that is killed leaves its `git.new-` folder beside the store. Its name is random and nothing uses it again. And the contents of the working files stay in the store, also of an untracked file with a secret that nobody ignored. Only this user can read them.
