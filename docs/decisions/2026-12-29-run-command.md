# Running the checks from the command line

29 December 2026

These choices add to sections 5 and 7 of the [build plan](../plan.md) and to the notes on [what a run tests](2026-12-29-what-a-run-tests.md) and on [womm logs](2026-12-29-womm-logs.md). The code is `internal/cli`.

## The command line

- **Until marking exists, `womm` with none of `--no-mark`, `--wip` and `--only` does nothing** and exits with 2. The message says so. A run that looked like the finished `womm` and marked nothing would mislead.
- **A flag is given once,** and `--no-mark` takes no value. A base cannot be empty or start with a dash, which no branch does, so `womm --base --no-mark` is a mistake and not a base called `--no-mark`.
- **`parse` reads the arguments itself** and takes from the `flag` package only the list of flags. It knows which ones take a value, so a `--` that is one does not end the flags, and its messages write a flag as the user does, with two dashes. An on/off flag takes no value, also `--version` and `--raw`.
- **One dash works like two,** as it did from the start and does in other Go programs, so `-no-mark` runs the checks too. Nothing else does: `---no-mark`, `--no-mark=` and `--no-mark=true` are mistakes. Once `womm` marks, a spelling that is only nearly right must not decide whether it does.
- **`womm --only <check>` runs without `--no-mark`,** because the plan has it mark nothing. It can be given together with it, and "Not marked" then names `--only`, which alone is reason enough.
- **`--only` takes one name each time** and may be given again. The same name twice is accepted without a word, since it asks for nothing else. There are no lists with commas: a name has only lowercase letters, digits and dashes, so `--only a,b` is refused like any name that no check has, with exit code 2 and the names there are. An empty name, or one that starts with a dash, is a mistake too.
- **`womm --wip` tests the working files,** and has [a note of its own](2026-12-30-wip-runs.md).

## Stopping

- **The first SIGINT, SIGTERM or SIGHUP ends the run's context, and the second closes the channel that stops everything at once.** `Process.Stops` gives a run both, so tests need no signals. Two identical signals in the same instant can arrive as one, because the system merges them.
- **A third does nothing more.** None of these signals ends womm while its clean copy, which can hold secrets, is there. After the second, the message says that `kill -9` ends womm and that the next run removes the copy once whatever the checks started has ended.
- **SIGQUIT, which Ctrl-\ sends, is not caught.** Like `kill -9`, it is a way out that asks nothing of womm. It ends womm at once with exit code 2 and a trace of what the program was doing. `after` does not run, a check that was running goes on, and the clean copy stays with the `copy` files in it until the next run in the same folder removes it, which it does once that check has ended.
- **A second SIGHUP alone does not count as the second signal.** The maintainer decided this on 29 December 2026. A terminal that closes can send it twice, once by the system and once by the shell, and `after` would then be cut short.
- **A SIGHUP or SIGINT that was ignored when womm started stays ignored,** as SIGHUP is with `nohup`. A SIGTERM that was ignored still stops the run, because Go reports only the other two as ignored.
- **SIGPIPE is caught and does nothing until womm exits.** To ignore it would pass that on to every command of the project. The exit code is about the checks, also when nobody reads the summary. Another error in writing the summary is shown on standard error and changes no exit code.
- **What is printed during a run is printed on the side,** so a reader that takes nothing cannot keep womm from hearing a signal. Once the lock is given up, and the copy is gone unless `--keep` leaves it, signals end womm as they do any program, and only then does it wait for its output.
- **Any stop is exit code 130,** also one that comes after the last check had passed and before womm let go of the signals. The message names the signal. An error that came from the stop itself is not shown, unless something may still be running.

## What is printed

- **The verdict is the last thing on standard output** but for what `--keep` adds, and says that nothing was marked because of `--no-mark`, `--wip` or `--only`. Every error and warning goes to standard error, after the run.
- **A failure says how many checks did not pass,** and not how many failed as in the plan's example, because it also counts and names those that never started. When a `versions`, `setup` or `before` command stopped the run, the verdict names that instead.
- **A run with `--only` cannot be read as a pass of the project.** The verdict speaks of "selected checks", which are those that were named and those they need, and says how many checks were not selected, also if that is 0. It never has `LGTM`, which is for a run where every blocking check passed. Every check that was left out has its line, "not selected".
- **`womm logs` with the name of a check that was left out** says that the last run has no log of it and that `--only` may be why. It does not show the log of an earlier run.
- **A check whose result was reused** has the line `reused, same files as 2 hours ago`, as in the plan, and an advisory one `advisory, reused, same files as 2 hours ago`. The age is counted from when the check really ran up to when this run began, rounded down, in minutes, in hours up to two days, and then in days. A clock that was set back gives "less than a minute ago". The verdict says how many of the blocking checks were reused: `LGTM  4 checks passed (1 reused) in 9m 32s`. Nothing is reused yet: this is what will be shown.
- **A failed `after` command** is a warning.
- **Checks whose pass cannot be saved** are named in one warning, with the reason. The note on [saving passes](2026-12-31-saving-passes.md#what-a-user-sees) has the rest.
- **While a run goes on,** there is one line when a command starts and one when it is over. On a terminal, a [live line](2026-12-31-live-lines.md) takes the place of the first. At the end every command has its line again, in the order of the config, because checks that run side by side end in any order.
- **The header** names the branch and the commit. On the base branch it says no more, as in the plan. For a detached HEAD there is no branch, so it has the commit and "(HEAD is detached)". "contains main" means that the files are those of the branch alone.
- **The number of uncommitted files is left out.** `git status` can write to the project's index, and a run writes nothing into a project. It needs a way of asking that does not.
- **The output of a failed command** is its last 40 lines, for setup, `versions`, `before` and `after` as well. A failed advisory check has only its line, and the verdict names it. The lines can hold secrets that the command printed, such as the content of a `copy` file or an inherited variable. They are shown as they are, since they are on the user's own machine, as with `womm logs`. Removing secrets is for what goes to GitHub.
- **What changed in the clean copy** is listed above the logs, because a check that edits a tracked file can exit with 0 and have a log that looks like a success. If the copy itself was removed or replaced and there are `copy` files, womm says that they may lie where a command moved it. It does not say so of a copy that can no longer be opened, because that one is still in its place and womm removes it. It says so whenever a comparison of the files finds the copy gone, whether a check, an earlier command or `after` moved it.
- **A moved copy goes unnoticed for now** when nothing compares the files after the move: when the run was stopped, whoever moved it, when `after` moves it and the files had changed earlier, or when a `versions`, `setup` or `before` command moves it and then fails. For that, its removal would have to ask whether the folder at its path is still the one that womm made. Since 30 December `Identity` [can tell](2026-12-28-clean-copy-folder.md#whether-it-is-still-womms-folder), and womm asks it when a copy is kept or its removal fails, but not when the removal succeeds.
- **The setup cache** has words of its own: `reused`, as in the plan's example, a line while setup is restored or saved, the reasons why it was not, and its warnings on standard error.
- **Everything from the project is made visible** as in womm's messages, whatever standard output is, because the summary is womm's own text. `womm logs` gives the exact bytes.

## What git and filters print

git can report success while a filter failed that is not required, and then a file is in the clean copy as it is stored. So womm shows what they printed to standard error while it wrote the files, as a warning, on standard error and in `warnings` of `--json`.

- **It is introduced as what git or one of its filters printed,** because womm does not judge it. A filter that prints a line each time gives this warning in each run. `run.PrintedError` marks it, so nothing is added to the text, such as a full stop.
- **It changes no result.** It comes also if the run ends later without a command, such as when a `copy` file is missing. If womm has to make a second copy, the same text is shown once.
- **It cannot drive a terminal.** The [rule for messages](2026-12-29-womm-logs.md) holds: what cannot be printed is shown as U+FFFD, a tab becomes a space, and that whether or not standard error is a terminal. git keeps only the last 1,024 bytes for womm.
- **Secrets in it are not hidden,** as in the output of a failed command. They are removed only from output that goes to GitHub or is saved with a result, and this warning is neither. It is not in a log, so `womm logs` does not show it.

## Keeping the clean copy

- **`womm --keep` leaves the clean copy in place once the commands have run,** whatever came of them, also after one stop or two. It changes no verdict and no exit code. Like `--no-mark`, it takes no value.
- **The path comes last,** after the verdict, because it is what the user needs next. It is on standard output, as part of the summary.
- **womm says that the copy holds the `copy` files,** if the config names any, with the secrets in them, and that the next run in the folder removes it. More exactly, it is the next run that gets as far as making its own copy, with or without `--keep`, so at most one copy is kept for a working folder. A run that ends earlier, such as with a mistake in `womm.yml` or a stop while it still reads the project, leaves the kept copy there, with the `copy` files in it. The lock is given up as after any run.
- **A run that ends before its first command says what is at the path,** if something is, with or without `--keep`: what an earlier run kept, or what is left of a copy that could not be removed. It says that this can hold `copy` files and any secrets in them, and not which run it is from, because womm does not know that here. If a warning of the run already says what could not be removed there, such as after two stops while the copy is made, womm says no more. `Outcome.ToldOfLeft` in `internal/run` tells it that, and no text is searched. To find the path after an error such as a mistake in `womm.yml`, it asks git once more where the project is.
- **It says nothing of a kept copy if it does not look or cannot find the path:** after a stop while it still reads the project, when another run holds the folder, because the copy is then most likely that run's, when git is not on `PATH`, when `HOME` is unset and so there is no cache folder, when `.git/HEAD` or `.git/config` is broken, and outside a repository.
- **This early look can go wrong in three ways,** which are still to be corrected:
  - It comes after signals are given back, and runs git without a time limit. If git hangs there, womm waits, and a signal then ends womm without an object. The error is on standard error by then.
  - It comes after the lock is given up. If another run starts in that moment, or if the lock file cannot be opened while another run goes on, womm does not say that the copy is in use.
  - After an old copy could not be removed, two messages disagree. The error says to remove the folder by hand, and the lines after it say that the next run removes it, although that run will most likely fail in the same way.
- **Whether what is there is the clean copy is asked of the copy itself,** when all commands have ended and before the lock is given up. `Identity` compares the folder at the path with [the one that womm made](2026-12-28-clean-copy-folder.md#whether-it-is-still-womms-folder), and `Outcome.Kept` has the answer: the path with "same", "gone", "other" or an error. `internal/cli` only words it. It no longer matters whether a comparison of the files saw a change.
- **If the copy is gone from its place,** the summary says so and that womm does not remove one that was moved.
- **If something else is in its place,** the summary says so, that womm did not make it, and whether it is a folder, a link, a file or a special file, such as a named pipe. It follows no link, so one that leads to the copy's new place is something else too. It shows the path, and says that what is there stays until the next run and that a copy that was moved is not removed where it is now. That word for the kind comes from a second look, after the lock is given up. If nothing is there any more by then, the copy counts as gone.
- **If womm cannot find out,** such as when a folder above may not be opened, it says only that and why.
- **The path is on one line.** A line break or a tab in it is shown as `^J` or `^I`.
- **If the run ended before its first command,** such as when a `copy` file is missing, nothing is kept: a copy that is not finished explains no failure. Standard error says so, after the reason, unless something is at the path. The same holds if womm began again because of a setup cache and ended before the first command in the second copy. An error from before the clean copy was begun, such as a mistake in `womm.yml`, says nothing of that.
- **A kept copy stays without a word if the output is lost,** because its path is the last thing printed: with `womm --no-mark --keep | head`, on a full disk, or when a signal ends womm while it waits for a reader after the commands. Only an error in writing is shown, on standard error. The next run removes the copy as always.

## One JSON object

- **`womm --json` prints one object on one line of standard output when the run is over,** and nothing else there. All that a run says without it, the summary included, goes to standard error in the same words.
- **There is an object for every run that was begun,** whatever came of it: also when `womm.yml` or the base is wrong, another run holds the folder, or womm was told to stop. Its `exit_code` is that of womm.
- **No object means that nothing was run or that nobody can say what came of it.** With exit code 2, the command line was wrong. Otherwise womm was killed, or standard output could not be written, which changes no exit code. Standard error says so when a write failed, as on a full disk, but not when the reader is gone or standard output was closed from the start. `womm --json --help` and `womm --json --version` print their text and no object. A script takes an object for complete only if it parses.
- **`version` is that of the shape,** now 1. Nothing has been released yet, so the changes made to the shape before the first release did not raise it. After that it goes up when a field goes away or changes its meaning. A new field or a new value does not change it, so a script passes over what it does not know. The plan does not protect the shape until 1.0, so until then it can change with any release.
- **Every field is always there,** and is `null` if it does not apply. Lists are empty and never `null`.
- **Text is that of womm's messages,** for people and not for comparing. What a script needs to decide on has a field or a fixed word of its own. Nothing in the object is the value of a variable, the content of a `copy` file or the output of a command of `womm.yml`, whose output `womm logs` shows. The exception is a warning with [what git or a filter printed](#what-git-and-filters-print).
- **Characters that could drive a terminal are escaped** as `\u001b` is, and a parser gives them back. A byte that is not UTF-8 becomes U+FFFD, the replacement character. Only a path or a message with one can have such a byte, and such a path no longer leads to the file.

| Field | What it holds |
|---|---|
| `result` | `passed` (0), `failed` (1), `invalid` (2), `not_marked` (3: the checks passed and the commit could not be marked), `could_not_run` (4) or `interrupted` (130) |
| `error` | Why the run came to no result, or with `not_marked` why there is no mark. `null` if the commands say it, as when one of `versions` failed |
| `marked`, `not_marked_reason` | `marked` is `true` only if GitHub has confirmed the tick, also if womm was stopped afterwards, and the reason is then `null`. Otherwise the reason is one of the words [below](#when-there-is-no-mark) |
| `status` | `success` or `failure` if womm has posted that and GitHub has confirmed it, and otherwise `null` |
| `account`, `repository` | Who posted or was to post, and where, as GitHub names them. `null` if womm did not come to ask, or got no answer |
| `pull_requests` | The numbers of those whose comment of this run GitHub has confirmed. If there are none, it is an empty list, or `null` if womm did not look through all open pull requests |
| `only` | The names that `--only` was given, each once. `null` for a full run. If it is not `null`, `result` and `exit_code` are about the selected checks alone and not about the project, also if every check was named |
| `run_id`, `started`, `duration_ms` | `null` if no command was reached. Times are in UTC, and durations in whole milliseconds |
| `womm_version` | What `womm --version` prints after the name |
| `tested` | What was tested, or was to be. The full hash of the commit at HEAD, its branch, the hash of the tree that was tested, and whether that is the commit's own. `base_commit` is what the base was then, and `base_stale` says that it could not be fetched. `base_unused_reason` is `detached`, `no_base`, `on_base` or `wip`, or `null` if the base counted. With `wip` the [working files were tested](2026-12-30-wip-runs.md) and not the commit. After a mistake in `womm.yml` or a merge conflict, the commit is there, and whatever womm does not know is `null`. `tested` itself is `null` after any other error that ends the run before womm has settled what to test. For some of these womm does know the commit: one with Git LFS files or a submodule, a base that could not be fetched, or no shared history with the base |
| `commands` | All commands of the config, in its order: `versions`, `setup`, `before`, the checks, `after`. `kind` is one of these, or `check` |
| `changes` | What no longer matched the commit in the clean copy, as described below |
| `changes_omitted` | How many more changes there were. A comparison names at most ten |
| `setup_cache` | `restored` and `saved` are `true`, `false`, or `null` if it was not tried. `false` comes with a reason, with one of the `warnings`, or with the `error` of the `setup` command if a restore went wrong. After a stop it can come alone. If a cache could not be used and womm began again, this is about the second time |
| `warnings` | What standard error warns of |
| `kept_copy` | With `--keep`, the path of the clean copy, and only if the folder that womm made is there. Otherwise `null`: if nothing is there, something else is, or womm cannot find out. In the last two cases `warnings` says so, with the path |

A command has the `name` that `womm logs` takes, if `has_log` is true. Its `state` is `passed`, `failed`, `timed_out`, `blocked` (`blocked_by` names the command), `interrupted`, `unverified` (files changed or could not be compared), `not_started`, `not_selected` for a check that `--only` left out, `restored` for a setup that came from the cache, or `reused` for a check that did not run because the pass of an earlier run counts. A reused check has `null` in `started`, `duration_ms` and `exit_code`, because it did not run in this run. Its `reused` says when it really ran (`started`), for how long (`duration_ms`) and the `commit` that was tested then, and is `null` for every other command. `exit_code` is `null` if the command did not run or did not end by itself. `signal` is the number of the signal that ended it, and `signal_name` its name, such as `SIGKILL`, because some numbers differ between Linux and macOS. The name is `null` for a signal that not every system has.

A change has these fields:

- **`path`** is that of the file in the commit, whole and unchanged, however long it is. It is `null` for the clean copy as a whole, and for a path that is not UTF-8.
- **`path_base64`** has the exact bytes of a path that is not UTF-8, in standard Base64 with padding, and is `null` otherwise. JSON holds only Unicode text, and Go's encoder puts U+FFFD in place of every other byte without a word. Two files could then have the same `path`, or a script could open a file that womm did not mean. If both fields are `null`, the change is one of the clean copy as a whole.
- **`change`** is `missing`, `other_content`, `executable`, `not_executable`, `other_kind` (such as a folder in place of a file), `other_target` (of a link), `changing` (while womm read it), `unreadable`, `other_commit` (of `.git/HEAD`, which a git command moved) or `removed_or_replaced` (the clean copy itself).
- **`when`** is `before_checks`, `during_checks` or `after_checks`. Only the last changes no result.
- **`text`** is the line of the summary. It quotes the path, and shortens one of more than 200 bytes in the middle, so it is for reading only.

All of these come from the [entries of the clean copy](2026-12-29-clean-copy-content.md) as data, and nothing is read out of a line. Only the commit of a merge conflict still comes from the text of the error. A field of its own in `internal/snapshot` can replace that without changing the object.

An example, with line breaks added:

```json
{
  "version": 1, "womm_version": "v0.1.0", "result": "failed", "exit_code": 1, "error": null, "marked": false, "not_marked_reason": "no_mark", "only": null,
  "run_id": "r1f0c2ab93d7e", "started": "2026-12-29T18:20:31.120Z", "duration_ms": 7312,
  "tested": {
    "commit": "3f9c2ab0c1d2e3f405162738495a6b7c8d9e0f12", "branch": "feature/login", "tree": "9d8c7b6a5f4e3d2c1b0a99887766554433221100", "own_files": true,
    "base": "main", "base_commit": "77aa01e5b4c3d2e1f00918273645546372819a0b", "base_stale": false, "base_unused_reason": null
  },
  "commands": [
    {"name": "unit", "kind": "check", "advisory": false, "state": "failed", "exit_code": 1, "signal": null, "signal_name": null, "blocked_by": null, "error": null, "started": "2026-12-29T18:20:31.402Z", "duration_ms": 7003, "has_log": true, "reused": null},
    {"name": "e2e", "kind": "check", "advisory": false, "state": "blocked", "exit_code": null, "signal": null, "signal_name": null, "blocked_by": "unit", "error": null, "started": null, "duration_ms": null, "has_log": false, "reused": null}
  ],
  "changes": [], "changes_omitted": 0,
  "setup_cache": {"restored": null, "not_restored_reason": null, "saved": null, "not_saved_reason": null}, "warnings": [], "kept_copy": null
}
```

**`kept_copy` says what was there when the commands had ended.** It is no promise for a moment later: something that a command left running can still move the folder. That the folder holds what the checks left there is not checked either.

### When there is no mark

`not_marked_reason` is one of these. Of several, the first in this list counts.

| Word | Why |
|---|---|
| `wip`, `only`, `no_mark` | The flag was given |
| `no_result` | Exit code 2 or 4 |
| `behind_base` | The merge result was tested, and not the commit's own files |
| `stopped` | womm was told to stop before it posted anything |
| `failed` | A check did not pass. `status` says whether GitHub shows that |
| `pass_gone` | A pass did not count any more when womm read it again |
| `refused` | womm or GitHub does not mark this commit, or not with this token. A missing login is here too |
| `unreachable` | GitHub did not answer, or takes no requests for now |
| `unknown` | The answer was lost, so only GitHub knows |

What comes later adds and renames nothing:

- **Saved passes** add the state `reused` for a check, apart from `restored` for setup, and a field of the command for when it passed.
- **Marking** came on 1 January 2027, with the fields and words above. This note had said that exit code 3 would keep `result` as `passed`. It is `not_marked` instead, so that a script which looks at `result` alone does not take a commit without a tick for done.
