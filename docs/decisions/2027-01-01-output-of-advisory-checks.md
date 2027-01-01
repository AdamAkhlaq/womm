# The output of advisory checks

1 January 2027

These choices add to section 8 of the [build plan](../plan.md), "Advisory checks", and follow the notes on the [pass store](2026-12-30-pass-store.md), on [saving passes](2026-12-31-saving-passes.md) and on [cleaning output](2026-12-30-cleaning-output.md). None of them changes a decision in the plan, or what a tick means. They describe what the record of an advisory check holds beside its result, so that a later run can show a review again without running it again.

No result is reused yet, and nothing reads the output yet. It is saved now because the record of a check changes with it. Otherwise the first womm that reuses results would find none that it can use, or an old review without its text.

## What is kept

- **The output of an advisory check is in its record,** whatever its exit code. That of a blocking check is never in one: its record says `null`. A failed blocking check is not reused, and nobody asks for the output of one that passed.
- **An advisory check that fails is still not recorded.** The run discards such a result, as before, and `Find` refuses everything that did not pass. What the record can hold is ready for the day when that changes.
- **The end of the output, and at most 200 lines and 60,000 characters of it.** The comment shows no more than 200 lines of an advisory check and has fewer than 60,000 characters as a whole. If one line alone is longer, its end is kept. The record says whether there was more.
- **If there is no output, the record says why,** in one of four fixed words:
  - `unknown secrets`: a `copy` file could not be read for its secrets. Nothing is cleaned then.
  - `too hard to search`: the search for secrets gave up.
  - `log not read`: the log could not be read.
  - `last line too long`: the last line alone has more than the 1,048,576 characters that womm searches.
- **An empty text without one of these** means that the check printed nothing, or nothing that can be seen. If there was more before it, the record says that too.
- **Nothing that was not cleaned is ever in a record,** also with `comment.excerpts: always`. So with a `copy` file that is not `KEY=value` lines, the comment of the run itself shows the output, and the comment of a later run that reuses the result says that it is left out. The log on the machine still has it, as long as it is kept.

## How it is cleaned

- **Once when it is saved,** with the secrets of the run that the check was in, and **once more when it is shown,** with those of the run that shows it. The first keeps them from the disk. The second finds what only the later run knows, such as the GitHub token, which womm asks for after the checks, or a variable in `env.inherit_untracked` that is new or has a new value.
- **The whole path of the home folder is in the file.** A secret can have that path in it, such as `/home/al/keys/private`. If it were already `~/keys/private`, a later run that learns of this secret would not find it. The second cleaning shortens the path after its search for secrets. So the user's name can be in this file, which only that user can read. A comment has it only where the cleaning misses it: where a control character stood right behind it, as below, and in the [forms of a path that stay](2026-12-30-cleaning-output.md#paths), such as `/home//al`.
- **The path of the clean copy is shortened when it is saved.** Another worktree can reuse the result, and its clean copy has another path.
- **The cleaner is made when the first advisory check of a run is saved,** because that can take a second and 230 MB. All checks of the run share it, and it goes when the commands are over. A run without an advisory check makes none. If womm begins again in a second clean copy, that one has a cleaner of its own, with the `copy` files as they were then.

**What can stay readable:** the second cleaning sees only what the first one left, and misses some things that a single cleaning with all secrets would find. Nothing that the first run knew is among them.

- **A secret in a secret.** If a secret that only the later run knows has one in it that the first run knew, the first has been replaced by its name, and the rest of the longer one is not found. Of `very-long-start-of-it-hunter2hunter2`, the text has `very-long-start-of-it-[PASS]`. The secret that was known then is gone in any case. The same can happen to a GitHub token with another secret in it.
- **What a control character showed.** The first cleaning takes out colours, NUL characters and backspaces, and the second would need them. Three things are known:
  - Of the output of `env -0`, one cleaning makes `HOME=~PATH=/bin`. Two make `HOME=/home/aliciaPATH=/bin`, because nothing separates the home folder from the next variable any more.
  - After a colour that begins right behind the home folder, the text has `/home/aliciafoo`. So the user's name can come into a comment, when a check prints it like that.
  - A secret that only the later run knows, printed with every character struck over, stays as doubled letters, such as `hhuunntteerr22`.

A secret that only the later run knows needs a variable in `env.inherit_untracked` that has a new value or was not listed there before, or a GitHub token. A new value in a `copy` file or in a variable of `env.inherit` is another fingerprint, so the old result is not found. A test shows that on real runs.

**What the cleaning does not find** in a log, it does not find here. The list is in the note on [cleaning output](2026-12-30-cleaning-output.md#what-is-not-found).

## Who can get at the text

- **Only cleaned output can become one.** `passes.KeepOutput` takes a `clean.Output`, which only a cleaner makes.
- **`Output.Clean` is the only way to the text,** and it needs a cleaner. For an output that was left out it returns an error, so that nobody takes it for an empty one.
- **Nothing that prints a record shows the text,** and nor does `json.Marshal`. It is behind a function, as the secrets of a run are. Only the store writes it, in a form of its own.

## Reading it

- **The record is of version 2.** One of version 1 is refused with "it is of version 1, and this womm uses version 2". It counts neither as a pass nor as a failure, and the check runs.
- **A record has at most 1 MiB.** It was 64 KiB. An output of full length takes 360 KB if JSON has to write each character with six.
- **An output that womm would not have written makes the whole record damaged:** more than the 200 lines or 60,000 characters, a text or the mark that it was cut beside a reason, or a reason that is none of the four. The check then runs. The same holds when it is saved, where it is a fault in womm.
- **The output has no part in whether a check passed.**

## What it costs

With 100 secrets, cleaning a log of 10,000 characters took 5 milliseconds, and one of 1 MiB with ordinary lines 0.5 seconds, on the Linux machine where this was written. It was not measured on macOS. A log that is made to be slow can take most of a minute, as the note on [cleaning output](2026-12-30-cleaning-output.md#how-a-secret-is-found) says. What needs this check waits for it, and so does the end of the run. The check also holds its place of `parallel` until then, so with `parallel: 1` the next check waits for it.

**A stop does not wait for it.** Otherwise Ctrl-C could seem to do nothing for that minute, and so could a second one. At the first, womm leaves the cleaning behind, and the attempt ends without a pass. So the check runs again next time, although it had passed. The plan lets checks that had finished keep their passes, but this one could only be saved without its output, as if that had been too hard to search. What is left behind uses nothing but what is in memory: the log was read before. It keeps the secrets there until it has finished or womm ends, which is soon after a stop.

## For the pull requests that follow

- **When failed advisory results are saved,** `attempt.Save` in `internal/run` has to say so in `Passed`. Today it is only called for a check that passed.
- **A record without an output is not one that printed nothing.** An advisory check finds one if it was a blocking check when it ran, or if a blocking check has the same fingerprint, because whether a check is advisory is no part of that. The comment then has to say that womm did not keep the output. `Record.Output` is nil then, also for an advisory check that passed, so whoever reads it has to check for that.
- **Clean before the text goes anywhere,** also to the terminal or to `--json`, with the cleaner of `Subject.Cleaner`.
