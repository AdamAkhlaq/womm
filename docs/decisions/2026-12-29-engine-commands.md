# Running a config's commands

29 December 2026

These choices add to sections 3, 5, 6 and 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/engine`, which runs the commands of a config in a folder that the caller has prepared, and records what happened. So far it runs everything but the checks, which it leaves "not started", so no run can pass yet.

## What runs after a failure

- **`after` runs once `before` has begun,** even if the first `before` command fails, because that command may have started a container by then. Section 6 of the plan says that it "always runs if `before` started". When the config has no `before`, that step still begins, and `after` runs. It does not run when a `versions` command or setup failed, or when the run was interrupted earlier.
- **Every `after` command runs,** also when an earlier one failed, because each may clear up something else. In every other step the first failure is the last command.
- **A failed `after` does not change the verdict.** Section 14 of the plan lists it among what must not block a tick: "A warning. Passes, tick and exit code are unaffected".
- **`versions` commands may take 5 minutes** each. The plan gives them no timeout, and none may run for ever, so they have that of `before` and `after`.

## The verdict

- **An interruption comes first,** because exit code 130 posts nothing. Then comes a failure that womm saw, and then anything that womm could not find out.
- **A failed `versions` command** gives exit code 4, as section 7 says, also when it timed out.
- **A command that womm could not start,** for example because the disk is full, gives exit code 4 and not 1. womm does not know that anything is wrong with the project, and exit code 1 will say so on GitHub.
- **A pass during an interruption is none.** A request to stop that comes while a command's leftovers are being stopped does not show in what `internal/command` returns, so the engine looks again.

## What is kept

- **Of a `versions` command's output, its SHA-256.** That is bounded and exact. A text cut short could make two outputs look the same, and the whole text is in the log. If the log cannot be read, the command has failed.
- **Progress goes to a channel,** and a result that finds it full is dropped. The engine never waits for a reader, and the record is the only complete account.

## For the pull requests that follow

- **Before calling `Run`,** the caller settles commands that survived a killed run, prepares the folder and starts the logs. Afterwards it looks at the context again before it marks anything, and shows every `Err`, whatever the state beside it: a process may still be running.
- **The checks** run between `before` and `after`, through `internal/schedule`. Each is verified before its result is told, in the `finish` function that `versions` already uses.
- **Signals:** the first cancels the context, and the second closes `StopNow`. The summary and `womm --json` read the `Record`.
- **The setup cache** goes around `setup.run` in `prepare`, and is saved before `before` starts.
- **Planning,** and with it `--only` and reuse, goes between `versions` and setup, as a function in `Input` that is given the hashes. It adds the states "reused" and "not selected".
