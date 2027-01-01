# Config validation

24 December 2026

These choices add to section 6 of the [build plan](../plan.md) and follow the note on [config parsing](2026-12-24-config-parsing.md). None of them changes a decision in the plan.

- **`version` is required** and must be `1`. When it is missing, the message says to add `version: 1` and any other problems are reported with it.
- **A file for a newer womm:** when `version` is above 1, or `requires` asks for a newer release than the one running, only those errors are reported. The rest of the file may be right for the womm it was written for.
- **Release or development build:** a womm whose version is exactly `vX.Y.Z`, with or without the `v`, is a release. Any other version, such as a pseudo-version, a pre-release or one ending in `+dirty`, is a development build and satisfies any `requires`. `RequiresUnchecked` is then true, on `Config` and on `ParseError` alike, so that the command line can say so whether or not the file has errors. A malformed `requires` and an unknown `version` are errors for a development build too.
- **Check names** start and end with a letter or digit and are at most 64 characters long. A name that starts with a dash would look like a flag on a command line.
- **`needs`:** a check that needs itself and a name listed twice are errors. An advisory check may need any check.
- **`files` on a check** may not be empty, and may not hold only entries that start with `!`. Both would mean that the check depends on nothing, so its pass would fit every commit. `setup.files` may not hold only such entries either, with or without `setup.cache`, and may not be empty when `setup.cache` is set. The same applies to a `setup.cache` that is not empty: with only exclusions, womm would save an empty cache and a later run would skip the install. An empty `setup.files` with no cache is accepted and means the same as leaving it out, and so does an empty `setup.cache`.
- **Variable names** use letters, digits and underscores, and do not start with a digit. `WOMM` itself is refused along with every name that starts with `WOMM_`, because womm sets it. Names are case-sensitive.
- **Paths:** besides absolute paths and `..`, a path that starts with `~/` is refused, because womm would look for a folder named `~`. So are control characters, and a needless `.` or `/`, as in `./a` or `a//b`: patterns are matched as text, and `./a` could quietly match nothing. The repository root itself is refused, `dir: .` included, since leaving `dir` out means the same.
- **Exclusions:** in `setup.files` and `setup.cache`, one `!` at the start is set aside and the rest follows the same path rules. In `copy` and `dir` a `!` is part of the name.
- **`.git`:** a path in `copy`, `dir`, `setup.files` or `setup.cache` may not be `.git` at the repository root or anything inside it, in any mix of capitals, because macOS does not tell them apart. A `.git` that was copied in or restored could hold an old HEAD, and a `uses_git` check would then pass for the wrong commit.
- **A slash at the end of a path** means a folder. It is an error in `copy`, which takes files. It is also an error in `dir`, which is always a folder, so that a folder has one spelling and a change of spelling cannot look like a change of check. It is accepted in `setup.files` and `setup.cache`, where it is part of the pattern.
- **`parallel`** has no upper limit.
- **`repo`** uses only the characters GitHub allows, and the owner may not start with a dash. A full address or a name ending in `.git` is refused with the short form as a suggestion.
- **`base`** follows git's own rules for a branch name. `@` is refused because git reads it as HEAD, and a name that starts with `refs/` because it is almost always a full reference written by mistake. `None`, `NONE` and other capitals are refused with a question whether `none` was meant.
- **`ports` names** start with a lowercase letter and use lowercase letters, digits and underscores. A dash cannot be part of a variable name, and refusing capitals means that two ports can never share a variable.
- **The character U+0000** is refused in any text. Quoted YAML can produce it with `\0`, and no command, path or variable can hold it.
- **Number of problems:** at most 50 are reported in one run, the first in file order, followed by a line that says how many more there are. This amends the parsing note, which says that every problem is reported in one run.
- **Names that cannot be read:** when the name of any check cannot be read, an unknown name in `needs` is not reported, because it may be that check. Nor is one that matches the name suggested for a misnamed check, such as `lint` when a check is named `Lint`: correcting that check solves both.

## For the pull requests that follow

- **Pattern matching still owed** an error for a `files` list whose exclusions cancel everything it includes, such as `["a", "!a"]`. Validation cannot see that without matching patterns. The note on [files patterns](2026-12-24-files-patterns.md) settles it.
- **The `.git` at the repository root is never touched** by saving or restoring a cache, or by copying files in. Patterns such as `**` and `**/.git` can match it, and the file alone cannot show that, so the code that does the work must leave it out. A `.git` in a folder below the root is ordinary content, because some tools keep git checkouts inside their build folders.
- **`parallel` may be any number,** so nothing may be sized by it without a bound of its own.
