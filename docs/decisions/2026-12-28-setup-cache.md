# Setup cache

28 December 2026

These choices add to sections 6 and 7 of the [build plan](../plan.md) and settle what the notes on [files patterns](2026-12-24-files-patterns.md) and [patterns in the config](2026-12-28-config-patterns.md) leave open for `setup.cache`. None of them changes a decision in the plan. They describe `internal/setupcache`, which so far only copies the folders that a cache holds from one folder to another. Saving a cache as a whole, restoring it and removing old ones follow, and add to this note.

Everything was tried on Linux. The tests also run on macOS in CI, and what only that job shows is said below.

## What an entry selects

- **Files and links go by their path, and a folder by its path with a slash at the end,** which stands for something in it that has no name yet. So `node_modules`, `node_modules/` and `node_modules/**` all select the folder of that name with everything in it, even when it is empty. `internal/pattern` is used as it is.
- **The tree is walked once.** `**/node_modules` finds every folder of that name at any depth, and one inside another is saved once, as part of the outer one.
- **The last entry that matches decides,** as in `files`. `['node_modules', '!node_modules/.cache']` leaves out that folder, and a later entry can include something in it again.
- **A folder on the way to a selected one,** such as `packages/a` for `packages/a/node_modules`, is saved with its mode and time but without its other content.
- **A folder in which no entry can match is not opened.** An entry can only match at or below its plain start, which is its path up to the first segment with a `*`, `?`, `[` or `\`. So `node_modules` never looks into a closed `data` folder that a database left. An entry such as `**/node_modules` could match anywhere, so there a folder that cannot be read is an error: leaving it out could make a cache that lacks something. Such a folder can be excluded, because a folder that a `!` entry removes whole is not opened either, unless a later entry could match in it.
- **Looking for a match has a cost.** Each folder that is opened is also made in the cache, and removed again when nothing in it was copied. Walking 5,501 folders with 50,000 files for an entry that matched nothing took 0.7 to 0.8 seconds, about half the time of copying them all.

## What is never saved

- **The `.git` at the top of the clean copy,** whatever the entries say. One further down, as in a dependency installed from git, belongs to what setup made and is saved.
- **The project's own files.** The caller passes the path of every tracked file and link and of every `copy` file, and none of them is saved. `copy` files often hold secrets, and are in the copy anyway. The paths that an entry selects and that are left out in this way are listed, because the cache is only complete together with them.
- **A folder that belongs to the project and from which nothing was copied.** It belongs to the project when one of the project's files has its place beneath it, at any depth. Whatever else is in it was excluded or is a special file. A folder that setup made is saved even when it is empty.

## When there must be no cache

A cache that lacks something would later skip a setup that is needed. So nothing may be kept, and the user is told why, in two cases:

- **An including entry matches nothing that can be saved.** That is so when nothing matches, and when all that matches is the project's own or a named pipe, a socket or a device. The entry may be misspelt. Where setup makes a folder on some machines only, the entry for it means that setup runs every time on the others. That costs time and never a wrong result. An entry whose matches are all excluded is not at fault, as in `files`. One that could only match inside a folder that is excluded whole counts as matching nothing, because womm does not look there.
- **No file or link is copied at all,** as with `['a', '!a']`, or when no file or link that can be saved is in the folders that are selected.

The reason names the entry, and for something that cannot be saved also one path.

An empty list means that the project wants no cache. The caller does not copy anything then.

## Links and special files

- **A symbolic link is copied as a link, with the same text, and never followed.** That holds for a link that leads out of the copy and for a selected folder that is itself a link. `node_modules` selects a link of that name, and `node_modules/` does not. What a link leads to is not in the cache unless an entry selects it too.
- **Named pipes, sockets and devices are skipped,** and listed for the caller to show. They are not an error, because a tool may leave its socket in a cache folder, and it means nothing without its process. None of them is opened. If one takes the place of a file while womm copies, womm does not wait for it.
- **Hard links become separate files.** pnpm links files from a store outside the copy, and a program that writes to one of them changes it under every name. A cache must not change in that way. The cost is disk space for each file.

## Writing

- **Nothing that is there is replaced.** A file is made exclusively, so a file or a link that has its name already is an error. A folder that is there is filled, and gets neither the mode nor the time of the one in the cache. Its time becomes that of the last thing written in it. In a clean copy such a folder belongs to the snapshot, and git gives folders no times either.
- **No path goes through a link.** Each folder is opened from the one above it and compared with what womm had looked at, on the side that is read and on the side that is written. A program that swaps a folder for a link at that moment causes an error and no write elsewhere. Modes and times are set through what womm has open and not by name, since a name can lead to a hard link to another file by then. For the time of a file, that is `/proc/self/fd` on Linux and `/.vol/<device>/<inode number>` on macOS. Where that path does not lead there, as on Linux without `/proc` or on a disk without `/.vol` on macOS, every save and restore fails with an error that names it, and there is never a cache. Before that, the name must still lead to what was written. On macOS, `/.vol` finds no file that has lost its last name.
- **Until it is complete, a folder has mode 0700 and a file 0600.** The final mode is set last, because it may be read-only.
- **What changes while it is copied is an error,** because processes can outlive setup, such as a build daemon that writes in `node_modules/.cache`. The copy could hold half of an old file and half of a new one, or lack what was added late, and every later run would use it. So womm compares the size and time of each file before and after it is copied, and the time of each folder before and after everything in it.
  - **Not noticed:** a change within one step of the file system's clock, a file that is rewritten with the same length and gets its old time back, a file that is rewritten in place after it was copied, a mode that changes, and a file that is added to, removed from or replaced in a folder that is finished, while womm copies the rest of the folder above it. Walking everything a second time is not worth its cost.
  - **What follows:** a cache holds what each folder held at some moment, and not all of them at the same one. Nothing verifies a cache later. So saving relies on the rule below that nothing else writes in the clean copy at that time.
- **A context** is checked before each entry, so a very large file is finished before womm stops. After an error or a stop, what was copied stays, and the caller deals with it.
- **At most 1,000 folders inside each other** are copied, because each level needs two open files. Beyond that there is an error.
- **An error names the path and the side:** reading or writing. The clean copy and the cache are different places, so the advice differs. A long path is shortened in it, because a deep tree can have paths of 200 kB. A caller must shorten the other paths that it prints. With such paths a copy also needs some hundred megabytes of memory, which was not changed.

## What is preserved

- **Kept:** content, the permission bits, the modification times of files and folders, the text of links, empty folders, and names with any bytes that the file system allows.
- **Not kept:** the owner, the setuid, setgid and sticky bits, extended attributes, access control lists, times of access, and the modification time of a link, which Go's standard library cannot set. A sparse file may take its full size on the disk.

## Copying the content

One function, `copyContent`, copies what a file holds. Cloning (`FICLONE` on Linux, `clonefile` on macOS) is a later pull request that changes only this place, and decides then between `golang.org/x/sys` and raw system calls. `clonefile` makes the new file itself, so it needs the folder and the name and not an open file.

- **What a full copy costs:** 50,000 files in 5,000 folders with 3,000 links, 279 MB in all, took 1.4 to 1.9 seconds and 11 MB of memory on Linux with ext4. `cp -a` took 1.4 seconds. While the machine was very busy, an earlier version took 3 to 7 seconds. Memory grows with the largest folder and with the lists of paths, not with the number of files copied.
- **Not verified:** Go's `io.Copy` uses `copy_file_range` on Linux, and the kernel may share the blocks on file systems that can, such as Btrfs and XFS. Linux may then need no more work. Only ext4 was tried, which cannot.

## What only macOS shows

The `test (macos-26-intel)` job is the only evidence that modes, times and links are kept on APFS, that a swapped file or folder is noticed there, that `/.vol` leads to an open file so that its time can be set, and that 1,000 levels fit within the limit of open files. The test of those levels fails in CI where the limit is too low, and is skipped elsewhere. Names that are not UTF-8 are tested on Linux only, because APFS refuses them.

Permission bits do not stop root, so the tests of folders that may not be read run only as an ordinary user, as in both CI jobs.

## What a restore owes

A restored copy must hold nothing that a fresh copy after `setup.run` could not hold. While a cache is saved, womm knows which paths belong to the snapshot, so the rule is settled then:

- **A folder with one of the project's files beneath it belongs to the snapshot.** Those that were copied are listed, whether an entry selects them or they are only on the way. Each must be in the copy already, as a real folder. Otherwise there is no cache, and the reason names the folder. A restore never makes one. Without this, `packages/a` would come back after that package was removed, and a check that lists folders could pass because of it.
- **Every other folder was made by setup,** and a restore may make it. That includes a folder that is only on the way, such as `dist` for the entry `dist/*.js`.
- **The project's files that an entry selects and that were left out** must all be among the project's files again. Otherwise the cache lacks them.
- **Setup may have put a folder where the project has a file or a link.** The cache then holds that folder. In a fresh copy the restore finds the file or link in its place, and there is no cache.
- **Anything else that is in the way** also means that there is no cache.

All of this must be looked at before anything is written.

## For the pull requests that follow

- **The errors here are only causes.** The caller adds what they mean for the run and what to do. An error while a cache is saved means that none is saved.
- **Nothing else may write in the clean copy while a cache is saved.** The engine calls it when setup has ended and its processes are stopped, and before any check starts. A process that left setup's group can still break this, and only what is noticed above protects against it.
- **The copy must be the only one that writes to its target,** and the target of a save must be new and empty.
- **Something mounted in the clean copy** is not looked for here, and would be copied like any folder. Saving has to look for it first and save nothing, as removing a clean copy does.
- **Names on a disk that ignores capitals:** when a snapshot has `Vendor/a` and `vendor/b`, the disk shows one folder, for example `Vendor` with both files. `internal/cleancopy` refuses two files that become one, but not two folders. womm then finds `Vendor/b`, which is not among the paths of the snapshot, and would save a tracked file. A restore finds it in the way, so nothing is overwritten, but the cache is never used. Before a save, the caller should therefore pass each path as the disk spells it, or save nothing when a tracked file is found under another spelling. This was not tried.
