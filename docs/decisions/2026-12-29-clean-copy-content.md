# The content of the clean copy

29 December 2026

This note adds to the one on [making the clean copy](2026-12-28-clean-copy.md) and changes no decision in the [build plan](../plan.md). git was tried with 2.38.0, 2.43.0 and 2.56.1 on Linux.

git does not compare an object with its name when it checks it out. An object that was damaged or changed on purpose, but can still be unpacked, was written into the copy and reported as success. A filter can also change files other than its own. Checks would then run on something that is not the commit.

**The engine must not use the copy yet.** The pull request that adds `Verify` closes what is open until then: a path that is not in the commit, such as a named pipe on which a check's git waits, a Git LFS pointer that only the checkout makes visible, and whatever changes after `Create` has returned.

## What is compared

- **Every file and link of the commit is read from the disk,** once, and named as git would name it: the hash of its type, its size and its bytes, or the target of a link. The same name as in the commit means that it is right. The kind and the bit for a program are compared again at that moment.
- **A file with another name is accepted only if git converts it on checkout:** it has a filter with a command, an encoding, `ident`, or line endings that become CRLF. git is asked for the attributes, and a test compares womm's rule for line endings with what git does in 864 cases. A link is never converted.
- **What git stores for such a file has to have the right name,** so a wrong object is found there too. **The converted bytes themselves are not checked.** Nothing but the filter says what they should be, so a file that git converts can still be changed by another filter without notice.
- **The commit and all its folders** have to be stored under the right names. `git rev-list --verify-objects` compares each object that it is given. If it fails, womm looks for the object by halves, since only git's words would name it. The error is `ErrDamaged`, and git's own words follow. If no object turns out to be wrong, the error is git's.
- **A wrong size in an object's header is accepted** if git does not convert the file. With `blob 3`, or `blob 99999999999`, in front of the word `two` and a line break, all three versions write exactly that, and it has the right name. So the check gets the right file, and `git show` prints it correctly. `git diff` in the copy trusts the size, and showed the old side of a changed file wrongly. If git converts the file, `Create` refuses it with `ErrDamaged`.
- **The attributes are those that the checkout went by.** A relative `core.attributesFile` names a file of the commit, which was not on the disk when the checkout began. So womm asks git from outside the copy's files, or it would take a converted file for an altered one. The search for filters without a command does the same.

## Errors

- **Four failures are the system's and say nothing about the copy:** too many open files in womm (`EMFILE`) or on the machine (`ENFILE`), no memory (`ENOMEM`), and a disk that cannot be read (`EIO`). womm names them and asks to try again.
- **Any other failure to read a path is `ErrAltered`,** with the cause: it is gone, may not be read, was replaced, or changed its size while womm read it.
- **When git was stopped,** the error stays `git.ErrStopped` or `git.ErrStillRunning`.
- **What is kept for `Verify`:** `Create` keeps the kind, the program bit and the hash of the bytes on the disk for each file and link, in memory. For a converted file that is the hash of the converted bytes. `git status` would not do as a measure, since it can call a file modified straight after a checkout. HEAD and the folders are not kept, as they follow from the commit.

## Cost

Four files are read at a time, and more did not make it faster. womm looks at the context before each file and after each 128 KiB. With a file of 300 MB it stopped within 0.2 milliseconds, and its memory stayed at 11 MiB. A git command is stopped as `internal/git` does it, and git itself takes as much memory as the largest file that it converts.

| `Create`, best of four, 4 processors | Before | With the comparison |
|---|---|---|
| 50,000 files, 350 MB | 3.6 s | 3.8 s |
| The same with `core.autocrlf=true` | 4.5 s | 9.1 s |
| One file of 300 MB | 0.25 s | 0.5 s |
| The same with `eol=crlf` | 0.6 s | 1.9 s |

With `core.autocrlf=true` git reads every object once more. The project of this test was packed by `git fast-import`, which is slow to read. After `git repack -adf` that step took 1.4 seconds instead of 4.7. There is no number for a cold cache: the files were written a moment before, so the system still holds them.
