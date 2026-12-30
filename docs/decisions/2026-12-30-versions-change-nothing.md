# A `versions` command changes nothing that womm made

30 December 2026

These choices add to sections 7 and 8 of the [build plan](../plan.md) and to the notes on [the commands of a run](2026-12-29-engine-commands.md) and on [what a run tests](2026-12-29-what-a-run-tests.md). They do not change a decision in the plan. The rule behind them is that womm never gives a false pass.

## What went wrong

A `versions` command could change a file of the commit, setup could build from the changed file, and setup could then put the file back. Every later comparison found the files as they were, and the checks passed on something that the commit does not hold. With `setup.cache` the result was also saved. The next run restored it and passed too, although no `versions` command changed anything any more. Without a cache the first run passed in the same way, also before there was one.

## What womm does

- **When every `versions` command has passed, and before anything else runs, womm compares the files of the commit and the `copy` files with what it made.** If one differs, or cannot be compared, the run ends. Nothing else runs, and that includes `after`, because `before` has not begun.
- **The exit code is 4** and not 1. Like a `versions` command that fails, this says nothing about whether the project's checks pass.
- **With and without a cache,** and again when the commands run a second time because a cache could not be used. The cache stays as it is, because nothing has been restored from it yet.
- **Without a `versions` command there is nothing to compare,** and womm does not.
- **The files of the commit come first.** If any of them differs, the `copy` files are not looked at, because the run ends anyway. Of the `copy` files only the first that differs is named. A `copy` file differs in its content, in whether its owner can run it, or because something else has its place or that of a folder above it.
- **A folder of the clean copy that was moved or replaced** is such a change. womm removes only what is at the copy's own path, so the message then says that the copy that was moved still holds the `copy` files.

**Something that is left behind,** such as a folder that a tool makes when it is asked for its version, does not end the run. womm made nothing there that could have changed. The checks run, and no setup is restored or saved, as [before](2026-12-29-what-a-run-tests.md#the-setup-cache).

## What is shown

- **On standard error** and in `error` of `--json`: that the clean copy was no longer as womm had made it, which files differ and how, and that the `versions` command has to be corrected. womm cannot tell which one it was if there are several.
- **In the summary** the `versions` commands have passed, everything after them was "not started, because files changed or could not be compared", and the verdict says the same of everything after the `versions` commands.
- **In `--json`** `result` is `could_not_run` and the state of all that did not start is `unverified`. `changes` stays empty, because it is for changes that count against the project.
- **`engine.Record.Err`** is an `ErrTouched`. After a stop during the comparison the run is interrupted, with exit code 130, whatever the comparison found.
- **`engine.Record.Touched`** has the same as data: the changed files of the commit as entries, or the path of the `copy` file in a field of its own. A `copy` file is not of the commit, and womm says only that it differs and not how, so it is no entry. The advice about a copy that was moved is given for what stands there, and not for what the text says.

## A changed file after a restore

The files are now compared just before a restore if there is any `versions` command, and nothing else has run in the clean copy if there is none. Between that comparison and the one after the restore, only womm itself works there. So a file that differs then was changed by the restore, and the message says so again. The one exception is another program that changes the clean copy at that moment, such as a process that a `versions` command started and that left its process group. womm cannot tell that apart. After a restore that costs the cache and one setup, and is never a false pass. During setup it can be one, as the last section says.

## What it costs

One more reading of every tracked file and every `copy` file, in each run with a `versions` command. On Linux, with 50,000 files of about 2 KB and one `versions` command, the median of seven runs went from 0.64 to 0.91 seconds. Without a `versions` command there was no difference.

A stop ends the comparison of the tracked files at once. The `copy` files are read to their end first, as before a save, because they are few and small in almost every project.

## What stays open

- **Changes inside `.git`** of the clean copy are not seen, but for HEAD, which must still name the commit. So a false pass is still possible, and can still be saved: a `versions` command changes only the index or adds a tag, and setup builds from what `git show :path` or `git describe` then says. With `setup.cache`, later runs restore the result, although nothing is changed any more.
- **A process that left its process group** can outlive the `versions` command that started it. It can change a file after the comparison, while setup reads it, and put it back before the next one. Nothing notices, and what setup made of it is saved too.
- **Changes outside the clean copy** are not seen, such as in the home folder or in a tool's own cache. Nor are they after any other command.
- **What a `versions` command does and undoes itself** cannot be seen, and changes nothing for what follows.
- **Setup and `before`** can still change a file, use it, and put it back. What the checks see then comes from commands that the commit itself names, with the files of the commit, and is the same in each run.
