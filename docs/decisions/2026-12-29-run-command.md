# Running the checks from the command line

29 December 2026

These choices add to sections 5 and 7 of the [build plan](../plan.md) and to the notes on [what a run tests](2026-12-29-what-a-run-tests.md) and on [womm logs](2026-12-29-womm-logs.md). The code is `internal/cli`.

## The command line

- **Until marking exists, `womm` without `--no-mark` does nothing** and exits with 2. The message says so. A run that looked like the finished `womm` and marked nothing would mislead.
- **A flag is given once,** and `--no-mark` takes no value. A base cannot be empty or start with a dash, which no branch does, so `womm --base --no-mark` is a mistake and not a base called `--no-mark`.
- **`parse` knows which flags take a value,** so a `--` that is one does not end the flags.

## Stopping

- **The first SIGINT, SIGTERM or SIGHUP ends the run's context, and the second closes the channel that stops everything at once.** `Process.Stops` gives a run both, so tests need no signals.
- **A third does nothing more.** This settles differently what the note on what a run tests proposed. womm never ends by a signal while its clean copy, which can hold secrets, is there. After the second, the message says that `kill -9` ends womm and that the next run removes the copy.
- **A second SIGHUP does not count.** A terminal that closes can send it twice, once by the system and once by the shell, and `after` would then be cut short.
- **A signal that womm was started without stays ignored,** as SIGHUP is with `nohup`.
- **SIGPIPE is caught and does nothing until womm exits.** To ignore it would pass that on to every command of the project. The exit code is about the checks, also when nobody reads the summary. Another error in writing the summary is shown on standard error and changes no exit code.
- **What is printed during a run is printed on the side,** so a reader that takes nothing cannot keep womm from hearing a signal. Once the copy and the lock are gone, signals end womm as they do any program, and only then does it wait for its output.
- **Any stop is exit code 130,** also one that comes after the last check had passed and before womm let go of the signals. The message names the signal. An error that came from the stop itself is not shown, unless something may still be running.

## What is printed

- **The verdict is the last thing on standard output,** and says that nothing was marked because of `--no-mark`. Every error and warning goes to standard error, after the run.
- **A failure says how many checks did not pass,** and not how many failed as in the plan's example, because it also counts those that never started.
- **A failed `after` command** is a warning.
