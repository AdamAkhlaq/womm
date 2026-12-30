# Working out the base

28 December 2026

These choices add to sections 5, 6 and 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/base`, which decides whether a run tests the commit exactly as it is or the merge result, and against which base. It fetches nothing, merges nothing and writes nothing.

## Where the base comes from

- **The first place that has one wins:** `--base`, then `base` in the `womm.yml` of the commit at HEAD, then the default branch recorded for `origin`. A later place is not looked at, so a `womm.yml` that cannot be used does not stop a run that was given `--base`. The rest of the file is still judged when it is read from the snapshot.
- **No `womm.yml` at HEAD** counts as a file that does not set `base`. The branch may be older than the file, and the merge result can still hold it.
- **A `womm.yml` at HEAD that does not parse, or is not a regular file,** stops the run. It may set a base that womm cannot see, and testing against another one without saying so would mislead. The message says that womm reads the commit and not the working files, and that `--base` gets past it. That also helps a branch whose broken file has since been corrected on the base.
- **A `womm.yml` above 1 MiB** is refused in the same way and is not read. The limit is there only for the memory, and `config.Parse` accepts far less. The limit and the words are those of `internal/run`, which reads the file again from the snapshot.
- **`none` means no base only when a person wrote it,** in the flag or the file. If the default branch recorded for `origin` is itself called `none`, it is a branch like any other. It cannot be named in the flag or the file.
- **A branch that sets `base: none`, or its own name, in its own `womm.yml`** is tested exactly as it is. The tick claims only that the commit's own files passed. The same branch controls its `checks` as well, so `base` gives it no new power, and the change shows in its diff.
- **An empty `--base`** is refused and not taken as "not given". It usually comes from a variable in a script that was not set, and the script meant some other base.

## When the base is not needed

- **HEAD is detached:** the commit is tested as it is whatever the base, so womm does not look for one. A GitHub Actions checkout with nothing recorded for `origin` works. A `womm.yml` that cannot be used is not reported here, because the snapshot is the same commit and reading that reports it.
- **`--base` on a detached HEAD** is still checked, because a name that cannot be a branch is bad usage wherever it is typed. A good one is kept in the decision, though it changes nothing, so that the summary can say so.
- **`--wip`** tests no commit and needs no base. The engine should read HEAD itself and not call this package, so that a missing base cannot stop such a run.
- **More than one reason can hold.** The decision gives one: a detached HEAD first, then a base of `none`, then being on the base branch.

## The current branch is the base

- **Names are compared exactly,** byte for byte. On a file system that ignores case, `git switch Main` can put HEAD on `Main` when the branch is `main`. womm then tests a merge result, which is slower to be marked but never marks a commit for files it does not hold.
- **Only the name counts.** A local `main` that is ahead of or behind the one on `origin`, or a fork's, is the base branch and is tested exactly as it is. The tick is about the commit's own files, so it stays true.

## Names that are refused

- **Git judges the name,** through `git check-ref-format refs/heads/<name>`. With the prefix the name cannot be read as an option, or as shorthand such as `@{-1}`, which `--branch` would turn into the previous branch. That form accepts a leading dash, `HEAD` and `@`, so womm refuses those itself. The default branch recorded for `origin` is checked in the same way.
- **Likely mistakes** are refused in the flag and the file: a name that starts with `refs/`, and `none` in other capitals, as `internal/config` does. So is a name that starts with `origin/`, `heads/` or `remotes/origin/`, which `internal/config` accepts. womm always takes the base from `origin`, so `origin/main` would mean a branch called `origin/main` there. A branch really called that cannot be the base unless it is the default branch recorded for `origin`. `upstream/main` is accepted, because a branch may well be called that. The message suggests the name without its prefix, unless that is wrong too. Only one prefix is taken off, so git is asked about two names at most.
- **A name longer than 4,096 bytes** is refused without asking git, and every message cuts a name at 100 characters. Git itself sets no limit in `check-ref-format`, but a branch has to be stored. As a file, its path may be at most 4,096 bytes on Linux and 1,024 on macOS. In a reftable the whole record has to fit in a block, which is 4,096 bytes unless configured otherwise. Tried on Linux, git 2.43 with files and git 2.56 with a reftable both made a branch with a name of about 3,900 bytes and refused one of about 4,060. The limit therefore refuses no branch that these can hold, and it is far below the 128 KiB that Linux allows for one argument.
- **When git cannot judge a name,** because it failed or was stopped, that is reported as it is and never as a fault of the name.
- **Whether the branch exists** is not checked, and nor is a commit hash or a tag recognised, since both can be branch names. The fetch finds that out.

## No base can be found

- **The message** asks for `base` in `womm.yml` or `--base`, and mentions `git fetch origin` and then `git remote set-head origin --auto`. Tried with git 2.43, the second contacts `origin` and writes `refs/remotes/origin/HEAD` and its reflog in the project's git directory. It fails when the default branch was never fetched, hence the first. The message says that it writes to the project, and womm runs neither.
- **A record that git cannot read,** such as a damaged `refs/remotes/origin/HEAD`, is an error of its own that shows git's message and says that `base` or `--base` gets past it.

## For the pull requests that follow

- **HEAD is asked for once,** through `Repository.Head`, and everything else in the decision follows from its answer. The note on [git plumbing](2026-12-24-git-plumbing.md) says what one reading of HEAD covers. Whatever follows must use the commit in the decision and not the name `HEAD`, which may have moved.
- **Quote a base when printing it,** `Decision.Base` included. Git accepts invisible characters, ones that change the direction of text, and bytes that are not UTF-8 in a branch name. The errors of this package already do.
- **Exit codes:** `NameError`, `FileError`, `RecordError` and `ErrNoBase` are exit code 2. A `FileError` can hold a `*config.ParseError`, whose `RequiresUnchecked` must be reported as for any other.
- **`internal/run` asks for the size of `womm.yml` itself.** That question can go once `internal/snapshot` passes `ReadFileUpTo` on.
- **On a command line,** write the base as a full reference, `refs/heads/<name>`. A recorded default branch may have an odd name such as `refs/x`.
