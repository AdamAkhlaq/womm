# Patterns in the config

28 December 2026, with an addition of 29 December 2026 at the end

These choices add to section 6 of the [build plan](../plan.md) and follow the notes on [config validation](2026-12-24-config-validation.md) and [files patterns](2026-12-24-files-patterns.md). None of them changes a decision in the plan.

- **Every list of patterns is compiled while the file is read.** A check's `files`, `setup.files` and `setup.cache` all go through `pattern.Compile`, and each malformed pattern is reported with its own line and column, together with every other problem in the file.
- **The message** is `an item in "files" is not a valid pattern: ` followed by the pattern package's own words, so there is one text for each fault and one place to change it. Two things are fitted to the file. In double quotes YAML has its own use for `\`, so advice to write one also says to write it twice there. That holds for any entry in double quotes, so the advice need not say to change the quotes: single quotes would need a `'` in the entry to be doubled and cannot hold an escape such as `\u00a0`. In every other form YAML leaves a `\` alone, and the advice is right as it stands. It corrects the fault it is about. And a pattern that the message repeats is shown as the addition below says.
- **`Config` keeps only the text,** exactly as written. The fingerprint needs that text, and `Config` stays a plain description of the file. Holding the compiled list as well would mean keeping two forms of one setting in step. Nothing is lost by compiling again: `pattern.Compile` takes no options, so the same text always gives the same list. What a caller can vary, such as leaving out `womm.yml`, belongs to `Select`. An error from compiling a list of a parsed `Config` is a fault in womm, not in the user's file.
- **A new list of patterns is hard to forget.** A test finds every list of text in `Config`, however deeply nested, and fails until a new one is named there as patterns, which must then be refused when malformed, or as something else. It does not notice a single pattern in a plain string, a list of structs or pointers that each hold one pattern, or a map with patterns as its keys.

## One line for one entry

An entry is reported once, for the first fault found in it. Another fault in the same entry shows only once that one is corrected. The table says who finds which fault. The checks of `internal/config` run first, and an entry that they refuse gets no second message from `pattern.Compile`.

| Fault | In a check's `files` | In `setup.files` and `setup.cache` |
| --- | --- | --- |
| Not text, blank, or holding U+0000 | config | config |
| A line break, a tab or another control character | config: `contains a line break or another control character` | the same |
| A lone `!` | config: `is only a "!", which excludes nothing` | the same |
| `/a` | pattern: `patterns always start at the repository root` | config: `is an absolute path` |
| `../a` | pattern: `".." is not supported` | config: `contains ".."` |
| `.` | pattern: `"." is not supported` | config: `is the repository root itself` |
| `./a`, `a/./b` | pattern: `"." is not supported` | config: `has a "." or an extra "/" that is not needed`, with the right spelling |
| `a//b` | pattern: `there is nothing between two slashes` | config: the same as for `./a` |
| `~/a`, `.git/a` | accepted | config: `starts with "~"`, `is inside the .git folder` |
| More than one leading `!`, a space at the end, `**` mixed into a segment, `**/` at the end, a `\` at the end or before a `/`, a malformed `[...]`, and `.` or `..` written with a `\` | pattern | pattern |

- **The two columns differ** because the plan's rules for paths cover `setup.files` and `setup.cache` but not a check's `files`. Where both packages can tell, config speaks, because it can often give the right spelling. The entries that a check's `files` accepts and `setup` refuses were accepted before and are not malformed. git tracks nothing inside its own `.git`, and `~/a` matches only in a folder that is really named `~`, so an including entry written by mistake is refused when files are selected. An exclusion may match nothing, so `!~/a` written by mistake is not noticed.
- **A list that only excludes** is a fault of its own, reported as well as a malformed exclusion in it, such as `!a**`. A lone `!` and an exclusion that config refuses, such as `!/a` in `setup`, count as exclusions too, because correcting them does not make the list include anything. The list is not judged while it holds an entry that may turn out to include something. One is `!!a`, which may be meant as `\!a`, a file whose name starts with `!`. The others are an entry that cannot be read and one that config refuses and that does not start with `!`.

## The setup cache

The entries of `setup.cache` go through the same rules. What `pattern.Compile` refuses is about how a pattern is written, not about what it is matched against, and nothing it refuses is needed to name a folder. A slash at the end, as in `dist/`, is accepted.

## For the pull requests that follow

- **Whether a pattern matches a file is not checked here.** It cannot be known from `womm.yml` alone. `Select` reports it where the files of the snapshot are known, along with a list whose exclusions cancel everything it includes.
- **The setup cache must settle what it matches against.** Patterns cover the files beneath a folder, and `node_modules/` and `node_modules/**` do not match the path `node_modules` itself. Matching the paths of folders alone would find nothing for them, and an empty cache would be saved without a word. It must match the paths of files, or treat a pattern that covers everything beneath a folder as naming that folder. It must also decide what an exclusion inside a cached folder does, what happens when an entry matches nothing after the install, and what `node_modules/` means when `node_modules` is a symbolic link. Two entries are accepted here that it must judge: `**`, which means the whole tree, tracked files included, and a list whose exclusions cancel everything, such as `["a", "!a"]`.
- **A pattern may hold a character that cannot be seen,** such as U+200B or U+2028, though no line break. So `--dry-run` and every message must quote the patterns they show. The fingerprint must record the length of each pattern before its text all the same, so that two different lists can never look the same, whatever is accepted here.
- **The lists in `Config` are read only.** Later code must not join, sort or edit them in place, because the fingerprint, the selection and the output must all see what the file says.

## Added 29 December 2026: small refusals and suggestions

### What is refused

- **A file listed twice under `copy`** is an error on the second entry, which names the line of the first. Two entries are the same file when they are the same text once every needless `.` and `/` is gone, so `a/b` and `./a//b` are, and the second gets this one message and not another about its spelling. The file alone cannot show that a disk takes two names for one: names that differ only in capitals or in Unicode form are accepted here. On such a disk `internal/copyfiles` refuses the second of them during the run, and on any other disk both are copied.
- **Control characters in a check's `files`,** as in every other path and pattern. They are the characters of Unicode category Cc: U+0001 to U+001F, which include the tab, the line feed and the carriage return, then U+007F, and U+0080 to U+009F. U+0000 has its own message for all text. git can track a file with such a name, and a check that depends on one can select it with a wildcard, such as `a?b`. Other characters that cannot be seen, such as U+200B, are accepted, and messages show them as escapes.
- **Config speaks, and not `pattern.Compile`.** It names the real fault. The advice of `pattern.Compile` on white space at the end is to put a `\` before it, and a tab or a line break would still be refused after that.

### What a message suggests

- **A spelling is offered only if womm accepts it.** Before a message says `Write it as` or `Did you mean`, the text goes through the check that the entry itself goes through. When it fails, as `a/b**` does for `a//b**`, the message only says what to remove, and the next fault shows once that is done. The check is of the value alone: a suggested name of a check or a port may already be used by another one, which is then reported.
- **It means what the entry meant.** `./!a` in `setup.files` names a file called `!a`, so the suggestion is `\!a`. In `copy` a `!` is part of the name, so there it is `!a`. If that spelling cannot be offered, the message says to escape the `!`, because removing the `./` alone would turn the entry into an exclusion. `./a/` and `a/.` keep a slash at the end, because without it a pattern also covers a file. In `copy` an entry that ends in `/` or `/.` is a folder and is refused as one.
- **A time with no unit** gets the three spellings with a unit only if each of them is a time that womm accepts. `9999999h` is too long, so the message then says that the unit is missing and that the number is too large for hours.

### How an entry is shown

- **An entry respelt for the user to write** follows `Write`, `Write it as` or `Did you mean`. It is always whole and in the double quotes of YAML, so it can be copied into the file as it stands, quotes included. When the text would not be the same without its quotes, the message says to copy them too: `a #b` would silently become `a`, and `!a`, `*` or `0` would be refused. YAML itself decides that: womm loads the value without its quotes, as an item after `- ` and as one in square brackets. One form for all entries is simpler than one for each kind of quotes, and only double quotes can hold every character. A time with its unit needs no quotes and has none. The fixed advice of `pattern.Compile`, such as to write `\!`, shows a piece of an entry and is not covered by this.
- **A value longer than 100 characters is never offered.** Part of it would be wrong to copy, and all of it would bury the message. The message then says what to change instead.
- **Any other value shown is a description** of what the file holds, and not something to write. It is cut after 40 characters, and `...` before the closing quote marks the cut. The cut moves back so that it does not fall between a `\` and the character it belongs to, or before a combining mark. A text that begins with a very long run of combining marks is therefore shown as `...` alone.
- **An address in any place** can hold a password. A text with `://` is therefore shown as `config.ShowAddress` shows it: with `***` for its user unless that is `git`, or not at all when womm cannot tell where a secret would stand, as with two addresses in one text. A whole command with an address in it is not shown either. Nothing made from such a text is offered.
- **No message is longer than 3,381 characters,** not counting the place in front of it, whatever the file holds. That is the one about a long cycle of `needs` in which each name shows 40 characters that take ten to write, such as U+E0001. In ordinary text messages are far shorter.
