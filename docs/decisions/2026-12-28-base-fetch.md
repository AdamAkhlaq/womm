# Fetching the base

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `Store.FetchBase` in `internal/snapshot`, which brings the tip of a run's base branch from the project's `origin` into womm's own git storage. The [snapshot store](2026-12-28-snapshot-store.md) is the repository that it works in.

## What the caller gets

- **Fresh:** the full hash of the commit that `origin` has just given, of which the store has every file.
- **Stale:** the project's own `refs/remotes/origin/<name>`, with the reason why the fetch failed. The run must show it. Running `git fetch origin` in the project then either shows the same problem or brings the project's copy up to date. A partial clone may lack files of this commit.
- **`ErrNoBase`:** the fetch failed and the project has no such copy.
- **`ErrNoSuchBranch`:** `origin` answered and does not have the branch. The project may still have an old copy, but the branch was renamed or deleted, so testing against it would be wrong however good the network is. Git gives this failure the same exit code as any other, so after a failed fetch womm asks again with `git ls-remote` and looks for the exact name. If this second question fails, womm cannot tell, and the user gets the stale copy with git's words, which may be that the branch was not found.
- **`ErrBranchNotCommit`:** `origin` has the branch and it leads to a folder or a file. Git makes no such branch by itself, but a reference written by hand can be one. A branch that holds a tag object stands for the commit that the tag leads to, as in a merge.
- **`git.ErrStopped`:** womm was told to stop, by the context or by the channel of `git.StopNow`. That is no failure of the fetch, so there is no stale base. See below.
- **No remote called `origin`,** or one without an address, is a failed fetch like any other.
- **An `origin` that is a shallow clone** makes git skip the branch and still succeed. womm notices that nothing arrived and treats it as a failed fetch.
- **Only branch names are accepted.** `HEAD`, a name that starts with `-` or `refs/`, a full hash, and whatever `git check-ref-format` refuses give `ErrNotBranchName` before anything is contacted. The name of a tag looks like that of a branch, so it is asked for as one, and gives `ErrNoSuchBranch` unless `origin` has a branch of that name too. A short hash is treated in the same way.
- **Only a branch is fetched.** When there is no `refs/heads/main`, git also tries `refs/refs/heads/main`, `refs/tags/refs/heads/main`, `refs/heads/refs/heads/main` and the same under `refs/remotes/`, and would take a tag with that odd name. The fetch excludes those four places.

## Reaching origin as the project does

The fetch, and the `ls-remote` that may follow it, run in repositories of womm's own with the project's top folder as the current folder, so a relative address or path in a setting means what it means in the project. womm lists the settings that are in force in the project with `git config --list`, takes those that decide how git reaches `origin`, and gives them to these two commands in the same order. A setting without a value, such as `useHttpPath` alone under `[credential]`, is passed as `true`, which means the same. The commands read no global or system file. They therefore see the same values, as many times and in the same order, as `git fetch origin` in the project, for every kind of `includeIf`. A test compares what a server receives from both.

Reading the global file in the store as well was tried first and is wrong: git decides there anew which conditional includes apply, so some settings arrived twice and others in another order.

| Carried over | Left behind |
|---|---|
| `url.*`, `http.*` except `saveCookies`, `credential.*`, `protocol.*`, `core.sshCommand`, `core.gitProxy`, `ssh.variant` | Everything else, such as `core.bare`, `core.worktree`, `core.hooksPath`, `extensions.*`, `fetch.*` and `transfer.*` |
| `remote.origin.` with `url`, `proxy`, `proxyAuthMethod`, `uploadpack`, `vcs` and `serverOption` | Other `remote.origin.*`: `fetch`, `tagOpt`, `prune` and `mirror` would bring or remove other references, and `promisor` and `partialCloneFilter` would make the store a partial clone |

What is lost by not reading the files, and by leaving settings behind. The fetch then fails and womm falls back as above, with git's own words:

- **`safe.directory`** does not reach the `git-upload-pack` that git starts for an `origin` on the same machine. If another user owns that repository, git 2.43.0 from Ubuntu refuses it, although the developer has allowed it and `git fetch` in the project works. Git's own advice in the reason, to set `safe.directory`, then does not help. This does, in the project: `git config remote.origin.uploadpack "git -c safe.directory='/path/to/origin.git' upload-pack"`, with the path to the repository's git folder, which for one with a working copy ends in `/.git`. Without it, the stale copy is up to date after `git fetch origin`. The versions 2.38.0 and 2.56.1, built from source, did not refuse such an `origin`.
- **A credential helper that runs git** sees the carried settings, `credential.*` included, but neither the developer's aliases and other settings nor an answer to `git config --global`.
- **`transfer.fsckObjects`** and its like do not apply to the store.
- Not affected: the proxy variables, ssh's own configuration, and `core.askPass`, which is turned off in any case. Apple's git may still read a system file of its own, which names a credential helper. That was not tested.

The settings travel in the environment, in `GIT_CONFIG_COUNT` and its companions, so they are in no argument of the commands that womm starts. What git does with them is as with any `git fetch`: a password in the address, for example, can be seen in the arguments of `git-remote-https`.

## No prompt and no hang

`internal/git` already gives git no terminal and no way to ask. The fetch, with every command that belongs to it, may take one minute altogether. That is as long as the plan retries calls to GitHub, and enough for the few new commits that a fetch normally brings. Ending early is safe, because the project's own copy is then used. Git and everything it started are stopped as for any command. When the caller's context ends first, that is an error and not a stale base.

## Stopped is not failed

A fetch that came to its own limit gives the older base. One that was stopped must not, or womm would go on with an older base after the user had told it to stop. Git's error is the same for both, so womm asks in this order:

| What happened | What the caller gets |
|---|---|
| Something that git started may still be running | `git.ErrStillRunning`, whatever else happened |
| The outer context has ended | `git.ErrStopped` and the context's cause |
| Git was stopped and the limit has not passed | `git.ErrStopped` |
| Git gave no answer for any other reason: it could not be started, or the project's path leads elsewhere (`git.ErrMoved`) | That error |
| The limit has passed | The older base, stale because of the limit |
| Git ran and failed, or womm found something wrong with what it fetched | The older base, stale with the reason |

- **Only an answer counts as a failed fetch:** a `git.CommandError`, womm's own limit, and the reasons that this package gives itself. Any other error from `internal/git` says nothing about `origin`. After `git.ErrMoved`, for example, the older base could be another project's.
- **What a fetch leaves behind on purpose** is not in the first row. When git ends by itself in a command that contacts `origin`, `internal/git` does not look at what is left in its process group, such as a credential cache, and the base is fresh. A command that womm had to stop is in that row.
- **Before it returns an older base,** womm asks the project for it again. If the channel was closed at the moment when the fetch failed or came to its limit, that command does not start, and the error is `git.ErrStopped`.
- **A stop just after the fetch,** while womm checks what arrived or moves its reference, is `git.ErrStopped` too, although the commit is in the store.
- **After `git.ErrStillRunning`** the caller records no pass and goes no further. womm removes the `git.new-` folder that the fetch ran in, but what is still running can write there again, so a part of it can stay, and so can unfinished files in the store. Nothing reads either. The error keeps its identity everywhere in this package, and only secrets are taken out of its text.

## What is downloaded

- **The project's commits are named to the server.** The store has no history of its own, so git would download all of it. With `core.alternateRefsCommand` womm names two commits that git can read from the project: its copy of the base, and HEAD. Git tells the server that it has them, and also uses them to check that what arrives is complete without walking the whole history.
- **Not git's default,** which runs `git for-each-ref` in the project and offers every reference there. That only reads, but it takes time in a repository with many references, and a command that the developer has configured can take its place. `git fetch --negotiation-tip` was the other choice. It does not help with the check for completeness.
- **Measured** with 2.38.0, 2.43.0 and 2.56.1 on a project of 60 commits that lacks only the newest: 5 objects, against 365 without this. A test pins that the first fetch and the next ones receive only the new commit, and nothing when the project has the tip already.

## What the store keeps

- **`refs/womm/base/<hash of the name>`** is the last tip fetched of each base, so later fetches are small. The hash is the SHA-256 of the branch's name. It keeps `release` and `release/1.0` from getting in each other's way, and `Main` and `main` apart where the file system ignores case.
- **Each fetch runs in an empty repository of its own,** a folder called `git.new-` and a random number next to the store, which is removed afterwards. Its objects go straight into the store through `GIT_OBJECT_DIRECTORY`, and its only reference tells womm the tip. Then one `git update-ref` moves the base's reference in the store.
- **Why not fetch in the store:** after a fetch, git lists every reference of the repository and then opens each. An earlier form gave each run a temporary reference in the store. When one run removed its own between those two steps of another run, the other failed with "bad object", although `origin` was fine. Now no git that lists all references runs in the store: the check of a commit's files names the commit, and `update-ref` and `rev-parse` name one reference. The merge must keep to that, or bear that a reference changes. A lock around the fetch was the other choice. It would make runs wait for each other's network.
- **If the base's reference cannot be moved,** for example because another run or a crash has left a lock, the commit is in the store all the same and nothing prunes it. The reference stays at the older commit. A lock from another run is gone a moment later, and only the next fetch is larger. One that a killed `update-ref` left stays, so the later fetches grow with what `origin` has gained since and the project has not fetched itself. womm does not remove it, because it cannot tell the two apart. `womm clean` owes that. When two runs finish in the other order the reference goes back to the older commit, with the same effect.
- **Growth:** a run that is killed can leave its `git.new-` folder behind. A fetch that is killed, stopped or comes to its limit can leave its unfinished pack, a `tmp_pack_` file in `objects/pack` of the store with all that had arrived. Nothing reads either and nothing removes them yet, so they pile up. `womm clean` owes their removal, with the store or without it.

## What the project prunes, and damage

What the project already had is not copied into the store, and the project can prune it later. This can happen in an ordinary full clone.

- **The tip itself is gone:** git cannot read the base's reference in the store, so womm does not name that commit. References to other bases play no part in the fetch.
- **The tip is there and some of its files are not,** for example when a merge was fetched and the merged branch then pruned in the project. Git takes the commit to be complete. womm therefore checks each fetched commit as it does for an exact snapshot, which takes 0.1 to 0.2 seconds for 100,000 files. If `origin` has moved on first, git itself can fail, because it lacks what the new files are described against.
- **A second attempt** follows in both cases, and after most other failures when `origin` answers and has the branch. It does not name the commit that the store remembers, so git asks for what is missing. Both attempts share the one minute. There is none after a stop, for a branch that leads to no commit, or when womm cannot make the folder to fetch in: that says to look at the disk and the permissions, and nothing about a damaged store.
- **An empty or damaged reference file,** as a power loss can leave, counts as no reference. Git refuses to replace it, so womm removes it, and the fetch after that writes it anew.
- **A damaged `packed-refs` in the store** is found when the store is opened, and is `ErrUnusableStore`, which names the store. womm never writes that file, but git reads it for almost everything, and would then seem to complain about the project.
- **What is not healed:** a damaged object. Only removing the store cures it. The reason says so after two failed attempts, and asks the user to try `git fetch origin` in the project first. A lock file left by a crash makes later fetches larger, as described above.
- **History is not checked,** only the files of the tip. A missing older commit shows when the merge looks for a common ancestor.

## What a reason shows

A reason holds git's words, and git can repeat a setting: when a program is not found, for example, it prints the whole command. The following is done to git's words only. What womm adds, such as the path of a damaged store, stays as it is.

- **Values are replaced** by the setting's name in brackets, such as `[core.sshcommand]`. This covers `core.sshCommand`, `core.gitProxy`, `credential.*`, `http.extraHeader`, `http.proxy`, and `proxy`, `uploadpack` and `serverOption` of `remote.origin`, from whichever file they come. The whole value is replaced, each of its lines, each word of 8 characters or more, and for a header also what follows the colon and the last word. A part shorter than 4 characters, and `true` and `false`, are left.
- **The environment** can hold the same. `GIT_SSH_COMMAND`, `GIT_SSH`, `GIT_PROXY_COMMAND` and the proxy variables, such as `HTTPS_PROXY`, are replaced in the same way. `GIT_ASKPASS` cannot reach git's words, because womm sets it to nothing.
- **The name of a program alone is left,** as `credential.helper`, `core.sshCommand`, `core.gitProxy`, `uploadpack` or one of the first three variables. It is no secret, and without it git's message says little. A value counts as one only if it holds nothing but letters, digits and `/ . _ ~ + -`, such as `cache`, `osxkeychain` or a path. With anything else in it, a space or a semicolon for example, it can be a command that holds a secret, and is replaced.
- **Addresses:** the user name and password are removed by `internal/git`, unless they hold a line break or a `/`. So what stands between `://` and the last `@` in `remote.origin.url` and in both sides of `url.*` is replaced too. How depends on what it holds, as it is written or with its percent signs decoded:
  - **An ordinary user name** is replaced only where an `@` follows it. A name such as `octocat` is often also the owner in the path, and `user`, `token` or `host` are words that git uses itself. `git` stays. The password is replaced wherever it stands: together with the name, by itself, each end of it after an `@`, and each piece of it between `@` and `:`.
  - **With a `/`, `?`, `#`, `[`, `]`, `\` or control character in it, or an `@` in the user name,** any piece can be named alone: curl takes `SECRET` for the host in `https://SECRET?rest@host`, and git itself decodes `ssh://u:SECRET%2frest@host`. Then every piece between those characters, `@` and `:` is replaced wherever it stands, the user name too, and also each end after an `@`, each line and each longer word of a piece. For `https://git.example.com/@scope/project` that replaces the host, because womm cannot tell it from a password with a `/` in it.
  - **A piece of fewer than 4 characters** is left, here too.
- **The query of an address:** the part after the first question mark or `#` in `remote.origin.url` and `url.*` is replaced as a whole, and so is each piece of it between `?`, `#`, `&`, `=`, `;` and `,`, if it has 4 characters or more. Up to an `@` it can also be the end of a password, and is then also divided at the characters that divide that. All of these are also found when git prints them with percent signs, as it does when it asks for a password for an address with its path, and when the setting has percent signs that git prints decoded: womm compares the two after decoding each. For a path such as `/srv/c#/project` the reason then shows only its start.
- **A text that was cut** can start in the middle of a value, and of a letter. That end is replaced too.
- **Escape sequences and control characters** are removed, except line breaks.

Not covered: an address without `://`, such as `SECRET@host:path`, a token that is an ordinary user name in an address, if it is printed without the `@`, a piece of fewer than 4 characters of a password, if it is printed alone, a password of fewer than 8 characters that a program prints apart from the rest of its setting, a value that a program or the server prints in another form, a secret in the path of an address or of a program, and secrets that a helper, ssh or a server has from elsewhere.

## Nothing in the project changes

A test compares every file of the project before and after, and ignores only the modification times of object files, as the snapshot store note allows. It turns on automatic maintenance, commit graphs, pruning, a file system monitor, reference logs, a `reference-transaction` hook and a command for alternate references, both for the project and globally, and reads from git's own trace that none of it ran in the project or the store.

Every setting that git 2.56.1 documents under the names that are carried over was looked through for one that makes git itself write a file or leave a process running. `http.saveCookies` is the only one: it writes the file that `http.cookieFile` names, which can lie in the project. It is left behind, also when it is set for one address. The file is still read. All others name files to read, limits, or choices for the connection.

`credential.helper`, `core.sshCommand`, `core.gitProxy`, `remote.origin.uploadpack` and `remote.origin.vcs` start programs that the developer has chosen, as `git fetch` would. What those write or leave running, such as a credential cache or a shared ssh connection, is up to them.

## Shallow and partial clones

- **The fetch works** when the server sends what the clone lacks, and changes nothing in the project.
- **It can fail** when the server uses pack bitmaps and a new commit brings back old content. The server takes the clone to have everything before its last commit and leaves that content out. Git notices that objects are missing and records nothing, womm falls back, and the store stays usable. After `git fetch origin` in a shallow project the base is fresh again. A partial clone needs `git fetch --refetch --no-filter origin`, which the reason says. Tested with `--depth=1`, `--filter=blob:none` and `--filter=tree:0` on the three versions above.
- **A clone made with `--depth=1`** holds one branch only. When the base has a commit that this branch lacks, the fetch fails in the same way, and `git fetch origin` does not help. For a shallow project the reason therefore says to run `git fetch --unshallow origin`. womm goes by what git said when it found the project, so it needs no look at the `shallow` file. A damaged store in a shallow project gets this advice too, and nothing then speaks of the damage. If the reason stays after the advice was followed, the project is no longer shallow and the reason names the store.
- **Naming no commits would avoid that,** at the price of the whole history, which the owner of such a clone has chosen not to download.
- **A shallow clone's history** cannot be walked in the store, and a stale base may lack files. The merge must check for both.

## Known gap

With git 2.54, a hook that the developer has written into the global configuration runs for the store too, as the snapshot store note says.

## Open question

A credential helper can keep its passwords in the project, as `credential.helper=store --file=.git/cred` does. Git tells the helper when a password has worked or was refused. After a successful fetch the helper then writes `.git/cred` anew, and after a refused password it takes that password out, which can leave the file empty. `git fetch` in the project does exactly the same. Principle 3 says that a run writes nothing into the project, and the maintainer has so far allowed only renewed times of object files. The options are:

- **Accept it and document it,** as part of using the developer's own credentials. This is what happens now.
- **Do not carry over a helper that only the project's own configuration defines.** A project whose credentials come only from such a helper would then always get a stale base.
