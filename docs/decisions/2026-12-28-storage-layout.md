# Storage layout

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/storage`, the only package that knows where womm keeps its own files.

## The folder

- **Place:** a folder named `womm` in the user cache folder that Go reports: `$HOME/Library/Caches` on macOS, and `$XDG_CACHE_HOME` or else `$HOME/.cache` on Linux. Symbolic links above womm's own folder are resolved first, so linking the whole cache folder to another disk works.
- **No variable of womm's own moves it,** because two places would mean two locks for one working folder, and a check that failed in one place could still have a pass in the other. `HOME`, and `XDG_CACHE_HOME` on Linux, do move it, as they do for every program. Someone who starts womm with different values of them has two separate stores, as if on two machines.
- **No usable cache folder:** womm stops and says what to set when the variable that decides the place is missing or relative. On Linux that is `XDG_CACHE_HOME` whenever it is set, so a relative one stops womm even if `HOME` is fine: falling back to `HOME` would quietly use a second store. Go itself accepts a relative `HOME`, but womm does not, because the place would then depend on the current folder.
- **Tests:** `Open` takes the cache folder as an argument and never looks it up, so a unit test cannot reach the real one by accident. `CacheDir` looks it up. End-to-end tests set `HOME` and leave out every `XDG_` variable, as `gittest.Environ` does.

## When womm refuses to use it

- **Inside the project:** the check belongs to opening the folder and comes before anything is made, so a refusal leaves nothing in the project. womm looks at its folder and every folder above it, and refuses if one is the top of the working tree, the common git directory, or any other worktree of the project. To recognise a worktree it follows the folder's `.git` as git does: a file names a git directory, and a `commondir` file there names the common one. This needs no git process. It compares the folders themselves (device and file number) and not their paths, because a file system that ignores case gives one folder many paths.
- **A `.git` that leads nowhere,** or is not git's, is ignored.
- **A `.git` that cannot be read:** a real folder of that name is compared as it is, without looking into it. Git writes `commondir` only in the git directory of a linked worktree, under `worktrees/` in the common one, so an ordinary `.git` folder has none. Another user's private `/.git` therefore stops nobody. A `.git` file or link that cannot be followed does stop womm, because the folder may be a worktree of the project. So does one that leads to a `commondir` that is not a regular file. Nothing but a regular file is ever read, since reading a named pipe would wait for ever.
- **A working tree without a `.git`** is not recognised from another worktree. There are two kinds. The files of a bare repository used with `--git-dir` and `--work-tree` are recorded nowhere. Those of a repository made with `--work-tree` at `git init` are recorded in its configuration as `core.worktree`. womm reads neither. If such a folder is the home folder, and womm runs in a linked worktree of the same repository, womm's folder is inside the home folder and womm does not notice.
- **A home folder that is a worktree of the project,** as for some dotfiles, holds the cache folder, so womm refuses that one project, from every worktree of it. On Linux `XDG_CACHE_HOME` can name a folder outside. On macOS there is no way round it in the first version. Other projects below such a home folder are not affected.
- **A symbolic link, something other than a folder, or a folder of another user** in the place of womm's folder is refused. Running womm once with `sudo` can cause the last.
- **Any access for the group or others is refused, not tightened.** Someone who could write there may have left a pass, and someone who could read there may have the logs. One rule for both is simplest. womm makes the folder with mode 0700, so this only happens when something else changed it, and removing the folder costs one full run.
- **Below womm's folder nothing is checked,** since only the user can reach it. A link that the user puts there is followed, even into the project. The exceptions are `copies` and `runs`, which must be real folders, because womm deletes what it finds there: see [the folder of the clean copy](2026-12-28-clean-copy-folder.md) and [commands of a killed run](2026-12-31-commands-of-a-killed-run.md). Access control lists are not looked at, and neither is who may write to the cache folder itself.

## The layout

| Place | Holds |
|---|---|
| `copies/<folder id>` | The clean copy |
| `locks/<folder id>` | The lock file of a working folder |
| `ports/` | Port reservations |
| `runs/<folder id>/` | [A file for each run that goes on](2026-12-31-commands-of-a-killed-run.md) |
| `tmp/` | Files being written |
| `v1/projects/<project id>/passes/` | Passes |
| `v1/projects/<project id>/last-seen/` | [What the most recent run saw of each check](2026-12-30-last-seen.md) |
| `v1/projects/<project id>/last-seen-files/` | [The lists of files that those records name](2026-12-30-last-seen.md#the-lists-of-files) |
| `v1/projects/<project id>/git` | The bare repository for snapshots |
| `v1/folders/<folder id>/logs/` | Logs of recent runs |
| `v1/folders/<folder id>/setup/` | Setup caches |

- **Outside the version folder** is what must stay the same when womm is upgraded, or must be shared by two versions running at once. The clean copy's path is what direnv and mise remember. Locks, port reservations and the files of runs only work if every version uses the same ones. Their format can therefore never change in a way an older womm would misread.
- **`v1` is the version of what is kept below it,** not the pass format version that is part of a fingerprint. It is raised only when an older or newer womm would misread the files.
- **Folders are made when first asked for,** with mode 0700. The clean copy, the lock file and the snapshot repository are not made by this package, only the folder that holds them.

## Names

- **A working folder** is identified by the top of its working tree, and **a project** by its common git directory, both as git reports them with symbolic links resolved. Moving either gives it a new id, so its checks run again.
- **An id** is a short readable name, a dash, and the first 80 bits of the SHA-256 of the path in lowercase base32, such as `my-project-cu5zbxfi3qs6cfzr`. Only the hash tells paths apart. The name helps people who look at the folder. Ids are at most 33 characters, because some programs put sockets in the clean copy and the path of a socket is limited to about 100.
- **The readable name** is the folder's own name, or for a git directory named `.git` the name of the folder that holds it. Letters `a` to `z` and digits are kept, capitals become lowercase, and every run of anything else becomes one dash. Dashes at either end are dropped and the rest is cut to 16 characters. A name with nothing left, such as `..` or one in another script, gives an id that is only the hash. An id is therefore safe on file systems that ignore case or rewrite accented letters, and can never be `.` or `..` or start with a dash.
- **Capitals:** on macOS a folder can be reached through a path typed with other capitals. An id relies on git reporting one spelling whatever was typed. A test checks this wherever the temporary folder ignores case, and must run on macOS in CI. On `macos-26-intel` with git 2.55.0, git reported the same top folder and common git directory for ASCII capitals changed in the project's folder, in the folder above it, in a subfolder that womm starts from, in all three at once, and in the folder of a linked worktree. Not tested: a separate git directory, a worktree that was added through a path in other capitals, Unicode normal forms, and other versions of git.
- **Bind mounts:** on Linux a bind mount gives one folder a second path, and so a second id. Its runs then have their own lock, copy and logs, and their own passes if the git directory's path differs too, so two runs can go on at once and a failure under one path does not delete a pass under the other. womm does not detect this.

## Writing a file whole

- **Steps:** the content goes to a new file in `tmp/`, made exclusively with mode 0600, is synced to the disk, and is renamed into place. A failure at any step removes the new file and leaves the old one as it was.
- **`tmp/` and not the file's own folder,** so that whoever lists passes or logs never sees a half-written file. Both are in womm's folder, so normally on one file system. If someone links part of womm's folder to another disk, the rename fails with an error and nothing is lost.
- **A missing folder is made,** because `womm clean` may have removed it since the caller asked for it.
- **The folder is not synced.** After a power loss the new file may be missing, or the old content may be back. For a pass that was deleted before its check started, only the new pass can be lost, and the check runs again.
- **A path outside womm's folder is refused.** This looks only at the text of the path. It guards against a caller's mistake, not against a link below womm's folder.
- **Left by a crash:** nothing reads `tmp/`, so an old file there is only wasted space. Names start with the working folder's id and a dot, and ids hold no dots. `womm clean` can therefore take that folder's lock and remove its files, knowing that no run is writing them.

## For the pull requests that follow

- **The pass store** must sync the folder that the pass was in, and `passes` itself, after deleting it, or a power loss could bring the pass back.
- **Whoever writes with `WriteFile`** should hold the working folder's lock. Otherwise `womm clean` could remove the temporary file, and the write would fail with an error.
- **`womm clean`** can go from the id in `copies/`, `tmp/` and `v1/folders/` to the lock of the same name. A project's folder is shared by several working folders, and its id does not say which. What it finds is in the note on [listing what womm keeps](2027-01-01-listing-what-womm-keeps.md).
- **A new place** needs a row in `places` in `internal/storage/list.go`, in the table above and in the one in that note.
