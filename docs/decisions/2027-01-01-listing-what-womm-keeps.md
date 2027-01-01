# Listing what womm keeps

1 January 2027

These choices add to sections 5 and 7 of the [build plan](../plan.md) and to the note on [how womm lays out its own files](2026-12-28-storage-layout.md). None of them changes a decision in the plan. They describe `storage.List`, the first of three parts of `womm clean`. It removes nothing, and nothing calls it yet.

The second part removes what belongs to a working folder, and brings the command. The third removes what belongs to a project.

## What is listed

`List` looks at everything in womm's folder, whatever project it belongs to, and works outside a repository too. Each thing belongs to an owner, and is of one kind:

| Owner | Kind | Where |
|---|---|---|
| A working folder | Clean copy | `copies/<folder id>` |
| | Setup caches | `v1/folders/<folder id>/setup` |
| | Logs | `v1/folders/<folder id>/logs` |
| | Unfinished | `tmp/<folder id>.<digits>` |
| | Bookkeeping | `locks/<folder id>`, `runs/<folder id>` |
| A project | Snapshots | `v1/projects/<project id>/git` |
| | Results | `passes`, `last-seen` and `last-seen-files` beside it |
| | Unfinished | `git.new-*` beside it |
| Shared | Bookkeeping | `ports` |

- **One table in the code says this,** `places` in `internal/storage/list.go`. A test calls every method of `Storage` that returns a place, and fails for any other method that it does not know. Another lists what a whole run left. Both fail if something has no row there.
- **Bookkeeping** is in the list so that the sum is right. It must never be removed: see the note on [the folder lock](2026-12-28-folder-lock.md).
- **What womm does not know** is counted as unknown, with its path, and must never be removed either. It can be from a newer womm, or from a person or a program. Only the names down to those in the table are judged. Whatever is inside one of them belongs to it, such as the leftovers of a killed save in a setup cache.
- **A folder above those in the table that cannot be opened** is unknown too, because nothing says what is in it.
- **An owner has only its id,** such as `my-project-cu5zbxfi3qs6cfzr`. womm writes down nowhere which path an id was made from, so it cannot say where the folder is, or whether it still exists.

## What the sizes mean

- **They are what the files take on the disk,** in blocks, and not their lengths. Folders count as well. Some file systems, such as APFS, may say that a folder takes nothing.
- **A file with several names counts once** in the whole list, where it is found first.
- **The sum** also has the few folders between womm's own and those in the table.
- **womm may say "takes up to", and never "frees" or "freed".** A file can have another name outside womm's folder, as with packages that pnpm links. It can also share its blocks with another file, on Btrfs, XFS and APFS. Nothing that womm reads shows either of them reliably.

## When something goes wrong

- **What cannot be looked at does not hide the rest.** Its item has the first error, and so has the whole list. The size of that item and the sum are then too low, and have to be shown as "at least".
- **What has gone in the meantime is left out** without an error, because a run can go on while womm looks. The same holds for a folder that has become something else, such as a link or a named pipe. Opening a named pipe would wait until somebody writes to it, so womm opens every folder as `name/.`, which fails for anything but a folder. If womm's own folder is replaced in that moment, `List` returns an error.
- **`List` takes no lock,** and does not say what is in use. That would be out of date at once. Whoever removes something finds it out under the lock.
- **Links are never followed.** A link counts as a link, also in the place of `setup` or `logs`. What it leads to is not in the sizes.
- **Another disk that is mounted in womm's folder** is not entered, and is an error of its item. A folder of the same file system that is mounted a second time is not noticed, and is counted like any other. For a size this does no harm. Removing looks for mounts itself.
- **womm's folder is refused** for the same reasons as when a run opens it: a link, another owner, or open to others. If it is not there, the list is empty, and womm does not make it. A run also refuses a folder that is inside its own project. `List` knows of no project, so it does not.

## What it costs

50,000 files in 5,000 folders took 0.14 to 0.18 seconds on Linux with ext4, with the disk's content in memory. 3,000 working folders and as many projects took 0.3 seconds. Neither was tried with a disk that has to be read first, or on macOS.

## For the pull requests that follow

- **Removing goes through the packages that own the files,** and not by the paths here alone. For example, a clean copy has to be removed by `internal/cleancopy`.
- **From the id of a working folder** womm gets to the lock of the same name. It takes that first, and then asks `internal/survivors`.
- **A list is old at once.** What is there has to be looked at again under the lock.
