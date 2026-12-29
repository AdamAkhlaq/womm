# The content of the clean copy

29 December 2026

This note adds to the one on [making the clean copy](2026-12-28-clean-copy.md) and changes no decision in the [build plan](../plan.md). git was tried with 2.38.0, 2.43.0 and 2.56.1 on Linux.

git does not compare an object with its name when it checks it out. An object that was damaged or changed on purpose, but can still be unpacked, was written into the copy and reported as success. A filter can also change files other than its own. Checks would then run on something that is not the commit.

## What the copy may be used for

Two gaps are left, and the next pull request closes them:

- A Git LFS pointer that only the checkout makes visible is not noticed. A check then gets a file that the developer does not see.
- `Create` does not compare a file that git converts with the commit on the disk, so a filter for another file can change it. The section on files that git converts says more.

**`womm --no-mark` may use the copy now,** because it records and posts nothing. It can still print a pass for files that are not quite the commit's. **Nothing may record or mark a pass before both gaps are closed.** The other notes point here.

## What is compared

- **Every file and link of the commit is read from the disk,** once, and named as git would name it: the hash of its type, its size and its bytes, or the target of a link. The same name as in the commit means that it is right. The kind and the bit for a program are compared again at that moment.
- **The list of files has to be the same in the copy as in womm's store.** `Create` takes the list from the store, which reads its own objects first, and the checkout goes by the copy, which reads the project's first. With a wrong folder object in the store, a file was once left out of the comparison. Now each path, mode and name has to agree. If they do not, the error is `ErrDamaged` with the first paths. If the wrong object is in the project instead, the checkout goes by it, and the next point finds it, also when the store holds the right one. A wrong object in the store that only changes a mode or adds a path is refused earlier, with `ErrAltered` or `ErrIncomplete`, so the message then blames a filter.
- **The commit and all its folders** have to be stored under the right names. `git rev-list --verify-objects` compares each object that it is given. If it fails, womm looks for the object by halves, since only git's words would name it. A wrong folder gives `ErrDamaged`, and git's own words follow. A wrong commit or top folder gives `snapshot.ErrUnreadable` or git's own error, because git refuses it earlier. If no object turns out to be wrong, the error is git's.
- **The size in the header of each file's object has to be right.** All three versions of git check such a file out with the right bytes. But when the size was wrong, `git archive` packed bytes that are not in the file or cut its end off, `git show` called the file binary or without a last line break, and `git diff` showed the wrong old content. A check that builds from such an archive would test something else than the commit. So `Create` refuses it with `ErrDamaged`. `git ls-tree -l` gives the size from the header, and costs nearly nothing. A size that is wrong inside a pack made by hand gives `ErrCheckout`, since git cannot unpack it.

## Files that git converts

- **A file with another name is accepted only if git converts it on checkout:** it has a filter with a command, an encoding other than UTF-8, `ident`, or line endings that become CRLF. A link is never converted.
- **For these files only the stored object is compared with its name, and not the bytes on the disk.** One setting is enough to take every file to which it applies out of the comparison on the disk: `core.autocrlf=true`, `* eol=crlf`, `* text=auto` with `core.eol=crlf`, `* ident`, an encoding, or `* filter=x` with a command. Another filter can then change such a file without notice.
- **What is still owed:** if line endings are the only conversion, the next pull request takes the CR before each LF away and names the content again. The right name then proves both the file and the object, and git need not read the object again. It also finds out which encodings git knows. Until then a file with an encoding that git does not know counts as converted, although git leaves it as it is stored, and binary files, empty files and files that already have CRLF also count as converted where a rule for line endings applies to them.
- **What git does not convert is compared:** a file with the encoding UTF-8 and one whose filter has an empty command. `git check-attr` shows a file without a filter as `unspecified`, so a filter that is really named `unspecified`, `unset` or `set` does not count.
- **womm's rule for line endings** is compared with what git does in 864 cases by a test.
- **The attributes are those that the checkout went by.** A relative `core.attributesFile` names a file of the commit, which was not on the disk when the checkout began. So womm asks git from outside the copy's files, or it would take a converted file for an altered one. The search for filters without a command does the same. A relative path that leads out of the project is refused with `ErrSetting`, because it would lead to another place from the copy.

## Paths that are not in the commit

- **`Create` refuses them** with `ErrAltered` and the first ten paths. git leaves none behind, so a filter made them, or a process that outlived an earlier run in the same folder. A pipe at `src/.gitattributes` made `git commit` in a check wait for ever.
- **An empty folder is refused too.** git cannot store one and leaves none, and a tool can act on the mere existence of a folder.
- **womm looks last,** when no git command of its own is still to come. It follows no link, opens only folders, and looks at the context for each. Beyond the paths of the commit it gives up at 500,000 entries.
- **A commit with a path inside 1,024 folders or more is refused** before womm makes anything, because womm could not remove such a copy again.
- **A disk can list a name in another way** than the commit writes it. So a path with another name is accepted if it is the same file or folder as one of the commit, unless that file has a second name.

## After each check

- **`Verify` compares every file and link with what `Create` kept:** its kind, the bit for a program, and its content. For a submodule only a folder has to be there. It reads every file each time, since a check can put a time back. It starts no git command.
- **HEAD has to name the commit still, with no branch.** The index and the rest of `.git` are not looked at. So `git add` in a check is no change, and `git commit` or `git switch` is one.
- **What it does not see:** any path that the commit does not have. Checks make build output, setup makes `node_modules`, and the `copy` files are not tracked. A file that a check adds beside the tracked ones can therefore change the result of another check, and nothing notices. Neither does it see a change that is undone before womm looks, or any permission but the one to run a file.
- **The answer** is a line for each path, such as `"src/a.go" has other content`, in the order of the paths. After ten lines the last one says how many more there are. A folder that is gone or is now a link has one line, and what it held has none. The folders are looked at after the files, because womm would read files through a link that leads to another place in the copy.
- **A copy that is gone or replaced is a change too,** with one line for the copy itself. So is one whose top folder may no longer be opened. womm has found something out then, so the checks have failed. Whoever deletes womm's cache during a run sees failed checks for the same reason.
- **womm knows the folder by its number on the disk,** and a disk can give the number of a deleted folder to the next one. Here it did so nearly every time. Then `Verify` compares the files, links and HEAD of the new folder as usual. If they are all the same, the answer is clean, and otherwise it is a change. A new clone of the project with the same commit checked out came back as clean 40 of 40 times. That is accepted: what else differs, such as `.git/config`, `.git/info/exclude`, what setup made and the `copy` files, a check can also change without replacing the folder. With another number the same folder is named as one that replaced the copy. So in this one case the answer still depends on the disk.
- **A failure of the system is an error.** Anything else that keeps womm from reading a path is a change.
- **What the caller owes:** to cancel the context before it closes the channel that stops commands at once, since `Verify` hears only the context. To show the lines. And to record no pass after an error.

## Errors

- **Four failures are the system's and say nothing about the copy:** too many open files in womm (`EMFILE`) or on the machine (`ENFILE`), no memory (`ENOMEM`), and a disk that cannot be read (`EIO`). womm names them and asks to try again.
- **Any other failure to read a path is `ErrAltered`,** with the cause: it is gone, may not be read, was replaced, or changed its size while womm read it.
- **When git was stopped,** the error stays `git.ErrStopped` or `git.ErrStillRunning`.
- **What is kept for `Verify`:** `Create` keeps the kind, the program bit and the hash of the bytes on the disk for each file and link, in memory. For a converted file that is the hash of the converted bytes. `git status` would not do as a measure, since it can call a file modified straight after a checkout. For HEAD it keeps the hash that follows from the commit.

## Cost

Four files are read at a time, and more did not make it faster. womm looks at the context before each file and after each 128 KiB. With a file of 300 MB it stopped within 0.2 milliseconds, and its memory stayed at 11 MiB. A git command is stopped as `internal/git` does it, and git itself takes as much memory as the largest file that it converts.

| `Create`, best of four, 4 processors | Before | With the comparison |
|---|---|---|
| 50,000 files, 350 MB | 3.6 s | 3.8 s |
| The same with `core.autocrlf=true` | 4.5 s | 9.1 s |
| One file of 300 MB | 0.25 s | 0.5 s |
| The same with `eol=crlf` | 0.6 s | 1.9 s |

With `core.autocrlf=true` git reads every object once more. The project of this test was packed by `git fast-import`, which is slow to read. After `git repack -adf` that step took 1.4 seconds instead of 4.7. There is no number for a cold cache: the files were written a moment before, so the system still holds them.

`Verify` and the look for other paths were measured while other programs kept the machine busy:

| | Time | Processor time |
|---|---|---|
| `Verify`, 50,000 files, 350 MB | 0.7 to 1.0 s | 1.1 s |
| `Verify`, one file of 300 MB | 0.35 to 0.4 s | 0.25 s |
| The look for other paths, 50,000 files | 0.4 s | not measured |

`Verify` runs after every check. With ten times as many files it would take ten times as long, so 7 to 10 seconds, and longer if the system no longer holds the files. womm itself took up to 67 MiB for 50,000 files, most of it for the list of paths, and 8 MiB for the large file. At most four files are open at a time, besides folders. It stopped within 2 milliseconds.
