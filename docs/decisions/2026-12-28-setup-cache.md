# Setup cache

28 December 2026

These choices add to sections 6 and 7 of the [build plan](../plan.md) and settle what the notes on [files patterns](2026-12-24-files-patterns.md) and [patterns in the config](2026-12-28-config-patterns.md) leave open for `setup.cache`. None of them changes a decision in the plan. They describe `internal/setupcache`, which so far only copies the folders that a cache holds from one folder to another. Saving a cache as a whole, restoring it and removing old ones follow, and add to this note.

Everything was tried on Linux. The tests also run on macOS in CI, and what only that job shows is said below.

## What an entry selects

- **Files and links go by their path, and a folder by its path with a slash at the end,** which stands for something in it that has no name yet. So `node_modules`, `node_modules/` and `node_modules/**` all select the folder of that name with everything in it, even when it is empty. `internal/pattern` is used as it is.
- **The tree is walked once.** `**/node_modules` finds every folder of that name at any depth, and one inside another is saved once, as part of the outer one.
- **The last entry that matches decides,** as in `files`. `['node_modules', '!node_modules/.cache']` leaves out that folder, and a later entry can include something in it again.
- **A folder on the way to a selected one,** such as `packages/a` for `packages/a/node_modules`, is saved with its mode and time but without its other content.
- **A folder in which no entry can match is not opened.** An entry can only match at or below its plain start, which is its path up to the first segment with a `*`, `?`, `[` or `\`. So `node_modules` never looks into a closed `data` folder that a database left. An entry such as `**/node_modules` could match anywhere, so there a folder that cannot be read is an error. Leaving it out could make a cache that lacks something.

## What is never saved

- **The `.git` at the top of the clean copy,** whatever the entries say. One further down, as in a dependency installed from git, belongs to what setup made and is saved.
- **The project's own files.** The caller passes the path of every tracked file and link and of every `copy` file, and none of them is saved. `copy` files often hold secrets, and are in the copy anyway. The paths that an entry selects and that are left out in this way are listed, because the cache is only complete together with them.

## When there must be no cache

A cache that lacks something would later skip a setup that is needed. So nothing may be kept, and the user is told why, in two cases:

- **An including entry matches nothing.** It may be misspelt. Where setup makes a folder on some machines only, the entry for it means that setup runs every time on the others. That costs time and never a wrong result.
- **No file or link is selected at all,** as with `['a', '!a']`, or with an entry whose files are all tracked.

An empty list means that the project wants no cache. The caller does not copy anything then.

## Links and special files

- **A symbolic link is copied as a link, with the same text, and never followed.** That holds for a link that leads out of the copy and for a selected folder that is itself a link. `node_modules` selects a link of that name, and `node_modules/` does not. What a link leads to is not in the cache unless an entry selects it too.
- **Named pipes, sockets and devices are skipped,** and listed for the caller to show. They are not an error, because a tool may leave its socket in a cache folder, and it means nothing without its process. None of them is opened. If one takes the place of a file while womm copies, womm does not wait for it.
- **Hard links become separate files.** pnpm links files from a store outside the copy, and a program that writes to one of them changes it under every name. A cache must not change in that way. The cost is disk space for each file.

## Writing

- **Nothing that is there is replaced.** A file is made exclusively, so a file or a link that has its name already is an error. A folder that is there is filled and keeps its mode and time.
- **No path goes through a link.** Each folder is opened from the one above it and compared with what womm had looked at, on the side that is read and on the side that is written. A program that swaps a folder for a link at that moment causes an error and no write elsewhere.
- **Until it is complete, a folder has mode 0700 and a file 0600.** The final mode is set last, because it may be read-only.
- **A file that changes its length while it is copied** is an error. A change that keeps the length is not noticed, so nothing should be running in the copy.
- **A context** is checked before each entry. After an error or a stop, what was copied stays, and the caller deals with it.
- **At most 1,000 folders inside each other** are copied, because each level needs two open files. Beyond that there is an error.

## What is preserved

- **Kept:** content, the permission bits, the modification times of files and folders, the text of links, empty folders, and names with any bytes that the file system allows.
- **Not kept:** the owner, the setuid, setgid and sticky bits, extended attributes, access control lists, times of access, and the modification time of a link, which Go's standard library cannot set. A sparse file may take its full size on the disk.

## Copying the content

One function, `copyContent`, copies what a file holds. Cloning (`FICLONE` on Linux, `clonefile` on macOS) is a later pull request that changes only this place, and decides then between `golang.org/x/sys` and raw system calls. `clonefile` makes the new file itself, so it needs the folder and the name and not an open file.

- **What a full copy costs:** 50,000 files in 5,000 folders with 3,000 links, 279 MB in all, took 1.6 to 1.7 seconds and 11 MB of memory on Linux with ext4, on a machine with little else to do. `cp -a` took 1.4 seconds. Earlier, while the machine was very busy, similar copies took 3 to 7 seconds. Memory grows with the largest folder and with the lists of paths, not with the number of files copied.
- **Not verified:** Go's `io.Copy` uses `copy_file_range` on Linux, and the kernel may share the blocks on file systems that can, such as Btrfs and XFS. Linux may then need no more work. Only ext4 was tried, which cannot.

## What only macOS shows

The `test (macos-26-intel)` job is the only evidence that modes, times and links are kept on APFS, that a swapped file or folder is noticed there, and that 1,000 levels fit within the limit of open files. Names that are not UTF-8 are tested on Linux only, because APFS refuses them. Where a file system ignores letter case, two names in one folder that differ only in case cannot both exist, so there is nothing to decide.

Permission bits do not stop root, so the tests of folders that may not be read run only as an ordinary user, as in both CI jobs.

## For the pull requests that follow

- **Restoring** must not bring back a folder on the way that the snapshot no longer has, such as `packages/a` after that package was removed.
- **The errors here are only causes.** The caller adds the path, what it means for the run and what to do.
