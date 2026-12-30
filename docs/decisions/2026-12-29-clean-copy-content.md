# The content of the clean copy

29 December 2026

This note adds to the one on [making the clean copy](2026-12-28-clean-copy.md) and changes no decision in the [build plan](../plan.md). git was tried with 2.38.0, 2.43.0 and 2.56.1 on Linux.

git does not compare an object with its name when it checks it out. An object that was damaged or changed on purpose, but can still be unpacked, was written into the copy and reported as success. A filter can also change files other than its own. Checks would then run on something that is not the commit.

## What the copy may be used for

What stays as it is, because womm cannot undo what git did to these files:

- **A file with a filter that has a command,** such as git-crypt.
- **A file with a `working-tree-encoding` other than UTF-8,** whether git knows it or not.
- **A file with `eol=crlf`, or with `text` and `core.eol=crlf`, that was committed with both CRLF and LF, or that git takes for binary.** Which of the CRLF on the disk were in the commit cannot be seen there. A rule that lets git look at the file first, as `core.autocrlf` and `text=auto` do, has no such case.
- **A file with `ident` that was committed with an `$Id: ...$` written out,** or in which `$Id$` follows directly on `$` or `$I`. What git replaced cannot be seen on the disk either.

For these four, `Create` compares the object that git stores with its name, as for every file, but it takes what it finds on the disk right after the checkout for what git wrote. So if a filter for another file, another program or a fault changes one of them in the moment between, womm tests the changed file and says nothing. **A check that changes one of them is noticed like any other,** because `Verify` compares every file with what `Create` found. Reading the stored files as well, with one `git cat-file --batch` for just those, would close the last two. It is possible later, and left out for now because only a file that nobody has normalised is in this state, and for nearly all of them `git add --renormalize .` ends it.

**Apart from that, and from the open point below, the copy is the commit as git writes it,** so a run may record and mark a pass for it. What can happen to the copy during the run, and what `Verify` does not see of that, is in "After each check".

## What is compared

- **Every file and link of the commit is read from the disk,** once, and named as git would name it: the hash of its type, its size and its bytes, or the target of a link. The same name as in the commit means that it is right. The kind and the bit for a program are compared again at that moment.
- **The list of files has to be the same in the copy as in womm's store.** `Create` takes the list from the store, which reads its own objects first, and the checkout goes by the copy, which reads the project's first. With a wrong folder object in the store, a file was once left out of the comparison. Now each path, mode and name has to agree. If they do not, the error is `ErrDamaged` with the first paths. If the wrong object is in the project instead, the checkout goes by it, and the next point finds it, also when the store holds the right one. A wrong object in the store that only changes a mode or adds a path is refused earlier, with `ErrAltered` or `ErrIncomplete`, so the message then blames a filter.
- **git compares the object of the commit and of each of its folders, files and links with its name.** The bytes on the disk are no proof of the object. By some filters and by rules for line endings and `ident`, git can write the right bytes from a wrong object that was made by hand. By others an object can go on after its end: git writes only what comes before, `git fsck` finds nothing, and `git show` in a check prints the rest. Which rules hide what differs from one to the next, so womm makes no exception for any rule. What is not compared is the commit of a submodule, which is in another repository, and what the next two points name.
- **Open point for the maintainer: a wrong copy of an object beside a right one.** git compares the copy that it happens to read. If the project holds an object twice, once wrong in a pack made by hand, git can compare the right copy and write the wrong one. It takes a pack index written by hand, since git names what it packs from the content.
  - **What womm does not notice:** for the four kinds of file above, a wrong file on the disk, neither in `Create` nor in `Verify`. This was seen on all three versions with a filter and with `working-tree-encoding=UTF-16LE`. For any file, `git show` in a check can print the wrong copy. A wrong file without a rule, or with `text=auto` or `text eol=crlf`, was refused each time.
  - **Why it stays for now:** whoever can write such a pack into the project's `.git/objects` can also set a filter in `.git/config`, and womm trusts what a filter writes. To close it, womm would have to read the whole repository with `git fsck --full`, or give each copy objects that womm packed anew, which is another design.
- **A file's object that the commit lists as a submodule,** with mode 160000, is not compared either. The disk gets an empty folder and `git archive` leaves it out. Only `git show HEAD:sub` in a check prints it.
- **`git rev-list --verify-objects` does the comparing,** with one start for all objects. If it fails, womm looks for the object by halves, since only git's words would name it. The error is `ErrDamaged` with the path, and git's own words follow. A wrong commit or top folder gives `snapshot.ErrUnreadable` or git's own error, because git refuses it earlier. If no object turns out to be wrong, the error is git's. A git that fails each time looks as if the commit itself were wrong, so the message then says that git may be what fails.
- **A wrong size in the header of an object is found in the same way.** All three versions of git check such a file out with the right bytes. But `git archive` packed bytes that are not in the file or cut its end off, `git show` called the file binary or without a last line break, and `git diff` showed the wrong old content. A size that is wrong inside a pack made by hand gives `ErrCheckout`, since git cannot unpack it.
- **Only this commit is compared.** A check that reads an older commit, as `git show HEAD~1:file` does, gets what the project stores for it.

## Files that git converts

- **womm undoes line endings and `ident` itself,** while it reads the file. It takes the CR before each LF away, and puts `$Id$` where git wrote the name of the object. If the result has the name from the commit, that proves the file.
- **The bytes have to be the ones that git writes, and no others.** womm also applies git's rules to the result: with `text=auto` or `core.autocrlf` git leaves a file alone that is binary or has any CR, and it never writes a second CR. So a file is refused with `ErrAltered` if one CR is missing or one too many is there, if an `$Id$` was not replaced or another one was, and also if the file is exactly as git stores it although git would convert it. Replacing the idents can make one content out of two: `$Id$Id$` comes from what git writes, and also from a file in which the second ident was written out and not the first. So womm puts them back in as git does, and compares each byte with the disk. A test compares all this with git for 52 contents under five rules, with about 20 changes to each.
- **git is not asked to undo encodings and filters.** `git hash-object` could, but it took 12 to 16 seconds for 5,000 files with 2.38.0 and 2.43.0, and 0.3 seconds with 2.56.1. It goes by the `.gitattributes` on the disk, which can have an encoding of its own. It did not give the stored bytes back for `UTF-16BE-BOM`. And it would run the developer's `clean` commands on files that are to be tested.
- **For these files the bytes on the disk are not compared.** The section above says what follows from that. To find those with mixed line endings or an old `$Id: ...$`, womm asks `git ls-files --eol` and `git grep`, and only when a file with such a rule is not as expected.
- **womm does not ask whether git knows an encoding.** With an unknown one git prints an error, leaves the bytes as they are stored and reports success, so such a file could be compared. An earlier version had git read a few bytes in each encoding and looked for that error. It decided by git's words, which no code may do, and it was wrong twice: git writes `UTF-16BE-BOM` but cannot read it back, so every such file was refused, and with a path of 1,209 bytes the error was cut off. The exit code of `git hash-object` tells it too, but what git knows comes from the system's `iconv`, and macOS has another one than Linux, which nobody tried. So these files have the same exemption as those with a known encoding.
- **What git does not convert is compared:** a file with the encoding UTF-8 and one whose filter has an empty command. `git check-attr` shows a file without a filter as `unspecified`, so womm takes these words for no filter, and refuses a file that names one of them as below.
- **womm's rule for line endings** is compared with what git does in 3,360 cases by another test. git takes a value of `text` that it does not know, such as `text=true`, as if there were none, and then goes by the older attribute `crlf`. So does womm.
- **A rule such as `text=set` is refused** with `ErrAttribute`, which names the files and says what to write. The word is another unknown value for git, but `git check-attr` prints it like a plain `text`. womm would take a wrong file for the right one. A pathspec such as `:(attr:text=set)` matches only the word, also when it comes from `info/attributes`, a nested file or a macro.
  - **Refused:** `=set` and `=unset` for `text` and `crlf`, `ident=set`, and `=set`, `=unset` and `=unspecified` for `filter` if the configuration has a filter of that name.
  - **Not refused, because both forms do the same:** `=unspecified` for `text` and `crlf`, as an unknown value counts as none. Any such word for `eol`, where only `lf` and `crlf` count. `ident=unset` and `ident=unspecified`, as only a plain `ident` counts. For `working-tree-encoding` git knows no encoding of such a name and leaves the bytes alone, which womm expects, and a checkout fails when the attribute has no value.
  - **womm asks only when it can matter,** when a file shows one of these words for `text`, `crlf` or `ident`, or there is a filter of such a name. It took about 0.1 s of processor time for 20,000 files.
- **The attributes are those that the checkout went by.** A relative `core.attributesFile` names a file of the commit, which was not on the disk when the checkout began. So womm asks git from outside the copy's files, or it would take a converted file for an altered one. The search for filters without a command does the same. A relative path that leads out of the project is refused with `ErrSetting`, because it would lead to another place from the copy.

## Git LFS pointers

`internal/unsupported` refuses a commit in which git stores a pointer. Such a text can also appear only on the disk: a filter prints one, `working-tree-encoding=IBM037` turns other bytes into one, or spaces make one longer than the 4,096 bytes that are looked at there. All three were made with a commit that `unsupported.Check` accepts.

- **`Create` looks at the first 1,024 bytes of every file on the disk,** which is what Git LFS reads, whatever its attributes are. It refuses a pointer with the same `unsupported.ContentError`. The mark that git writes before UTF-16 does not hide one, in either order of bytes. Which order `working-tree-encoding=UTF-16` gives is up to the system's `iconv`: glibc on Linux writes `FF FE`. A comment in git's source says that `iconv` typically writes `FE FF`, and git writes that itself where the system's writes no mark. `UTF-16LE-BOM` and `UTF-16BE-BOM` give one of them each on every system, so both were tried on Linux. What macOS writes for the plain name was not looked at, but the test there passes with either.
- **An altered file comes before a pointer.** If a filter changed other files too, the error is `ErrAltered`, because the pointer can be its work as well and then says nothing about the commit.
- **A longer file that only begins like a pointer is refused too,** such as a text about Git LFS whose first line is the address. That is the safe side, as for the shorter ones, and the message says so and what to change.
- **A stored pointer is refused, whatever Git LFS could fetch.** womm's checkout turns the filter `lfs` off with `-c filter.lfs.smudge= -c filter.lfs.process= -c filter.lfs.required=false`. So Git LFS does not start, a pointer stays on the disk where womm finds it, real content is written as it is stored, and there is no request to a server. Only `git read-tree -m -u` runs filters: of all git commands in a run with two checks, no other one started a logging filter, and `Verify` starts no git. The configuration of the copy keeps the filter, so git commands of a check have it.
  - **Before this,** Git LFS replaced each pointer that `unsupported.Check` does not see: one padded beyond 4,096 bytes, one behind `working-tree-encoding=IBM037`, or one behind a no-break space under UTF-16LE. It took the content from the project's `.git/lfs` or from a server, and the run passed.
  - **`GIT_LFS_SKIP_SMUDGE=1` alone was not enough.** Git LFS still ran, and wrote an empty file for a padded pointer of size 0. The variable is set as well, for a filter of another name that runs Git LFS. womm cannot know such a filter, but Git LFS writes `[lfs] repositoryformatversion = 0` into the copy's `.git/config` when it runs, and `Create` refuses the copy for that, also with only real content. That holds even if the filter's command removes the variable. Then Git LFS can still ask a server before the copy is refused.
  - **Git LFS can delete `/dev/null`.** For a pointer with the hash of empty content and a size other than 0, `git checkout` with Git LFS 3.8.1 did so without womm when root ran it, by `smudge` and by `process`. Another user gets only the error. womm's checkout can no longer cause it through the filter `lfs`, nor through one of another name that keeps the variable.
  - **Under another filter name, the change time of the project's Git LFS object still moves,** because Git LFS links it into the copy. Its content does not change.
  - **Not covered:** a filter named `lfs` that is not Git LFS. That name belongs to Git LFS, so womm's checkout does not run it either, and the checks get the stored bytes where the developer's own checkout gets the filter's output.
- **A check's own git command runs Git LFS,** as in the developer's checkout. The developer's `GIT_LFS_SKIP_SMUDGE` does not reach it.
  - **With real content under `filter=lfs`, `git status` shows the file as modified from the start,** as in the developer's own checkout, because Git LFS would store a pointer. A check that wants a clean tree fails.
  - **What it leaves:** after `git checkout -- <file>` the setting above and four hooks (`post-checkout`, `post-commit`, `post-merge` and `pre-push`) are in the copy, and later git commands of the checks run the hooks. Neither is a change for `Verify`. After `Create` there are none.
  - **A link to the project's object:** if a check makes Git LFS replace a pointer, such as one of another commit, Git LFS links the object from the project's `.git/lfs` into the copy. Writing to that file in the copy would change the project's object. A copy that `Create` accepts holds no such link.
- **Pointers that are not seen:** one behind spaces and a mark other than those of UTF-16, and one in `ISO-2022-KR`, behind the escape that this encoding begins with. Both take deliberate editing.

## Paths that are not in the commit

- **`Create` refuses them** with `ErrAltered` and the first ten paths. git leaves none behind, so a filter made them, or a process that outlived an earlier run in the same folder. A pipe at `src/.gitattributes` made `git commit` in a check wait for ever.
- **Hooks and other new files in the copy's `.git` are not looked at,** apart from links, special files and womm's own files there. A filter can leave some, and a git command in a check would run such a hook.
- **An empty folder is refused too.** git cannot store one and leaves none, and a tool can act on the mere existence of a folder.
- **womm looks last,** when no git command of its own is still to come. It follows no link, opens only folders, and looks at the context for each. Beyond the paths of the commit it gives up at 500,000 entries.
- **A commit with a path inside 1,024 folders or more is refused** before womm makes anything, because womm could not remove such a copy again. A submodule counts as one folder more, because womm makes one for it.
- **A disk can list a name in another way** than the commit writes it. So a path with another name is accepted if it is the same file or folder as one of the commit, unless that file has a second name.

## After each check

- **`Verify` compares every file and link with what `Create` kept:** its kind, the bit for a program, and its content. For a submodule only a folder has to be there. It reads every file each time, since a check can put a time back. It starts no git command.
- **HEAD has to name the commit still, with no branch.** The index and the rest of `.git` are not looked at. So `git add` in a check is no change, and `git commit` or `git switch` is one.
- **What it does not see:** any path that the commit does not have. Checks make build output, setup makes `node_modules`, and the `copy` files are not tracked. A file that a check adds beside the tracked ones can therefore change the result of another check, and nothing notices. Neither does it see a change that is undone before womm looks, or any permission but the one to run a file.
- **The answer** is a line for each path, such as `"src/a.go" has other content`, in the order of the paths. After ten lines the last one says how many more there are. A folder that is gone or is now a link has one line, and what it held has none. The folders are looked at after the files, because womm would read files through a link that leads to another place in the copy.
- **`Changes` gives the same answer as data,** and `Verify` makes its lines from that. Added on 30 December 2026.
  - An entry has the path, a fixed word for the kind, and sometimes a detail. The path is whole and has the bytes of the commit, which need not be UTF-8. Only the lines quote it, and shorten one of more than 200 bytes.
  - Every entry is there, however many there are, in the order of the bytes of the paths. Only the lines stop after ten. `Lines` makes them from any entries, so whoever shows both needs one comparison.
  - The kinds are `missing`, `other_content`, `executable`, `not_executable`, `other_kind`, `other_target`, `changing`, `unreadable`, `other_commit` and `removed_or_replaced`. These are the words that `--json` has already. There is one kind for a path, the first that fits: a file that became a program and also has other content is `executable`.
  - The detail is what is there now for `other_kind`, and the system's reason for `unreadable`. It is for people to read, and can differ between systems.
  - The copy itself is an entry with an empty path, alone in its list. Its kind is `removed_or_replaced`, or `unreadable` if it may not be opened. `Identity` says which it was, gone or replaced.
- **A copy that is gone or replaced is a change too,** with one line for the copy itself. So is one whose top folder may no longer be opened. womm has found something out then, so the checks have failed. Whoever deletes womm's cache during a run sees failed checks for the same reason.
- **womm knows the folder by its number on the disk,** and holds the folder open from the checkout until `Remove` succeeds. A disk can give the number of a deleted folder to the next one, and here it did so nearly every time, but not while the old one is open. So a new folder is always named as one that replaced the copy, even with the same files and HEAD. This takes one open file for the length of a run.
- **A failure of the system is an error.** Anything else that keeps womm from reading a path is a change.
- **What the caller owes:** to cancel the context before it closes the channel that stops commands at once, since `Verify` hears only the context. To show the lines. And to record no pass after an error.

## Errors

- **Four failures are the system's and say nothing about the copy:** too many open files in womm (`EMFILE`) or on the machine (`ENFILE`), no memory (`ENOMEM`), and a disk that cannot be read (`EIO`). womm names them and asks to try again.
- **Any other failure to read a path is `ErrAltered`,** with the cause: it is gone, may not be read, was replaced, or changed its size while womm read it.
- **When git crashed or was killed by another program,** the error is `ErrCrashed`, whichever git command it was. There is one exception: when git is killed while womm looks for the reason of another failure, the error can be `snapshot.ErrUnreadable`. `ErrCrashed` says to try again, to look at the memory, and that a newer git may be needed. git does crash on some content: all three versions read past the end of their memory for `$Id:$` with `text=auto` and `ident`. A test kills git at each of its starts in turn, and each time `Create` fails and leaves nothing behind.
- **When git was stopped,** the error stays `git.ErrStopped` or `git.ErrStillRunning`.
- **What is kept for `Verify`:** `Create` keeps the kind, the program bit and the hash of the bytes on the disk for each file and link, in memory. For a converted file that is the hash of the converted bytes. `git status` would not do as a measure, since it can call a file modified straight after a checkout. For HEAD it keeps the hash that follows from the commit.

## Cost

Four files are read at a time, and more did not make it faster. womm looks at the context before each file and after each 128 KiB. With a file of 300 MB it stopped within 0.2 milliseconds, and its memory stayed at 11 MiB. A git command is stopped as `internal/git` does it, and git itself takes as much memory as the largest file that it converts.

womm asks for the attributes of 50,000 files at a time, because the answer has each path six times. For 500,000 files that took up to 0.3 GB where all at once took 0.75 GB, and 90 MB of it is kept until `Create` returns.

| `Create`, best of four, 4 processors | Before | With the comparison |
|---|---|---|
| 50,000 files, 350 MB | 3.6 s | 3.8 s |
| The same with `core.autocrlf=true` | 4.5 s | 9.1 s |
| One file of 300 MB | 0.25 s | 0.5 s |
| The same with `eol=crlf` | 0.6 s | 1.9 s |

The table is from before womm undid line endings, when git read every object once more with `core.autocrlf=true`. Both were then measured again, one after the other on a quiet machine:

| `Create` | git reads the objects again | womm undoes line endings |
|---|---|---|
| 50,000 files, 350 MB | 4.9 to 5.0 s | 4.9 to 5.1 s |
| The same with `core.autocrlf=true` | 9.8 to 10.1 s | 6.4 to 6.8 s |
| One file of 300 MB with `eol=crlf` | 1.9 s | 2.2 s |

A large file takes a little longer, because womm works on one file with one processor, and names both the bytes on the disk and those without CR. There is no number for a cold cache: the files were written a moment before, so the system still holds them.

Both tables are from before git compared the object of every file. That was measured on its own, three times each while other programs used the machine a little:

| `Create` | Only the objects of some files | Every object | Processor time |
|---|---|---|---|
| 20,000 files, 140 MB, without a rule | 1.2 to 1.5 s | 1.8 to 2.0 s | 1.4 to 1.5 s, then 1.9 to 2.0 s |
| `* text=auto` | 1.0 to 1.1 s | 1.9 to 2.1 s | 1.3 to 1.6 s, then 1.9 to 2.0 s |
| `* text=auto eol=crlf` | 2.0 to 2.5 s | 3.0 to 3.2 s | 2.9 s, then 3.4 to 3.6 s |
| `*.go text` and `*.png -text` | 1.4 to 1.6 s | 1.9 to 2.1 s | 1.5 to 1.6 s, then 2.0 to 2.2 s |
| `* text` | 1.3 to 1.6 s | 2.3 to 2.6 s | 1.6 to 1.7 s, then 2.4 s |
| `* text eol=crlf`, compared before too | 2.8 to 3.2 s | 2.8 to 3.1 s | 3.4 to 3.5 s, then 3.3 to 3.4 s |
| One file of 300 MB | 0.6 s | 1.6 to 2.4 s | 0.5 to 0.6 s, then 1.5 to 1.6 s |
| The same with `eol=crlf`, compared before too | 3.7 to 4.7 s | 3.5 to 5.2 s | 3.3 to 3.5 s, then 3.2 to 3.7 s |

`Verify` and the look for other paths were measured while other programs kept the machine busy:

| | Time | Processor time |
|---|---|---|
| `Verify`, 50,000 files, 350 MB | 0.7 to 1.0 s | 1.1 s |
| `Verify`, one file of 300 MB | 0.35 to 0.4 s | 0.25 s |
| The look for other paths, 50,000 files | 0.4 s | not measured |

`Verify` runs after every check. With ten times as many files it would take ten times as long, so 7 to 10 seconds, and longer if the system no longer holds the files. womm itself took up to 67 MiB for 50,000 files, most of it for the list of paths, and 8 MiB for the large file. At most four files are open at a time, besides folders. It stopped within 2 milliseconds.
