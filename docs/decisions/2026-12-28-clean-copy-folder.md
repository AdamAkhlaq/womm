# The folder of the clean copy

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/cleancopy`, and how it makes the folder of the clean copy and removes it with whatever checks left in it. What goes into the folder is in the note on [making the clean copy](2026-12-28-clean-copy.md).

Everything was tried on Linux. The tests also run on macOS in CI, and what only that job shows is said below.

## What womm treats as its own

`Claim` removes whatever is at `copies/<folder id>` in womm's storage, and makes an empty folder there. It does not ask who made it. A process that outlived its run may well have made the path again, and the next run has to clear that without help.

**Do not keep anything of your own in womm's cache folder.** Whatever is in the place of a copy is deleted without a question when the next run starts in that working folder.

- `internal/storage` makes sure that womm's folder is a real folder, belongs to the user, is closed to others and is outside the project. It also resolves the links above it.
- `copies` is the only folder between that one and the copy. `internal/cleancopy` stops with `ErrLinkedFolder` if it is a link or no folder. So `copies` alone cannot be linked to another disk. Linking the whole cache folder there still works, and on Linux so does `XDG_CACHE_HOME`.
- At the copy's own path, a folder is emptied and removed. Of a link, a file, a named pipe or anything else, only the name is deleted. None of them is opened.

There is no marker that says which folder womm made. An inode number does not identify one: ext4 gives the number of a removed folder to the next one at once. A marker would also have refused what a surviving process leaves.

A kill at any point leaves part of a copy, an empty folder or nothing. The next `Claim` clears all three, so the folder is made under its final name.

`WOMM_ROOT` should be `Path`, which has no link in it. Programs that ask for their current folder get that form, so a check that compares the two sees one path.

## Removing

- **Links are deleted, never followed.** Each folder is opened from the one above it, and compared with what womm had looked at. Nothing but a folder can be opened, so a named pipe put in the way cannot make womm wait.
- **Permissions change only when they have to,** when womm may not open a folder, or may not delete from one that holds something. A file's mode must not change, because the file can be a hard link to one of the project's.
  - On Linux, the mode is changed through a handle to the folder, after comparing it. In 20,000 removals, while another process kept swapping a closed folder with a hard link, the linked file's mode never changed. Changing it by name went wrong in 7,007 of 20,000.
  - macOS has no handle for a folder that may not be read. There, womm uses the path `/.vol/<device>/<inode number>`, which leads to that folder whatever has taken its name. One race remains: the folder would have to be deleted, and its number given to another file of the user's, between two steps of the removal. APFS counts its numbers upwards, so this should not happen, but it was not tried.
- **A context** is checked before each entry. What an interrupted removal leaves, the next `Claim` clears.
- **At most 1,024 folders inside each other** are removed, the copy included. Beyond that womm stops with `ErrTooDeep`. It holds one open file for each level, because going back up by `..` could lead out of the copy if a program moves a folder. Where the hard limit on open files is lower than that, a copy may fail below 1,024 levels, and the error says which limit to raise.
- **What cannot be removed** gives an error that names the path. Files that a container made as another user are the likely case. Each later run stops in the same way until they are gone.

## Something mounted in the copy

Removing the copy would delete what the mount holds, so womm stops with `ErrMounted`, which names the place.

- On Linux, `/proc/self/mountinfo` is read before anything is deleted. It also shows a folder of the same file system that is mounted a second time. If it cannot be read, womm removes nothing and returns `ErrUnknownMounts`.
- Everywhere, a folder on another device than the copy is not entered. By then, other parts of the copy may be gone, which does no harm. This is all that protects on macOS, which has no such list.

Nothing was mounted to try this: the tests use a list in the kernel's format and made-up device numbers.

## What removal can still harm

- **A folder that a program moves out of the copy** while womm is deleting it loses what it holds, at its new place, and may have its mode changed. `rm -rf` does the same. Going by path instead of by handle would be worse, because a path can be made to lead elsewhere. No check just before a deletion helps, because the move can follow it. This is accepted: what is lost came from the copy, and only a process that outlived its run can do it.
- **A mount that the checks do not see** loses its content: on Linux, one from the same file system that is made after the list was read. On macOS, one with the copy's own device number.

## Commands that survive a hard kill

After a hard kill of womm its commands live on, each in its own session. One was left running in an old copy while the copy was removed and made again. Writing by a relative path failed, because its folder was gone. Writing by an absolute path succeeded, in the new copy. A check could then pass on a file that no check of this run made, so the engine must settle this before it uses a new copy. The options are:

1. **Record each command's process group and start time** on the disk, so that the next run can stop what is left. The start time guards against a number that has been used again, and reading it differs between Linux and macOS. The record must exist before the command does any work.
2. **A small supervisor for each command,** which holds a pipe from womm and stops the group when the pipe closes. There is nothing to clean up later and no number to mistake, but there is one more process for each command, and it can be killed too.
3. **A second lock that the commands inherit.** The next run cannot take it while one of them lives, and can only say so. A program meant to stay, such as a build daemon, would hold it for ever.

The first is recommended. None of them reaches a process that has left its group.

womm's own git commands are among the survivors, and the answer must cover them too. One that was still checking out the old copy made a later `Create` fail, as the note on [making the clean copy](2026-12-28-clean-copy.md) says.

## For the pull requests that follow

- **The caller holds the working folder's lock** from before `Claim` until `Remove` has returned. Nothing here guards against two runs at once.
- **Exit codes:** every error from `Claim` maps to exit code 4, unless the context ended. An error from `Remove` after the checks says nothing about them, so it is a warning.
- **After Ctrl-C** the run's own context has ended, so `Remove` needs another, which a second signal ends.
- **`womm clean`** must remove a copy through this package.

## What only macOS shows

The `test (macos-26-intel)` job is the only evidence for these: that a folder with mode 0000 can be opened up through `/.vol` and removed there, that device and inode numbers read as on Linux, and that 1,024 levels fit within the limit of open files. The Linux job also runs as an ordinary user, whom permission bits do stop.
