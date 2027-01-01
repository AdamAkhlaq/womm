# Setup cache

28 December 2026

These choices add to sections 6 and 7 of the [build plan](../plan.md) and settle what the notes on [files patterns](2026-12-24-files-patterns.md) and [patterns in the config](2026-12-28-config-patterns.md) leave open for `setup.cache`. None of them changes a decision in the plan. They describe `internal/setupcache`, which saves and restores a cache and removes old ones. Saving, removing and restoring were added on 29 December 2026, from "How a cache lies on the disk" on.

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
- **A context** is checked before each entry, and after every 16 MiB of a large file. After an error or a stop, what was copied stays, and the caller deals with it.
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

The macOS jobs of CI are the only evidence that modes, times and links are kept on APFS, that a swapped file or folder is noticed there, that `/.vol` leads to an open file so that its time can be set, and that 1,000 levels fit within the limit of open files. The test of those levels copies only the last 20 and counts exactly two more open files for each. It fails in CI where the limit is too low for 1,000 such levels. Names that are not UTF-8 are tested on Linux only, because APFS refuses them.

Permission bits do not stop root, so the tests of folders that may not be read run only as an ordinary user, as in every CI job that has them.

## What a restore owes

A restored copy must hold nothing that a fresh copy after `setup.run` could not hold. While a cache is saved, womm knows which paths belong to the snapshot, so the rule is settled then:

- **A folder with one of the project's files beneath it belongs to the snapshot.** Those that were copied are listed, whether an entry selects them or they are only on the way. Each must be in the copy already, as a real folder. Otherwise there is no cache, and the reason names the folder. A restore never makes one. Without this, `packages/a` would come back after that package was removed, and a check that lists folders could pass because of it.
- **Every other folder was made by setup,** and a restore may make it. That includes a folder that is only on the way, such as `dist` for the entry `dist/*.js`.
- **The project's files that an entry selects and that were left out** must all be among the project's files again. Otherwise the cache lacks them. `Restore` is stricter, see "What a reader must verify" below.
- **Setup may have put a folder where the project has a file or a link.** The cache then holds that folder. In a fresh copy the restore finds the file or link in its place, and there is no cache.
- **Anything else that is in the way** also means that there is no cache.

All of this must be looked at before anything is written.

## What copying leaves to its callers

- **The errors of a copy are only causes.** Its caller adds what they mean for the run and what to do. An error while a cache is saved means that none is saved.
- **Nothing else may write in the clean copy while a cache is saved.** The engine calls it when setup has ended and its processes are stopped, and before any check starts. A process that left setup's group can still break this, and only what is noticed above protects against it.
- **The copy must be the only one that writes to its target,** and the target of a save must be new and empty.
- **Names on a disk that ignores capitals:** when a snapshot has `Vendor/a` and `vendor/b`, the disk shows one folder, for example `Vendor` with both files. `internal/cleancopy` refuses two files that become one, but not two folders. womm then finds `Vendor/b`, which is not among the paths of the snapshot. Entries tell capitals apart on every disk, so what follows depends on them. When they select `Vendor` only, `Save` takes `Vendor/b` for something that setup made and saves it. Every restore finds it in the way, so nothing is overwritten, but the cache is never used, and `Save` does not say so. When they select `vendor/b` too, `Save` misses it, saves nothing and names it. `Restore` compares the lists of paths as text, and leaves it to the disk whether something is in the way. So the caller should pass each path as the disk spells it, and then none of this happens. The first case was tried on Linux only, with a list that spells a path differently from the disk. The second was read from the code, and nothing was tried on a disk that ignores capitals.

## How a cache lies on the disk

Added on 29 December 2026, with everything below.

- **Layout, version 1:** each working folder has one folder for all its setup caches, and a cache is a folder in it, named by its key. It holds `content`, with what was copied, and `record.json`. Both folders have mode 0700 and the record 0600.
- **The key** is 64 lowercase hexadecimal characters, a SHA-256 that the caller makes. Any other form is refused before it becomes a path, as a fault in womm. So are a folder of all caches and a clean copy of which one is inside the other, or that are not absolute paths in their simplest form.
- **The record** holds the version of the layout, the key, the path of the clean copy, the number of files, links and folders and of bytes in `content`, the project's files that were left out, and the folders that belong to the snapshot. The last two are what "What a restore owes" needs. The path of the copy is in it because what setup makes often contains it, as Python's virtual environments do. Paths are stored as bytes in base64, because JSON text cannot hold every file name, and they are sorted, so that the same cache gives the same record.
- **The version** is raised when an older womm would misread a cache, or when older caches must not be used any more.

## Saving

- **A save is all or nothing.** The cache is built under a name of its own, `unfinished-` and a random part, beside the others. Only when it is complete does one rename give it the key as its name. A save that fails or is stopped, or that finds that the clean copy changed, leaves the key as it was.
- **No cache without a reason.** When a cache would lack something, `Save` gives the reason and no error. What was there before stays. With no entries it does nothing at all.
- **An older cache with the same key is replaced.** Because a folder with something in it cannot be replaced in one step, the old cache is renamed to an `unfinished-` name first, then the new one gets the key, and only then is the old one deleted. So at every instant the key holds the whole old cache, the whole new one, or nothing. It holds nothing between the two renames, which took 7 to 8 microseconds in three tries. A kill there means that the next run runs setup again. A stop does not separate the two renames. When the second one fails, the old cache gets its name back. If that fails too, the key stays empty: `Save` returns an error, the old cache is still whole under its `unfinished-` name, and the next save removes it, which costs one more setup.
- **Once the new cache has its name, the save has succeeded.** When the old one or another cache cannot be deleted, `Save` returns no error and says in `Left` what is in the way, because the cache can be used. After a stop it says nothing. The next save tries again.
- **What a killed save leaves** starts with `unfinished-`, which no key does. The next save in the same working folder removes it before it does anything else. When it cannot, for example because of a folder without permissions, it saves all the same and says in `Left` what is in the way, at every save until a person removes it. Something mounted in a leftover has that effect only where womm does not find it beforehand, as on macOS. See "A mount" below. That is safe, because a leftover never has a key as its name and no name is used twice. Otherwise one old cache that cannot be deleted would end all saving. A save that is stopped cleans nothing up, so that womm ends soon, and leaves that to the next one too. A save that fails removes what it wrote.
- **Two saves at the same time** are prevented by the lock of the working folder. If a caller does not hold it, nothing incomplete ever has a key as its name, and caches with other keys stay as they are. One save may remove what the other is building, which then fails. In the tests, where a second save ran at every step of a first one, there was always a whole cache at the end. With other timing there may be none.
- **A mount** in the clean copy or among the caches means that nothing is saved, because its content would be copied or deleted. On Linux, womm looks through `/proc/self/mountinfo` first. That also shows a folder of the same file system that is mounted a second time. Without `/proc`, with an empty list, or with a line in it that womm does not understand, nothing is saved, with an error that says so. On both systems, a folder on another device than the top of its tree is an error while copying and while deleting. On macOS this is the only protection. Something that is mounted after the look at the list, from the same file system, is not noticed.
- **The caches and the clean copy may not be inside each other,** also not through links. `New` compares the paths as text. `Save` resolves links in both and compares each folder above one with the other as the system identifies it, before it writes anything. That also covers two spellings on a disk that ignores capitals, which a test shows on macOS only. A path that cannot be resolved means that nothing is saved. One route is not found: a folder below the copy that is mounted a second time elsewhere and used as the folder of all caches. The way up from there leaves through the mount and never meets the copy, and the mount is in neither tree. This was read from the code and not tried.
- **womm opens only the folders that it looked at.** It first resolves the links above a folder and then looks at the folder itself, which may not be a link. When it opens the folder after the comparison, it must be the one that it looked at, and its path must still have no link in it. Otherwise nothing is saved, restored or removed. So a link that another program puts in the place of the folder of all caches, of the copy or of a folder above them is not followed once womm has looked at that folder. A link above them that is there before that looks like one that was always there, and is followed. Until 30 December 2026, one in the place of the folder of all caches was followed when it came between two calls at the start, and `Remove` then deleted the entry with the same key in another folder.
- **Everything after that goes through the open folder,** whatever becomes of its path. That includes the removal of old caches at the end of a restore, which looked for the folder by its path once more before. Only the list of mounts is compared with the paths again there.
- **What remains:** a folder above that another program replaces by a link and puts back, both between the first look and the opening, can still be followed. A folder that is replaced and put back while the two are compared is not noticed either, and then another folder was compared than the one that is opened. The worst case is a folder above both that is swapped between the look at the caches and the look at the copy, and put back before the copy is opened. `Save` can then store the files of another copy under this key and report success, and a later run would restore them.
- **What it takes:** the right to rename folders above womm's storage. Only the same user or root has that, and both can change the caches directly. So all of this guards against accidents more than against attacks.

## A power loss

A restored cache with silently wrong content is worse than none. Without a flush, the record could reach the disk before the files that it stands for. So a save writes the content, waits until it is on the disk, writes the record, waits for that, and only then gives the cache its name.

- **On Linux, `syncfs` flushes the file system that holds the caches,** and no other. The folder is opened for it before anything is copied, so that an error in writing during the save is reported to it. Any error, also that the system has no such call, means that there is no cache. Linux before 5.8 does not report errors in writing here.
- **What it costs,** for a copy of 50,000 files in 5,000 folders with 3,000 links, 279 MB in all, on ext4 and an idle machine, three times each:

  | Flush | Whole save | Flush alone |
  | --- | --- | --- |
  | none | 1.40 to 1.42 s | - |
  | `syncfs` | 1.71 to 1.75 s | 0.33 to 0.35 s |
  | `sync`, for the whole system | 1.67 to 1.76 s | 0.29 to 0.33 s |
  | `fsync` for each file and folder | 15.5 to 27.7 s | part of the copy |

  Replacing an old cache of the same size took 7.0 to 7.3 s with `syncfs`, of which 5.2 to 5.5 s went into deleting the old one after the new one was in place. The machine was busier then, and a first save took 1.9 s.

- **Not `sync`,** although it measured the same here. It waits for every file system of the machine, so a network share that does not answer or a slow removable disk could hold up a save without limit, and it slows down everything else. `syncfs` also writes what other programs have waiting, but only on the disk that holds the caches.
- **Not a flush for each file on Linux,** because a save would take 10 to 20 times as long.
- **On macOS** there is no such call for one file system. Each file and each folder below `content` is handed to the disk with `fsync`. `content` itself, the folder of the cache and symbolic links are not. The sync of the record, which Go does with `F_FULLFSYNC`, then makes the disk keep everything. That this covers the earlier files is how Apple describes the call, and was not tried. If a link or a name in one of those two folders were lost all the same, the counts would show it, but a link with another text would not be noticed. On a disk that cannot do it, such as some network shares, Go uses `fsync` there too, which promises less. What it costs is known only from the tests in CI, which save small trees.
- **What a reader can notice:** a record that is missing or cannot be read, and a number of files, links, folders or bytes that differs. **What it cannot notice** is a file that has its length but other content, or a wrong mode or time. Only the order above protects against that, as far as the disk keeps what it says it has kept.
- **After `Save` has returned,** a power loss can still undo the last renames, because the folder of all caches is not flushed after them. Then the new cache may be missing under its key and an `unfinished-` folder may remain. That is safe, and only means that setup runs again, so a second flush is not worth its time.
- **A flush cannot be stopped.** The system does not let go of `syncfs` or `fsync` when the context ends, so a disk that does not answer blocks a save until it does. A flush that a signal interrupts is tried again, at most 100 times. The engine owes nothing for this, but the user documentation should say that womm can hang when the disk with its storage does.
- **The number of the system call** is written down for amd64 in one file, because the table in Go's `syscall` package is frozen and lacks it there. Linux never changes such a number. A test makes the real call on every Linux system that the tests run on, also on a pipe, which `fsync` refuses. For other architectures the package has the number or womm does not build: `arm64`, `riscv64` and `arm` build, and `386` does not. `golang.org/x/sys` has all of them, but one number is not worth a dependency. It is looked at again when cloning is written.

## Removing

- **A name is taken away first.** What is to be deleted is renamed to `unfinished-` and a new random part, and then deleted. So a cache of which a part is gone never has a key as its name, even when womm is killed in the middle.
- **Nothing outside is touched.** No link is followed, and each folder is opened from the one above it and compared with what womm had looked at. Deleting a file removes its name only, so a hard link elsewhere keeps its content, mode and time. A folder of all caches that is itself a link is refused, also when it becomes one while womm works.
- **A folder without write permission** gets mode 0700 through the open folder before it is emptied.
- **The code resembles that in `internal/cleancopy`,** for the list of mounts and for deleting. Sharing it is a change of its own that comes later.

### A cache that must not come back

Added on 29 December 2026. A restored cache can turn out to be bad, for example when files of the commit have changed after the restore. The next run would find it under the same key and end in the same way, so `Remove` takes it away.

- **The name goes first, whatever happens to the run.** Taking it away is one rename and does not listen to the context. So a stop in that moment cannot leave the cache where the next run finds it. Only the deletion after it stops, and the next save deletes the rest. A stop that comes when everything is deleted is no error, because nothing is left to do.
- **`ErrNotRemoved` says that the cache may still be there and can come back.** It also comes when the folder of all caches is missing, because womm cannot tell then. Any other error means that only files were left that nothing uses. The caller tells them apart with `errors.Is`, because the user has to know the first and need not do anything about the second.
- **It is called before the clean copy is removed.** `Remove` compares the two folders as `Save` does, and so needs the copy. It is also the safe order: if womm is killed between the two, the bad cache is already gone, and the next run removes the copy in any case.
- **When something is mounted in the cache or the copy, nothing is removed,** as for a save, because womm would delete what it does not know.
- **Whatever has the key as its name goes,** also a link, which is removed as a link, or a folder without a record. No cache under the key is no error.
- **What keeps womm from removing a cache can also keep a later save from replacing it,** since `Save` begins with the same comparison and takes the old cache away in the same way. The old cache is whole then. It is restored again next time, and what the caller finds out about it, it finds out again. That costs time and gives no false pass.
- **A power loss** straight after `Remove` can undo the rename, as for a save. The same holds then.
- **All of them at once** is `Clear`, for `womm clean`. It is narrower than the tidying of a save: of the names that begin with `unfinished-`, only those with the random part that womm adds go. See the note on [removing what womm keeps for a folder](2027-01-01-removing-what-womm-keeps-for-a-folder.md).

## Which caches are kept

The plan keeps the 2 most recently used caches of a working folder. So going back and forth between two branches with different dependencies needs no setup.

- **`Save` removes the others** after the new cache has its name. A cache that was restored was used too, so `Restore` does the same at its end as `Used`.
- **"Used" is the modification time of `record.json`.** `Save` and `Used` set it. The record is written once and never changed, so its time has no other meaning. It needs no file of its own that could be damaged, and setting it is one step that cannot be left half done.
- **A time is good enough here,** because no result depends on it. A wrong one only decides which cache is dropped, and that costs one setup. Whether a cache may be used is decided by its key and by what a reader verifies.
- **A clock that goes back does no harm.** The time that is set is the present one, or one second after that of the cache used last when the present one is not later by whole seconds, because some disks keep only those. So the order is right in the same second and when a cache has a time in the future. Times after April 2262 do not fit into what Go hands to the system, and the order may then be wrong. The cache that was just used is never removed, whatever its time. Of others with the same time, those with the lowest keys stay, so that the choice does not depend on the disk.
- **A cache counts by its form:** a real folder with a key as its name and a real file `record.json` in it. The record is not read. So a cache with a damaged record, or one of another version of the layout, is not left there for ever but goes when two others were used after it. A file that a person has put into such a folder goes with it.
- **First all names are taken away, then everything is deleted.** After a kill or a stop in between, the next save or `Used` deletes what is left. When one cannot be removed, the others still are, and the error names it.
- **A link with a key as its name is removed as a link,** also when there are few caches. What it leads to is not touched and is not a cache.
- **Everything else stays and is named in `Unknown`:** other names, and a file, or a folder without such a record, with a key as its name. It does not count as one of the two. womm did not make it, and a person has to decide. The same names come back at every save and use, so the engine shows them sparingly and passes over the `.DS_Store` that the macOS Finder leaves.
- **A folder with a key as its name that womm cannot look into** may be a cache. It stays, does not count, and is an error and not a name in `Unknown`. The other old caches are removed all the same.
- **When the use cannot be recorded,** nothing is removed, because the wrong cache could go. `Used` also removes nothing when its own cache is not there, and says so.

## What the engine owes

- **It passes only a folder from `internal/storage`.** That package makes the folder, and its mode and owner are decided there. `Save` does not look at them, and would write into a folder that everybody may change.
- **It holds the lock of the working folder** while it calls `Save` or `Restore`. That is how womm knows that no run is using what they remove.
- **It restores into a fresh copy, where setup would run,** and skips `setup.run` only when `Restore` returns no error and an empty `Why`. Otherwise setup runs, after the engine has shown `Why` or the error, and saves a new cache.
- **After `ErrHalfRestored` it removes the clean copy.** Nothing else runs in it, setup included. It makes the copy again and runs setup there without a second `Restore`, or it ends the run. After a stop the run ends, and after a kill the next run must not use the copy that it finds.
- **It saves after setup has succeeded and its processes are stopped, and before any check starts.** Nothing compares a cache with the copy again.
- **It saves only when setup left the project's own files alone.** After setup, the tracked files must match the snapshot and the `copy` files must be as they were copied. Otherwise there is no save: a cache is never saved from a copy in which setup altered these files. Where step 6 of the plan says that the `cache` folders are saved at once, "at once" means after this look. The cache holds none of these files. If setup changes a tracked file, step 8 of the plan fails that run, but the next one would restore the cache, skip setup, find the tracked files as committed and pass. A `copy` file that setup rewrote would have its old content in the next run. `Save` compares no content and cannot replace this look. It notices only what would make every restore refuse the cache: one of these files that an entry selects is gone, or something else that would be saved has the place of one of them or of a folder above one.
- **An error of `Save` is a warning.** It says nothing about the setup. The run goes on, and setup runs again next time. `Left` and the names in `Unknown` are warnings too, and say nothing about the cache that was saved or restored.
- **It passes every path that setup did not make,** spelled as on the disk. On a disk that ignores capitals, a tracked file that is found under another spelling can be saved, and then no restore accepts that cache. See "What copying leaves to its callers".

## Restoring

- **No cache is an ordinary answer.** `Restore` then returns no error, and says in `Why` what the reason is. That is so when there is none for this key, and when there is one that does not pass the checks below. Such a cache stays as it is. The save after setup replaces it.
- **Everything is looked at before anything is written.** womm goes through the whole content of the cache, and beside it through the folders of the copy that are there already. For the 50,000 files above this took 0.3 to 0.4 s of 3.5 to 4.0 s for the whole restore, with 12 MB of memory, on a machine so busy that the save took 4.1 to 4.2 s.
- **What is in the copy wins, and so does what belongs to the project.** A file, link or folder of the cache whose path is one of the project's files, or where the disk has anything but a folder for a folder, means that there is no cache. The list and the disk both count, because each can know of something that the other does not. Nothing is replaced or followed, so a tracked link above a selected folder also means that there is no cache.
- **A folder that is there already is filled.** It keeps its own mode, and what else is in it stays. In a fresh copy it can only be a folder with one of the project's files beneath it, and that must be allowed: a tracked file in a cached folder is one of the reasons for the list of what was left out.
- **Copying is the same code as in a save,** so the rules under "Writing" hold on both sides. What appears in the way after the look is an error, and it is not written over or through. Nothing is flushed to the disk, because after a power loss the next run makes a fresh copy.
- **Once writing has begun, every error is `ErrHalfRestored`,** also one from the first write and a stop. Only the caller knows that a restore was cut short, because a copy with a part of `node_modules` looks like one that setup made. Setup on top of it may leave other files than setup in a fresh copy, since many tools keep what they find. So the caller has to remove the copy. Any other error, such as something mounted or a stop during the look, leaves the copy as it was.
- **The cache is only read,** apart from the time of its use, which is set when everything is restored. A cache that cannot be read to its end, for example on a bad disk, is not removed. The save after setup replaces it.
- **Paths never come from the record.** They come from going through `content`. The paths in the record are only compared with them.

## What a reader must verify

`Restore` makes sure that all of this holds, and otherwise there is no cache:

- The folder of the cache and `content` are real folders and `record.json` is a real file. None of them is a link.
- The record is at most 64 MiB large, which bounds the memory that a damaged one takes, and can be read, nothing follows its JSON value, and each field is there once and spelled as womm writes it. Go accepts a field that is there twice or in other capitals, and turns `null` and `{}` into a record with version 0. None of these is a record. So womm writes what it has read once more, and the two must be the same to the last byte. `Save` writes no larger record. When so many of the project's files are in the cached folders, it saves nothing and says how many there are.
- The key in the record is the name of the folder.
- The version is the one that this womm writes.
- The path of the clean copy is the same, as text. Files in the cache can hold that text, so another spelling of the same place is another path, and only costs one setup.
- The number of files, links and folders and of bytes in `content` is what the record says.
- The project's files that the entries select are the ones that were left out. One that is new may change what setup does. One that setup removes would come back with a restore, and something else that setup puts in its place would be in the way of one. So `Save` saves nothing then, and `Why` names the path. An exclusion with `!` is not offered as a way out, because the restored copy would still differ from the one after setup.
- Every folder that belongs to the snapshot is in the copy, as a real folder, and is in the list of the record.
- Nothing is in the way of what it writes, and nothing is mounted there.
- The content holds no named pipe, socket or device, and no `.git` at its top.
- An entry selects each file and link in it, and each folder with nothing in it. A folder that no entry selects is only there because it is on the way to something. This was added on 30 December 2026. Before, a file that had been moved in the cache came back at a place that `setup.cache` does not name, because the counts were still right.

The counts find a cache that is incomplete, not one that was changed on purpose or by another program. One file added and another of the same size removed gives the same counts, and is noticed only if no entry selects the new one. A cache is womm's own storage and is trusted like the rest of it.
