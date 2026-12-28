# The project's checkout settings in the clean copy

28 December 2026

The [build plan](../plan.md) says in section 7 that line endings and other filters apply to the clean copy as to any checkout. This note says how the settings that only the project has get there. It adds to the note on [making the clean copy](2026-12-28-clean-copy.md) and changes no decision in the plan. What it says about git was tried with 2.38.0, 2.43.0 and 2.56.1 on Linux.

The measure is a linked worktree. The files of the copy have the same bytes and modes as those that `git worktree add --detach` gives in the project for the same commit, and `git status` says the same in both. Tests compare the two for every setting below.

## What is carried

- **These settings and no others:** `core.autocrlf`, `core.eol`, `core.attributesFile`, and `clean`, `smudge`, `process` and `required` of every filter.
- **The values in force in the project.** git is asked there, so files included by folder or by branch count, and the project's own value wins over the developer's global one. An empty value is carried as an empty value.
- **The project's `info/attributes`.** For a linked worktree git reads the one in the common git folder, and so does womm.

| Left behind | Why |
|---|---|
| `core.symlinks`, `core.fileMode`, `core.ignoreCase`, `core.precomposeUnicode` | They describe the disk on which a repository was made. git finds them out for the copy itself. |
| Sparse checkout, `core.worktree` | The copy is a full checkout in a place of its own. |
| Hooks, `core.fsmonitor`, remotes, credentials, signing, aliases, `include` | They do not say how files are written. |
| `core.safecrlf`, `core.checkRoundtripEncoding` | git uses them only when it adds files. |
| `core.bigFileThreshold`, `checkout.workers`, `core.checkStat`, `core.trustctime` | They change how git works and not the bytes that it writes. |
| `core.quotePath`, `i18n.*`, `merge.*`, `diff.*` | They change what git prints, or belong to merges and diffs. A checkout into an empty folder merges nothing. |
| `core.protectHFS`, `core.protectNTFS` | They refuse dangerous names. Where a project has turned one off, the copy still refuses, with an error. |
| `core.longpaths` | It exists only on Windows. |

## How it gets there

- **It is written into the copy's own configuration,** by `git config`, and only where the copy would otherwise have another value. With settings for womm's checkout alone, a check that runs `git status` or `git stash` in the copy would find every converted file modified.
- **Every value arrives exactly or womm stops** with `ErrSetting`. After writing, womm reads the values that are in force in the copy and compares them. That catches git 2.38.0, which loses a carriage return at the end of a value, and an `includeIf` in the developer's global file that applies only in the copy's folder. A value over 64 KiB is refused, because a system limits the length of one argument.
- **`core.attributesFile`:** a relative path is read from the top folder, so in the copy it means the commit's own file. It is not on the disk yet when the checkout begins, there as in a new worktree, so it has no effect on the checkout itself. A relative path to something that is only in the project's folder is refused, since git would pass over it without a word. So is anything that is neither a file nor a folder, such as a named pipe, on which git would wait for ever.

## Filters

- **`Create` runs programs that the project's configuration names,** as the developer, as any checkout does. womm is not a sandbox (section 11). They get the environment that `internal/git` gives to every git command, and end with the context. The pull request "let a caller stop git at once" (#31) deals with processes that they leave behind.
- **What a filter sees:** its current folder is the top folder of the copy, `GIT_DIR` is the copy's `.git`, and `GIT_WORK_TREE` is `.`. So `./tools/smudge.sh` is the commit's file, if git has written it by then. `git rev-parse --git-dir` gives the copy's `.git`, which holds nothing that a tool keeps in the project's.
- **A filter that needs a file from the project's `.git`,** such as a key, has to name it by an absolute path in its command. womm knows no tool by name.
- **A required filter that cannot run stops the checkout** with `ErrCheckout` and git's own words, which name the filter and the file. One that has no command at all does not stop git, which leaves the stored bytes and reports success. womm looks for that case itself and gives `ErrFilter`, but only if a file of the commit uses the filter.
- **A filter that is not required and fails** gives the same as in the project: the stored bytes, and success. **What is still owed is a warning.** git says what went wrong, but `internal/git` passes on what git printed only when git fails. Once it can do so for a command that succeeded, `Create` returns that, bounded, so that the engine can show it. Until then nobody is told that the filter failed, as the files are the same as in the developer's own checkout.
- **A filter that is named in `.gitattributes` and defined nowhere** is no filter for git, and so not for womm.

## What a filter cannot turn off

A filter can change the copy while git writes it. After the checkout, and before git runs there again, womm compares its own files in the copy's `.git` with what they were: HEAD, the configuration, the attributes, the list of borrowed objects and the list for a shallow clone. It also makes sure that the folders for objects and references are real folders. Otherwise a filter could send what a check's git command writes to another place with `core.worktree` or a link.

Whether modes count when womm looks at the files is what git found out about the disk, read from the copy's own configuration before the checkout. No setting of the developer's, in a file or in the environment, turns that off. For links the developer's `core.symlinks` counts, because git goes by it and writes files instead of links.

A filter can still give a link another target, or add a file that is not in the commit, with `Create` succeeding.
