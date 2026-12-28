# Command environment

28 December 2026

These choices add to sections 6, 7 and 8 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/runenv`, which builds the environment of every command womm runs for a project and makes the run id.

## What a command receives

- **A list of what to keep,** never of what to remove. The environment starts empty and gets the minimal variables, the variables that `env` names and womm's own. So `WOMM_*`, `GIT_*`, `CI` and the token variables from the shell do not reach a command, and neither does a variable that nobody has thought of yet. Names are compared exactly, capitals included.
- **`LC_*`** is every name that starts with `LC_` and holds only letters, digits and underscores. The shell can hold others, such as `LC_A B` or a name with a line break in it. dash drops those and bash passes them on, so womm drops them and a command sees the same on every machine.
- **Names that `env` may not hold are refused with an error,** not dropped: the token variables, `WOMM`, names that start with `WOMM_`, the minimal variables, names that are not valid, and a name that is given twice. The config package refuses the same names, so meeting one here is a fault in womm. Dropping it would run the checks in an environment that differs from the one `womm.yml` describes, and their passes would be recorded for the wrong one. With an error there is no environment, so nothing runs and no token is passed. A name such as `GH_TOKEN=x` has to be refused as invalid, because joined to its value it would set `GH_TOKEN`. The rules are written out again in this package on purpose, and a test compares them with the config's.
- **Tokens are recognised by name only.** A project that copies a token into another variable and names that one in `env.inherit` passes it on.
- **The facts of a run are checked too:** the run id must have the form below, the clean copy's path must be absolute, and the commit must be a full hash. An empty `WOMM_ROOT` or `WOMM_COMMIT` could send a check to the wrong files without failing.
- **`WOMM_COMMIT`** comes only from a method of its own, `VariablesWithCommit`, which takes the commit as its argument. `Variables`, which every other command uses, has no way to hold it.
- **`WOMM_PORT_<NAME>`** is the port's name in capitals: `app` gives `WOMM_PORT_APP` and `db_2` gives `WOMM_PORT_DB_2`. Port names have no capitals, so two of them never share a variable. A port with no number, a number for a port that the config does not name, a number outside 1 to 65535, a repeated name and two ports with one number are all errors. A check given another port's number could reach the wrong server and pass.
- **Order:** sorted by name, byte by byte. The same input in any order gives the same list.

## Reading the shell's environment

- **Duplicates:** the last entry for a name counts, because that is what `sh` does. A test starts `sh` with a duplicate to confirm it. The list from Go's `os.Environ()` never holds one: when a process starts, Go keeps the first entry for a name and removes the others, before womm can see them. If womm itself is started with a duplicate, which no ordinary shell does, commands therefore get the first value.
- **Malformed entries:** an entry with no `=` or with no name is ignored, as `sh` ignores it. It does not make a variable set, and does not undo an earlier entry.
- **Values** are everything after the first `=` and pass unchanged, line breaks and bytes that are not UTF-8 included. An empty value is set, not unset.
- **The character U+0000** is not looked for. No real environment can hold it, the config refuses it, and Go refuses to start a process with it.
- **A missing `PATH` or `HOME` stays missing,** as does any other minimal variable. An invented value would hide a problem in the developer's shell. Without `PATH`, `sh` searches a list of folders built into it and does not pass that list on, so ordinary system tools are found and tools installed elsewhere are not. Without `HOME`, `$HOME` is empty, and what `~` means depends on the shell: dash leaves it as it is, and bash looks the user up. A command that needs either normally fails, which is never a false pass.
- **`sh` adds a few variables of its own,** such as `PWD`, and `SHLVL` and `_` where it is bash. Without `SHELL` or `TERM`, bash also gives itself a value, `dumb` for `TERM`, which the programs it starts do not receive. All of these come from the shell that runs the command and not from the developer's.

## The run id

- **Form:** the letter `r` and 12 random characters from `a` to `z` and `2` to `7`, 13 in all, such as `rk3v7qpa2mzxc`. The fixed first letter is there because many databases want a name to start with a letter. There are no capitals because some databases fold them.
- **Length:** the shortest limit on names that is still common is 30 characters, in older Oracle releases. PostgreSQL allows 63 and MySQL 64. 13 characters leave room for a prefix such as `myapp_test_`.
- **Uniqueness:** each character is picked from 32 by one random byte, so all are equally likely and the id carries 60 random bits. Among a million runs, the chance that any two share an id is about 1 in 2 million. womm does not check for a repeat.
- **Source:** the operating system's, through Go's `crypto/rand`. There is no fallback to the clock, the process id or a constant. A source that fails or ends early gives an error and no id. Go's own source does not return errors: if the operating system cannot supply random bytes, Go ends the whole program with a message. Either way the run stops before anything is marked.

## For the pull requests that follow

- **The engine** builds one `Environment` for each run and gives `Variables()` to every command, and `VariablesWithCommit(commit)` to checks with `uses_git` only. An `Environment` never changes, so checks that run in parallel can share it.
- **`WOMM_ROOT` is passed as given.** Whether symbolic links in the path are resolved is for the code that makes the clean copy to decide.
- **The fingerprint** can be added as a method that reads the fields `set` and `tracked`. They are kept apart from `untracked` and from the variables that are always passed. Each inherited variable holds its name, its value and whether it was set, so unset and empty can be recorded as different. It must hash these fields and not the finished list, which holds the run id, the ports and the untracked variables.
- **Comment cleaning** can be added as a method that reads the names and values in `tracked` and `untracked`. An unset variable has nothing to remove.
- **Both read the same values that the commands got,** because the shell's environment is read once, when the `Environment` is made.
- **Names that can change what is tested** were still accepted when this package was written. That is done: `internal/config` now refuses the variables below and others like them, and so does this package. The note on [refused environment names](2026-12-28-refused-environment-names.md) has the full list and the reasons.
  - **Variables that move git to another repository.** In the clean copy, an inherited `GIT_DIR` made `git commit -a` move the real project's HEAD, `GIT_WORK_TREE` made a checkout overwrite a real file, and `GIT_INDEX_FILE` made `git add` break the real index. They can be set without the developer knowing, because git sets them for hooks: `GIT_DIR` only in a linked worktree, as an absolute path into the real `.git`, and `GIT_INDEX_FILE` for `pre-commit` in an ordinary clone and in a linked worktree alike.
  - **`SHELLOPTS`,** which switches on options in bash. With `SHELLOPTS` set to `noexec`, bash started as `sh` exits with code 0 and runs nothing, so every check would pass wherever `/bin/sh` is bash. dash ignores it.
