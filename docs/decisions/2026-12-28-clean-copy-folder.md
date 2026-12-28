# The folder of the clean copy

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/cleancopy`, which so far makes the folder of the clean copy, recognises it in a later run and removes it. The folder is empty: checking the snapshot out into it, the project's checkout settings, and the record of what the checkout wrote follow in that order. The engine must not use the package before all three are there.

Everything was tried on Linux. The tests also run on macOS in CI, and what only that job shows is said below.

## The path

`Path` has its symbolic links resolved, and `WOMM_ROOT` should be this path. Programs that ask for their current folder get the resolved form, so a check that compares the two sees one path. Only the folder that holds all copies can still be a link, since `internal/storage` resolves those above it. If the user points that link into the project, the copy is made inside the project, and womm does not notice.

## How womm recognises its copy

Removing a folder that womm did not make would be the worst thing this package could do, so it removes only what it can recognise.

- **A marker beside the copy,** `copies/<folder id>.marker`, holds the inode number of the copy's folder. It is not inside, because a check may delete anything there, `.git` included. The device number is left out, because it can change when the machine restarts, and the leftover of a power loss must still be recognised.
- **Order:** the folder is made as `copies/<folder id>.new`, the marker is written and synced to the disk, and only then does the folder get its own name. Removal deletes the content, then the folder, then the marker. So at every moment a copy of womm's has its marker. The rest of the work happens under the final name, so that no program sees another path.
- **Under the `.new` name** womm removes only an empty folder, which is all it ever leaves there.

| What is found | What womm does |
|---|---|
| A folder whose inode number is in the marker, whole or not | Removes it |
| A folder without a marker, or with a marker that is empty or holds another number | `ErrOccupied`. Nothing is changed |
| A file or a link in place of the copy | `ErrOccupied`. Nothing is changed |
| A marker and no copy | Removes the marker |
| An empty `.new` folder | Removes it |
| Anything else under the `.new` name | `ErrOccupied`. Nothing is changed |

`ErrOccupied` names the path to look at and remove by hand, and the next run then works. A kill cannot lead there: a test stops the work after each step, and the next run recovers from all of them. Three things can:

- a check that replaces the whole copy, for example with a link
- a file system whose inode numbers do not survive a restart
- a power loss on a file system that keeps the copy's new name and loses the marker, although the marker was synced first

One mistake remains possible. If womm is killed between removing the copy and removing the marker, and someone then makes a folder by hand at that path, which happens to get the same inode number, womm takes it for its own.

## Removing

- **Links are deleted, never followed.** Each folder is opened from the one above it, and compared with what womm had looked at. A program that is still running and puts a link in the way is therefore noticed.
- **Permissions are changed on folders only,** where the owner lacks one, as in Go's module cache or a folder with mode 0000. A file can be a hard link to one of the project's, whose mode would change with it. Deleting such a link leaves the project's file as it is, but for its link count.
- **Something mounted in the copy** would lose its content, so womm stops with `ErrMounted`, which names the place and says to unmount it. There are two checks:
  - On Linux, `/proc/self/mountinfo` is read before anything is deleted. It also shows a folder of the same file system that is mounted a second time.
  - Everywhere, a folder on another device than the copy is not entered. By then, other parts of the copy may be gone, which does no harm.
- **What the mount checks do not see:** on Linux, something from the same file system that is mounted after the list was read. On macOS, anything mounted that has the copy's own device number. Its content would be deleted. Nothing was mounted to try any of this: the tests use a list in the kernel's format and made-up device numbers.
- **What cannot be removed** gives an error that names the path. Files that a container made as another user are the likely case, and the error mentions `sudo`. Each later run stops in the same way until that is done.
- **Open files:** womm holds one for each level of folders while it removes them.

## Commands that survive a hard kill

After a hard kill of womm its commands live on, each in its own session. One was left running in an old copy while the copy was removed and made again. Writing by a relative path failed, because its folder was gone. Writing by an absolute path succeeded, in the new copy. A check could then pass on a file that no check of this run made, so the engine must settle this before it uses a new copy. The options are:

1. **Record each command's process group and start time** on the disk, so that the next run can stop what is left. The start time guards against a number that has been used again, and reading it differs between Linux and macOS. The record must exist before the command does any work.
2. **A small supervisor for each command,** which holds a pipe from womm and stops the group when the pipe closes. There is nothing to clean up later and no number to mistake, but there is one more process for each command, and it can be killed too.
3. **A second lock that the commands inherit.** The next run cannot take it while one of them lives, and can only say so. A program meant to stay, such as a build daemon, would hold it for ever.

The first is recommended. None of them reaches a process that has left its group.

## For the pull requests that follow

- **The caller holds the working folder's lock** from before `Claim` until `Remove` has returned. Nothing here guards against two runs at once.
- **Exit codes:** every error from `Claim` maps to exit code 4. An error from `Remove` after the checks says nothing about them, so it is a warning.
- **`Remove` takes no context,** because it also has to run after Ctrl-C.
- **`womm clean`** must remove a copy through this package, together with its marker. Names in `copies/` with a dot in them are not folder ids.

## What only macOS shows

The `test (macos-26-intel)` job is the only evidence for these: that a folder with mode 0000 can be opened up and removed there, that device and inode numbers read as on Linux, and that removal works without a list of mounts. The Linux job also runs as an ordinary user, whom permission bits do stop.
