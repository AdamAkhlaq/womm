# Repositories with submodules or Git LFS files

28 December 2026

These choices add to section 7 of the [build plan](../plan.md), which says that the first version does not support such repositories. None of them changes a decision in it. They describe `internal/unsupported`, which answers one question: does this commit hold anything that womm cannot test?

What is said here about Git LFS was tried with git-lfs 3.8.1 and git 2.43 on Linux. What is said about git 2.38, the oldest that womm supports, was tried with 2.38.0 built from source, on which the package's tests also pass. Neither is part of CI.

## Submodules

A submodule is an entry of kind commit in the commit's tree. The `.gitmodules` file plays no part: without an entry it describes nothing, and an entry without it is still an empty folder in the clean copy.

## Git LFS files

**womm looks at what git stores, not at attributes.** A file counts as a Git LFS file when all of these hold:

- it is a regular file, executable or not
- it is at most 1024 bytes long
- after any white space, it starts with `version https://git-lfs.github.com/spec/`, `version https://hawser.github.com/spec/` or `version http://git-media.io/v/`

Such a text is a pointer: what a checkout leaves in place of the file, or replaces by a download. The last two addresses are earlier names that git-lfs still accepts. The version number is not compared, so that a later format is noticed too. The rest of the pointer is not checked. This refuses a few files that git-lfs would leave alone, such as a damaged pointer, and that is the safe side.

**A pointer counts even when no attribute covers it.** The attribute can be in `.git/info/attributes` or in the developer's global attributes file. The developer then has the real file, and the clean copy may have the pointer. womm cannot tell this from a pointer that was committed on purpose, for example as test data, so it refuses both.

**A `filter=lfs` attribute alone does not count.** This covers a pattern that matches no file, an empty file, and a file that was committed with its real content although an attribute covers it. In the last case git-lfs passes the content through a checkout unchanged, so the copy holds the real file whether or not git-lfs is installed. A pass on it is not false.

Looking for attributes as well would find no further pointer, and has costs of its own. Git 2.38 can evaluate the attributes of a commit only through a temporary index, and it mixes in attributes from outside the commit. Doing it in womm means repeating git's rules for macros, unsetting, nested folders, and links and very large files named `.gitattributes`. None of that can matter when the content decides.

**One gap is known.** git-lfs 3.8.1 looks only at the first 1024 bytes, so it also accepts a pointer that is followed by enough white space to be longer than that. The format says that a pointer is shorter than 1024 bytes and git-lfs never writes a longer one, so such a file must have been made by hand. womm does not notice it, because that would mean reading every large file.

## What it costs

`Check` lists the commit, asks git for the size of each different content, and reads those of at most 1024 bytes, 10,000 at a time. So it never reads a large file, and holds about 10 MiB of file contents at most. The list of paths itself is held in memory, as `Repository.Tree` returns it.

On the development container, a commit of 100,000 different files took about 2.5 seconds when every file was just under 1000 bytes, the worst case, and about 0.6 seconds when every file was 5000 bytes. Listing the commit alone took about 0.2 seconds of that.

## Other choices

- **Not knowing is an error, not a pass.** When the repository lacks the content of a file, as a partial clone can, `Check` returns an ordinary error that says how to fetch everything. It never fetches into the project itself. Git 2.38 tries, and is refused, once for each missing file, at about 4 milliseconds each, so a partial clone that lacks 100,000 files would take minutes to refuse there.
- **Only a commit's full hash is accepted.** Git would list a tree or a tag just as well, so `Check` asks for the kind first.
- **The error** names the first 10 paths of each kind and counts the rest. Its advice for Git LFS, `git lfs untrack` followed by `git add --renormalize .`, was tried and stores the real content in the next commit without rewriting history.

## For the pull requests that follow

- **The engine** calls `Check` on the snapshot's commit before it builds the clean copy, and `womm doctor` calls it on the commit at HEAD. A `ContentError` maps to exit code 4. So does every other error from `Check`, since womm could not run.
- **Other checkout filters are not looked for.** `eol` and `ident` depend on attributes and git's settings, and work in the copy as in any checkout. Any other `filter=` runs in the copy only if its command is in the developer's global or system configuration. One that is set up in the project's own `.git/config`, as git-crypt does, does not run there, and the checks see the files as git stores them.
- **Verifying the copy:** where an attribute covers a file that was committed with its real content and git-lfs is installed, `git status` reports that file as changed straight after a checkout, because the filter would now store a pointer. Step 8 of a run would then fail checks that changed nothing. That is never a false pass, but the engine should compare in a way that avoids it or explain it.
