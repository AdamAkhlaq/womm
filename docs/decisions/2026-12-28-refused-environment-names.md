# Refused environment names

28 December 2026

These choices add to sections 3 and 6 of the [build plan](../plan.md) and to the notes on [config validation](2026-12-24-config-validation.md) and the [command environment](2026-12-28-command-environment.md). None of them changes a decision in the plan. Section 6 lists names that `env` may not hold, and this note adds more by the first and third principles: never a false pass, and never disturb the working folder.

## The boundary

womm refuses only a variable that would point a command at something other than the clean copy, or stop a shell from running the command as written. Variables that change how a project's own tools behave, such as `NODE_OPTIONS`, `PYTHONSTARTUP`, `LD_PRELOAD` and `DYLD_INSERT_LIBRARIES`, are the project's business and are fingerprinted through `env`.

The names below are refused in `set`, `inherit` and `inherit_untracked` alike. A command can still set any of them for itself, as in `run: GIT_DIR=fixtures/a.git ./test.sh`. That is written in `womm.yml`, takes nothing from the developer's shell and is part of the check's fingerprint.

## Git variables

Each of git's variables was judged by one question: can it make a git command in the clean copy read or write another repository, another index, other objects or other history than the copy's own? The list came from `git help git`, the names inside the git 2.43 program, and `environment.h` and `setup.c` in git's main branch. What is said to have been seen was tried with git 2.43 on two throwaway repositories, one standing for the real project.

Refused:

- **`GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`:** a commit, a checkout and a `git add` in the copy each changed the other repository. Git sets the first and the last for hooks, so a run started from a hook could pass them on without the developer knowing.
- **`GIT_COMMON_DIR`:** git looked for the copy's commits in the other repository and failed.
- **`GIT_OBJECT_DIRECTORY`, `GIT_ALTERNATE_OBJECT_DIRECTORIES`:** the first wrote an object into the other repository. With the second, a commit that the copy does not hold was found.
- **`GIT_CONFIG`:** `git config` wrote to the other repository's configuration. No other git command reads this variable.
- **`GIT_GRAFT_FILE`, `GIT_SHALLOW_FILE`, `GIT_REPLACE_REF_BASE`:** each changed which commits `git log` showed.
- **`GIT_NAMESPACE`:** a push went to other references than the ones it named.
- **`GIT_REF_STORAGE_FORMAT`, its older name `GIT_REFERENCE_BACKEND`, and `GIT_OBJECT_STORAGE_FORMAT`:** newer versions of git accept an address in these, such as `files:///some/folder`, and then keep references or objects there. This is from git's documentation and source. Git 2.43 does not know them, so it was not tried.
- **`GIT_IMPLICIT_WORK_TREE`, `GIT_PREFIX`:** git sets both for the programs it starts. Neither changed anything on its own. The first matters only together with `GIT_DIR`, and git replaces the second before it runs anything, but a script that reads it would look in the wrong folder. No project has a reason to pass either.

Allowed:

- **Configuration:** `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM`, `GIT_CONFIG_NOSYSTEM`, `GIT_CONFIG_COUNT` with its `GIT_CONFIG_KEY_*` and `GIT_CONFIG_VALUE_*`, and `GIT_CONFIG_PARAMETERS`, through which `git -c` passes the same thing on. They cannot move git: `core.worktree` given in either of the last two ways was ignored.
- **`GIT_NO_REPLACE_OBJECTS`** makes git show the history as it is stored.
- **`GIT_CEILING_DIRECTORIES`, `GIT_DISCOVERY_ACROSS_FILESYSTEM`** limit or widen the search for a repository in the folders above. The copy's own `.git` is found first.
- **`GIT_QUARANTINE_PATH`** only makes git refuse to change references, which fails loudly.
- **`GIT_ATTR_SOURCE`, `GIT_NOTES_*`, `GIT_*_PATHSPECS`, `GIT_INDEX_VERSION`, `GIT_REF_PARANOIA`, `GIT_COMMIT_GRAPH_PARANOIA`, `GIT_OPTIONAL_LOCKS`, `GIT_NO_LAZY_FETCH`** change how git reads or writes the copy's own repository, not which one it uses.
- **`GIT_TEMPLATE_DIR` and `GIT_DEFAULT_*`** apply to repositories that a check creates.
- **`GIT_TRACE*`** can write to any file the developer names, and one that names a file inside the real `.git` would damage it. That takes a deliberate value, which git never sets by itself, and it does not change what is tested.
- **Everything else** concerns identity, credentials, the network, editors, pagers, diff programs, messages, git's own test suite or the location of git's programs (`GIT_EXEC_PATH`), which is a choice of tool like `PATH`.

## Shell variables

Each was tried with `sh -e -c`, with dash 0.5.12 and with bash 5.2 started as `sh`.

| Variable | dash as `sh` | bash as `sh` | bash started by the command |
| --- | --- | --- | --- |
| `SHELLOPTS=noexec` | no effect | runs nothing and exits 0 | runs nothing and exits 0 |
| `BASHOPTS` | no effect | switches the option on: with `nocasematch` a failing command exited 0 | also switched on |
| `BASH_ENV` | no effect | no effect | runs the file first: with `exit 0` in it, a failing script exited 0 |
| `ENV` | no effect | no effect | no effect |
| `CDPATH` | `cd src` entered a `src` outside the copy | the same | the same |

- **`SHELLOPTS` and `BASHOPTS`** are refused.
- **`BASH_ENV`** is refused. The check's own `sh` ignores it, but `run: bash ci.sh` is an ordinary check and could pass without running a line of the script. The file it names is not in the fingerprint.
- **`ENV` is allowed.** Only an interactive shell reads it, and `sh -e -c` is not one. It could matter only to a check that runs `sh -i`. Many projects use `ENV` for a name such as `test` or `production`, so refusing it would cost them something for almost no protection. A test starts `/bin/sh` with it to confirm that it does nothing.
- **`CDPATH`** is refused, although nobody had reported it. It is searched before the current folder, so an inherited one can lead `cd packages/api && npm test` into the real project, and the check would then test the wrong files.
- **Functions that bash exports** have names such as `BASH_FUNC_test%%`, which were already refused as invalid.

## A list and not a pattern

The refused names are a fixed list. A pattern such as every `GIT_*` name with exceptions would also cover a variable that a future git adds, but it would refuse names that have nothing to do with git's behaviour. `GIT_COMMIT`, `GIT_BRANCH` and `GIT_SHA` are common names for facts about a build. It could also not say what is wrong with the name, while each entry in the list has its own message.

`internal/git` drops by pattern, because there a harmless variable that is dropped costs nothing and nobody has to be told.

The weakness of a list is covered by a test. `git rev-parse --local-env-vars` prints the variables that git itself ties to one repository, and the test fails if the installed git lists one that is neither refused nor allowed on purpose. It does not see everything: git leaves `GIT_NAMESPACE` and the storage variables out of that list.

## Two copies of the list

`internal/config` gives the user the message, and `internal/runenv` refuses the same names again just before a command would get them. The test that compares the two tries every name written in the code of either package, so a name added to only one of them fails it.
