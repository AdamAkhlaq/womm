# Repositories with submodules or Git LFS files

28 December 2026

These choices add to section 7 of the [build plan](../plan.md), which says that the first version does not support such repositories. None of them changes a decision in it. They describe `internal/unsupported`, which answers one question: does this commit hold anything that womm cannot test?

What is said here about Git LFS was tried with git-lfs 3.8.1 and git 2.43 on Linux. What is said about git 2.38, the oldest that womm supports, was tried with 2.38.0 built from source, on which the package's tests also pass. Neither is part of CI.

## Submodules

A submodule is an entry of kind commit in the commit's tree. The `.gitmodules` file plays no part: without an entry it describes nothing, and an entry without it is still an empty folder in the clean copy.

## Git LFS files

**womm looks at what git stores, not at attributes.** A file counts as a Git LFS file when all of these hold:

- it is a regular file, executable or not
- it is at most 4096 bytes long
- it starts with `version https://git-lfs.github.com/spec/`, `version https://hawser.github.com/spec/` or `version http://git-media.io/v/`, after any white space and any lines of the form `ext-0-name ...`. It may also start so only once its characters are written out as UTF-16, in either byte order. In that case only ASCII white space is skipped before the pointer

Such a text is a pointer: what a checkout leaves in place of the file, or replaces by a download. The last two addresses are earlier names that git-lfs still accepts. The version number is not compared, so that a later format is noticed too. The rest of the pointer is not checked. This refuses a few files that git-lfs would leave alone, such as a damaged pointer, and that is the safe side.

**A pointer counts even when no attribute covers it.** The attribute can be in `.git/info/attributes` or in the developer's global attributes file. The developer then has the real file, and the clean copy may have the pointer. womm cannot tell this from a pointer that was committed on purpose, for example as test data, so it refuses both.

**UTF-16 has to be undone.** With `working-tree-encoding=UTF-16LE` next to `filter=lfs`, git takes the pointer that git-lfs made for UTF-16 text and stores it converted to UTF-8, which looks like Chinese characters. A checkout without git-lfs converts it back and leaves the pointer. This was reproduced with `UTF-16LE`, `UTF-16BE` and `UTF-16LE-BOM`. Under the names `UTF-16`, `UTF-16BE-BOM`, `UTF-32LE` and `UTF-32BE`, `git add` refused the file.

**A `filter=lfs` attribute alone does not count.** This covers a pattern that matches no file, an empty file, and a file that was committed with its real content although an attribute covers it. In the last case the checkout holds the real file, both with git-lfs and in a git that has no filter of that name. If the configuration that `git lfs install` writes is there but the program is not on `PATH`, the checkout fails, even for real content. That is loud and never a false pass.

Looking for attributes as well would find the pointers under other encodings described below, but has costs of its own. Git 2.38 can evaluate the attributes of a commit only through a temporary index, and it mixes in attributes from outside the commit. Doing it in womm means repeating git's rules for macros, unsetting, nested folders, and links and very large files named `.gitattributes`.

**Known gaps:**

- **A pointer longer than 4096 bytes.** git-lfs has no limit when it writes one, but it needs only about 130 bytes and a line for each extension, whose length depends on the extension's name. An 850-character name gave 1055 bytes. When it reads, git-lfs decodes the first 1024 bytes and ignores the rest, so it accepts a pointer padded with white space to any size. Only deliberate editing, or extension names thousands of characters long in total, produces a pointer beyond the limit.
- **A pointer with Unicode white space typed in front of it, under a UTF-16 `working-tree-encoding`.** With a no-break space there, `Check` returned nil. git-lfs never writes one, so this too takes deliberate editing.
- **Any `working-tree-encoding`, other than the UTF-16 kinds, in which ASCII text has other bytes.** Examples are EBCDIC, such as `IBM037`, and UCS-4, which is UTF-32 under a name that git does not refuse. With `IBM037`, `UCS-4` and `UCS-4LE`, git-lfs wrote the pointer, `Check` returned nil and a checkout without git-lfs left the pointer. Which other names behave like this depends on the system's `iconv`.

The clean copy pull request can close most of these gaps with a second check, described at the end.

## What it costs

`Check` has git walk the commit once to see that nothing is missing, lists it, asks for the size of each different content, and reads those of at most 4096 bytes, 2,500 at a time. So it never reads a large file, and holds about 10 MiB of file contents at a time. The list of paths itself is held in memory, as `Repository.Tree` returns it.

Times on the development container for a commit of 100,000 different files, with git 2.43. Loose means one file for each object, as before git has packed them:

| Every file | Packed | Loose |
|---|---|---|
| 990 bytes of ASCII text | 2.5 to 3 seconds | 9 to 12 seconds |
| 4090 bytes of ASCII text | 5 to 8 seconds | 10 to 14 seconds |
| 4090 bytes of Chinese text | 4.5 to 5 seconds | 9 to 10 seconds |
| 4090 bytes of Chinese text whose first character could begin a pointer in UTF-16 | 10 seconds | 15 seconds |
| 5000 bytes, so none is read | 0.5 seconds | 1.5 to 2 seconds |

The fourth row is the slowest kind of content that was found, and it was built for the purpose. Only such a file is converted to UTF-16 as a whole. For any other, its first character is enough to rule out a pointer.

## Other choices

- **Not knowing is an error, not a pass.** When the repository lacks a file or a folder of the commit, as a partial clone can, `Check` returns an ordinary error that says how to fetch everything. It never fetches into the project itself. `git rev-list --objects` looks for this first, because it stops at the first missing object. On git 2.38, `git cat-file` instead tries to fetch each one and is refused each time, at about 4 milliseconds each.
- **Only a commit's full hash is accepted.** Git would list a tree or a tag just as well, so `Check` asks for the kind first.
- **The error** names the first 10 paths of each kind and counts the rest.
- **Its advice was tried** on throwaway repositories, until `Check` returned nil:
  - For a submodule: `git rm`, a commit, then `git subtree add` with the same path. Without the commit in between, `git subtree` refuses.
  - For Git LFS: in a clone with pointers only, with the attribute set in the root, in a nested `.gitattributes`, through a macro and in `.git/info/attributes`. Only `filter=lfs diff=lfs merge=lfs` may go. `git lfs track` also writes `-text` on the line, and without it `* text=auto` made `git add --renormalize .` change the line endings of a 6-byte file, which was then stored as 4 bytes. With `-text` kept, the stored bytes equalled the real file. `git lfs untrack` is not advised, because it does nothing for a pattern in a nested file or set through a macro.
  - For Git LFS with UTF-16: `git lfs pull` leaves the pointer in place. Deleting the working file and running `git checkout -- <file>` with git-lfs installed brings the real content, and the rest of the advice then works. This is why the message asks to check the files.
  - For a partial clone: a test follows the advice.

## For the pull requests that follow

- **The engine** calls `Check` on the snapshot's commit before it builds the clean copy, and `womm doctor` calls it on the commit at HEAD. A `ContentError` maps to exit code 4. So does every other error from `Check`, since womm could not run, except when the run was interrupted.
- **`Check` has no time limit of its own.** It waits for git as long as its context lives, so both callers must pass a context that Ctrl-C cancels.
- **Verifying the copy cannot use `git status`, `git diff-files` or `git update-index --refresh`.** A file that was committed with its real content under an LFS attribute can show as modified in all three straight after a checkout when git-lfs is installed, because the filter would now store a pointer. All 11 files of a small test did. Checks that changed nothing would then fail. The engine must compare the files on disk with what the checkout wrote.
- **Other checkout filters are not looked for, and the clean copy pull request must settle one case.** `eol` and `ident` work in the copy as in any checkout. A `filter=` runs there only if the developer's global or system configuration defines it. A stand-in for git-crypt, with clean and smudge commands and `required=true`, was set only in the project's own `.git/config`. The working file read `secret=on`, the copy held the encrypted bytes, the checkout exited with code 0 and `git status` was clean: git ignores a filter that no configuration defines, even when the project marks it as required. Checks would then run on files that the developer does not see.
- **A second check for pointers belongs after the checkout of the clean copy.** For every file in the copy whose `filter` attribute resolves to `lfs`, or that has a `working-tree-encoding`, read the first 1024 bytes on disk, skip a byte order mark and any white space, Unicode white space included, and match the same pattern as here. No size limit is needed. This finds a pointer stored under any encoding, because the checkout has undone the encoding, a padded pointer of any size that an attribute covers, and one behind Unicode white space.
  - Both attributes matter. With `working-tree-encoding=IBM037` committed and `filter=lfs` only in the project's `.git/info/attributes`, the `filter` attribute was unset in the copy and the file on disk was the pointer.
  - One case stays open even then: `filter=lfs` committed, and the encoding only in `.git/info/attributes`. The copy then held garbled text, in which no search for a pointer finds anything.
