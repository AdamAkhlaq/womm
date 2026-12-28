# Working out the base

28 December 2026

These choices add to sections 5, 6 and 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/base`, which decides whether a run tests the commit exactly as it is or the merge result, and against which base. It fetches nothing, merges nothing and writes nothing.

## Where the base comes from

- **The first place that has one wins:** `--base`, then `base` in the `womm.yml` of the commit at HEAD, then the default branch recorded for `origin`. A later place is not looked at, so a `womm.yml` that cannot be used does not stop a run that was given `--base`. The rest of the file is still judged when it is read from the snapshot.
- **No `womm.yml` at HEAD** counts as a file that does not set `base`. The branch may be older than the file, and the merge result can still hold it.
- **A `womm.yml` at HEAD that does not parse, or is not a regular file,** stops the run. It may set a base that womm cannot see, and testing against another one without saying so would mislead. The message says that womm reads the commit and not the working files, and that `--base` gets past it. That also helps a branch whose broken file has since been corrected on the base.
- **`none` means no base only when a person wrote it,** in the flag or the file. If the default branch recorded for `origin` is itself called `none`, it is a branch like any other. It cannot be named in the flag or the file.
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
- **Likely mistakes** are refused in the flag and the file: a name that starts with `refs/`, and `none` in other capitals, as `internal/config` does. So is a name that starts with `origin/`, which `internal/config` accepts. womm always takes the base from `origin`, so `origin/main` would mean a branch called `origin/main` there. A branch really called that cannot be the base unless it is the default branch recorded for `origin`.
- **Whether the branch exists** is not checked, and nor is a commit hash or a tag recognised, since both can be branch names. The fetch finds that out.

## No base can be found

- **The message** asks for `base` in `womm.yml` or `--base`, and mentions `git remote set-head origin --auto`. Tried with git 2.43, that command contacts `origin` and writes `refs/remotes/origin/HEAD` and its reflog in the project's git directory. The message says so, and womm never runs it.

## For the pull requests that follow

- **HEAD is read once.** Whatever follows must use the commit in the decision and not the name `HEAD`, which may have moved.
- **Exit codes:** `NameError`, `FileError` and `ErrNoBase` are exit code 2. A `FileError` can hold a `*config.ParseError`, whose `RequiresUnchecked` must be reported as for any other.
- **On a command line,** write the base as a full reference, `refs/heads/<name>`. A recorded default branch may have an odd name such as `refs/x`.
