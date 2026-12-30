# Running the checks from the command line

29 December 2026

These choices add to sections 5 and 7 of the [build plan](../plan.md) and to the notes on [what a run tests](2026-12-29-what-a-run-tests.md) and on [womm logs](2026-12-29-womm-logs.md). The code is `internal/cli`.

## The command line

- **Until marking exists, `womm` without `--no-mark` does nothing** and exits with 2. The message says so. A run that looked like the finished `womm` and marked nothing would mislead.
- **A flag is given once,** and `--no-mark` takes no value. A base cannot be empty or start with a dash, which no branch does, so `womm --base --no-mark` is a mistake and not a base called `--no-mark`.
- **`parse` reads the arguments itself** and takes from the `flag` package only the list of flags. It knows which ones take a value, so a `--` that is one does not end the flags, and its messages write a flag as the user does, with two dashes. An on/off flag takes no value, also `--version` and `--raw`.
- **One dash works like two,** as it did from the start and does in other Go programs, so `-no-mark` runs the checks too. Nothing else does: `---no-mark`, `--no-mark=` and `--no-mark=true` are mistakes. Once `womm` marks, a spelling that is only nearly right must not decide whether it does.

## Stopping

- **The first SIGINT, SIGTERM or SIGHUP ends the run's context, and the second closes the channel that stops everything at once.** `Process.Stops` gives a run both, so tests need no signals. Two identical signals in the same instant can arrive as one, because the system merges them.
- **A third does nothing more.** None of these signals ends womm while its clean copy, which can hold secrets, is there. After the second, the message says that `kill -9` ends womm and that the next run removes the copy.
- **SIGQUIT, which Ctrl-\ sends, is not caught.** Like `kill -9`, it is a way out that asks nothing of womm. It ends womm at once with exit code 2 and a trace of what the program was doing. `after` does not run, a check that was running goes on, and the clean copy stays with the `copy` files in it until the next run in the same folder removes it.
- **A second SIGHUP alone does not count as the second signal.** The maintainer decided this on 29 December 2026. A terminal that closes can send it twice, once by the system and once by the shell, and `after` would then be cut short.
- **A SIGHUP or SIGINT that was ignored when womm started stays ignored,** as SIGHUP is with `nohup`. A SIGTERM that was ignored still stops the run, because Go reports only the other two as ignored.
- **SIGPIPE is caught and does nothing until womm exits.** To ignore it would pass that on to every command of the project. The exit code is about the checks, also when nobody reads the summary. Another error in writing the summary is shown on standard error and changes no exit code.
- **What is printed during a run is printed on the side,** so a reader that takes nothing cannot keep womm from hearing a signal. Once the lock is given up, and the copy is gone unless `--keep` leaves it, signals end womm as they do any program, and only then does it wait for its output.
- **Any stop is exit code 130,** also one that comes after the last check had passed and before womm let go of the signals. The message names the signal. An error that came from the stop itself is not shown, unless something may still be running.

## What is printed

- **The verdict is the last thing on standard output** but for what `--keep` adds, and says that nothing was marked because of `--no-mark`. Every error and warning goes to standard error, after the run.
- **A failure says how many checks did not pass,** and not how many failed as in the plan's example, because it also counts and names those that never started. When a `versions`, `setup` or `before` command stopped the run, the verdict names that instead.
- **A failed `after` command** is a warning.
- **While a run goes on,** there is one line when a command starts and one when it is over, whatever standard output is. The terminal's live lines will replace `summary.progress`. At the end every command has its line again, in the order of the config, because checks that run side by side end in any order.
- **The header** names the branch and the commit. On the base branch it says no more, as in the plan. For a detached HEAD there is no branch, so it has the commit and "(HEAD is detached)". "contains main" means that the files are those of the branch alone.
- **The number of uncommitted files is left out.** `git status` can write to the project's index, and a run writes nothing into a project. It needs a way of asking that does not.
- **The output of a failed command** is its last 40 lines, for setup, `versions`, `before` and `after` as well. A failed advisory check has only its line, and the verdict names it. The lines can hold secrets that the command printed, such as the content of a `copy` file or an inherited variable. They are shown as they are, since they are on the user's own machine, as with `womm logs`. Removing secrets is for what goes to GitHub.
- **What changed in the clean copy** is listed above the logs, because a check that edits a tracked file can exit with 0 and have a log that looks like a success. If the copy itself was removed or replaced and there are `copy` files, womm says that they may lie where a command moved it. It does not say so of a copy that can no longer be opened, because that one is still in its place and womm removes it. It says so whenever a comparison of the files finds the copy gone, whether a check, an earlier command or `after` moved it.
- **A moved copy goes unnoticed for now** when nothing compares the files after the move: when the run was stopped, whoever moved it, when `after` moves it and the files had changed earlier, or when a `versions`, `setup` or `before` command moves it and then fails. The clean copy will have to say so when it is removed, by asking whether the folder at its path is still the one that womm made.
- **The setup cache** has its words already, though no run uses one yet: `reused`, as in the plan's example, a line while setup is restored or saved, the reasons why it was not, and its warnings on standard error. `womm --json` should keep `restored` for setup apart from `reused` for a check, which will mean a saved pass.
- **Everything from the project is made visible** as in womm's messages, whatever standard output is, because the summary is womm's own text. `womm logs` gives the exact bytes.

## Keeping the clean copy

- **`womm --keep` leaves the clean copy in place once the commands have run,** whatever came of them, also after one stop or two. It changes no verdict and no exit code. Like `--no-mark`, it takes no value.
- **The path comes last,** after the verdict, because it is what the user needs next. It is on standard output, as part of the summary.
- **womm says that the copy holds the `copy` files,** if the config names any, with the secrets in them, and that the next run in the folder removes it. More exactly, it is the next run that gets as far as making its own copy, with or without `--keep`, so at most one copy is kept for a working folder. A run that ends earlier, such as with a mistake in `womm.yml` or a stop while it still reads the project, leaves the kept copy there, with the `copy` files in it, and does not say so. The lock is given up as after any run.
- **If the copy is gone from its place,** the summary says so and that womm does not remove one that was moved.
- **If something else is in its place,** womm does not call it the clean copy. It says whether that is a folder, a link or a file, without following a link, and shows the path. What is there stays until the next run. womm knows this if a comparison of the files found the copy replaced, or if what is there is no folder. Another folder that no comparison saw, such as one that a failed `before` command put there, still passes for the clean copy. The clean copy will have to say whether the folder at its path is the one that womm made.
- **The path is on one line.** A line break or a tab in it is shown as `^J` or `^I`.
- **If the run ended before its first command,** such as when a `copy` file is missing, nothing is kept: a copy that is not finished explains no failure. Standard error says so, after the reason. It does not if something is still at the path, such as what a second stop left, because the error or the warning about that has said so. An error from before the clean copy was begun, such as a mistake in `womm.yml`, stands alone.
- **A kept copy stays without a word if the output is lost,** because its path is the last thing printed: with `womm --no-mark --keep | head`, on a full disk, or when a signal ends womm while it waits for a reader after the commands. Only an error in writing is shown, on standard error. The next run removes the copy as always.
