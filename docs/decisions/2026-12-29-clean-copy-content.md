# The content of the clean copy

29 December 2026

This note adds to the one on [making the clean copy](2026-12-28-clean-copy.md) and changes no decision in the [build plan](../plan.md). git was tried with 2.38.0, 2.43.0 and 2.56.1 on Linux.

git does not compare an object with its name when it checks it out. An object that was damaged or changed on purpose, but can still be unpacked, was written into the copy and reported as success. A filter can also change files other than its own. Checks would then run on something that is not the commit.

**The engine must not use the copy yet.** The pull request that adds `Verify` closes what is open until then: a path that is not in the commit, such as a named pipe on which a check's git waits, a Git LFS pointer that only the checkout makes visible, and whatever changes after `Create` has returned.

## What is compared

- **Every file and link of the commit is read from the disk,** once, and named as git would name it: the hash of its type, its size and its bytes, or the target of a link. The same name as in the commit means that it is right. The kind and the bit for a program are compared again at that moment.
- **The list of files has to be the same in the copy as in womm's store.** `Create` takes the list from the store, which reads its own objects first, and the checkout goes by the copy, which reads the project's first. With a wrong folder object in the store, a file was once left out of the comparison. Now each path, mode and name has to agree. If they do not, the error is `ErrDamaged` with the first paths. If the wrong object is in the project instead, the checkout goes by it, and the next point finds it, also when the store holds the right one. A wrong object in the store that only changes a mode or adds a path is refused earlier, with `ErrAltered` or `ErrIncomplete`, so the message then blames a filter.
- **The commit and all its folders** have to be stored under the right names. `git rev-list --verify-objects` compares each object that it is given. If it fails, womm looks for the object by halves, since only git's words would name it. A wrong folder gives `ErrDamaged`, and git's own words follow. A wrong commit or top folder gives `snapshot.ErrUnreadable` or git's own error, because git refuses it earlier. If no object turns out to be wrong, the error is git's.
- **The size in the header of each file's object has to be right.** All three versions of git check such a file out with the right bytes. But when the size was wrong, `git archive` packed bytes that are not in the file or cut its end off, `git show` called the file binary or without a last line break, and `git diff` showed the wrong old content. A check that builds from such an archive would test something else than the commit. So `Create` refuses it with `ErrDamaged`. `git ls-tree -l` gives the size from the header, and costs nearly nothing. A size that is wrong inside a pack made by hand gives `ErrCheckout`, since git cannot unpack it.

## Files that git converts

- **A file with another name is accepted only if git converts it on checkout:** it has a filter with a command, an encoding other than UTF-8, `ident`, or line endings that become CRLF. A link is never converted.
- **For these files only the stored object is compared with its name, and not the bytes on the disk.** One setting is enough to take every file to which it applies out of the comparison on the disk: `core.autocrlf=true`, `* eol=crlf`, `* text=auto` with `core.eol=crlf`, `* ident`, an encoding, or `* filter=x` with a command. Another filter can then change such a file without notice.
- **What is still owed:** if line endings are the only conversion, the pull request that adds `Verify` takes the CR before each LF away and names the content again. The right name then proves both the file and the object, and git need not read the object again. It also finds out which encodings git knows. Until then a file with an encoding that git does not know counts as converted, although git leaves it as it is stored, and binary files, empty files and files that already have CRLF also count as converted where a rule for line endings applies to them.
- **What git does not convert is compared:** a file with the encoding UTF-8 and one whose filter has an empty command. `git check-attr` shows a file without a filter as `unspecified`, so a filter that is really named `unspecified`, `unset` or `set` does not count.
- **womm's rule for line endings** is compared with what git does in 864 cases by a test.
- **The attributes are those that the checkout went by.** A relative `core.attributesFile` names a file of the commit, which was not on the disk when the checkout began. So womm asks git from outside the copy's files, or it would take a converted file for an altered one. The search for filters without a command does the same. A relative path that leads out of the project is refused with `ErrSetting`, because it would lead to another place from the copy.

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
