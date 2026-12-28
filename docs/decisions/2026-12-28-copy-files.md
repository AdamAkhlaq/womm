# The `copy` files

28 December 2026

These choices add to sections 6 and 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/copyfiles`, which copies the files listed under `copy` from the working folder womm was started in to the same paths in the clean copy. What is said here about git was tried with git 2.43 on Linux.

## What may be read

A `womm.yml` and the files beside it may have been written by someone else. Section 11 of the plan says that womm is not a sandbox: a check runs as the developer and can read any of the developer's files itself. So the rules below do not protect against a hostile check. They keep womm itself from reading, and later handling as a project file, something that a repository chose outside the project.

**The rule:** womm follows out of the working folder only a link that the developer made. That is the entry itself, when it is a symbolic link that git ignores and does not track, and whose own target is outside the working folder. Everything inside the working folder is opened through Go's `os.Root`, which no link can leave, whatever was checked before and whatever has changed since.

- **A link in the file's folders is refused,** wherever it leads. A repository can track a link `secrets` that points to `~/.ssh`, ignore `secrets/*` and list `secrets/id_rsa`. Git takes the same view: `git check-ignore` refuses a path beyond a symbolic link. A link that the developer made is refused too, for one simple rule. The way out is to name the real path, or to make the file itself the link.
- **The file itself may be a link.** People do link `.env.local` to a file they keep elsewhere, or to a tracked example. The clean copy gets a regular file with the content.
  - **A target inside the working folder** is opened under `os.Root`. A tracked link found there is followed as long as it stays inside, which gives away nothing. If it leads out, womm stops: a branch can turn the tracked example into a link to anything. `os.Root` also takes a link with an absolute path as one that leads out.
  - **A target outside** is followed link by link, and a chain of links out there is the developer's own. If it comes back to the working folder, by whatever name the folder has on that path, the rest is again opened under `os.Root`. womm recognises the folder by device and file number, not by its path.
- **The link is judged and followed as one.** womm reads the target before it asks git and again afterwards, and stops if it differs. It opens that target and does not read the link a third time. While git changes the working folder, it writes files first and the index last, so a link that a branch has just brought still counts as untracked. Git holds `index.lock` during that time, so womm stops if it finds one after reading a link. For an entry that is not a link the lock does not matter.
- **Only a regular file is read.** Folders, named pipes, devices and sockets are refused, also at the end of a link. Files are opened without waiting, so a named pipe with no writer cannot hang womm. Some password managers offer `.env` files as named pipes, and those do not work with `copy`.
- **At most 10 MiB for each file and 50 MiB for all of them.** The content is held in memory, and files of settings and secrets are far smaller. The limits are applied to what is read, not to the size reported beforehand.
- **A submodule or another repository inside the working folder** is refused as a place for a `copy` file. It has an index and ignore rules of its own, so this repository's git knows nothing about a link tracked there. womm looks for a `.git` in every folder of the entry's path, and in the index for a submodule that was never fetched.
- **The entry's form** is checked again, although reading `womm.yml` has done so: relative, no `..`, no needless `.` or `/`, no character U+0000, and not in the `.git` folder in any mix of capitals.

**Known limits:**

- **Git cannot say who made an untracked link.** After `git reset` to an older commit, or `git rm --cached`, a link that a commit brought stays behind as an untracked one. If the ignore rules cover it, womm takes it for the developer's.
- **Another working folder counts as outside.** A developer who links `.env.local` to the same file in the main worktree also trusts what is checked out there.
- **The names that HFS+ on macOS treats as `.git`,** because it skips invisible characters, are not looked for.

## Ignored by git

A tracked file is already in the snapshot, and copying over it would make the clean copy differ from the commit. An untracked file that git does not ignore is probably a file someone forgot to commit. Both are refused, with different advice. womm asks two questions for each entry:

1. `git ls-files -z -- ":(icase,literal)<entry>"`, with `core.precomposeunicode` off and then on: any output means that the file is tracked.
2. `git check-ignore --quiet --no-index -- ./<entry>`: exit code 0 means ignored, 1 means not ignored, and anything else is an error, never an answer.

- **One question is not enough.** Without `--no-index`, `git check-ignore` calls a tracked file not ignored, but it matches the entry against the index as a pattern. With a tracked file `ab`, an ignored file named `a*` was called not ignored. It takes neither `--literal-pathspecs` nor `:(literal)`. With `--no-index` it calls a tracked file ignored when a pattern matches it.
- **The `./`** keeps git from reading an entry such as `:x` as one of its own options.
- **Other spellings of a tracked name.** macOS usually ignores capitals and Unicode forms, and git does not. With a tracked link `Conf/key` and the entry `conf/key`, the disk finds the link and git calls the path ignored. Two layers stand against this:
  - **Git is asked without regard to capitals,** and in both Unicode forms: on macOS it composes its arguments unless told not to, and the index may hold either form. This applies on Linux too, where the two names are two files, because on macOS the same repository could not have both. Git compares only the capitals of ASCII letters this way.
  - **A link must have the entry's exact spelling on disk,** in every part of the path. This covers all other letters and forms. A regular file is not held to it, since its content is in the project whatever its name.
- **The rules are the ones on disk:** the working folder's `.gitignore` files, `.git/info/exclude` and the developer's global excludes file. The snapshot's own `.gitignore` files may differ. Git uses the working folder in the same way when it decides what `--wip` takes in.
- **Tracked means in the index,** which can differ from the snapshot after `git rm --cached` or when the base brings a file of that name. The clean copy then has a file at the path, and the rule on existing files below refuses the entry.
- **Nothing is written to the project.** The commands read only the index and the ignore files. A test compares the whole project before and after, modification times included. As the [git plumbing](2026-12-24-git-plumbing.md) note says, git renews the timestamp of a shared index file when `core.splitIndex` is on.

## What is written

- **Never through a link and never outside the clean copy.** The snapshot may track a link `conf` that leads outside, where the working folder has a real folder. A link in the file's folders is refused even if it stays inside the clean copy, and everything is written through an `os.Root` that was opened at the start.
- **Never over something else.** The file is created exclusively, so anything at the path stops the run: a file of the snapshot, a link, or an earlier entry. The file system decides what counts as the same name, so this also covers names that differ only in capitals or in Unicode form on macOS. An entry listed twice has its own message.
- **Missing folders are made** with mode 0700.
- **Mode 0600, or 0700 if the owner may run the source.** The other bits of the source are dropped: nobody else needs a file with secrets, and a file that is read-only in the project can be changed by a check in the clean copy.
- **Whole or not at all.** A file whose writing fails is removed. A temporary name and a rename are not used, because a rename would replace an existing file, and no check runs while files are copied. After a kill or a power loss a half-written file of mode 0600 can stay behind, until the next run removes the leftover clean copy as a whole.
- **What is returned is what was written.** The file is read once into memory, and the same bytes are written and returned. If the source changes meanwhile, the checks and the fingerprint still see the same content.

## Order and errors

Entries are handled in the order of the file, and the first problem stops with an error that names the entry. Files copied before it stay, as do folders that were made, because the caller removes the clean copy as a whole. The context is looked at before each file and by every git command. A read that hangs, for example on a network drive, cannot be interrupted.

## For the pull requests that follow

- **The engine** maps every error from `Copy` to exit code 4, except when the run was interrupted, and removes the clean copy. `Copy` must run before any command does.
- **The fingerprint** must cover each file's path, its content and whether it is executable. The plan names only the contents, but a check that passed can fail once a script loses its executable bit, so without it an old pass could be reused wrongly. The setup fingerprint covers the `copy` files too, and needs the same.
- **Removing secrets from output** can read the `KEY=value` lines from the returned content, without opening the file again. The content is returned and not only a hash for this reason. The caller should take the hash and the values from it early and then let go of it. Nothing may print it.
- **The clean copy** should list the copied files in its own `info/exclude`. A file that only the project's `info/exclude` or the global excludes file ignores is otherwise shown by `git status` there, and removed by `git clean -fd`.
  - Each line is a `/`, then the path with a backslash before every `\`, `*`, `?`, `[` and space. Tried with a name that holds a `*` and ends in a space: `git status` and `git clean -nd` were then silent about it.
  - `git clean -x` still removes the files.
  - A `.gitignore` in the snapshot wins over `info/exclude`. With `!.env.neg` there, the file was still shown.
  - A name with a line break cannot be written there, and git drops a carriage return at the end of a line. Reading `womm.yml` refuses both characters.
  - It must be the clean copy's own file. In a linked worktree, `info/exclude` is the one of the main repository.
- **The check of tracked files** after each check must not count untracked files, or it would report the copied ones.
- **Reading `womm.yml`** accepts a file listed twice under `copy`. `Copy` refuses it, but an error with a line number would be better.
