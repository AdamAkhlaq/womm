# Fetching the base

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `Store.FetchBase` in `internal/snapshot`, which brings the tip of a run's base branch from the project's `origin` into womm's own git storage. The [snapshot store](2026-12-28-snapshot-store.md) is the repository that it works in.

## What the caller gets

- **Fresh:** the full hash of the commit that `origin` has just given.
- **Stale:** the project's own `refs/remotes/origin/<name>`, with the reason why the fetch failed. The run must show it. Running `git fetch origin` in the project then either shows the same problem or brings the project's copy up to date.
- **`ErrNoBase`:** the fetch failed and the project has no such copy.
- **`ErrNoSuchBranch`:** `origin` answered and does not have the branch. The project may still have an old copy, but the branch was renamed or deleted, so testing against it would be wrong however good the network is. Git gives this failure the same exit code as any other, so after a failed fetch womm asks again with `git ls-remote` and looks for the exact name.
- **No remote called `origin`,** or one without an address, is a failed fetch like any other.
- **An `origin` that is a shallow clone** makes git skip the branch and still succeed. womm notices that nothing arrived and treats it as a failed fetch.
- **Only branch names are accepted.** A hash, a tag and a full reference are not names of base branches. `HEAD`, a name that starts with `-` or `refs/`, a full hash, and whatever `git check-ref-format` refuses give `ErrNotBranchName` before anything is contacted.

## Reaching origin as the project does

The fetch runs in the store, with the project's top folder as the current folder, so a relative address or path in a setting means what it means in the project. The store reads the developer's global and system configuration itself. womm lists the settings of both repositories with `git config --list --show-origin` and carries over those that come from a file the store does not read: the project's own configuration, the settings of one worktree, and files that the global configuration includes only for some projects. A setting that both read is not passed twice, because a repeated `http.extraHeader` makes some servers refuse the request.

| Carried over | Left behind |
|---|---|
| `url.*`, `http.*`, `credential.*`, `protocol.*`, `core.sshCommand`, `core.gitProxy`, `ssh.variant` | Everything else, such as `core.bare`, `core.worktree`, `core.hooksPath`, `extensions.*`, `fetch.*` and `transfer.*` |
| `remote.origin.` with `url`, `proxy`, `proxyAuthMethod`, `uploadpack`, `vcs` and `serverOption` | Other `remote.origin.*`: `fetch`, `tagOpt`, `prune` and `mirror` would bring or remove other references, and `promisor` and `partialCloneFilter` would make the store a partial clone |

- **They travel in the environment,** in `GIT_CONFIG_COUNT` and its companions, before any that the developer has set there. A secret in them is therefore in no argument, file or error message.
- **When a setting that is left behind was needed,** the fetch fails and womm falls back as above, with git's own words.
- **Credential helpers and ssh commands are the developer's programs.** womm runs them as `git fetch` would, and what they write is up to them.

## No prompt and no hang

`internal/git` already gives git no terminal and no way to ask. The fetch, with every command that belongs to it, may take one minute altogether. That is as long as the plan retries calls to GitHub, and enough for the few new commits that a fetch normally brings. Ending early is safe, because the project's own copy is then used. Git and everything it started are stopped as for any command. When the caller's context ends first, that is an error and not a stale base.

## What is downloaded

- **The project's commits are named to the server.** The store has no history of its own, so git would download all of it. With `core.alternateRefsCommand` womm names two commits that git can read from the project: its copy of the base, and HEAD. Git tells the server that it has them, and also uses them to check that what arrives is complete without walking the whole history.
- **Not git's default,** which runs `git for-each-ref` in the project and offers every reference there. That only reads, but it takes time in a repository with many references, and a command that the developer has configured can take its place. `git fetch --negotiation-tip` was the other choice. It does not help with the check for completeness.
- **Measured** with 2.38.0, 2.43.0 and 2.56.1 on a project of 60 commits that lacks only the newest: 5 objects, against 365 without this. A test pins that the first fetch and the next ones receive only the new commit, and nothing when the project has the tip already.

## What the store keeps

- **`refs/womm/base/<hash of the name>`** is the last tip fetched of each base, so later fetches are small and nothing prunes it. The hash is the SHA-256 of the branch's name. It keeps `release` and `release/1.0` from getting in each other's way, and `Main` and `main` apart where the file system ignores case.
- **Several runs at once:** each fetches to `refs/womm/fetch/<random>` and reads its answer there. Then one command moves the base's reference and removes its own. If that fails, for example because another run or a crash has left a lock, the first reference stays and keeps the commit. `FETCH_HEAD` is not used, because runs would overwrite each other's.
- **Commits that the project has pruned:** a tip that the project already had is not copied into the store, and the project can prune it after a force push. Every later fetch, of any base, would then fail with "bad object". Before each fetch womm therefore removes the references whose commit is gone.
- **Growth:** a killed run can leave its own reference behind, and a failed fetch can leave objects. `womm clean` will remove them with the store.

## Nothing in the project changes

A test compares every file of the project before and after, and ignores only the modification times of object files, as the snapshot store note allows. It turns on automatic maintenance, commit graphs, pruning, a file system monitor, reference logs, a `reference-transaction` hook and a command for alternate references, both for the project and globally, and reads from git's own trace that none of it ran in the project or the store.

## Shallow and partial clones

- **The fetch works** when the server sends what the clone lacks, and changes nothing in the project.
- **It can fail** when the server uses pack bitmaps and a new commit brings back old content. The server takes the clone to have everything before its last commit and leaves that content out. Git notices that objects are missing and records nothing, womm falls back, and the store stays usable. After `git fetch origin` in the project the base is fresh again. Tested with `--depth=1`, `--filter=blob:none` and `--filter=tree:0` on the three versions above.
- **Naming no commits would avoid that,** at the price of the whole history, which the owner of such a clone has chosen not to download.
- **A base that was fetched may still lack files** that a partial clone never had, and a shallow clone's history cannot be walked. The merge must check for both.

## Known gaps

- If `origin` lacks `main` but has a branch that is really called `refs/heads/main`, git fetches that one.
- With git 2.54, a hook that the developer has written into the global configuration runs for the store too, as the snapshot store note says.
