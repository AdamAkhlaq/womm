# Patterns in the config

28 December 2026

These choices add to section 6 of the [build plan](../plan.md) and follow the notes on [config validation](2026-12-24-config-validation.md) and [files patterns](2026-12-24-files-patterns.md). None of them changes a decision in the plan.

- **Every list of patterns is compiled while the file is read.** A check's `files`, `setup.files` and `setup.cache` all go through `pattern.Compile`, and each malformed pattern is reported with its own line and column, together with every other problem in the file.
- **The message** is `an item in "files" is not a valid pattern: ` followed by the pattern package's own words, so there is one text for each fault and one place to change it.
- **`Config` keeps only the text,** exactly as written. The fingerprint needs that text, and `Config` stays a plain description of the file. Holding the compiled list as well would mean keeping two forms of one setting in step. Nothing is lost by compiling again: `pattern.Compile` takes no options, so the same text always gives the same list. What a caller can vary, such as leaving out `womm.yml`, belongs to `Select`. An error from compiling a list of a parsed `Config` is a fault in womm, not in the user's file.
- **A new list of patterns cannot be forgotten.** A test finds every list of text in `Config` and fails until a new one is named there as patterns, which must then be refused when malformed, or as something else.

## One line for one entry

An entry is reported once, for the first fault found in it. Another fault in the same entry shows only once that one is corrected. The table says who finds which fault. The checks of `internal/config` run first, and an entry that they refuse gets no second message from `pattern.Compile`.

| Fault | In a check's `files` | In `setup.files` and `setup.cache` |
| --- | --- | --- |
| Not text, blank, or holding U+0000 | config | config |
| A lone `!` | config: `is only a "!", which excludes nothing` | the same |
| `/a` | pattern: `patterns always start at the repository root` | config: `is an absolute path` |
| `../a` | pattern: `".." is not supported` | config: `contains ".."` |
| `.` | pattern: `"." is not supported` | config: `is the repository root itself` |
| `./a`, `a/./b` | pattern: `"." is not supported` | config: `has a "." or an extra "/" that is not needed`, with the right spelling |
| `a//b` | pattern: `there is nothing between two slashes` | config: the same as for `./a` |
| A line break or a tab at the end | pattern: `this ends in white space` | config: `contains a line break or another control character` |
| Any other control character | accepted | config: the same as for a line break |
| `~/a`, `.git/a` | accepted | config: `starts with "~"`, `is inside the .git folder` |
| More than one leading `!`, a space at the end, `**` mixed into a segment, `**/` at the end, a `\` at the end or before a `/`, a malformed `[...]`, and `.` or `..` written with a `\` | pattern | pattern |

- **The two columns differ** because the plan's rules for paths cover `setup.files` and `setup.cache` but not a check's `files`. Where both packages can tell, config speaks, because it can often give the right spelling. The entries that a check's `files` accepts and `setup` refuses were accepted before and are not malformed. git tracks nothing inside its own `.git`, and `~/a` matches only in a folder that is really named `~`, so an entry written by mistake is refused when files are selected.
- **A list that only excludes** is a fault of its own, reported as well as a malformed exclusion in it, such as `!a**`. The exceptions are entries that may turn out to include something. One is `!!a`, which may be meant as `\!a`, a file whose name starts with `!`. The others are those that config itself refuses, a lone `!` among them. A list that holds one of these is not judged until the entry is corrected.

## The setup cache

The entries of `setup.cache` go through the same rules. What `pattern.Compile` refuses is about how a pattern is written, not about what it is matched against, and nothing it refuses is needed to name a folder. A slash at the end, as in `dist/`, is accepted.

## For the pull requests that follow

- **Whether a pattern matches a file is not checked here.** It cannot be known from `womm.yml` alone. `Select` reports it where the files of the snapshot are known, along with a list whose exclusions cancel everything it includes.
- **The setup cache must settle what it matches against.** Patterns cover the files beneath a folder, and `node_modules/` and `node_modules/**` do not match the path `node_modules` itself. Matching the paths of folders alone would find nothing for them, and an empty cache would be saved without a word. It must match the paths of files, or treat a pattern that covers everything beneath a folder as naming that folder. It must also decide what an exclusion inside a cached folder does, what happens when an entry matches nothing after the install, and what `node_modules/` means when `node_modules` is a symbolic link.
