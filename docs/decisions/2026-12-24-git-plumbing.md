# Git plumbing

24 December 2026

These choices add to sections 3, 7 and 12 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/git`, the only package that runs the `git` program.

## The environment given to git

- **Inherited variables:** git sees the developer's whole environment except the variables that start with `GIT_`. Of those it sees only a short list that carries configuration, credentials and network settings: `GIT_CONFIG_*`, `GIT_SSH*`, `GIT_SSL_*`, `GIT_HTTP_*`, the proxy variables, `GIT_ALLOW_PROTOCOL`, `GIT_PROTOCOL_FROM_USER`, `GIT_EXEC_PATH` and `GIT_DISCOVERY_ACROSS_FILESYSTEM`. The rest are dropped: `GIT_DIR` and everything else that points git at another repository, `GIT_AUTHOR_*` and `GIT_COMMITTER_*` that a hook passes on, and `GIT_TRACE*`, which can write to a file. A list of what to keep also covers variables that a future git adds.
- **Configuration files** are read as usual, so `insteadOf`, credential helpers and `safe.directory` apply.
- **No password prompts:** `GIT_TERMINAL_PROMPT=0` stops git from asking on the terminal. `GIT_ASKPASS` is set but empty, which also stops git from using `core.askPass` and `SSH_ASKPASS`. `SSH_ASKPASS_REQUIRE=force` with `SSH_ASKPASS=false` makes ssh ask a program that always refuses. `GCM_INTERACTIVE=never` keeps Git Credential Manager from opening a window. Git also runs in a session of its own, so nothing it starts has a terminal to ask on. Credentials therefore come from credential helpers, the ssh agent and unprotected keys. An editor that supplies credentials only through `GIT_ASKPASS` is not used, because such a program may open a window. A dialogue that the operating system opens itself, such as the macOS keychain asking whether a program may read an entry, cannot be prevented from here.
- **No pager or editor:** `GIT_PAGER=cat`, and `GIT_EDITOR` and `GIT_SEQUENCE_EDITOR` are `false`, so a command that wants an editor fails rather than carries on with a text nobody wrote.
- **No writes while reading:** `GIT_OPTIONAL_LOCKS=0` stops `git status` from refreshing the index. `git diff` ignores that variable, so `diff.autoRefreshIndex=false` is set as well. `core.fsmonitor=false` keeps git from starting a monitor, which leaves files in the git directory. `GIT_NO_LAZY_FETCH=1` stops a partial clone from fetching a missing object into the project. Git 2.38 does not know that variable, so commands that have no business with a remote also get `GIT_ALLOW_PROTOCOL=none`, which refuses every transport.
- **No local substitutes:** `GIT_NO_REPLACE_OBJECTS=1` and an empty `GIT_GRAFT_FILE` make git ignore `git replace` and grafts. With them a commit could show other files or other parents than the same commit has on GitHub, and womm could mark a commit for files it does not hold, or take a branch to contain its base when it does not.
- **One language:** `LC_ALL=C`. womm never reads the wording of a message, but shows a short piece of it in errors.

## Other choices

- **Oldest git:** 2.38, as section 12 says. The version is the first two numbers that `git version` prints. Whatever follows them, such as `(Apple Git-145)` or `-rc1`, is kept for display and not judged. Output with no version in it is an error. `Find` checks this, so holding a `Git` means that the check has passed.
- **Which git:** the first one on `PATH`. Relative entries in `PATH` are skipped, because they could find a program inside the project.
- **No repository, or one that git refuses:** git gives both the same exit code. womm then looks for a `.git` in the folder and those above it. If there is one, it shows git's own error, which may say that another user owns the repository. If there is none, the folder is not in a repository.
- **Inside the `.git` folder:** an error of its own, since there are no project files there.
- **Commits are named by full hash** when reading a file or a tree. A name such as `HEAD` could move between two commands.
- **A file that is not a regular file:** reading a folder, a symbolic link or a submodule from a commit is an error distinct from a missing file. For a link, git would return the path it points to as if it were the content.
- **HEAD on something other than a branch** counts as detached.
- **`origin` without an address,** which git allows, counts as no such remote.
- **Stopping:** when the context ends, git and everything it started are asked to terminate. After 5 seconds git is killed.

## For the pull requests that follow

- **Contacting a remote** needs `Network: true` on the command. The base fetch must also point git at womm's storage, and turn off what git does after a fetch with `-c maintenance.auto=false`, so that no background process is left there.
- **Variables for one command** go in `Env` and win over everything above, so `GIT_DIR` or `GIT_OBJECT_DIRECTORY` can be set on purpose. Commands that make commits must set `GIT_AUTHOR_*` and `GIT_COMMITTER_*`.
- **Commands that still write to the project:** `git describe --dirty` rewrites the index whatever the settings. So do `git update-index --refresh` and every command whose purpose is to write. Use `diff-index`, `diff-files` and `ls-files`, and prove any new command with `gittest.AssertUnchanged` after `MakeIndexStale`. Work in progress should be collected with `GIT_INDEX_FILE` set to a copy of the index in womm's storage. In a repository with `core.splitIndex` on, any command that reads the index, `ls-files` included, also renews the timestamp of the shared index file, and no setting stops it. The functions in `internal/git` never read the index.
- **Hooks** are not turned off, because no command here runs one. A command that writes to womm's storage must see to it that a `core.hooksPath` in the developer's own configuration does not run there.
- **Partial clones** can be listed, but an object the clone lacks is an error from git.
- **Tests** use `internal/gittest`. Its fingerprint includes modification times, so it also shows a lock file that was made and removed. Every program a test runs in a repository, womm included, should get the repository's `Environ`.
