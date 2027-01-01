# The secrets of a run

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "Before any output is posted", and follow the note on [cleaning output](2026-12-30-cleaning-output.md). None of them changes a decision in the plan. They describe what `internal/run` keeps so that the output of a run can be cleaned before it is posted. Since 1 January 2027 `internal/cli` calls `Subject.Cleaner` for the pull request comment.

## What is kept

- **The contents of the `copy` files,** as they were written to the clean copy. Until now a run made their hashes and let go of the contents. Reading the files again later would not do, because they may have changed since the commands saw them.
- **The value of every inherited variable that the shell has,** from `env.inherit` and from `env.inherit_untracked`. The second kind is no part of a pass, but a program prints it as easily. The values of `env.set` are left out: they are in `womm.yml`, which anybody who can read the repository can read.
- **The paths of the clean copy and of the home folder.** Commands get the path of the clean copy with every link resolved. The path through the user's cache folder as it is set is hidden too, since on macOS a folder such as `/var` is a link. The home folder is `HOME`, as the commands get it, and the same with its links resolved. If `HOME` is empty or not a full path, there is no home folder to shorten.
- **The token is not kept.** Whoever posts gives it when it asks for the cleaner, and it is shown as `[GitHub token]`. No variable can have that name.

If womm has to begin again in a second clean copy, because a saved setup could not be used, what counts is what belongs to that copy. That is enough. The second attempt has a run id and logs of its own, and only its results are in the record, so no output of the first can reach a comment. The second copy also has the same path. But a `copy` file may have changed between the two, so the contents are those of the second.

**One kind of value is not known:** an old value of a variable in `env.inherit_untracked`. If setup writes it into a folder that is cached, and the variable then changes or is no longer set, the saved setup is still restored, because such a value is not part of its key. A check that prints that file then prints the old value, and womm does not hide it. The same variable in `env.inherit` has no such gap, because a new value means a new setup.

## Who can get at it

- **`(*Subject).Cleaner` is the only way out of the package,** but for the [output of advisory checks](2027-01-01-output-of-advisory-checks.md), which is cleaned before it is saved. It returns the cleaner, and the names of the `copy` files in which the cleaner cannot know every secret. It returns no value. Without a run whose commands could start it returns an error, so that nobody goes on with a cleaner that knows nothing.
- **What is kept is behind a function,** as in the cleaner itself. Go prints a function as an address, with every verb, and refuses to turn one into JSON. So nothing that prints or encodes a struct with the secrets in it shows them, and nor does an error made from such a text. A type with its own `String` or `Format` would not be enough, because Go does not call those for a field that is not exported.
- **The list of the shell's variables is as it was.** A `Subject` has always held it, because the commands need it, and to print a whole `Subject` with `%v` would show that list. Nothing does.

## How long it lives

- **From the moment the commands of a run can start until `Release`,** which is the end of womm. A new `Test` lets go of what the last one kept before it does anything else. A cleaner that was handed out keeps the values for as long as its caller holds it.
- **They are in memory only.** Nothing writes them to disk, to a log or to `--json`. A test looks for them in everything that womm prints, with and without `--json`, and in every file that it leaves in its folder. Of course a command that prints a secret itself still has it in its log on this machine, as the plan says.
- **The memory is not overwritten when womm lets go of it.** Go gives no promise about that, and the system could have moved the memory to its swap space before. The values are also in the user's own files and shell, so this adds no new place on the machine that others can read.
- **The size is limited** by what may be copied: 10 MiB for each file and 50 MiB for all.
