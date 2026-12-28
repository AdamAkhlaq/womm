# Snapshot store

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/snapshot`, which keeps what a run tests as a commit in womm's own git storage. So far it holds the store and the snapshot of an exact commit. The merge result and work in progress follow.

## The store

- **What it is:** one bare repository for each project, at the path that `internal/storage` gives, shared by all worktrees of the project. It holds only what womm makes. Everything else is read from the project through `objects/info/alternates`, which names the `objects` folder of the project's common git directory.
- **A project that borrows objects itself,** as after `git clone --reference`, needs nothing more, because git follows the project's own alternates from there, relative ones included. Git follows at most five such steps, and the store adds one. The clean copy will add another. A project at the end of a longer chain gets an error about missing objects.
- **Checked at every opening:** the alternates file is compared with what it should hold and written whole if it differs. womm therefore repairs a store whose alternates are missing or lead elsewhere.
- **Paths:** a path is written as it is, and only one that holds a line break is put in quotes with escapes, which git understands. On macOS and Linux that covers every path, so none is refused.
- **A project that moves** gets a new id and so a new store. The old one stays until it is removed. If another project takes the old place, it takes over the old store, whose borrowed objects are then the new project's.
- **Object format:** the store has the format of its project, SHA-1 or SHA-256, and both are tested. If a project of the other format takes the place of the first, womm refuses the store.

## Making it

- **Under another name first:** the repository is made in a folder called `git.new-` and a random number, next to its final place, and then renamed. Nobody ever sees half a store. No lock is needed: when several runs make one at once, the first to rename wins and the others remove theirs and use it.
- **A hard kill** can leave a `git.new-` folder of a few kilobytes. Nothing reads it.
- **Git's defaults are not used,** since the developer's configuration can change them. The template is empty, so it brings no hooks. The first branch, the object format and the reference format are given. The reference format is always `files`, because git before 2.45 cannot read the newer one, and one machine may have several versions of git.

## When womm refuses it

womm refuses anything in the store's place that is not a folder, that git cannot read as a repository, that is not bare, that has the other object format, or whose `objects` folder is the project's own through a link. It changes and deletes nothing then. The error names the place and says to remove it when no womm is running, which costs nothing but time. The error does not name `womm clean`, which does not exist yet.

A sound bare repository in that place is taken to be womm's, whoever made it, and its alternates are replaced. Only the user can reach the folder, and its name holds a hash, so nothing else belongs there.

A power loss just after the store was made can leave files empty. womm then refuses the store.

## Nothing runs there behind womm's back

These settings go on every command in the store, with `-c`. The store's own configuration file would win over the developer's global file, but not over configuration in the environment, such as `GIT_CONFIG_COUNT`. The file therefore holds only what `git init` writes.

| Setting | Why |
|---|---|
| `core.hooksPath=/dev/null` | No hook from a folder that the developer has configured, nor from the store's own |
| `hook.reference-transaction.enabled=false`, `hook.post-index-change.enabled=false` | Since 2.54 git also runs hooks that are written in configuration files, and `core.hooksPath` does not stop them. These two events are the ones that commands in a bare repository cause |
| `maintenance.auto=false` | No clean-up or background process after a fetch |

- **Git 2.54 has a gap.** It runs hooks from configuration files but can turn them off only one by one, by the name the developer gave them. Turning off an event came in 2.55. With 2.54, a developer who has configured such a hook for every repository will see it run for the store too. It can make a command fail, but it cannot change what a commit holds.
- **Signing:** `git commit-tree` ignores `commit.gpgSign`, so no setting is needed. Do not pass `-S`.
- **Prompts** are already turned off for every git command.
- **Missing objects:** the store has no remote and does not know that a project is a partial clone, so git has nowhere to fetch a missing object from.

## The exact snapshot

- **Named by full hash,** in lowercase. A hash of a tag, a tree or a file is refused, even when a tag leads to a commit.
- **The check that everything is there** is `git rev-list --objects --quiet --missing=print` on the commit's tree. It reads every folder and looks up every file without reading it, and prints only what is missing. For 100,000 files it took 0.1 to 0.2 seconds, and 1 to 2 seconds when all of them were missing. It does not notice an object that is there but damaged. Submodules are skipped, since their commits are not in the project.
- **A partial clone** passes if it happens to hold every file of the commit, as it does for the commit that is checked out. Otherwise womm stops and suggests `git fetch --refetch --no-filter origin`, which was tested. A history with holes in it is not looked for.
- **A shallow clone** is fine.
- **What can mark a commit:** a snapshot whose `Kind` is `Exact`, and then only the commit in its `Commit`. Later kinds are new values of `Kind`, and none of them can mark anything. When a branch already contains its base, the merge result is the branch's own files, so the snapshot to take is the exact one. The zero value of `Kind` is no kind, so an empty `Snapshot` never passes for an exact one.

## Refs, growth and pruning

- **No refs:** nothing prunes the store, since womm runs no collection there, so a snapshot's commit needs no ref to survive.
- **Growth:** an exact snapshot adds nothing. A merge result will add a commit and the folders and files that the merge changed, and a fetch the new objects of the base. Nothing limits this yet. `womm clean` owes the removal of the whole store when no run in any worktree of the project is using it, and of `git.new-` folders. The next run makes the store again.
- **The project's own `git gc`** packs objects and does not disturb the store. By default it keeps what the reflog names, and unreachable objects for two weeks.
- **Rewriting history and pruning at once during a run,** with `git reflog expire --expire=now` and `git gc --prune=now`, can remove the commit that is being tested. git names an object by its content, so an object can go missing but cannot turn into another. Files that are already in the clean copy stay as they are, and a git command that needs a missing object fails. womm must treat every such failure as a failed run. One case is out of its hands: a check that reads history and ignores git's own failure could pass when it should not. Taking the exact snapshot again before marking finds a commit that was pruned.

## Versions of git

Everything used is in git 2.38: `git init` with `--object-format`, `--initial-branch` and `--template`, `rev-parse --show-object-format`, `cat-file --batch-check` and `rev-list --missing=print`. Older versions ignore the settings that they do not know. The tests of this package passed with 2.38.0, 2.43.0, 2.54.0 and 2.55.0.

## For the pull requests that follow

- **Use `Store.Run`** for every command in the store. A command that can cause a hook other than the two above must turn that event off too.
- **Fetching:** git asks each repository it borrows from for its refs, so as not to fetch what is there. It does so with `core.alternateRefsCommand` if the developer has set that. This is a command of the developer's own, and an empty value does not turn it off. Decide there what to do about it.
- **Merging and other commands that read configuration or attributes** see the developer's global settings in the store, but not the project's own `.git/config` or `.git/info/attributes`.
- **`GIT_ALTERNATE_OBJECT_DIRECTORIES`** takes the same quoted form as the alternates file, and there a colon also ends a path.
