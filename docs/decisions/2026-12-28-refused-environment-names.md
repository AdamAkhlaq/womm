# Refused environment names

28 December 2026

These choices add to sections 3 and 6 of the [build plan](../plan.md) and to the notes on [config validation](2026-12-24-config-validation.md) and the [command environment](2026-12-28-command-environment.md). None of them changes a decision in the plan. Section 6 lists names that `env` may not hold, and this note adds more by the first and third principles: never a false pass, and never disturb the working folder.

## The boundary

womm refuses only a variable that would point a command at something other than the clean copy, or stop a shell from running the command as written. Variables that change how a project's own tools behave, such as `NODE_OPTIONS`, `PYTHONSTARTUP`, `LD_PRELOAD` and `DYLD_INSERT_LIBRARIES`, are the project's business and are fingerprinted through `env`.

The names below are refused in `set`, `inherit` and `inherit_untracked` alike. A command can still set any of them for itself, as in `run: GIT_DIR=fixtures/a.git ./test.sh`. That is written in `womm.yml`, takes nothing from the developer's shell and is part of the check's fingerprint.

## Git variables

Each of git's variables was judged by one question: can it make a git command in the clean copy read or write another repository, another index, other objects or other history than the copy's own? The list came from `git help git`, the names inside the git 2.43 program, and the source of git's main branch. What is said to have been seen was tried on throwaway repositories, one of them standing for the real project, with git 2.43.0 and with git built from its main branch on 28 December 2026, which reports its version as 2.98.GIT. Both did the same unless the text says otherwise.

Refused:

- **`GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`:** a commit, a checkout and a `git add` in the copy each changed the other repository. Git sets the first and the last for hooks, so a run started from a hook could pass them on without the developer knowing.
- **`GIT_COMMON_DIR`:** `git add` put an object into the other repository and `git config a.b c` changed its configuration. `git log` failed, because the copy's commits are not there.
- **`GIT_OBJECT_DIRECTORY`, `GIT_ALTERNATE_OBJECT_DIRECTORIES`:** the first wrote an object into the other repository. With the second, a commit that the copy does not hold was found.
- **`GIT_CONFIG`:** `git config` wrote to the other repository's configuration. No other git command reads this variable.
- **`GIT_GRAFT_FILE`, `GIT_SHALLOW_FILE`, `GIT_REPLACE_REF_BASE`:** each changed which commits `git log` showed.
- **`GIT_NAMESPACE`:** a push went to other references than the ones it named.
- **`GIT_REF_STORAGE_FORMAT`, its older name `GIT_REFERENCE_BACKEND`, and `GIT_OBJECT_STORAGE_FORMAT`:** newer versions of git accept an address in these, such as `files:///some/folder`. With 2.98, `git branch made` in a copy that borrows the other repository's objects, as womm's will, created the branch in the other repository with either of the first two. Between two unrelated repositories the same command failed with "not a valid branch point", and created the branch there when it was given a commit by its hash. The third made `git add` write an object into the other repository. Git 2.43 ignores all three.
- **`GIT_DEFAULT_REF_STORAGE_FORMAT`, its older name `GIT_DEFAULT_REF_FORMAT`, and `GIT_DEFAULT_OBJECT_STORAGE_FORMAT`:** they apply to repositories that a check creates, and accept an address too. With 2.98, `git init` and a commit in a new repository changed the other repository's `HEAD` and created a branch there with either of the first two, and wrote three objects there with the third. Git 2.43 ignored the address.
- **`GIT_IMPLICIT_WORK_TREE`, `GIT_PREFIX`:** git sets both for the programs it starts. Neither changed anything on its own. The first matters only together with `GIT_DIR`, and git replaces the second before it runs anything, but a script that reads it would look in the wrong folder. No project has a reason to pass either.

Allowed:

- **Configuration:** `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM`, `GIT_CONFIG_NOSYSTEM`, `GIT_CONFIG_COUNT` with its `GIT_CONFIG_KEY_*` and `GIT_CONFIG_VALUE_*`, and `GIT_CONFIG_PARAMETERS`, through which `git -c` passes the same thing on. Configuration cannot move git away from the copy's own repository: `core.worktree` given in either of the last two ways was ignored, and so were `extensions.refStorage` and `extensions.objectStorage` through `GIT_CONFIG_COUNT`. On newer git it can place the storage of a repository that a check creates somewhere else, the real project included. `init.defaultRefStorageFormat`, `init.defaultRefFormat` and `init.defaultObjectStorageFormat` accept the same addresses as the three `GIT_DEFAULT_*` variables above. With 2.98 they did the same damage through `GIT_CONFIG_COUNT`, `GIT_CONFIG_PARAMETERS` and a file named by `GIT_CONFIG_GLOBAL`, and git 2.43 ignored them. womm does not prevent this. It takes a deliberate address, these variables have many ordinary uses, and the same setting in the developer's own `~/.gitconfig` would apply anyway, because `HOME` is always passed.
- **`GIT_NO_REPLACE_OBJECTS`** makes git show the history as it is stored.
- **`GIT_CEILING_DIRECTORIES`, `GIT_DISCOVERY_ACROSS_FILESYSTEM`** limit or widen the search for a repository in the folders above. The copy's own `.git` is found first.
- **`GIT_QUARANTINE_PATH`** only makes git refuse to change references, which fails loudly.
- **`GIT_ATTR_SOURCE`, `GIT_NOTES_*`, `GIT_*_PATHSPECS`, `GIT_INDEX_VERSION`, `GIT_REF_PARANOIA`, `GIT_COMMIT_GRAPH_PARANOIA`, `GIT_OPTIONAL_LOCKS`, `GIT_NO_LAZY_FETCH`** change how git reads or writes the copy's own repository, not which one it uses. Some of them can still turn a failing check green, as described below.
- **`GIT_TEMPLATE_DIR` and `GIT_DEFAULT_HASH`** apply to repositories that a check creates. The second takes the name of a hash and refuses an address.
- **`GIT_TRACE*`** can write to any file the developer names, and one that names a file inside the real `.git` would damage it. That takes a deliberate value, which git never sets by itself, and it does not change what is tested.
- **Everything else** concerns identity, credentials, the network, editors, pagers, diff programs, messages, git's own test suite or the location of git's programs (`GIT_EXEC_PATH`), which is a choice of tool like `PATH`.

**Allowed does not mean harmless.** Some of these variables can make a check that relies on git pass when it should fail, while git still uses the copy's own repository. With `GIT_LITERAL_PATHSPECS=1` or `GIT_NOGLOB_PATHSPECS=1`, `git diff --exit-code -- '*f'` exited 0 on a changed file. So did `git diff --exit-code` with `GIT_EXTERNAL_DIFF=true` and `GIT_EXTERNAL_DIFF_TRUST_EXIT_CODE=1` on 2.98. Through configuration, `core.fileMode=false` hid a changed file mode from `git status`, and `status.showUntrackedFiles=no` hid a new file. They stay allowed because they change how a tool behaves on the copy, which is the project's business. In `set` and `inherit` they are part of the fingerprint. In `inherit_untracked` nothing is, and that is what a project accepts by using it.

## Shell variables

Each was tried with `sh -e -c`, with dash 0.5.12 and with bash 5.2 started as `sh`, and with bash 5.2 or zsh 5.9 started by the command.

| Variable | dash as `sh` | bash as `sh` | bash or zsh started by the command |
| --- | --- | --- | --- |
| `SHELLOPTS=noexec` | no effect | runs nothing and exits 0 | bash runs nothing and exits 0 |
| `BASHOPTS=nocasematch` | no effect | a failing command exited 0 | the same in bash |
| `BASH_COMPAT=3.1` | no effect | a failing `[[ =~ ]]` test exited 0 | the same in bash |
| `TMOUT=1` | no effect | a loop over slow output ended early and exited 0 | the same in bash |
| `BASH_ENV` | no effect | no effect | bash runs the file first: with `exit 0` in it, a failing script exited 0 |
| `ZDOTDIR` | no effect | no effect | zsh runs the `.zshenv` in that folder first: with `exit 0` in it, a failing script exited 0 |
| `ENV` | no effect | no effect | no effect |
| `CDPATH` | `cd src` entered a `src` outside the copy | the same | the same in both |
| `OLDPWD` | `cd -` and `cd "$OLDPWD"` entered a folder outside the copy | the same | the same in bash, no effect in zsh |

All but `ENV` are refused.

- **`SHELLOPTS`, `BASHOPTS` and `BASH_COMPAT`** make bash read a command differently from how it is written. For the last, `[[ v1x2 =~ "1.2" ]]` is false, and true with `BASH_COMPAT=3.1`.
- **`TMOUT`** is the time limit of bash's `read`. A loop such as `long | while read -r line; do echo "$line"; exit 1; done` should fail on the first line that `long` prints. If that line comes after the limit, the loop ends without it and the check passes.
- **`BASH_ENV` and `ZDOTDIR`:** the check's own `sh` ignores them, but `run: bash ci.sh` and `run: zsh ci.sh` are ordinary checks and could pass without running a line of the script. The files they lead to are not in the fingerprint. Without `ZDOTDIR`, zsh still reads `.zshenv` in the developer's own `HOME`. That is the machine's own setup, like `PATH`, and not something that `womm.yml` asked for.
- **`ENV` is allowed.** Only an interactive shell reads it, and `sh -e -c` is not one. It could matter only to a check that runs `sh -i`. Many projects use `ENV` for a name such as `test` or `production`, so refusing it would cost them something for almost no protection. A test starts `/bin/sh` with it to confirm that it does nothing, and an interactive one to confirm that the file would have been noticed.
- **`CDPATH`** is searched before the current folder, so an inherited one can lead `cd packages/api && npm test` into the real project, and the check would then test the wrong files.
- **`OLDPWD`** matters only to a command that goes back before it has gone anywhere, which is rare, but nothing is lost by refusing it.
- **Functions that bash exports** have names such as `BASH_FUNC_test%%`, which were already refused as invalid.
- **`FPATH`** stays allowed. zsh looks there for functions that a script loads by name with `autoload`, so it is a search path like `PATH`, and a script that loads none is not affected. With a file `chk` that says `exit 0` in that folder, `zsh -c 'autoload chk; chk; exit 7'` exited 0.
- **`XDG_CONFIG_HOME`** stays allowed. fish reads its start-up file from there, which is general knowledge and was not tried, but the name has too many ordinary uses to refuse.

## A list and not a pattern

The refused names are a fixed list. A pattern such as every `GIT_*` name with exceptions would also cover a variable that a future git adds, but it would refuse names that have nothing to do with git's behaviour. `GIT_COMMIT`, `GIT_BRANCH` and `GIT_SHA` are common names for facts about a build. It could also not say what is wrong with the name, while each entry in the list has its own message.

`internal/git` drops by pattern, because there a harmless variable that is dropped costs nothing and nobody has to be told.

The weakness of a list is covered by a test. `git rev-parse --local-env-vars` prints the variables that git itself ties to one repository, and the test fails if the installed git lists one that is neither refused nor allowed on purpose. It does not see everything: git leaves `GIT_NAMESPACE` and the storage variables, those for new repositories included, out of that list.

## What the messages advise

Most messages for git variables say to set the variable in the one command that needs it, to a path inside the clean copy. The storage variables take the name of a format, not a path: 2.98 refuses a path with "unknown ref storage format", and 2.43 ignores the variables. With 2.98, a new repository with `reftable` for its references or `files` for its objects worked. `GIT_REF_STORAGE_FORMAT` and `GIT_REFERENCE_BACKEND` also apply to a repository that exists, and `reftable` broke `git log` in one that uses `files`, so their messages ask for the format that the repository already has.

## Two copies of the list

`internal/config` gives the user the message, and `internal/runenv` refuses the same names again just before a command would get them. The test that compares the two tries every name written out in the code of either package, so a name added to only one of them fails it. It does not see a name that the code puts together from parts, or one that only a pattern matches.
