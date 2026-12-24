# Files patterns

24 December 2026

These choices settle what "in the style of `.gitignore`" means in section 6 of the [build plan](../plan.md). None of them changes a decision in it. They apply to a check's `files`, and to `setup.files` and `setup.cache`. Where git and safety pull apart, a pattern that could be misread is refused with an error.

## What a pattern means

- **Anchoring:** every pattern starts at the repository root. `package.json` is the root file only, and `**/package.json` is a file of that name at any depth, the root included. The same goes for wildcards: `*.go` is only the Go files at the root, and `**/*.go` is all of them.
- **Folders:** a pattern that matches a folder covers every file beneath it, for including and excluding patterns alike. This holds for wildcards too, so `src/*` also covers `src/a/b.go`.
- **Trailing slash:** `src` covers a file named `src` or everything beneath a folder of that name. `src/` and `src/**` both cover only what is beneath the folder. A submodule or a symbolic link is a single entry in git and not a folder, so `src` matches one and `src/` does not.
- **`*`** matches any run of characters within one name, including none. **`?`** matches exactly one character. Neither matches a `/`, and both match a dot at the start of a name.
- **`[...]`** matches one character from a set: `[abc]`, `[a-z]`, or anything else with `[!a-z]` or `[^a-z]`. It never matches a `/`. A `]` that comes first, and a `-` that comes first or last, stand for themselves.
- **`**`** is valid only as a whole segment, between slashes or at either end. At the start or in the middle it matches any number of folders, including none. At the end it matches everything beneath.
- **Backslash:** `\` makes the next character literal, inside `[...]` too. `\!important` is a file whose name starts with `!`, and `\*` is a star.
- **Everything else is literal,** including `#`, `{` and `}`. There is no `{a,b}` alternative, as in git.
- **Characters:** a character is one Unicode code point. A byte that is not valid UTF-8 counts as one character. Names are compared exactly as git stores them, and nothing is normalised. An `é` stored as `e` and U+0301 is two characters, so `docs/?.md` does not match `docs/é.md` stored that way, and a pattern typed in one Unicode normal form does not match a name stored in the other.
- **Case:** matching is always case-sensitive, on every file system, because it works on paths as git stores them.
- **Order:** the last pattern that matches a path decides. A path that no pattern matches is not selected, so a list of only excluding patterns selects nothing.

## What is refused

An empty pattern, a bare `!`, more than one leading `!`, a leading `/`, a doubled `/`, a segment that is `.` or `..`, a `**` mixed into a segment (`a**b`, `***`), `**/` at the end, white space at the end unless a backslash comes before it, a backslash at the end or before a `/`, an unclosed `[`, a `/` inside `[...]`, a range that runs backwards, a named class such as `[[:alpha:]]`, and a NUL character. Every malformed pattern in a list is reported at once.

## Differences from git

A pattern that womm accepts matches what git would match for the same pattern written with a leading slash, on its own in a `.gitignore`, except as listed here. The tests compare the two.

- **Anchoring:** git matches a pattern with no slash, or only one at the end, at any depth. This is the difference most likely to cause harm: someone used to `.gitignore` may write `*.go` for every Go file, and if one Go file sits at the root, the pattern matches it and nothing warns that the rest are left out.
- **Including again:** in git, a file cannot be included again once its folder is excluded, so `!` has no effect there. Here the last matching pattern always decides.
- **Excluding a folder:** in git, `!src` does not undo an earlier `src/*.go`. Here it covers everything beneath `src`.
- **Characters:** in git, `?` and `[...]` match one byte. There, listing `docs/?.md` would silently leave out `docs/é.md`, and a pass could then be reused after that file changed.
- **Case:** git ignores case when `core.ignorecase` is set, which it usually is on macOS.
- **`#`** at the start is literal here and a comment in git, because a YAML list already has comments.
- **Refused here and accepted by git:** a leading `/`, which is ordinary in a `.gitignore` and only repeats what womm always does, repeated `!`, a `**` mixed into a segment (git reads it as `*`), `**/` at the end (git matches only folders, so files directly in the folder would be left out silently), named classes, and spaces at the end (git drops them). git also accepts several other malformed patterns, which then never match or match almost nothing.

## Matching nothing

- **Two faults, one error:** selecting files fails when an including pattern matches no file, and when the list as a whole selects none. Either way no files are returned, so a check cannot come to depend on nothing unless the caller ignores an error. This settles what the note on [config validation](2026-12-24-config-validation.md) says pattern matching still owes: a list whose exclusions cancel everything it includes, such as `["a", "!a"]`, is an error.
- **An including pattern is unmatched when it matches no file at all.** One whose matches are all excluded by later patterns is not unmatched, because it is not a typo.
- **When both faults are present, both are reported.** They can have separate causes, as in `["a", "!a", "typo"]`, and the caller can still choose to show only one. The error's own text leaves out the second when no including pattern matches a file, because correcting those patterns is then what helps.
- **An empty list selects nothing, so it is an error too.** Where validation gives an empty or absent list another meaning, such as every file for a check with no `files`, the caller acts on that meaning and does not match patterns at all.
- **`womm.yml`** is treated as if it were not in the repository unless an including pattern is exactly `womm.yml`. So `*.yml` in a repository whose only such file is `womm.yml` is an error, not a dependency that is silently dropped. That error has its own message, which says that the pattern matches only `womm.yml` and to write that name instead. Once listed by name, the usual order applies, so a later pattern can still exclude it. The caller chooses whether this rule applies.

## For the pull requests that follow

- **The user documentation must lead with anchoring:** `*.go` selects files at the root only, silently when one is there. `--dry-run` should show how many files each pattern selects, which makes this visible.
- **The user documentation must carry the limit on Unicode forms.** A name written out in the wrong form is reported as unmatched. A wildcard that misses one name but matches other files is not.
- **The setup cache must decide which paths it matches.** This package expects the paths of files. `node_modules/` matches every path beneath that folder but not the path `node_modules` itself, so passing in folder paths would find nothing for it.
