# Fetching the base

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `Store.FetchBase` in `internal/snapshot`, which brings the tip of a run's base branch from the project's `origin` into womm's own git storage. The [snapshot store](2026-12-28-snapshot-store.md) is the repository that it works in.

## What the caller gets

- **Fresh:** the full hash of the commit that `origin` has just given, of which the store has every file.
- **Stale:** the project's own `refs/remotes/origin/<name>`, with the reason why the fetch failed. The run must show it. Running `git fetch origin` in the project then either shows the same problem or brings the project's copy up to date. A partial clone may lack files of this commit.
- **`ErrNoBase`:** the fetch failed and the project has no such copy.
- **`ErrNoSuchBranch`:** `origin` answered and does not have the branch. The project may still have an old copy, but the branch was renamed or deleted, so testing against it would be wrong however good the network is. Git gives this failure the same exit code as any other, so after a failed fetch womm asks again with `git ls-remote` and looks for the exact name. If this second question fails, womm cannot tell, and the user gets the stale copy with git's words, which may be that the branch was not found.
- **No remote called `origin`,** or one without an address, is a failed fetch like any other.
- **An `origin` that is a shallow clone** makes git skip the branch and still succeed. womm notices that nothing arrived and treats it as a failed fetch.
- **Only branch names are accepted.** A hash, a tag and a full reference are not names of base branches. `HEAD`, a name that starts with `-` or `refs/`, a full hash, and whatever `git check-ref-format` refuses give `ErrNotBranchName` before anything is contacted.
- **Only a branch is fetched.** When there is no `refs/heads/main`, git also tries `refs/refs/heads/main`, `refs/tags/refs/heads/main`, `refs/heads/refs/heads/main` and the same under `refs/remotes/`, and would take a tag with that odd name. The fetch excludes those four places.

## Reaching origin as the project does

The fetch, and the `ls-remote` that may follow it, run in the store with the project's top folder as the current folder, so a relative address or path in a setting means what it means in the project. womm lists the settings that are in force in the project with `git config --list`, takes those that decide how git reaches `origin`, and gives them to these two commands in the same order. The commands read no global or system file. They therefore see the same values, as many times and in the same order, as `git fetch origin` in the project, for every kind of `includeIf`. A test compares what a server receives from both.

Reading the global file in the store as well was tried first and is wrong: git decides there anew which conditional includes apply, so some settings arrived twice and others in another order.

| Carried over | Left behind |
|---|---|
| `url.*`, `http.*` except `saveCookies`, `credential.*`, `protocol.*`, `core.sshCommand`, `core.gitProxy`, `ssh.variant` | Everything else, such as `core.bare`, `core.worktree`, `core.hooksPath`, `extensions.*`, `fetch.*` and `transfer.*` |
| `remote.origin.` with `url`, `proxy`, `proxyAuthMethod`, `uploadpack`, `vcs` and `serverOption` | Other `remote.origin.*`: `fetch`, `tagOpt`, `prune` and `mirror` would bring or remove other references, and `promisor` and `partialCloneFilter` would make the store a partial clone |

What is lost by not reading the files, and by leaving settings behind. The fetch then fails and womm falls back as above, with git's own words:

- **`safe.directory`** does not reach the `git-upload-pack` that git starts for an `origin` on the same machine. If another user owns that repository, git refuses it although the developer has allowed it. After `git fetch origin` in the project the stale copy is up to date.
- **A credential helper that runs git** sees the carried settings, `credential.*` included, but neither the developer's aliases and other settings nor an answer to `git config --global`.
- **`transfer.fsckObjects`** and its like do not apply to the store.
- Not affected: the proxy variables, ssh's own configuration, and `core.askPass`, which is turned off in any case. Apple's git may still read a system file of its own, which names a credential helper. That was not tested.

The settings travel in the environment, in `GIT_CONFIG_COUNT` and its companions, so they are in no argument of the commands that womm starts. What git does with them is as with any `git fetch`: a password in the address, for example, can be seen in the arguments of `git-remote-https`.

## No prompt and no hang

`internal/git` already gives git no terminal and no way to ask. The fetch, with every command that belongs to it, may take one minute altogether. That is as long as the plan retries calls to GitHub, and enough for the few new commits that a fetch normally brings. Ending early is safe, because the project's own copy is then used. Git and everything it started are stopped as for any command. When the caller's context ends first, that is an error and not a stale base.

## What is downloaded

- **The project's commits are named to the server.** The store has no history of its own, so git would download all of it. With `core.alternateRefsCommand` womm names two commits that git can read from the project: its copy of the base, and HEAD. Git tells the server that it has them, and also uses them to check that what arrives is complete without walking the whole history.
- **Not git's default,** which runs `git for-each-ref` in the project and offers every reference there. That only reads, but it takes time in a repository with many references, and a command that the developer has configured can take its place. `git fetch --negotiation-tip` was the other choice. It does not help with the check for completeness.
- **Measured** with 2.38.0, 2.43.0 and 2.56.1 on a project of 60 commits that lacks only the newest: 5 objects, against 365 without this. A test pins that the first fetch and the next ones receive only the new commit, and nothing when the project has the tip already.

## What the store keeps

- **`refs/womm/base/<hash of the name>`** is the last tip fetched of each base, so later fetches are small and nothing prunes it. The hash is the SHA-256 of the branch's name. It keeps `release` and `release/1.0` from getting in each other's way, and `Main` and `main` apart where the file system ignores case. `--refmap=` keeps git from writing any other reference.
- **Several runs at once:** each fetches to `refs/womm/fetch/<random>` and reads its answer there. Then one command moves the base's reference and removes its own. If that fails, for example because another run or a crash has left a lock, the first reference stays and keeps the commit. `FETCH_HEAD` is not used, because runs would overwrite each other's.
- **Growth:** a killed run can leave its own reference behind, and a failed fetch can leave objects. `womm clean` will remove them with the store.

## What the project prunes, and damage

What the project already had is not copied into the store, and the project can prune it later. This can happen in an ordinary full clone.

- **The tip itself is gone:** every later fetch, of any base, would fail with "bad object". Before each fetch womm removes every reference in the store whose commit is gone, but only if it still leads to that commit, since another run may have moved it.
- **The tip is there and some of its files are not,** for example when a merge was fetched and the merged branch then pruned in the project. Git takes the commit to be complete. womm therefore checks each fetched commit as it does for an exact snapshot, which takes 0.1 to 0.2 seconds for 100,000 files. If something is missing, it removes its references to all bases, reports a stale base, and advises `git fetch origin` in the project. The next fetch then asks for what is missing.
- **An empty or damaged reference file,** as a power loss can leave, makes every fetch fail. womm removes it before the fetch.
- **What is not healed:** a damaged `packed-refs`, a damaged object or a lock file left by a crash. Only removing the store cures the first two, and the reason then says so. A lock on a base's reference does no harm.
- **History is not checked,** only the files of the tip. A missing older commit shows when the merge looks for a common ancestor.

## What a reason shows

A reason holds git's words, and git can repeat a setting: when a program is not found, for example, it prints the whole command. Before womm returns them:

- **Values are replaced** by the setting's name in brackets, such as `[core.sshcommand]`. This covers `core.sshCommand`, `core.gitProxy`, `credential.*`, `http.extraHeader`, `http.proxy`, and `proxy`, `uploadpack` and `serverOption` of `remote.origin`, from whichever file they come. The whole value is replaced, each of its lines, each word of 8 characters or more, and for a header also what follows the colon and the last word. A part shorter than 4 characters, and `true` and `false`, are left.
- **Addresses:** the user name and password are removed by `internal/git`. The part after a question mark in `remote.origin.url` and `url.*` is replaced as above.
- **A text that was cut** can start in the middle of a value. That end is replaced too.
- **Escape sequences and control characters** are removed, except line breaks.

Not covered: a password of fewer than 8 characters that a program prints apart from the rest of its setting, a value that a program or the server prints in another form, a secret in the path of an address, and secrets that a helper, ssh or a server has from elsewhere.

## Nothing in the project changes

A test compares every file of the project before and after, and ignores only the modification times of object files, as the snapshot store note allows. It turns on automatic maintenance, commit graphs, pruning, a file system monitor, reference logs, a `reference-transaction` hook and a command for alternate references, both for the project and globally, and reads from git's own trace that none of it ran in the project or the store.

Every setting that git 2.56.1 documents under the names that are carried over was looked through for one that makes git itself write a file or leave a process running. `http.saveCookies` is the only one: it writes the file that `http.cookieFile` names, which can lie in the project. It is left behind, also when it is set for one address. The file is still read. All others name files to read, limits, or choices for the connection.

`credential.helper`, `core.sshCommand`, `core.gitProxy`, `remote.origin.uploadpack` and `remote.origin.vcs` start programs that the developer has chosen, as `git fetch` would. What those write or leave running, such as a credential cache or a shared ssh connection, is up to them.

## Shallow and partial clones

- **The fetch works** when the server sends what the clone lacks, and changes nothing in the project.
- **It can fail** when the server uses pack bitmaps and a new commit brings back old content. The server takes the clone to have everything before its last commit and leaves that content out. Git notices that objects are missing and records nothing, womm falls back, and the store stays usable. After `git fetch origin` in a shallow project the base is fresh again. A partial clone needs `git fetch --refetch --no-filter origin`, which the reason says. Tested with `--depth=1`, `--filter=blob:none` and `--filter=tree:0` on the three versions above.
- **Naming no commits would avoid that,** at the price of the whole history, which the owner of such a clone has chosen not to download.
- **A shallow clone's history** cannot be walked in the store, and a stale base may lack files. The merge must check for both.

## Known gap

With git 2.54, a hook that the developer has written into the global configuration runs for the store too, as the snapshot store note says.

## Open question

A credential helper can keep its passwords in the project, as `credential.helper=store --file=.git/cred` does. Git tells the helper when a password has worked or was refused. After a successful fetch the helper then writes `.git/cred` anew, and after a refused password it takes that password out, which can leave the file empty. `git fetch` in the project does exactly the same. Principle 3 says that a run writes nothing into the project, and the maintainer has so far allowed only renewed times of object files. The options are:

- **Accept it and document it,** as part of using the developer's own credentials. This is what happens now.
- **Do not carry over a helper that only the project's own configuration defines.** A project whose credentials come only from such a helper would then always get a stale base.
