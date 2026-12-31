# The project's checkout settings in the clean copy

28 December 2026

The [build plan](../plan.md) says in section 7 that line endings and other filters apply to the clean copy as to any checkout. This note says how the settings that only the project has get there. It adds to the note on [making the clean copy](2026-12-28-clean-copy.md) and changes no decision in the plan. What it says about git was tried with 2.38.0, 2.43.0 and 2.56.1 on Linux.

The measure is a linked worktree. The files of the copy have the same bytes and modes as those that `git worktree add --detach` gives in the project for the same commit, and `git status` says the same in both, except for what the section on differences lists. Tests compare the two for every setting that is carried.

## What is carried

- **These settings and no others:** `core.autocrlf`, `core.eol`, `core.attributesFile`, and `clean`, `smudge`, `process` and `required` of every filter.
- **The values in force in the project.** git is asked there, so files included by folder or by branch count as they do in the developer's shell. The project's own value wins over the developer's global one. An empty value is carried as an empty value.
- **The project's `info/attributes`.** For a linked worktree git reads the one in the common git folder, and so does womm.

| Left behind | Why |
|---|---|
| `core.symlinks`, `core.fileMode`, `core.ignoreCase`, `core.precomposeUnicode` | They describe the disk on which a repository was made. git finds them out for the copy itself, which can make a difference: see below. |
| Sparse checkout, `core.worktree` | The copy is a full checkout in a place of its own. |
| Hooks, `core.fsmonitor`, remotes, credentials, signing, aliases, `include` | They do not say how files are written. |
| `core.safecrlf`, `core.checkRoundtripEncoding` | git uses them only when it adds files. |
| `core.bigFileThreshold`, `checkout.workers`, `core.checkStat`, `core.trustctime` | They change how git works and not the bytes that it writes. |
| `core.quotePath`, `i18n.*`, `merge.*`, `diff.*` | They change what git prints, or belong to merges and diffs. A checkout into an empty folder merges nothing. |
| `core.protectHFS`, `core.protectNTFS` | They refuse dangerous names. Where a project has turned one off, the copy still refuses, with an error. |
| `core.longpaths` | It exists only on Windows. |

**`attr.tree` is refused,** with `ErrSetting`, unless it is empty. Since 2.43 it names a tree from which git reads attributes in place of the `.gitattributes` files, and 2.38.0 ignores it. Writing the tree's hash into the copy would not do: with `attr.tree=HEAD` a new worktree goes by the commit that is checked out, and the project by its own HEAD. A name that leads nowhere is passed over without a word, and a branch of the project leads nowhere in the copy. An empty value has no effect on any version, and is carried so that it wins over a global one. So the error names `git config --local attr.tree ""`, which leaves other projects alone.

No other setting was found that changes where attributes come from. The variables `GIT_ATTR_SOURCE` and `GIT_ATTR_NOSYSTEM` do, and `internal/git` removes both, so git reads the system's attributes in the project and in the copy alike.

## How it gets there

- **It is written into the copy's own configuration,** by `git config`, every one of them, also when the same value is in force there already. That can be due to a variable such as `GIT_CONFIG_COUNT`, which a check does not get. With settings for womm's checkout alone, a check that runs `git status` or `git stash` in the copy would find every converted file modified.
- **Every value arrives exactly or womm stops** with `ErrSetting`. After writing, womm compares two things with the project: what the copy's own file holds, and what is in force in the copy. The first catches git 2.38.0, which loses a carriage return at the end of a value, where the way out is a newer git. The second catches an `includeIf` in the developer's global file that applies only in the copy's folder. A value over 64 KiB is refused, because a system limits the length of one argument.
- **`core.attributesFile`:** a relative path is read from the top folder, so in the copy it means the commit's own file. It is not on the disk yet when the checkout begins, there as in a new worktree, so it has no effect on the checkout itself. A relative path that leads out of the project's folder is refused, since it leads to another place from the copy. So is one to something that is only in the project's folder, since git would pass over it without a word. So is anything that is neither a file nor a folder, such as a named pipe, on which git would wait for ever. An optional path, `:(optional)/some/path`, works as in a worktree: 2.56.1 passes over a missing file, and 2.38.0 and 2.43.0 take the whole text for a relative path.
- **A file of attributes with 100 MiB or more is refused.** 2.43.0 and later ignore one, and 2.38.0 reads it.
- **`info/attributes` as a link to `/dev/null` is refused,** though git accepts it. `core.attributesFile` may be `/dev/null`.

## Where the copy differs

- **An `includeIf "gitdir:"` through a linked folder** is followed as in the developer's shell. Say `~/work` is a link to `/data/code`, and the global configuration has `includeIf.gitdir:~/work/.path` with a file that defines a required filter. git in `~/work/project` applies the filter, and so does the copy. In a linked worktree git does not match such a condition, and neither does womm. In a subfolder of the project neither does, except when `PWD` still names the top folder, as after `make -C`, and then both do. The note on [settings as reached](2026-12-29-settings-as-reached.md) has every case.
- **`core.ignoreCase`:** git also compares the patterns in attributes by it. With `*.TXT text eol=crlf`, the file `b.txt` has CRLF line endings in a worktree with `core.ignoreCase=true`, and LF in a copy without. No one needs to have set anything: the project and womm's cache can lie on two disks of which one ignores capitals. Write the pattern as the files are written, or as `*.[tT][xX][tT]`.
- **`core.symlinks=false` in the project:** its worktrees hold a file for each link, and the copy holds a link if its disk can. In the global configuration the setting counts for both.
- **A filter that asks git for something that the copy lacks:** the copy has no tags or branches, and of the project's configuration only what is listed above. `git describe --tags` gives a tag's name in a worktree and a bare hash in the copy, and `git config tool.key`, or another key of the filter's own section, gives nothing. Such a filter does not fail by itself. A setting that it reads can be in the developer's global configuration, or in the filter's command.
- **`XDG_CONFIG_HOME`:** a check does not get this variable unless the config names it. If the developer keeps `git/attributes` there and not in `~/.config`, the checkout goes by it, and git in a check does not. Name the file in `core.attributesFile`.

## Filters

- **`Create` runs programs that the project's configuration names,** as the developer, as any checkout does. womm is not a sandbox (section 11). They get the environment that `internal/git` gives to every git command without `Network`, so none of `GH_TOKEN`, `GITHUB_TOKEN` and `WOMM_GITHUB_TOKEN`, and end with the context. The pull request "let a caller stop git at once" (#31) deals with processes that they leave behind.
- **What a filter sees:** its current folder is the top folder of the copy, `GIT_DIR` is the copy's `.git`, and `GIT_WORK_TREE` is `.`. So `./tools/smudge.sh` is the commit's file, if git has written it by then. `git rev-parse --git-dir` gives the copy's `.git`, which holds nothing that a tool keeps in the project's.
- **A filter that needs a file from the project's `.git`,** such as a key, has to name it by an absolute path in its command. One that is required then fails when the file is missing. womm knows no tool by name, except Git LFS, whose filter it turns off for the checkout, as the note on [the content](2026-12-29-clean-copy-content.md) says.
- **A filter that needs a GitHub token,** for example to download something, does not find one in its environment, although it does in the developer's own checkout. One that is required and fails then stops the checkout, and the message says to get the token in another way, such as from `gh auth token`. That gives the login that the GitHub CLI stored.
- **A required filter that cannot run stops the checkout** with `ErrCheckout` and git's own words, which name the filter and the file. One that has no command at all does not stop git, which leaves the stored bytes and reports success. womm looks for that case itself and gives `ErrFilter`, but only if a file of the commit uses the filter.
- **A filter that is not required and fails** gives the same as in the project: the stored bytes, and success. `(*Copy).Warning` returns the end of what git and the filters printed as errors, at most about 1,000 bytes, with a mark in place of each control character. A mark takes three bytes, so a text of control characters alone can reach about 3,075. It is there to be shown and never an error, as the files are the same as in the developer's own checkout.
  - **Whoever shows it** has to say that git or a filter printed this, and not that something failed: a filter that prints and succeeds makes every run warn. A flood of line breaks gives about 1,000 empty lines, which have to be folded.
  - **It can hold a secret:** a bare `Bearer ...` token that a filter prints stays in it.
- **A filter that is named in `.gitattributes` and defined nowhere** is no filter for git, and so not for womm.

## What a filter cannot turn off

A filter can change the copy while git writes it. After the checkout's git has ended, and before git runs in the copy again, womm looks at the copy's `.git`:

- **Everything in it must be a file or a real folder.** git would wait for ever on a named pipe, in more than a dozen places, and a check's git would write through a link, for example out of the copy through `.git/logs` or `.git/objects/00`. Something that womm cannot look at stops it too. So do more than 500,000 entries, or folders more than 1,024 deep, so that a filter cannot keep womm busy without end. womm stops between two folders when the context ends, so it first finishes one that is very large, which took up to 0.7 seconds. A folder that is replaced while womm looks counts as changed.
- **womm's own files must be as they were:** HEAD, the configuration, the attributes, the list of borrowed objects and the list for a shallow clone. One that is gone or new counts as changed. A filter could otherwise use `core.worktree` to send what a check's git writes to another place.
- **`config.worktree` must not be there.** git ignores it at first, but a check that runs `git sparse-checkout` turns it on, with whatever a filter wrote into it.

So when `Create` returns there is no special file and no link anywhere in the copy's `.git`. A process that a filter detached from git's process group can still change it later.

Whether modes count when womm looks at the files is what git found out about the disk, read from the copy's own configuration before the checkout. No setting of the developer's, in a file or in the environment, turns that off. For links the developer's `core.symlinks` counts, because git goes by it and writes files instead of links.

What stays open, with `Create` succeeding:

- Other ordinary files in `.git`. Tools such as git-lfs keep some there. `http-alternates` is one that git reads only for a server that it fetches from, so it does no harm.
