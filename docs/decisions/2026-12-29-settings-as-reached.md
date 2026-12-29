# Reading git's settings from the folder as it was reached

29 December 2026

These choices add to section 7 of the [build plan](../plan.md) and to the note on [git plumbing](2026-12-24-git-plumbing.md). None of them changes a decision in the plan. They describe how `internal/git` makes a condition such as `[includeIf "gitdir:~/work/"]` hold in womm when it holds in the developer's shell.

## What git compares

This was read in the source of git 2.38.0 and 2.56.1 and tried on 2.38.0, 2.43.0 and 2.56.1, which all gave the same answers.

- **git compares a `gitdir:` pattern twice** with the path of the git directory: with every link resolved, and as git itself holds that path at that moment. One match is enough. Links that the pattern itself names are not resolved, except that `~` stands for the home folder without links. `gitdir/i:` does the same without regard to capitals, and a pattern that ends in `/` means the same as one that ends in `/**`.
- **The path that git holds** is `.git` in the top folder of a project. git puts the current folder before it, and takes that from `PWD` if `PWD` leads to the current folder, else from the system, which gives it without links. `PWD` is used as it is, with any `..` in it.
- **Below the top folder** git first goes to the top folder and holds `.git` there. `PWD` then usually names the folder below, so git puts the top folder without links before it, and a pattern that names a link does not match, in the shell either. The exception is a `PWD` that names the top folder, as `make -C sub` leaves it when it is started in the top folder and its recipe needs no shell. Then git uses `PWD`, and such a pattern matches.
- **Where `.git` is a file,** in a linked worktree and with a separate git directory, git holds the absolute path without links. It does so too below the top folder of a project that sets `core.worktree`. For this, git reads only the repository's own `config` and `config.worktree`, and nothing that they include. The global configuration and the variables for settings do not count, and womm asks git with `--no-includes` and `--show-scope` to leave them out too.
- **With `GIT_DIR` set to an absolute path** git holds that path as given, unless the current folder is below the top folder of the project. womm always set it to the path without links, so a pattern that names a link never matched. One for the real folder did not match either if `.git` itself was a link.
- **`onbranch:` and `hasconfig:remote.*.url:`** do not look at the path. They were right before.

## What womm does

- **`Discover` keeps one more path:** the git directory as git holds it when it is started in the folder where womm was started. git does not tell, so womm works it out by the rules above. If `.git` in the top folder is the git directory, the path is that `.git`, below the folder that womm was given if that is the top folder, else below `PWD` if that is, else below the top folder without links. In every other case, and below the top folder with `core.worktree`, it is the path without links. The folder comes from `os.Getwd`, which trusts `PWD` on the same terms as git. Nothing is cleaned, because removing `..` from a path with links in it can lead to another folder. For the same reason `Discover` no longer cleans the folder it is given.
- **`Discover` runs several git commands,** and a link that is turned to another repository between two of them would mix the answers. It looks at the folder before the first and after the last, and returns `ErrMoved` if it is not the same one. If the link is turned to a folder without a repository, git fails first, and its own error is returned. A link that is turned and turned back in between is not noticed.
- **`Repository.Run` gives git that path as `GIT_DIR`.** It is one place, so every caller gets the developer's settings without a change of its own: the settings and filters of the clean copy, the way to `origin`, `OriginURL`, and the `core.excludesFile` that decides which files are untracked. Setting `PWD` for git would not do, because womm names the git directory by an absolute path.
- **`Root`, `GitDir` and `CommonDir` stay without links.** They say which project it is, for the lock and the storage, and HEAD, trees and files are still read by them.
- **The other path is never trusted.** Each time, just before git starts and again when it has ended, womm asks the system whether the path still leads to `GitDir`. If not, the error is `ErrMoved`. `ErrStopped` and `ErrStillRunning` come before it, because they say what the developer has to know first. In all three cases there is no output and `Command.Stderr` is empty. A link that is turned to another repository and back while git runs is not noticed. womm's own bare repositories have no such path.

## Each case

The global configuration includes one file for each of the conditions `gitdir:~/work/`, `gitdir:~/work/**`, `gitdir/i:~/WORK/`, `gitdir:~/project/` and `gitdir:~/near/`, one for the real folder `gitdir:/disk/work/`, and one each for `onbranch:main` and `hasconfig:`. `~/work` is a link to `/disk/work`, and `~/project` and `~/near/project` are links to `/disk/work/project`. The table shows which path conditions hold. The other two held wherever they should, in all three columns.

| Case | In the shell | womm before | womm now |
| --- | --- | --- | --- |
| `/disk/work/project` | real | real | real |
| `~/work/project`, a link in a parent | work (all three), real | real | work (all three), real |
| `~/project`, itself a link | project, real | real | project, real |
| `~/work/project/sub` | real | real | real |
| `~/work/project/sub`, `PWD=~/work/project`, as `make -C sub` leaves it | work (all three), real | real | work (all three), real |
| `~/work/other`, a linked worktree | real | real | real |
| `~/work/separate`, whose git directory is elsewhere | none | none | none |
| `~/work/dotgit`, whose `.git` is a link to elsewhere | work (all three) | none | work (all three) |
| `~/work/dotgit/sub` | real | none | real |
| `~/work/named`, with `core.worktree` set to its own folder | work (all three), real | real | work (all three), real |
| `~/work/named/sub`, also with `PWD=~/work/named` | real | real | real |
| `~/work/project`, `PWD` unset | real | real | real |
| `~/work/project`, `PWD` is another folder or repository | real | real | real |
| `~/work/project`, `PWD=~/near/project` | near, real | real | near, real |
| `~/work/project`, `PWD=~/near/../work/project` | near, real | real | near, real |
| `/disk/work/project`, `GIT_DIR=~/project/.git` | project, real | real | real |
| `~/work/project/sub`, `GIT_CEILING_DIRECTORIES=~/work/project` | no repository | real | real |
| `~/work/bare.git`, a bare repository | work (all three), real | refused | refused |
| `~/work/project/.git` | work (all three), real | refused | refused |

The last four lines are the differences that are left, and all are meant. womm drops an inherited `GIT_DIR` and `GIT_CEILING_DIRECTORIES`, as the note on git plumbing says, and goes by the folder it is started in. It needs the project's own files, so it refuses to start where there are none.

So a developer can get other settings below the top folder than in it. That is how git works, and womm follows it.

## What a successful command printed

- **`Command.Stderr`** receives what git printed on standard error, also when git succeeds. It is what `CommandError.Stderr` holds after a failure: at most the last 1,024 bytes, without credentials. A filter that is not `required` and fails is the reason, because git then exits with 0 and only prints a warning.
- **It is a field that the caller sets,** so nothing changes for a caller that does not ask. `CommandError` could not carry it, since there is no error.
- **It is for people to read.** womm must not decide anything by its words. Control characters stay in it, as in `CommandError`, so whoever prints it has to make them visible, as `internal/cli` does for errors.

## Owed elsewhere

- **`ErrMoved` is not a failed fetch.** `FetchBase` would take it for being offline and return the base it knows, marked as stale. `internal/snapshot`, or the part that prepares a run, has to treat it as an error of its own.
- **`Create` in `internal/cleancopy`** has to set `Command.Stderr` for the checkout and return what a failed optional filter printed, so that the developer is warned.
