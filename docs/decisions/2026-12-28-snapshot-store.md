# Snapshot store

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it, and one is an exception to principle 3, which the maintainer has made: see "Writing can renew times in the project". They describe `internal/snapshot`, which keeps what a run tests as a commit in womm's own git storage. At first it held the store and the snapshot of an exact commit. The [merge result](2026-12-28-merge-result.md) and [work in progress](2026-12-29-wip-snapshot.md) followed and have notes of their own.

## The store

- **What it is:** one bare repository for each project, at the path that `internal/storage` gives, shared by all worktrees of the project. It holds only what womm makes or fetches. Everything else is read from the project through `objects/info/alternates`, which names the `objects` folder of the project's common git directory.
- **A project that borrows objects itself,** as after `git clone --reference`, needs nothing more, because git follows the project's own alternates from there, relative ones included. Git follows at most six such steps. The store takes one of them and the clean copy will take another, so a project that is six steps from its objects works by itself but not through the store. womm then shows git's own words and says how to give the project copies of its own: `git repack -a`, and only after that the removal of its alternates file. It does not suggest `-d`, which would at once remove packed work that nothing refers to any more, such as a dropped stash. A clone that borrows from the project may read objects through it that the project itself has no use for, such as those of a branch the project has deleted. It would lose them, so the advice is to run `git repack -a` in such clones first.
- **Reading never touches the project.** Opening the store, `Exact`, `Tree` and `ReadFile` leave every file and time in it as they were, which the tests check. Writing through the store can change times in the project: see "Writing can renew times in the project" below.
- **Checked at every opening:** the alternates file is compared with what it should hold and written whole if it differs. womm therefore repairs a store whose alternates are missing or lead elsewhere.
- **Paths:** a path is written as it is, and only one that holds a line break is put in quotes with escapes, which git understands. On macOS and Linux that covers every path, so none is refused.
- **A project that moves** gets a new id and so a new store. The old one stays until it is removed. If another project takes the old place, it takes over the old store, whose borrowed objects are then the new project's.
- **Object format:** the store has the format of its project, SHA-1 or SHA-256, and both are tested. If a project of the other format takes the place of the first, womm refuses the store.

## Making it

- **Under another name first:** the repository is made in a folder called `git.new-` and a random number, next to its final place, and then renamed. Nobody ever sees half a store. No lock is needed: when several runs make one at once, the first to rename wins and the others remove theirs and use it.
- **A hard kill** can leave a `git.new-` folder of a few kilobytes. Nothing reads it. A [fetch of the base](2026-12-28-base-fetch.md) makes and removes such a folder too.
- **Git's defaults are not used,** since the developer's configuration can change them. The template is empty, so it brings no hooks. The first branch, the object format and the reference format are given. The reference format is always `files`, because git before 2.45 cannot read the newer one, and one machine may have several versions of git.

## When womm refuses it

womm refuses anything in the store's place that is not a real folder, that git cannot read as a repository, that is not bare, or that has the other object format. The folders `objects` and `objects/info` in it must be real too, because through a link womm would replace the alternates of the project or of another repository. Only `objects/info` may be missing, and womm makes it. A named pipe or a folder in place of the alternates file is refused before git runs in the store: git 2.56.1 opens that file even for `rev-parse`, and would wait on the pipe for ever. womm changes and deletes nothing then. The error names the place and says to remove it when no womm is running, which costs nothing but time. The error does not name `womm clean`, which does not exist yet.

Whether the store is bare comes from `git rev-parse --is-bare-repository`. With `core.bare=true` passed on the command, as below, git answers from the store's own file, whatever the environment says. That saves a separate command to read the file.

A sound bare repository in that place is taken to be womm's, whoever made it, and its alternates are replaced. Only the user can reach the folder, and its name holds a hash, so nothing else belongs there.

A power loss just after the store was made can leave files empty. womm then refuses the store.

## Nothing runs there behind womm's back

These settings go on every command in the store, with `-c`. The store's own configuration file would win over the developer's global file, but not over configuration in the environment, such as `GIT_CONFIG_COUNT`. The file therefore holds only what `git init` writes.

| Setting | Why |
|---|---|
| `core.bare=true` | A `core.bare=false` in the environment would make git take the store for a repository with a working tree. The setting does not hide one that really has a working tree |
| `core.hooksPath=/dev/null` | No hook from a folder that the developer has configured, nor from the store's own |
| `hook.reference-transaction.enabled=false`, `hook.post-index-change.enabled=false` | Since 2.54 git also runs hooks that are written in configuration files, and `core.hooksPath` does not stop them. These two events are the ones that commands in a bare repository cause |
| `maintenance.auto=false` | No clean-up or background process after a fetch |

- **Git 2.54 has a gap.** It runs hooks from configuration files but can turn them off only one by one, by the name the developer gave them. Turning off an event came in 2.55. With 2.54, a developer who has configured such a hook for every repository will see it run for the store too. It can make a command fail, but it cannot change what a commit holds.
- **Signing:** `git commit-tree` ignores `commit.gpgSign`, so no setting is needed. Do not pass `-S`.
- **Prompts** are already turned off for every git command.
- **Missing objects** are never fetched, because `internal/git` sets `GIT_NO_LAZY_FETCH` and `GIT_ALLOW_PROTOCOL=none`. The store has no remote of its own, but that alone is not enough: plain git in the store does fetch when the developer's global file names a promisor remote and its address.

## The exact snapshot

- **Named by full hash,** in lowercase and of the length that the store's object format has: 40 digits are a full hash with SHA-1 and an abbreviation with SHA-256. `Tree` and `ReadFile` ask for the same. A hash of a tag, a tree or a file is refused, even when a tag leads to a commit.
- **The check that everything is there** takes two commands. `git rev-list --objects --no-walk --quiet --missing=print` looks up every folder and file of the commit and prints what is missing. `git ls-tree -r` then reads every folder. Both are needed: where the file of a folder's object is empty, as after a power loss, `rev-list` leaves out all that the folder holds and still succeeds, with git 2.43, 2.54 and 2.55. `ls-tree` fails there, but does not look for the files.
- **What the check does not see:** a file whose object is there but damaged, since no file is read. Reading does not find all damage either: git does not notice a file or folder whose object is well formed but holds other content than its name says. The note on [making the clean copy](2026-12-28-clean-copy.md) says what closes that. Submodules are skipped, since their commits are not in the project.
- **What it costs:** for 100,000 files, 0.1 to 0.2 seconds for the first command and under 0.1 for the second. The first takes 1 to 2 seconds when all the files are missing.
- **What git prints is shown, not judged.** When an object is not there, the error says so and adds whatever git printed while it looked, which may be the reason, such as alternates that it does not follow, or an unrelated warning. Only an object that is there but cannot be read gives an error of its own.
- **A partial clone** passes if it happens to hold every file of the commit, as it does for the commit that is checked out. Otherwise womm stops and suggests `git fetch --refetch --no-filter origin`, which was tested. A history with holes in it is not looked for.
- **A shallow clone** is fine.
- **What can mark a commit:** a snapshot whose `Kind` is `Exact`, and then only the commit in its `Commit`. Later kinds are new values of `Kind`, and none of them can mark anything. When a branch already contains its base, the merge result is the branch's own files, so the snapshot to take is the exact one. The zero value of `Kind` is no kind, so an empty `Snapshot` never passes for an exact one. The fields are exported, so whatever marks a commit must not rely on a value that it was given. `ConfirmPass` calls `Exact` again and [compares the trees](2026-12-31-marking-a-commit.md#the-conditions).

## Writing can renew times in the project

When git is asked to write an object that already exists in a repository it borrows from, it writes nothing. It sets the modification time of the file that holds the object to the current time, so that a prune does not take it. In the store, that file is one of the project's: a loose object, or a whole pack. Only the time changes, never the content. No setting turns this off, as the source of git 2.38.0, 2.54.0 and 2.55.0 shows, and it was seen with those versions and 2.43.0.

| Command in the store | What it renews in the project |
|---|---|
| `hash-object -w` of a file that the project has | That loose object, or the pack that holds it |
| `merge-tree --write-tree` of a branch and its own ancestor | The top folder's loose object, or the pack |
| `fetch` of a tip that brings back old content | The pack |
| `add -A` and `write-tree` with a new, empty index | Every file and folder of the commit |

When this was written, nothing in womm did such a write. The merge result and work in progress do now, and two things make it rare:

- **Merging:** when the branch already contains its base, take the exact snapshot and do not merge.
- **Work in progress:** start from a copy of the project's index, so that files which have not changed are not hashed again.

**This is accepted.** Principle 3 of the plan says that a run writes nothing into the project, including its `.git` folder. The maintainer decided on 28 December 2026 that renewed times are an exception, and this note records it: womm may renew the modification times of the project's existing object files, and never changes their content. The pull requests that write through the store:

- keep it rare, in the two ways above,
- document it for users, and
- in tests that compare the project before and after, ignore only the times of object files and packs, and still compare everything else.

## Refs, growth and pruning

- **No refs:** nothing prunes the store, since womm runs no collection there, so a snapshot's commit needs no ref to survive.
- **Growth:** an exact snapshot adds nothing. A merge result adds a commit and the folders and files that the merge changed, and a fetch the new objects of the base. Nothing limits this yet. `womm clean` owes the removal of the whole store when no run in any worktree of the project is using it, and of `git.new-` folders. The next run makes the store again.
- **The project's own `git gc`** packs objects and does not disturb the store. By default it keeps what the reflog names, and unreachable objects for two weeks.
- **Rewriting history and pruning at once during a run,** with `git reflog expire --expire=now` and `git gc --prune=now`, can remove the commit that is being tested. git names an object by its content, so an object can go missing but cannot turn into another. Files that are already in the clean copy stay as they are, and a git command that needs a missing object fails. womm must treat every such failure as a failed run. One case is out of its hands: a check that reads history and ignores git's own failure could pass when it should not. Taking the exact snapshot again before marking finds a commit that was pruned.

## Versions of git

Everything used is in git 2.38: `git init` with `--object-format`, `--initial-branch` and `--template`, `rev-parse --show-object-format`, `cat-file --batch-check` and `rev-list --missing=print`. Older versions ignore the settings that they do not know. The tests of this package passed with 2.38.0, 2.43.0, 2.54.0, 2.55.0 and 2.56.1.

## For the pull requests that follow

- **Use `Store.Run`** for every command in the store. A command that can cause a hook other than the two above must turn that event off too.
- **Fetching:** git asks each repository it borrows from for its refs, so as not to fetch what is there. It does so with `core.alternateRefsCommand` if the developer has set that, which is a command of the developer's own, and an empty value does not turn it off. Another value does: with `true`, for example, no refs are named, at the price of a first fetch of the whole history. The fetch of the base therefore names two commits of its own choice, as the note on [fetching the base](2026-12-28-base-fetch.md) says.
- **Fetching for a shallow or partial clone** can fail when commits of the project are named. Git tells the server that it has the project's commits, and a server that uses pack bitmaps then leaves out old objects that the clone lacks. With `git repack -adb` in the origin and a new tip that goes back to old content, `fetch` in the store failed for clones made with `--depth=1`, `--filter=blob:none` and `--filter=tree:0`, and said that the origin "did not send all necessary objects". It succeeded with `core.alternateRefsCommand=true`, and for a full clone. This was not tried against GitHub.
- **A shallow clone's history** cannot be walked in the store, which does not see the project's `shallow` file: `git rev-list --count` of its HEAD fails with "Failed to traverse parents". That matters for finding the merge base, and for `uses_git` checks in the clean copy.
- **Merging and other commands that read configuration or attributes** see the developer's global settings in the store, but not the project's own `.git/config` or `.git/info/attributes`.
- **`GIT_ALTERNATE_OBJECT_DIRECTORIES`** takes the same quoted form as the alternates file, and there a colon also ends a path.
