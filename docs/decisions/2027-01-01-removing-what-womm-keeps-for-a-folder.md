# Removing what womm keeps for a folder

1 January 2027

**Nothing is deleted by a path of the listing.** The note on [listing what womm keeps](2027-01-01-listing-what-womm-keeps.md) says what there is. From the list womm takes only which working folders have something. Everything else is looked at again, in womm's own folder and under the lock, before it is deleted. An item without an error is no proof that womm saw all of it: what was replaced while the list was made counts as gone.

These choices add to sections 5 and 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe how the setup caches, the logs, the clean copy and the unfinished files of one working folder are reached and removed. The caller holds the lock of that folder.

## How a folder is reached

`storage.Belongings` does this, and makes nothing on the way.

- **One step at a time.** womm opens its own folder and goes down from there. At each step it looks at the name, opens it, and compares the two. Something that took the place of a folder at that moment is not entered, and the error names the path.
- **A link is never followed, also where a run follows one.** A run accepts a link in the place of `v1`, `setup`, `logs`, `copies` or `tmp`, for example to another disk. Removing does not go through it. For `setup` and `logs` the error names the link. Any of the others is unknown in the list, and nothing behind it is listed or removed. A link in the place of `locks` keeps everything.
- **The last step has only a name.** The system removes a file or an empty folder by its name, in an open folder. If somebody puts a file or a link in the place of one between the look and the removal, that file or link goes instead. Nothing behind a link does, and no folder that holds something. Asking for a folder only would need a slash after the name, and that follows a link.
- **From then on womm works in the open folder,** whatever becomes of its path.
- **womm's own folder must be one that a run would use:** no link, of this user, and closed to others.

## An id must have its lock file

Any name that ends in 16 of the letters that womm uses looks like an id. A run makes the lock file of its working folder before anything else, and womm never removes one. So without `locks/<id>` nothing says that womm made what has the id. womm then removes nothing of it, and does not make the lock file either.

If a person deletes `locks`, the next run in a working folder makes its file again. What belongs to a folder that nobody uses any more then has to be removed by hand.

## Mounts

- **Nothing is removed from a place in which something is mounted,** or above which something is, up to womm's own folder. A folder can be mounted a second time, and a single file too, and then the file belongs to somebody else although it has a name of womm's.
- **On Linux** womm reads `/proc/self/mountinfo` for this, each time before it opens one of the places. If it cannot, it removes nothing and says so, also when there is no such list. `internal/mounts` does that. `internal/cleancopy` and `internal/setupcache` still have code of their own for the same list, and can use it in a change of their own.
- **On macOS** there is no such list. There womm notices another disk, by comparing the number of each folder's disk with that of the folder it is in. It would not notice a second mount of a folder of the same one.
- **womm's own folder may be a mount,** as in a container.
- **Something mounted in the moment after womm has looked** is noticed if it is another disk, and not if it is a second mount of a folder of the same one.

## What is deleted

Only what has a name that womm gives, in the place where womm gives it. Anything else is not touched.

| Place | Names |
|---|---|
| `v1/folders/<folder id>/setup` | 64 hexadecimal characters, and `unfinished-` with the 26 random characters that womm adds |
| `v1/folders/<folder id>/logs` | `last-attempt`, `last-attempt.new`, and in the folders of runs the files with the names of logs |
| `copies` | `<folder id>` |
| `tmp` | `<folder id>.` and digits |

- **A cache and a clean copy are removed with all they hold,** because setup and checks write there whatever they like. So nobody should keep a file of their own in one. Of everything else womm deletes single files, and then folders that are empty. It never deletes a tree there.
- **A file is a regular file.** A link or a folder with the name of a log or of an unfinished file is left. For an unfinished file it is an error, because nothing but womm should use such a name.
- **No id holds a dot,** so a file in `tmp` never belongs to two working folders, also when one id begins like another.
- **The folder of the caches or of the logs goes too if it is empty,** and then `<folder id>` above them. If not, it stays, and the caller is told.

## When womm is stopped or killed

- **A cache loses its key first,** by a rename, and is deleted after that. So no run ever restores a part of one. The next save or the next removal deletes what is left.
- **The last attempt goes before the logs, and the oldest run first.** So the last attempt never speaks of logs that are gone, and the most recent logs stay whole for longest. If the last attempt cannot be removed, the logs of every run stay too, and womm says so.
- **A part of a clean copy** is removed by the next run in the folder, as after every kill.
- **An empty `<folder id>`** can be left if womm is killed just before it would have removed it. The list does not show it, because it holds nothing. It goes the next time that something of that folder is removed.

## Errors

- **One error does not keep the rest.** womm goes on with the next cache, the next run's logs or the next file. Only a last attempt that cannot be removed keeps all logs, as above.
- **Each error names the path and what to do.** Only the path of something deep inside a clean copy is shortened, when it is longer than 200 characters. The path of the copy itself is always whole.

## When the cache folder is the wrong one

`XDG_CACHE_HOME` can lead into a project, or to the user's home folder. A run refuses a folder inside its own project, but `List` and what removes know of no project, so they refuse nothing for that. What protects the user's own files is this:

- **Only what is inside a folder named `womm` there is ever looked at.** Nothing beside it is.
- **That folder must be closed to others.** One that a person made, such as a clone of a project named womm, usually is not, and womm refuses it.
- **Inside it, only the names that womm gives count,** in the places where womm gives them, and only for an id with a lock file.
