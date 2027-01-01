# Deciding what a run tests, and testing it

29 December 2026

These choices add to sections 5, 6 and 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/run`, which joins the parts of womm into a run. `Choose` covers steps 1 and 2 of section 7, from the folder womm was started in to a snapshot that can be copied. `Test` covers the clean copy and the commands, and puts everything away. It makes the fingerprints of the checks and [saves passes](2026-12-31-saving-passes.md), but skips no check because of one yet, and nothing here prints.

## The shape

`Choose` takes `Options` and returns a `Subject`. It finds git and the project, takes the lock of the working folder, reads HEAD, decides the base, records the snapshot, loads its `womm.yml` and checks that womm supports what is in it, in this order.

- **The lock is held until `Subject.Release`.** After an error there is no `Subject` and nothing is held. Before the lock, womm only reads, and makes its own folders.
- **HEAD is read once,** by `base.Resolve`, or by `take` itself when the [working files](2026-12-30-wip-runs.md) are asked for. Everything after it uses the commit in the decision, so a checkout during the run changes nothing.
- **`womm.yml` comes from the snapshot's commit.** For a merge result that is the merged file, which can differ from the one at HEAD. The message says which of the two it was. A file above 1 MiB is refused before it is read. The limit of `config.Parse`, 256 KiB, holds below that.
- **The check for submodules and Git LFS files** looks in womm's own storage, because the project does not have a merge commit, and the base can bring either.
- **The GitHub repository comes last, and only for a run that is to mark its commit** (`Options.Marks`). Added on 1 January 2027. womm finds its name without the network, before anything runs: a setting that is missing now would still be missing after ten minutes of checks. `--wip`, `--no-mark` and `--only` post nothing, so they need no repository on GitHub and nobody asks for one.
- **A `Subject` holds no result.** Nothing in it can be taken for a pass.

## Exit codes

`ExitCode` answers for any error, and the error's own text is the message.

| Error | Code |
|---|---|
| `git.ErrStopped` or a cancelled context, whatever else is in the error | 130 |
| `run.ConfigError`: the snapshot has no `womm.yml`, or one that is not a regular file, is too large or has problems | 2 |
| `base.NameError`, `base.FileError`, `base.RecordError`, `base.ErrNoBase`, `snapshot.ErrNotBranchName` | 2 |
| `snapshot.ErrNoSuchBranch`, `snapshot.ErrBranchNotCommit` | 2 |
| `github.RepositoryError`, only with `Options.Marks` | 2 |
| Everything else, such as `lock.HeldError`, `snapshot.ErrConflict`, `snapshot.ErrNoSharedHistory`, `snapshot.ErrNoBase`, `unsupported.ContentError` and any error that is not known here | 4 |

- **`ErrNoSuchBranch` and `ErrBranchNotCommit` are bad usage,** because `origin` answered and the base that was named is not there or leads to no commit. The way out is to name another one. `snapshot.ErrNoBase` is not, because the name may well be right and only the network is gone.
- **`git.ErrStillRunning` is exit code 4,** since womm could not do its work and nobody interrupted it. If womm was also told to stop, it is 130. `errors.Is` finds it in both cases, and it must be shown in both. Neither code posts anything.
- **No error at all is 4 too.** `ExitCode` is for runs that came to no result, and never says that checks passed or failed.
- **An interruption always wins.** `Choose` looks at the context and the channel once more at the very end. If womm was told to stop by then, there is no `Subject`, even if every step had succeeded, and the error is `git.ErrStopped` with the step's own error behind it. So a fetch that was stopped can never lead to a run on an older base, whatever the fetch itself returned. `FetchBase` now says so by itself, but the last look is still needed for the steps that do not run git, for a step that fails in the moment when womm is told to stop, and for a stop just after the last command.
- **`git.ErrMoved` is exit code 4 and never a stale base.** `FetchBase` returns it as an error, and `Choose` passes it on. The project is then not the one that womm was started in, and the message says to go to its folder again.
- **`RequiresUnchecked`** says of an error what `Config.RequiresUnchecked` says of a config. It also knows about a file that was fine when a later step failed. It does not know about one at HEAD that parsed when the run then ended before the snapshot had a file, such as with a conflict, because `base.Decision` does not say so.

## Testing it

`Subject.Test` always returns an `Outcome`, also after an error, because a warning about a copy that could not be removed matters then too. It works in this order: claim the folder of the copy, make the copy, copy the `copy` files, reserve the ports, choose the run's id, build the environment, start the logs, run the engine.

- **Nothing runs in a copy that is not finished.** The engine starts only when every step before it has succeeded.
- **The folder is claimed before `cleancopy.Create`,** which claims it again. `Create` first reads the project, and when that fails, a copy that an earlier run left would stay, with the secrets in it.
- **The `copy` files are listed in the copy's own `.git/info/exclude`.** Neither `cleancopy` nor `copyfiles` did that, and the notes of both ask for it. Without it, `git status` in a check shows a file that only the project's `info/exclude` or the developer's global file ignores, and `git clean -fd` deletes it. `Verify` takes no notice of the files or of the list.
- **The environment** is built from `Options.Environ`, for the same folder that the engine gets.
- **The logs stay,** and those of all but the last 20 runs go. If they cannot be removed, that is a warning.

### Putting away

1. **The ports go first.** Nothing uses them after `after`, their release is immediate, and removing the copy can take long or be stopped.
2. **Then the clean copy,** unless `Keep` is set and the engine has run. A copy that was never finished is always removed. For one that was kept, `Outcome.Kept` says whether the folder that womm made is still at the path, and the next run removes what is there.
3. **The lock last, by the caller,** with `Subject.Release`, whatever `Test` returned. `Test` refuses a `Subject` that was released, even if the release failed.

The first two happen also when the engine panics, and the panic goes on to the caller. A failure in either is a warning and changes no exit code.

**The first stop does not stop the removal,** whether it is the end of the context or the closed channel. Only when both have ended does womm leave the rest of the copy. It can hold the `copy` files, and the warning says so. The next run removes it. `cleancopy.Create` removes an unfinished copy of its own whatever has ended.

**The copy that `Create` returned is kept or removed,** and not the one from `Claim`, whose folder `Create` has replaced. Only that one knows which folder womm made. If its removal fails or is stopped, the warning says whose the rest is. If something else is there, it says that the clean copy was moved or removed, and that one that was moved still holds the `copy` files. If `Create` itself failed, womm removes what there is through the claimed one, and says nothing of that kind.

**The same holds for a copy that an earlier run left.** One stop once `Test` has begun lets womm finish removing it, although the run is already over, because it holds the same secrets. After the second stop the rest stays. Whenever something is still there and the run was stopped in either way, that is a warning as well as the error of the run, also when it could not be removed for another reason, since the command does not show why a run was interrupted. This warning always names the `copy` files, as womm does not know what the config of the earlier run was.

**A stop while `Choose` still reads the project** leaves an old copy as it was, and says nothing about it. `Choose` deletes nothing, and `Test`, which would remove the copy even after a stop, is not reached. The next run removes it.

**A check that moves the copy away** fails the run, because `Verify` then says that the copy itself was removed or replaced. womm removes only what is at the copy's own path, so what the check moved stays where it put it, with the `copy` files.

### The checks of a run

`Options.Only` has the names that `--only` was given. `Choose` refuses a name that no check in the snapshot's `womm.yml` has, with an `UnknownCheckError` that lists the names there are. The exit code is 2, and nothing has run by then. A name may be given twice, because that asks for nothing else than giving it once. [What a partial run is](2026-12-29-engine-commands.md#a-partial-run) has a part of its own in the note on the engine.

### What a killed run left running

`Choose` looks for it as soon as it has the lock, and `Release` says that this run left nothing. The note on [commands of a killed run](2026-12-31-commands-of-a-killed-run.md#in-a-run) has the rules.

### The exit code of an outcome

`Outcome.ExitCode` is `ExitCode` of `Outcome.Err` if there is one, and otherwise follows the verdict: 0, 1, 4 or 130.

- **An interruption still wins.** womm asks once more after everything is put away, so a stop during the removal gives 130 even if every check had passed.
- **`git.ErrStillRunning` leaves no result standing,** wherever it is found: in the error, a warning or the record. The exit code is 4, or 130 after a stop, and the error names the copy's path, because what is still running may write there. No step after the copy is made runs git today except for the `copy` files, so in the record and the warnings this is a safeguard.

## What the setup fingerprint is made from

The [setup fingerprint](2026-12-29-setup-fingerprint.md) must cover exactly what the commands got. `internal/run` gathers that, in `Choose` and just before setup.

- **The variables** come from `runenv.Environment.Counted`, which looks each name up in what the commands get. So the two cannot differ, and the shell's environment is not read a second time. The variables of `env.inherit_untracked` and those that womm always passes are not in it.
- **The `copy` files** are hashed as soon as they are copied, and their content is let go. Two hashes stay in memory while `Test` runs: the one for the fingerprint, which can be neither read nor compared, and a SHA-256 for finding out before a save whether setup has changed the file in the clean copy. Neither is in the `Outcome`, because whoever reads the hash of a short secret can guess it.
- **The files** are those of the snapshot's tree that `setup.files` selects, with `womm.yml` only if an entry is exactly its name, as for a check.
- **The kind and the content of these files** come from `Copy.Written`, which returns what `Create` found on the disk right after the checkout. So no file is read a second time, and no link is followed. It is asked for each clean copy anew, because a setting outside the commit can make git write other bytes the next time, or a file for a link. A path that the clean copy does not know is a fault in womm, and gives an error and no fingerprint. A `versions` command that changes one of these files does not change what `Copy.Written` returns. Such a run [is refused](2026-12-30-versions-change-nothing.md) before setup.
- **An entry of `setup.files` that selects no file is a mistake in `womm.yml`,** and [ends the run](#a-list-that-matches-nothing) before a command has run.
- **A number that is not that of `womm.yml`** gives an error and no fingerprint: of the results of the `versions` commands, of the variables in `env.set` and `env.inherit`, or of the `copy` files. That would be a fault in womm, and something that a result depends on could be left out unseen.

## The fingerprints of the checks

Added on 30 December 2026. Every run makes the [fingerprint](2026-12-30-check-fingerprint.md) of each check that it is to run. A pass is [saved](2026-12-31-saving-passes.md) under them. No check is skipped yet.

- **When:** once the `versions` commands have passed and the clean copy was found as it was made, and before setup. Only the engine knows what those commands printed, so it calls `Input.Fingerprints` there. If the run begins again in a second clean copy, they are made anew for it.
- **`Record.Fingerprints`** has them by the name of the check. Each is a fingerprint or the reason why there is none, and only `Get` tells. It gives an error for the zero value too, so a check that is missing in the map never seems to have one.
- **Without a fingerprint nothing more runs,** because womm could not delete an old pass of the check. The note on [saving passes](2026-12-31-saving-passes.md#when-the-old-pass-goes) says why. These are the reasons: a check that it needs has none, git cannot list the files, the clean copy does not know one of them, womm cannot tell whether a `versions` command left something in the clean copy, a number is not that of `womm.yml`, the commit of a check with `uses_git` has another kind of hash than the files, `internal/fingerprint` refuses the input, or the code panicked. A stop meanwhile is a reason too, and the run then ends as stopped. If the run ended before that point, there is no map.
- **What a `versions` command leaves in the clean copy** is in no fingerprint, though a check or setup can read it. If it copies a file from elsewhere, the check could pass with one content and fail with another under the same fingerprint. So womm looks for it as it does for the [setup cache](#the-setup-cache), and by the same rule: every path counts that is neither of the commit nor a `copy` file, also one that git ignores, because commands read ignored files too. The check then has a fingerprint that serves only to delete an old pass, and `Get` gives an error for it. A project whose `versions` commands leave something in every run never has a pass.
- **A known limit:** that look passes over `.git`, and [what is left out](2026-12-30-clean-copy-git-state.md#what-is-left-out) of the comparison there, such as `.git/lfs`, can hold a file that a command hid on purpose. If a check reads it, no fingerprint shows it. The same is true for the setup cache.
- **A list that selects nothing** has ended the run before that. The code still gives no fingerprint for one, in case somebody calls it another way.
- **The files** are those of `Snapshot.Commit`, and the commit for a check with `uses_git` is the same one, as in `WOMM_COMMIT`. How far its history goes comes from `Copy.Shallow`, which has the clean copy's own list, as it was after the checkout. For a merge result it is the merge that womm made, and with `--wip` the commit that womm made of the working files. So the other checks have the same fingerprints with `--wip` as after a commit of the same files.
- **What it costs:** no file is read for it, because `Create` has hashed each one, and git lists the files once. What remains is one hash over the list for each check: about 0.1 seconds with 50,000 files, and 1 second for ten checks that all depend on every file. A whole run of ten checks that do nothing took 10 to 20 seconds there, and the difference was lost in that. Sharing the hash of the list between checks would save most of it. The look for what a `versions` command left took another 0.06 seconds, once for all checks, and once more in a run with a setup cache.

## A list that matches nothing

Added on 30 December 2026. By the plan an including entry in `files` that matches no file ends the run with exit code 2. The same holds for `setup.files`, because the fingerprint of every check depends on it, with and without a cache.

- **`Choose` finds it out,** after it has read `womm.yml` and compared the names of `--only`. No command has run by then, and nothing is saved or marked. The error is a `ConfigError`. It names each list and each entry at fault, so that all can be corrected at once.
- **It looks at every check, also with `--only`.** Otherwise the same files could pass today and be refused tomorrow, only because another check was asked for. The price is that a misspelt entry in one check keeps `--only` from running another.
- **What counts are the files that are tested.** With `--wip` that includes files that nobody has added yet, but not those that git ignores. For a merge result it is the merge, so an entry can match a file that only the base has, and fail because the base removed one. For a commit womm says that only committed files count.
- **A list whose files are all excluded again** is refused too. An excluding entry that matches nothing is no mistake, as the plan says.
- **What it costs:** git lists the files once, which the fingerprints need anyway. With 50,000 files each check that has a list took about 20 milliseconds more.

## The setup cache

With `setup.cache` in `womm.yml`, `Test` gives the engine a cache. [What a cache holds](2026-12-28-setup-cache.md) and [when the engine asks for it](2026-12-29-engine-commands.md#the-setup-cache) have notes of their own. Without it, none is passed and nothing below happens.

- **No key, no cache.** The key is made in `Restore`, because it covers the output of the `versions` commands. Whatever goes wrong while it is made is a warning. Then setup runs, and nothing is restored or saved. There is no key to fall back to.
- **What a cache leaves out:** every path of the snapshot and every `copy` file, in git's own spelling. On a disk that ignores capitals, setup can leave a file under another spelling. The saved cache can then hold it, and the restore finds something in its way and refuses that cache before it writes. That costs one setup each time and overwrites nothing. It follows from the code, and was not tried on macOS.
- **Nothing is saved when a `copy` file has changed,** in its content, in whether its owner can run it, or because something else has its place or that of a folder above it. The engine compares only the tracked files. The comparison is with what was copied and not with what setup found. The reason names the file and never its content.
- **A `versions` command that left something in the clean copy** means that nothing is restored and nothing is saved, and the reason names the path. The key covers what womm put there, and setup could make something else of what it finds. So before a restore womm looks for any file, link or folder that is neither of the commit nor a `copy` file. Before a save would be too late, because by then setup has made files of its own. The second attempt is asked too, since it saves. A `versions` command that leaves something behind in every run, such as a folder of its own cache, means that setup is never reused, and the summary says why each time. One that changes a file of the commit or a `copy` file [ends the run](2026-12-30-versions-change-nothing.md) before anything is restored.
- **What that does not see:** anything outside the clean copy, such as in the home folder. What git keeps in `.git` is [compared before that](2026-12-30-versions-change-nothing.md#what-womm-does).
- **`setup.files` has to name all that setup reads.** If setup builds from a source that is not listed there, a change to it restores the old result, and a check can pass on that where it would fail without the cache. That is by design and the most likely way to a wrong pass, so the documentation for users has to say it.
- **What is among the caches and is none** is a warning in each run until it is gone, with at most five names. `.DS_Store` is passed over.

### When a cache cannot be used

After a restore that ended half-way, that changed files of the commit, or after which they could not be compared, nothing may run in that copy. The run then begins again, once: a new clean copy, all `versions` commands, no restore, setup, and then as always. The user gets one result, and a warning with the reason.

- **The bad cache goes first,** before the copy that it was restored into. So a kill in between leaves no cache that would do the same again. It goes whatever the cause was, because that costs one setup. This holds for half a restore too: the cause can be that another program changed the cache at that moment. A later restore compares only counts and sizes, so it might not notice, and the save after the new setup replaces the cache only if that setup passes and has the same key.
- **After a stop nothing begins again.** The cache goes all the same. After half a restore the error names the stop as its cause whenever the run was stopped by then, also if something else had failed just before. So nothing says for certain that only the stop was in the way. A stop in the middle of a restore therefore costs one setup.
- **If the cache could not be removed,** a warning says so and where it is. The save after the fresh setup tries again and replaces it if the cause has gone. Otherwise the next run goes the same way again: it restores, finds the changed files, and runs setup afresh. That is never a false pass and only costs time, and the warning comes each time until the cause is removed.
- **The restore changed the files,** and not a `versions` command, because the files were compared just before it. The one exception is a process that a `versions` command started and that left its process group, as the note on [what a `versions` command may change](2026-12-30-versions-change-nothing.md) says.
- **The second time has an id and logs of its own,** and the `Outcome` names those. Logs are only ever added to, so under the same id the output of a `versions` command would be there twice, and its hash would be another. The logs of the first time stay as an older run, with only its `versions` commands in it. `womm logs` shows the last run, and that is the one that counted. The ports stay reserved for both, so `WOMM_PORT_*` is the same.
- **There is no third time.** The second restores nothing, so nothing can be unusable. If making the new copy fails, the run ends with that error.
- **The duration** is that of both together.

## For the pull requests that follow

- **The command line** fills `Options`, and prints `Decision.Reason`, `Snapshot.Base`, `StaleBase` and `Snapshot.OwnFiles` in the summary. It quotes `Decision.Base`, says when `requires` was not checked, prints a failed `Release` as a warning, shows `Outcome.Err`, every warning and every `Err` in the record, ends with `Outcome.ExitCode`, and passes all text through `report` in `internal/cli`.
- **Signals:** the first cancels the context, and the second closes `StopNow`. That channel must not come from the run's own context. A third does nothing more, as the note on the [run command](2026-12-29-run-command.md) decides, although a file system that hangs can hold up even the second.
- **`--keep`** is `TestOptions.Keep`. **`--json`** changes nothing here. It acts on what follows.
- **Passes** take the files from `Snapshot.Tree` and their folder from `Storage`. The note on the [content of the clean copy](2026-12-29-clean-copy-content.md) says what a pass stands for.
- **Marking** needs a snapshot of the kind `Exact`, taken again just before, and compares the trees itself, without trusting `OwnFiles`. [`Subject.ConfirmPass`](2026-12-31-marking-a-commit.md) does that. A method of `Subject` can also look whether the lock file is still in its place, which needs one on `lock.Lock` first.
