# womm build plan

Status: approved by the maintainer on 23 December 2026. Nothing in this repository has been built yet. The work starts at section 13: the maintainer's prerequisites, then milestone 1.

This document is the brief for building womm. It is meant to be enough on its own: someone who has not seen the planning conversation should be able to build from it. Where it leaves a detail open, the principles in section 3 decide.

## 1. Goal

womm ("Works On My Machine") is a command line tool that runs a project's checks on the developer's own machine and, only if they pass, marks the exact commit as passed on GitHub. That mark can then allow a merge or a release. It replaces paid CI minutes for solo developers and small trusted teams.

The command is `womm`. It prints `LGTM` when everything passes. The name is settled, and section 17 sets out exactly how it is written.

"Marking a commit" means posting a GitHub commit status: a small label on a commit with a name (`womm`), a state (passed or failed) and a one-line description. It is the green tick or red cross shown beside a commit and at the bottom of a pull request. Anyone with write access to a repository can post one. Vercel can hold a production release until a named status is green, and GitHub can block a merge on one (on public repositories and paid plans only).

The core promise: **a tick means these exact files passed, and it still counts after the merge.**

## 2. Who it is for

- First: solo developers with private repositories on GitHub's free plan who have run out of, or do not want to pay for, Actions minutes.
- Second: small teams whose members trust each other.
- Not in the first version: public projects that take pull requests from strangers. womm only ever runs code the developer chose to check out.

The one thing womm does better than the alternatives: **a pass belongs to the files a check depends on.** Nothing that already passed runs twice, including after a squash merge, and nothing gets a tick that did not pass.

When not to use womm: when a team needs proof that nobody on it could have faked, when checks must run on the production operating system, or when pull requests come from people who are not trusted. Cloud CI remains the right answer there.

## 3. Principles

These decide any question the plan does not answer.

1. **Never a false pass.** A failed, skipped, timed-out, interrupted or empty run never produces a green tick. When in doubt, womm runs the check again or refuses to mark.
2. **A pass belongs to file contents, not to a commit.** Each check's pass is tied to the files it depends on, so it survives a squash merge. A check that reads git history or the commit itself says so and is tied to its commit instead.
3. **It never disturbs the working folder** or a running dev setup. A run writes nothing into the project, including its `.git` folder.
4. **No server and no account.** It uses the GitHub login the developer already has. It makes no network calls except to GitHub, sends no telemetry and never checks for updates.
5. **Checks are plain commands.** womm knows nothing about any language, framework or package manager.
6. **GitHub and Vercel are the first targets, not assumptions.** Code that talks to GitHub sits behind one small interface so GitLab, Azure DevOps and others can follow. Release gates need no code in the first version: they read the GitHub status, or call `womm verify`.
7. **Honest about trust.** The mark is self-reported. womm says so in its README and in every pull request comment.
8. **Faster than cloud CI** for the same checks.

When quality and development cost pull apart, choose quality, simplicity, robustness and long-term maintainability.

## 4. Decisions already made

| Topic | Decision |
|---|---|
| When checks run | The developer runs `womm` by hand. No git hook in the first version |
| Where checks run | A clean copy of the exact snapshot on the developer's machine. No containers in the first version |
| What a branch run tests | The merge result: what the base branch will contain once the branch is merged (section 7) |
| What a tick means | The commit's own files passed. A branch that is behind its base is tested as a merge result and is not marked (section 9) |
| Config | One YAML file, `womm.yml`, parsed strictly (section 6) |
| Reuse | Per check, by the files it lists (default: all files). Passes expire after 24 hours by default |
| On the pull request | The tick plus one summary comment, updated in place. Full logs stay on the machine |
| AI review | No AI code in womm. Review is an ordinary check marked advisory |
| Ignored files | The config names each ignored file to copy into the clean copy |
| Databases and ports | womm provides free ports, a unique run name, and runs the project's own before and after commands |
| Environment | Checks see a minimal set of variables plus those the config names |
| GitHub login | Reuse the GitHub CLI login, with a `WOMM_GITHUB_TOKEN` override |
| Uncommitted work | `womm` tests the last commit. `womm --wip` tests work in progress and posts nothing |
| After a merge | Run `womm` on the base branch. A `womm merge` command comes later |
| Machine unavailable | A template GitHub Actions workflow, started by hand, runs womm and posts the same tick |
| Several runs at once | One run per working folder. Different worktrees of one repository may run side by side |
| Language | Go |
| Install | Homebrew and release downloads with checksums. npm later |
| Licence | MIT |
| Repository | Public from the first commit, under the maintainer's personal GitHub account |
| Commit email | GitHub's private no-reply address, never a real address |
| Platforms | macOS and Linux. No Windows in the first version |
| Name | `womm`, always lowercase. "Works On My Machine" appears only where section 17 lists |
| Branches | One long-lived branch, `main`. Short-lived work branches, pull requests only, squash merge only |
| Commits | Pull request titles follow Conventional Commits, enforced by a required check |
| Releases | A release pull request, opened by a bot and merged by the maintainer, tags and publishes each version |
| Contributors | No sign-off or agreement. Contributions come in under the MIT licence |

## 5. Everyday experience

### Commands

| Command | What it does |
|---|---|
| `womm` | Tests the last commit, marks it when its own files passed (section 9), and updates the pull request comment |
| `womm --wip` | Tests the working files as they are now, including uncommitted and untracked (not ignored) files. Posts nothing. Its passes are saved, so a later run on the same files reuses them |
| `womm --fresh` | Ignores saved passes and runs every check |
| `womm --no-mark` | Tests the last commit but posts nothing |
| `womm --only <check>` | Runs the named checks and everything they need, and saves their passes as usual. Posts nothing. Can be given more than once |
| `womm --dry-run` | Shows which checks would run and why, and which would be reused. It still builds the clean copy and runs the `versions` commands, so it takes a few seconds. Posts nothing |
| `womm --base <branch>` | Uses another base branch for this run. `--base none` tests the commit exactly as it is |
| `womm --keep` | Keeps the clean copy after the run and prints its path, for debugging a failure |
| `womm --json` | Prints the final result as one JSON object on standard output, with progress on standard error |
| `womm init` | Writes a commented starter `womm.yml`. It detects nothing about the project's stack. `womm init --fallback` also writes the fallback workflow (section 9) |
| `womm logs [check]` | Shows the full output of the last run in this folder, or of one check in it |
| `womm doctor` | Checks the things a run depends on and says how to fix each problem: git version, the GitHub login and which account it is, the detected repository and base branch, permission to post, a valid config, submodules or Git LFS, copy-on-write support, and a fallback workflow that pins an older womm. Exits 1 if it finds a problem |
| `womm verify [commit]` | Exits 0 if the commit's latest `womm` status on GitHub is a pass, 1 if it is not or there is none, and 3 if GitHub cannot be reached. For deploy scripts and platforms that cannot read GitHub statuses |
| `womm clean` | Shows how much disk womm is using and removes its caches, logs and leftover copies. It leaves alone anything a run in progress is using |
| `womm --version` | Prints the version |

### Exit codes of a run

| Code | Meaning |
|---|---|
| 0 | Every blocking check passed. The summary says whether the commit was marked |
| 1 | A blocking check, setup or `before` failed or timed out |
| 2 | Bad usage or invalid config |
| 3 | The commit's own files passed but it could not be marked (not on GitHub yet, or GitHub refused) |
| 4 | womm could not run: another run holds this folder, the branch conflicts with its base, a `copy` file is missing, the repository uses submodules or Git LFS, the disk is full, or an internal error |
| 130 | Interrupted |

Codes 2, 4 and 130 never post anything to GitHub. `--only` uses the same codes for the checks it ran. `womm logs`, `womm clean` and `womm init` exit 0, or 4 when they cannot do what was asked.

### A pass on a branch that is up to date

```
$ womm
womm  feature/login @ 3f9c2ab  (contains main @ 77aa01e)
      2 uncommitted files not included

  ✓ setup    reused
  ✓ lint     4s
  ✓ unit     reused, same files as 2 hours ago
  ✓ build    52s
  ✓ e2e      8m 31s
  ~ review   advisory, exit 0

LGTM  4 checks passed (1 reused) in 9m 32s
Marked 3f9c2ab on octo/app as octocat, and updated the comment on pull request 42
```

While checks run, a terminal shows one live line per running check with its elapsed time. When output is not a terminal, womm prints one line as each check starts and one as it finishes.

### A pass on a branch that is behind its base

```
$ womm
womm  feature/login @ 3f9c2ab, merged with main @ 77aa01e
  ...
LGTM  4 checks passed in 9m 40s, for the merge result
Not marked: 3f9c2ab is behind main, so its own files are not what was tested.
Merge it and run womm on main, which will take seconds. Or update the branch and run womm again.
Updated the comment on pull request 42
```

### A failure

```
  ✗ unit     7s, exit 1

unit, last 40 of 812 lines:
  ...
  full log: womm logs unit

Not marked. 1 of 4 checks failed, and 3f9c2ab shows as failed on GitHub.
```

"The useful part of a failure" is, in the first version, the last 40 lines of the check's combined output. Smarter extraction is later work.

### After a merge

A squash merge creates a new commit on the base branch. The release gate waits for its tick.

```
$ git switch main && git pull
$ womm
womm  main @ 9ab01cd

  ✓ all checks reused, files identical to the merge result tested for 3f9c2ab

LGTM  nothing to run
Marked 9ab01cd on octo/app as octocat
```

This takes seconds, not minutes: womm still builds the clean copy and runs the `versions` commands before it can tell that nothing needs to run. If the merged files differ from what passed, only the checks whose files changed run again. If the passes are older than the expiry, they run again. A `uses_git` check always runs again on a new commit.

### Why did this run again?

```
$ womm --dry-run
  lint     would run     src/app.ts changed since the last run
  unit     reused        passed 2 hours ago
  build    would run     src/app.ts changed since the last run
  e2e      would run     needs build
  review   would run     the last result is 26 hours old (limit 24h)
```

### A commit that is not on GitHub yet

womm runs the checks and saves the passes. When it comes to mark the commit and GitHub does not know it, womm says so and exits with code 3. After a push, running `womm` again takes seconds. womm never pushes.

## 6. Config file

`womm.yml` at the repository root. womm can be run from any folder inside the repository. An example with every top-level setting of the first version:

```yaml
version: 1
requires: ">=0.1.0"       # oldest womm that may use this file. Optional

base: main                # the branch this project merges into. Default: the repository's default branch
parallel: 4               # most checks running at once. Default: half the machine's cores
max_age: 24h              # how long a pass may be reused. Default 24h
repo: octo/app            # GitHub repository. Default: read from the origin remote

copy: [.env.local]        # ignored files the clean copy needs

env:
  set: { CI: "true" }                            # fixed values
  inherit: [NODE_ENV]                            # taken from your shell. A new value re-runs checks
  inherit_untracked: [SSH_AUTH_SOCK, DOCKER_HOST] # taken from your shell. Not part of a pass

versions:                 # commands whose output is part of every pass
  - node --version
ports: [app, db]          # free ports, passed as WOMM_PORT_APP and WOMM_PORT_DB

setup:                    # installs dependencies. Reused while its inputs are unchanged
  run: pnpm install --frozen-lockfile
  files: [pnpm-lock.yaml, package.json, .npmrc]
  cache: [node_modules]
  timeout: 30m

before:                   # runs every time at least one check will run
  - ./scripts/test-db-create.sh
after:                    # always runs if `before` started, even after a failure or Ctrl-C
  - ./scripts/test-db-drop.sh

comment:
  enabled: true           # post the pull request comment. Default true
  excerpts: auto          # include output in it: auto, always or never. Default auto

checks:
  - name: lint
    run: pnpm lint
  - name: unit
    run: pnpm test
    files: ["src/**", "package.json"]
  - name: build
    run: pnpm build
  - name: e2e
    run: PORT=$WOMM_PORT_APP pnpm e2e
    needs: [build]
    timeout: 20m
  - name: review
    run: ./scripts/review.sh
    advisory: true
```

A check has three more optional settings, shown here on their own:

```yaml
  - name: api
    run: pnpm test
    dir: packages/api     # folder to run in. Default: the repository root
    max_age: 1h           # overrides the top-level max_age for this check
  - name: changelog
    run: ./scripts/check-changelog.sh
    uses_git: true        # reads git history, so its pass is tied to the exact commit
```

### Rules

- **Strict parsing.** An unknown setting, a wrong type, a duplicate key or a duplicate check name is an error. YAML tags, anchors and aliases are rejected, so an unquoted pattern such as `!src/generated/**` fails loudly instead of being misread. Only one format is supported.
- **`version` and `requires`.** `requires` takes the single form `>=X.Y.Z`. A womm that does not know the file's `version`, or is older than `requires`, stops with an error that says which womm is needed. A development build with no version number satisfies any `requires` and says so.
- **`base`** may be a branch name or `none`. It is the one setting read from the commit at HEAD, because it is needed before the snapshot exists. Everything else is read from the snapshot.
- **`run`** is passed to `sh -c` in the check's `dir`. Standard input is empty and there is no terminal. `sh` has no pipefail, so `pnpm test | tee log` reports the exit code of `tee`: the documentation must warn about pipes.
- **`files`** are patterns in the style of `.gitignore`: `**` crosses folders, patterns are anchored at the repository root, match dotfiles and are case-sensitive. A leading `!` excludes, and the last matching pattern wins. Default: every file. `womm.yml` itself is never included unless a check lists it by name, because check definitions are fingerprinted directly (section 8).
- **An including pattern that matches no file is an error.** Otherwise a typo such as `scr/**` would give a pass that fits every commit. Excluding patterns may match nothing.
- **`needs`** orders checks. Unknown names and cycles are errors. A check whose need failed does not run and counts as failed. A blocking check may not need an advisory check.
- **`advisory: true`** means the check runs and is reported but never affects the tick or the exit code, whatever its own exit code.
- **`uses_git: true`** is for a check that reads git history, the branch or the commit itself. Its pass is tied to the exact commit and is never reused on another one. Only these checks receive `WOMM_COMMIT`.
- **`timeout`** defaults to 30 minutes for a check and for `setup`, and 5 minutes for each `before` and `after` command. A timeout is a failure.
- **Durations** are written like `90s`, `20m` or `24h`. `max_age: 0` means never reuse. There is no "never expire".
- **Check names** use lowercase letters, digits and dashes. `setup`, `before` and `after` are reserved.
- **Paths** in `copy`, `dir`, `setup.files` and `setup.cache` are relative to the repository root and may not be absolute or contain `..`.
- **`copy`** entries are files, not folders. Each must be ignored by git and must exist: a missing `copy` file stops the run. They are read from the folder womm was started in, which matters in a linked worktree.
- **`env`.** A name may appear in only one of the three lists. The minimal variables womm always passes, the GitHub token variables and anything starting with `WOMM_` may not be named. An inherited variable that is not set in the shell is passed as unset, and "unset" is what its fingerprint records.
- **`versions`** commands run before `setup`, so they can only ask about tools already on the machine. Tools that setup installs are covered by `setup.files`.
- **`setup.files` is required when `setup.cache` is set,** and should list everything the install reads: the lockfile, the package manager's own config, and any patches.
- **`setup.cache`** entries are folders or patterns such as `**/node_modules`.
- **`comment.excerpts`:** `auto` includes output unless a `copy` file cannot be cleaned of secrets (section 9), `always` includes it regardless, `never` leaves it out.
- **womm sets no `CI` variable itself.** A project that wants one uses `env.set`.
- Examples in this repository must stay generic. Nothing from any private project may be copied here.

### Checks share one clean copy

All checks of a run work in the same clean copy, several at a time. Two rules follow, and the documentation must state them plainly:

- A check may rely on another check's output only if it `needs` that check.
- Checks that write to the same paths must be ordered with `needs`.

Giving each check its own copy is later work.

## 7. How a run works

### What is tested

- **With `--wip`:** the working files as they are, including uncommitted and untracked files that git does not ignore.
- **The commit exactly as it is,** when any of these holds: the current branch is the base branch, HEAD is detached (as it is in a GitHub Actions checkout), or the base is `none`.
- **Otherwise, the merge result:** what the base branch would contain after merging the current branch into it. This is what cloud CI tests for a pull request. If the branch already contains the base, the merge result is the branch's own files.

How the merge result is found:

- **The base** is `--base` if given, else `base` in the `womm.yml` of the commit at HEAD, else the default branch the project has recorded for `origin`. If none can be found, womm stops with exit code 2 and asks for `base` to be set.
- **Fetching.** womm fetches the tip of the base branch from `origin` into its own storage, never into the project's `.git`, and never prompts for a password. If the fetch fails, it uses the base as the project last fetched it and says so. A stale base cannot cause a false pass, because a commit is only ever marked for its own files (section 9).
- **Merging** happens in womm's own storage, without touching the working folder. If the merge has conflicts, womm stops with exit code 4 and asks for the branch to be updated. A shallow clone with no shared history also stops with exit code 4 and a suggestion to fetch full history or use `--base none`.

After a squash merge, the base branch holds exactly the files that were tested, so its run takes seconds unless the base moved again in between.

### Steps

1. **Lock.** One run per working folder at a time, held with an operating system file lock so a crash releases it. A second `womm` in the same folder exits with code 4. Runs in different folders, including different worktrees of one repository, may proceed side by side.
2. **Snapshot.** Work out the snapshot as above and record it as a commit in womm's own storage. Load and validate `womm.yml` from the snapshot, not from the working folder.
3. **Clean copy.** Create a copy of exactly the snapshot (below). Copy in the `copy` files. Reserve the `ports`.
4. **Versions.** Run the `versions` commands inside the clean copy with the same environment the checks get. A command that fails stops the run with exit code 4.
5. **Plan.** Work out each check's fingerprint (section 8) and which checks hold a valid pass. Delete the saved pass of every check that is going to run. If no check needs to run, go to step 9.
6. **Setup.** If a saved cache exists for the current setup fingerprint, clone it in (copy-on-write where the filesystem supports it, a full copy otherwise) and skip `setup.run`. Otherwise run `setup.run`, and on success save the `cache` folders at once, before anything else can change them. A cache that has vanished means setup runs. A failed setup fails the run.
7. **Before, checks, after.** Run `before`, then the checks, in parallel up to `parallel`, ordered by `needs`. Then run `after`.
8. **Verify.** Each time a check finishes, and once more at the end, confirm the copy's tracked files still match the snapshot. If they do not, every check that was running since the last clean verification has failed, no further check starts, and the error lists the changed files.
9. **Report.** Print the summary, decide the tick and update the comment (section 9), and remove the clean copy unless `--keep` was given.

### The clean copy

- It lives in womm's own folder under the user's cache directory, at a path that stays the same for a given working folder. A stable path lets tools that trust or cache by path, such as direnv and mise, be set up once.
- It must not sit inside the project folder: tools such as Node look in parent folders, and a missing dependency could be found in the real project and pass wrongly.
- It is a real git repository that borrows the project's stored history without writing to it. It is checked out at the snapshot's commit, so the tree is clean and every snapshot file is tracked. For an exact run that is the tested commit itself. For a merge result it is a merge commit of the base and the branch, and for work in progress a commit on top of HEAD: both exist only in womm's storage.
- Checks may not rely on its branch names or remotes. A check that needs git state sets `uses_git` and should use only HEAD and its history.
- Fingerprints use file contents as git stores them. Line-ending and other checkout filters apply to the copy as they would to any checkout.
- **Not supported in the first version:** repositories with submodules or Git LFS files. womm stops with exit code 4 and a clear message, and `womm doctor` reports it.

### Environment given to every command

- A minimal set from the developer's shell: `PATH`, `HOME`, `USER`, `SHELL`, `TERM`, `TMPDIR`, `LANG` and `LC_*`.
- The `env.set` values, and the `env.inherit` and `env.inherit_untracked` variables.
- womm's own: `WOMM=1`, `WOMM_RUN_ID` (short, unique, lowercase letters and digits, so it is safe as a database name), `WOMM_ROOT` (the clean copy) and one `WOMM_PORT_<NAME>` per entry in `ports`. Checks with `uses_git` also get `WOMM_COMMIT`, the commit being tested.
- Never the GitHub token. womm always removes `GH_TOKEN`, `GITHUB_TOKEN` and `WOMM_GITHUB_TOKEN`.

`PATH` comes from the shell womm was started in, so the tool versions are the ones active there, which may not be the ones a file in the snapshot asks for. `versions` is how a project makes that count. The documentation must carry tested recipes for nvm, mise, asdf and direnv (section 15).

### Processes

- Each command runs in its own process group. Its output goes straight to a log file, so a background process it leaves behind cannot make womm hang.
- When a command's main process exits, womm stops whatever remains of its process group.
- To stop a command, womm asks its process group to terminate, waits 5 seconds, then kills it.
- Processes that leave the group, such as Docker containers, are the project's to stop in `after`.
- Ports are per run, not per check. Two checks that both start a server on the same port must be ordered with `needs`. A reservation lasts as long as its run's lock, so two womm runs on one machine never get the same port and a crashed run's ports are freed. Another program can still take a port in the instant before a check binds it: that produces a failure, never a false pass.

### Stopping

- Ctrl-C, a terminal closing, or a termination signal (SIGINT, SIGHUP, SIGTERM) stops every running command, runs `after`, removes the clean copy and exits 130. A second signal stops at once.
- Checks that had already finished keep their passes. The commit is not marked.
- After a hard kill or power loss, the next run removes the leftover copy. `after` did not run in that case, so a project's `before` command should be written to clear leftovers.
- Timeouts are measured by the clock. A machine that sleeps mid-run can cause a timeout, which is a failure, never a false pass.

### Storage

- Everything womm stores lives under the user's cache directory, readable only by that user: passes, setup caches, recent logs, clean copies and the git objects for snapshots. Logs hold unredacted output.
- A "project" is one repository together with all its worktrees.
- Pass records and other shared files are written whole and then renamed into place, so runs in different folders cannot corrupt each other.
- Kept automatically: logs of the last 20 runs per working folder, the 2 most recently used setup caches per working folder, and passes until they expire. `womm clean` removes everything that no run in progress is using.
- A run writes nothing into the project. The only commands that write project files are `womm init` and `womm init --fallback`.

## 8. Passes: when one is reused and when it is not

A pass is the record that one check succeeded for one fingerprint. A check is skipped only if a pass exists for exactly its current fingerprint and the pass is younger than `max_age`.

### The fingerprint

A check's fingerprint covers:

- the paths, modes and contents of every file matching its `files`, in the tested snapshot
- its own definition: `run`, `dir`, `timeout`, `uses_git`, and the fingerprints of the checks it `needs`
- the setup fingerprint (below)
- the `before` and `after` commands and the `ports` names
- the contents of every `copy` file
- the `env.set` values and the values of every `env.inherit` variable
- the output of every `versions` command
- the operating system and processor type
- womm's pass format version, raised whenever these rules change
- for a `uses_git` check only: the commit being tested

The setup fingerprint covers `setup.run`, `setup.cache`, the contents of `setup.files`, the `versions` output, the operating system and processor type, the `env` values above and the `copy` files. The setup cache is keyed by it and by the clean copy's path, so a cache is only ever restored to the path it was made at. Each worktree therefore builds its own cache.

Not covered: `advisory`, `env.inherit_untracked` variables, the repository's name or location, and the bytes of `womm.yml` (editing a comment changes nothing, because definitions are fingerprinted, not the file).

So a pass is **not** reused when any of these change: a file the check lists, its command, a dependency lockfile, an environment file, a tracked variable, a listed tool version, the machine type, or womm's own rules.

### When a pass is recorded

A pass is recorded only when all of these hold:

- the command exited with code 0 within its timeout
- setup and `before` succeeded
- the clean copy's tracked files matched the snapshot when the check finished
- the check was not stopped by a signal

### When a pass is deleted

**The moment womm decides a check will run, it deletes every saved pass for that check's fingerprint.** A pass exists again only if that run ends in one. So a pass always means "the most recent run of this check on these inputs passed", whether the run failed, was blocked by a failed need, was interrupted, or was cut off by a power loss. Without this rule, a check that fails under `--fresh` would be green again on the next plain run.

Runs in other folders can delete a pass at any time. So immediately before womm posts a `success` status, it reads every pass it is relying on again and confirms each still exists and is still within its age limit.

### The record

Each record holds the check name, the fingerprint, a separate hash for each part of it (files, definition, setup, environment, copied files, versions, machine type), the snapshot's tree hash, the commit and base commit it was tested for, when it ran, how long it took and the womm version. Records hold hashes only, never the values of variables or copied files.

Separately, for explanation only, womm keeps per project and check name what the most recent run saw: the same part-by-part hashes and the list of matched files with their content hashes, whatever the outcome. This is what lets `--dry-run` say which part or which file changed. It is never used to decide reuse.

### Advisory checks

An advisory check's result is recorded whatever its exit code, together with its cleaned output, and is reused under the same fingerprint and age rules. The pull request comment can then show a review again without running it again, with the time it really ran.

### Further rules

- **Age is measured from when the check really ran.** Reusing a pass does not renew it.
- **A check that must run makes every check it `needs` run too,** because a fresh clean copy does not contain their output. Saving and restoring check output is later work.
- **The pass store fails closed.** A record that is unreadable, malformed, from another format version or dated in the future is ignored and the check runs.
- **A failed or timed-out `after` is a loud warning,** in the summary and in the comment. It changes neither the passes, the tick nor the exit code, because cleanup failing does not make a passed check untrue.
- **After an upgrade that changes the pass format,** every check runs once, and womm prints one line saying why.
- **Passes are local to one machine and user** in the first version. The Actions fallback always runs fresh.
- **Known trade-off:** a `files` or `setup.files` list that leaves out something really depended on can reuse a pass it should not. The default (all files) is safe, the summary and comment always show which checks were reused, and `--fresh` runs everything.
- **Known limit:** a tick on GitHub is permanent, while passes expire. Expiry limits reuse, not ticks already posted.

## 9. GitHub

### The tick

**The `womm` status is only ever about a commit's own files.** womm never posts it, in either direction, on the strength of files the commit does not contain.

- **Success.** There is exactly one place in the code that can produce a `success` status. It requires all of: the tested snapshot is exactly the commit's own files, at least one blocking check exists, every blocking check holds a valid pass for that snapshot, each of those passes has just been read again from the store, and nothing blocking failed in this run.
- **On the base branch, on a detached HEAD, or on a branch that contains its base,** the tested snapshot is the commit's own files, so a passing run marks the commit.
- **On a branch behind its base,** the run tests the merge result, which is not the commit's own files, so no status is posted, pass or fail. The summary explains why and the comment reports the result. The passes are saved, so the run on the base branch after the merge takes seconds.
- **Failure.** A `failure` status is posted when the run tested the commit's own files and something blocking did not pass: a check, setup, `before`, or the tracked-file verification. Its description gives the reason, such as "1 of 4 checks failed". A failed merge-result run on a branch behind its base posts no status: it exits with code 1 and reports in the comment.
- Nothing is posted for an interrupted run, a config error, or a run that could not start (exit codes 130, 2 and 4), nor with `--wip`, `--no-mark`, `--only` or `--dry-run`.
- womm never posts a `pending` status, so a killed run cannot leave a commit stuck as "running".
- The description says how many checks passed and how many were reused, for example "4 checks passed, 1 reused". It is cut to GitHub's limit.
- GitHub calls are retried for up to a minute on network errors, server errors and rate limits. After that womm exits with code 3, or with code 1 if the run had failed anyway. GitHub allows 1,000 statuses per commit and name: beyond that womm says so and exits 3.

### The pull request comment

- For each open pull request whose head is the tested commit, one comment, found by a hidden marker on its first line.
- womm updates only a marked comment written by the account it is posting as. Otherwise it adds its own. So a developer and the Actions fallback each keep one comment, and a planted marker is never trusted.
- It states the commit, what was tested (the commit's own files, or the merge result with which base commit), whether the commit was marked, the time, the womm version and the GitHub account that ran it, and that the result is self-reported from a developer's machine.
- It lists each check with its result, duration and whether it ran fresh or was reused, the tail of any failed check's output, and the output of advisory checks (this is where review notes appear).
- The whole comment stays under 60,000 characters. Advisory output is cut to 200 lines per check.
- With no open pull request, for example on the base branch, there is no comment.

Before any output is posted:

- **Secrets are removed.** Every value of 8 characters or more from the `copy` files (read as `KEY=value` lines) and from the inherited variables is replaced by its name in brackets, such as `[DATABASE_URL]`. Because the name is shown, replacing an ordinary value such as `production` leaves the output readable. Shorter values are left alone.
- **A `copy` file that is not `KEY=value` lines** cannot be cleaned this way. With `comment.excerpts: auto`, output is then left out of the comment and womm says so. `always` posts it anyway.
- **Paths are rewritten:** the clean copy's path becomes `.` and the home folder becomes `~`.
- **Colour codes are stripped,** and output goes in a fenced code block longer than any run of backticks inside it, so `@name` and `#123` in test output notify nobody.

### Login and repository

- womm calls the GitHub API directly. It takes the token from `WOMM_GITHUB_TOKEN` if set, otherwise from the GitHub CLI (`gh auth token`). It reads the token only when it first needs the API, which is after the checks. Fetching the base branch uses the developer's ordinary git credentials, not this token.
- Before posting it prints the account and repository it is about to use. Someone with several GitHub accounts sets `WOMM_GITHUB_TOKEN` or switches the GitHub CLI's active account.
- It needs to write commit statuses and to read and write pull request comments, nothing else. The README documents a narrow fine-grained token, with the exact permissions confirmed in milestone 4.
- The repository comes from `repo` in the config, else `WOMM_REPO`, else the `origin` remote. If `origin` is not recognisably a github.com address, for example an SSH host alias, womm asks for `repo` to be set.
- Only github.com is supported in the first version.

### The fallback when the machine is unavailable

- `womm init --fallback` writes a template workflow, `.github/workflows/womm-fallback.yml`, started by hand (`workflow_dispatch`). It checks out the commit, installs a pinned womm release after verifying its checksum, and runs `womm` with `WOMM_GITHUB_TOKEN` set to the workflow's own token.
- A GitHub Actions checkout has a detached HEAD, so the fallback tests the chosen commit exactly as it is and marks that commit.
- The workflow asks for exactly these permissions: read contents, write statuses, write pull requests.
- It posts the same `womm` status, so one gate is satisfied two ways. The workflow's job must not itself be named `womm`.
- Where a GitHub rule requires the `womm` status, it must accept any source, because the developer's login and the Actions token are different sources.
- Each project adds its own tool setup and writes its `copy` files from Actions secrets.
- GitHub only offers a manually started workflow once its file is on the default branch.
- Nothing updates the pinned version automatically. `womm doctor` warns when it is older than the womm being run.
- This is why Linux support is required in the first version.

## 10. The Vercel release gate

No Vercel code is needed. Vercel's Deployment Checks read GitHub commit statuses.

Tested on 23 December 2026 with a throwaway repository and Vercel project, with `womm` as the required check:

| Question | Result |
|---|---|
| Can Vercel require a status posted from a developer's machine? | Yes. It appeared under "Import from GitHub" in the Deployment Checks settings once it had been posted to one commit |
| Is a production release with no `womm` status held? | Yes. Vercel shows "Waiting for checks to complete" |
| Does a status posted later release it? | Yes, within about a second |
| Does a failed status under another name block it? | No |
| After a failed `womm` status, does a later pass on the same commit release it? | Yes |

Setup recipe for the README: run `womm` once so the status exists, then in the Vercel project's settings open Deployment Checks, choose "Import from GitHub" and select `womm`.

One trap to document: on a private repository, Vercel refused to deploy a commit whose author email was not linked to a GitHub account ("GitHub couldn't verify an account for the commit"). That happens before any check is read.

Emergency route: Vercel's own Force Promote button skips the gate.

For platforms that cannot read GitHub statuses, a deploy script calls `womm verify` and stops if it fails.

## 11. Security and known limits

State these openly in the README.

- **The mark is self-reported.** Anyone with write access to a repository can post a `womm` status by hand. It is not independent proof.
- **Checks run as the developer.** A branch's code runs with the developer's full access to the machine and network. Leaving the GitHub token out of the environment is tidiness, not protection: a check can still read the developer's files. womm is not a sandbox. Run it only on code you would run anyway.
- **A pull request can weaken its own gate.** The tick says the checks listed in that commit's `womm.yml` passed. Review changes to `womm.yml` as you would review code.
- **A tick is about one commit's own files.** A branch behind its base is tested as a merge result and not marked. Where a GitHub rule requires `womm`, keep branches up to date with their base. An old tick on a branch says nothing about what happens once the base has moved: the comment and the run on the base branch do.
- **Checks that read git without saying so.** The clean copy is a real repository, so a build that stamps a version from git, for example, can read the commit without `uses_git`. Its pass is then reused on other commits. Declare such checks.
- **Not the production machine.** Checks run on the developer's operating system and tools. In particular, macOS usually ignores letter case in file names and Linux does not, so an import with the wrong case can pass locally and fail in production.
- **GitHub cannot enforce the tick on free private repositories.** Branch protection and rulesets need a public repository or a paid plan. There, only the release gate is enforced.
- **The fallback needs Actions minutes.** A private repository that has used its free minutes cannot run it until they reset. Vercel's Force Promote is then the only way past the gate.
- **Teams share one tick.** The last result posted wins, so one person's machine-specific failure can replace another's pass. The comment says who ran what. GitHub's merge queue is not supported.
- **Nobody is told that a merge is waiting.** After a merge made on GitHub's website, the release is held until someone runs `womm` on the base branch.
- **No scheduled runs.** womm has no background service. A scheduled run can use the Actions fallback.
- **Reuse depends on honest `files` lists** (section 8), and on checks not relying on each other's output without saying so (section 6).
- **Stacked pull requests** need `--base`, because womm does not look up a pull request's base.

## 12. Language, install, licence

- **Go.** One self-contained program with no runtime to install, easy to ship through Homebrew and to download in the Actions fallback, strong control over starting and stopping processes, and the language of the GitHub CLI and most similar tools. Keep dependencies few. The Go version and the linter version are pinned in the repository, so a new release of either cannot break unrelated pull requests.
- **Install:** a Homebrew tap, and GitHub release downloads for macOS and Linux on Intel and ARM with checksums. The Homebrew formula builds from source, which needs no Apple signing. The downloads are not signed in the first version: the README tells macOS users to install through Homebrew or with the documented download-and-verify commands, because a file downloaded in a browser is quarantined. `go install` also works and reports its version from the build information.
- **Licence:** MIT. Short, widely understood, and what comparable tools use.
- **Home:** the maintainer's personal GitHub account. If the project later moves to an organisation, GitHub redirects download links, the npm name is unaffected, the documented Homebrew command changes, and the `go install` path stops receiving updates. That cost is accepted.
- **Git:** 2.38 or newer, which the merge result needs. `womm doctor` checks it.

## 13. Milestones

Each one ends in something that can be checked. Do them in order.

### Before milestone 1: things only the maintainer can do

1. In GitHub's email settings, switch on "Keep my email addresses private". Leave "Block command line pushes that expose my email" off, since it could reject pushes to other repositories that use a real address.
2. Confirm this repository's local git email is the account's ID-based no-reply address (already set on 23 December 2026) and that no real address appears in any commit.
3. Reserve the npm name `womm` with a placeholder that points to the repository.

### The milestones

1. **Repository.** In this order: push a first commit to `main` (this plan, the licence, a README stub and the standard files), then switch on the branch rules of section 18, then add a Go skeleton and the GitHub Actions workflow through the first pull request. Done when a direct push to `main` is refused, a pull request cannot merge with a failing check or a title that breaks the commit rules, and the first squash-merged commit on `main` shows the no-reply address.
2. **Run.** `womm --no-mark`, `--wip`, `--only`, `--keep`, `--json` and `womm logs`: strict config, snapshots including the merge result, the clean copy, setup with cache, before and after, parallel checks with `needs` and timeouts, the environment, ports, process handling, locking, signals and exit codes. No GitHub and no reuse. From here on, this repository runs `womm --no-mark` on itself as a GitHub Actions job. Done when the commands and output in section 5 work on a sample project and the working folder, including its `.git`, is untouched.
3. **Passes.** Fingerprints, the pass store, reuse, deletion, expiry, `--fresh`, `--dry-run` and `womm clean`. Done when every rule in section 8 has a test.
4. **GitHub.** The tick, the pull request comment with its cleaning rules, login and repository detection, and `womm doctor`. Done when `womm` marks a real commit and the never-a-false-pass tests in section 14 pass.
5. **First real release.** The maintainer's first real project, a private web application with database and browser tests, adopts womm built from source, and its Vercel project requires `womm`. Changes to that project are made in its own repository with the maintainer's approval, and none of its code, data or business details may appear in this one. Done when a production release of it has been held and then released by a `womm` tick, including once after squash-merging a branch that was behind its base when it was tested.
6. **Release.** The release automation of section 18, rehearsed first on a scratch repository. The Homebrew tap. `womm init` and `womm init --fallback`. `womm verify`. Tested example configs for at least four stacks (Node, Python, Go and Rust), run in this repository's CI to prove womm is not tied to one. A published schema for `womm.yml` so editors can complete and check it. The README, with the Vercel recipe, the version manager recipes, the known limits and the comparison of section 16. Done when version 0.1.0 is published and a stranger can install womm and gate a project from the README alone. This completes the first version.

After the first version, in this order:

1. `womm merge`: check the pull request has passed, squash-merge it, and mark or re-check the new commit in one step.
2. An npm package, so JavaScript projects can pin the womm version.
3. An optional git push hook.
4. A check that lets a project's own script choose what to run, with the base commit recorded in the pass.
5. Saving and restoring a check's output, so `needs` does not force re-runs, and a separate copy per check.
6. Screenshots and files in the pull request comment.
7. Signed macOS downloads.
8. Submodules and Git LFS.
9. Per-check containers.
10. Other platforms: GitLab, Azure DevOps, GitHub Enterprise. Recipes for other release gates, such as Cloudflare.
11. Sharing passes between machines for teams.

Not planned: automatic fixes, opening pull requests, dashboards, background services, hosted servers, running GitHub workflow files, telemetry.

## 14. Testing

- **Unit tests** for config strictness, pattern matching, fingerprints, the pass store and output cleaning.
- **End-to-end tests** that run the real `womm` program against temporary git repositories and a local stand-in for the GitHub API that records every request.
- **The stand-in must behave like GitHub where it matters:** it rejects a status for an unknown commit, answers with redirects, server errors and rate limits on request, and returns merged as well as open pull requests for a commit.
- **The API address can be overridden for tests only.** womm refuses any override that is not a loopback address, so a real token can never be sent elsewhere.
- **No sleeps.** Tests of signals, timeouts and parallel runs wait on explicit signals from the test commands (a file appearing, a line printed), never on elapsed time. This is what makes the no-flaky-tests rule of section 18 achievable.
- **Speed is measured, not claimed.** Milestone 5 records the first project's full and reused run times beside its old cloud CI times, and the README reports them.

### Proof that womm never marks a commit that did not pass

Each row is an end-to-end test asserting that no `success` status is sent and no pass is recorded for the affected check.

| Situation | Expected |
|---|---|
| A check exits non-zero | `failure` status, exit 1 |
| A check times out | `failure` status, exit 1 |
| A check's need failed | `failure` status, the check did not run |
| Setup or `before` fails or times out | `failure` status, exit 1 |
| A check passes, then fails on a later run of the same inputs, then `womm` is run again | The check runs again. The old pass is gone |
| A check with a saved pass is interrupted during a `--fresh` run, then `womm` is run again | The check runs again. The old pass is gone |
| Another folder's run deletes a pass between this run's planning and its posting | No `success` status. The next run runs the check |
| A branch behind its base: the merge result passes | No status. Exit 0. The comment reports the merge result |
| A branch behind its base: the merge result fails | No status. Exit 1. The comment reports it |
| The base cannot be fetched, and a stale base is used | A commit is still marked only for its own files |
| The config has no checks, or only advisory checks | Exit 2, nothing posted |
| Invalid config, unknown setting, YAML tag or alias, a name in two `env` lists | Exit 2, nothing posted |
| An including `files` pattern matches nothing | Exit 2, nothing posted |
| A blocking check needs an advisory check | Exit 2, nothing posted |
| `requires` asks for a newer womm | Exit 2, nothing posted |
| A `copy` file is missing | Exit 4, nothing posted |
| A `versions` command fails | Exit 4, nothing posted |
| The branch conflicts with its base | Exit 4, nothing posted |
| The repository has submodules or Git LFS files | Exit 4, nothing posted |
| A check changes tracked files in the clean copy | `failure` status for every check running at the time |
| Interrupted by SIGINT, SIGTERM or SIGHUP during setup, during a check, and during `after` | Nothing posted, exit 130, no child process left |
| A check leaves a background process holding its output | womm does not hang, and the process is stopped |
| The commit is not on GitHub | Nothing posted, exit 3 |
| GitHub rejects the status | Exit 3, womm does not claim to have marked |
| HEAD moves during the run | Only the commit resolved at the start is ever marked |
| `--wip`, `--no-mark`, `--only` or `--dry-run` | Nothing posted |
| A second run starts in the same folder | Exit 4, nothing run or posted |

And three that must not block a tick:

| Situation | Expected |
|---|---|
| An advisory check exits non-zero | The tick and exit code are unaffected |
| `after` fails or times out | A warning. Passes, tick and exit code are unaffected |
| An excluding `files` pattern matches nothing | No error |

### Proof that reuse is exact

Each row asserts whether the check really runs again.

| Change since the pass | Expected |
|---|---|
| One byte in a file the check lists | Runs |
| A file outside its `files` | Reused |
| Its `run` command, `dir` or timeout | Runs |
| A `setup` file such as the lockfile | Every check runs, and setup runs |
| A `copy` file's contents, an `env.set` or `env.inherit` value, a `versions` output | Every check runs, and setup runs |
| An inherited variable becomes unset | Every check runs |
| An `env.inherit_untracked` value | Reused |
| A comment in `womm.yml` | Reused |
| A check it `needs` has a new fingerprint | Runs |
| The pass is older than `max_age` | Runs |
| The pass record is corrupt, from another format version, or dated in the future | Runs |
| The same files on a different commit: a squash merge of a tested merge result | Reused, and the new commit is marked |
| The same files on a different commit, for a `uses_git` check | Runs |
| The same files on a detached HEAD | Tested exactly, reused, and that commit is marked |

### A randomised test

Generate many random sequences of edits, runs, failures, interruptions, merges and base-branch movements. After each one, an independent checker in the test code recomputes from the repository whether the last posted status was deserved. The rule it checks: a `success` status on a commit implies that, for every blocking check, the most recent run on that commit's own inputs passed, within the age limit.

## 15. Experiments still to run

Ask the maintainer before any that touches GitHub or Vercel. The throwaway repository and Vercel project used on 23 December 2026 are not to be reused, so these need a new one.

1. **How long Vercel waits.** A release was held for 100 seconds in testing. Confirm it still releases after a wait longer than the slowest realistic run, at least 30 minutes.
2. **Failed GitHub Actions jobs under other names.** A failed commit status under another name did not block a release. Confirm the same for a failed Actions job, which is what a project that has run out of minutes will have on every commit.
3. **The fallback.** Confirm Vercel accepts a `womm` status posted from inside GitHub Actions with the workflow's own token, and that a GitHub rule requiring `womm` from any source accepts both.
4. **Squash merges and merge results.** Confirm that the files of a GitHub squash merge are identical to the merge result womm computed locally for the same branch and base.
5. **No-reply merges and Vercel.** After the maintainer switches on email privacy, confirm on a private repository that Vercel deploys a commit merged on GitHub's website. If it does not, the setting is switched off again.
6. **Setup cache.** Confirm that restoring a saved dependency folder into a clean copy works for pnpm, npm and a Python virtual environment, and measure it against simply running the install. Where it is unreliable, the documentation says not to cache that case.
7. **Version managers.** In a clean copy, try nvm, mise, asdf and direnv, and write the recipe each one needs.
8. **A real project in a clean copy.** Confirm database and browser tests run in a clean copy beside a running dev setup without clashing on ports or the database (part of milestone 5).
9. **Token permissions.** Confirm the smallest fine-grained token that can post the status and the comment.

## 16. Prior art and positioning

Read on 23 December 2026. Learn from these, and do not copy code without checking its licence.

Tools that mark a commit from a developer's machine:

- **DiversioTeam/local-ci-runner** (Go, MIT): the closest. Runs checks in a frozen snapshot, reuses a whole run for identical files and posts statuses. It reuses only whole runs, keeps its snapshot inside the repository, passes the full shell environment to checks, and treats an empty plan as a success. Its open issues are a useful list of failure cases.
- **lapdog-ci/lapdog-ci** (TypeScript, MIT): posts one status per check and has path filters. Results are reused per commit, not per file contents.
- **supapow/local-ci** (shell, MIT): a small script plus a Vercel build gate. Runs everything again after a merge.
- **basecamp/gh-signoff** (shell, MIT): posts the mark and manages the branch rule. Runs nothing.

Tools people will ask about, and the answer the README should give:

- **Turborepo, Nx and Bazel** already reuse task results by hashing their inputs. They do not mark the commit or gate a release. Use womm with them, not instead of them: a check's `run` can be `turbo test`, and womm adds the tick.
- **lefthook, pre-commit and plain git hooks** run checks at commit or push time in the working folder. They block the developer while they run, test whatever happens to be in the folder, and leave nothing on GitHub for a gate to read.
- **act and redwoodjs/local-ci** run GitHub workflow files locally. That is a different problem, and womm does not read workflow files.
- **kenn-io/roborev and kunchenguid/no-mistakes** do AI review and AI gating. womm runs tools like these as advisory checks and does not compete with them.

## 17. Name and branding

- **The name is `womm`, always lowercase.** That holds at the start of a sentence and in headings. Never "WOMM" or "Womm". Reword a sentence rather than capitalise it.
- **"Works On My Machine" is the expansion, in title case.** It appears in exactly four places: the README title, the GitHub repository description, the Homebrew description and the first line of `womm --help`. Everywhere else the tool is just womm.
- **README title:** `# womm - Works On My Machine`, with a plain dash.
- **The line under it:** "Run your checks locally. Mark the commit on GitHub only if they pass."
- **Repository description:** "womm (Works On My Machine): run your checks locally and mark the commit on GitHub only if they pass."
- **One name everywhere:** the command is `womm`, the config file is `womm.yml`, the commit status is `womm`, the Homebrew formula is `womm`. Environment variables use the prefix `WOMM_`, the only place capitals appear, because that is how environment variables are written.
- **In prose,** write `womm` in code formatting when it means the command to type, and plain womm when it means the project.
- **`LGTM` is the one piece of humour in the output.** It is printed only when every blocking check passed and never otherwise.
- **Tone:** the joke lives in the name. The README, the documentation, error messages and pull request comments are plain and calm, because people trust this tool to guard releases. No hype words, no emoji.
- **Symbols:** `✓`, `✗` and `~` are the only decoration in output. Where the terminal cannot show them, womm prints `ok`, `FAIL` and `note`.
- **No logo** in the first version.

## 18. Repository standards

The repository is public from its first commit and is held to a high bar from that commit on. Every rule below that GitHub can enforce is enforced by GitHub, for everyone including the maintainer.

### Branches

- **`main` is the only long-lived branch** and is always releasable.
- **A ruleset on `main`** requires a pull request for every change, allows squash merging only, keeps history linear, requires the required check to pass on a branch that is up to date with `main`, and blocks force pushes and deletion. No one bypasses it. No approving review is required, because a sole maintainer cannot approve their own pull request.
- **A ruleset on version tags** (`v*`) blocks changing or deleting them.
- **Work branches are short-lived** and named `type/short-description`, with the same types as commits: `feat/pass-store`, `fix/ctrl-c-cleanup`, `docs/vercel-recipe`.
- **One pull request is one logical change,** kept small enough to review in one sitting. Merged branches are deleted automatically.
- **No release or development branches.** Releases are tags on `main`. A maintenance branch is created only if an old version ever needs a fix after 1.0.

### Commits

- **Every pull request is squash-merged,** so it becomes exactly one commit on `main`. The repository is set to use the pull request's title and description as that commit's message, and the maintainer does not edit them in the merge box.
- **Pull request titles follow Conventional Commits:** `type: summary` or `type(scope): summary`. The types are `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci` and `chore`.
- **The summary** is in the imperative, starts lowercase, has no full stop and fits in 72 characters: `feat: reuse passes after a squash merge`.
- **A breaking change** is marked with `!` (`feat!: rename the files setting`) and explained in the description.
- **The description** says what changed, why, and how it was tested. A pull request template asks for those three things.
- **A check validates the title** and runs again when the title is edited. It reads the title only and never checks out or runs a pull request's code with elevated permissions. Commits inside a pull request are not checked, since they are squashed away.
- **Bots follow the same rule.** Dependency update and release pull requests are configured to use titles that pass.
- **Every commit carries the author's GitHub no-reply address,** never a real one.

### The required check

- **GitHub Actions is the gate on this repository,** not the `womm` tick. A pull request from a fork, a dependency bot or the release bot can never receive a tick posted from the maintainer's machine, and section 11 says not to run strangers' code locally.
- **One job is required.** It depends on every other job and passes only if all of them did, so renaming or adding a job never silently changes what is required. The rule accepts it from GitHub Actions only.
- **What it covers:** formatting, lint with a strict agreed rule set, tests with the race detector on macOS and Linux, the end-to-end suite, and the title check. From milestone 2, a job that builds womm from the pull request and runs `womm --no-mark --base none` on this repository with its own `womm.yml`.
- **The known-vulnerability scan** of dependencies runs on a schedule and reports on pull requests without blocking them, so an advisory published overnight cannot block unrelated work.
- **No path filters** on required workflows, since a skipped required check never reports and blocks the merge.
- **The maintainer also uses womm on this repository for real,** posting ticks from their own machine. That tick is not required here.

### Releases

- **Semantic versioning,** with tags of the form `v0.1.0` on `main`.
- **What the version number protects:** the commands and flags, the exit codes, the `womm.yml` format, the name and meaning of the `womm` status, and the environment variables given to checks. Not protected: the Go packages (all of them internal), the pass store format (a change only makes checks run again), the wording of output, and the shape of `--json` output until 1.0.
- **Before 1.0,** a breaking change raises the minor version and a fix raises the patch version. After 1.0, a breaking change raises the major version. The release tool must be configured for this explicitly, and for 0.1.0 as the first version, since neither is its default.
- **A bot keeps one release pull request open.** It raises the version and writes `CHANGELOG.md` from the merged pull request titles (`feat` raises the minor version, `fix` the patch). The maintainer merges it when a release is wanted.
- **The bot acts through its own GitHub App** (or a narrow token), not the workflow's default token. Pull requests and tags created with the default token do not start other workflows, so the release pull request's required check would never run.
- **Merging it publishes, in one workflow and in this order:** create the tag and a draft GitHub release, build the macOS and Linux downloads for Intel and ARM, write checksums and build provenance, attach them, publish the release, then update the Homebrew tap. One tool creates the release and the other only uploads to it. Nothing in a release is built or uploaded by hand.
- **The Homebrew tap is a second repository that holds only generated content.** The release workflow is its only writer: it writes the formula from a template, with the address and checksum of the release's source archive, and pushes it with a narrow token. Its commits use the no-reply address too.
- **`CHANGELOG.md` is generated** and never edited by hand.
- **Published versions are permanent.** A bad release is fixed by a new patch release. A tag is never moved or deleted.
- **0.1.0** is the end of milestone 6. **1.0.0** comes when the `womm.yml` format and the meaning of the tick have stayed unchanged through at least three months of real use.
- The fallback workflow template pins an exact womm version and its checksum.
- **The whole release path is rehearsed on a scratch repository** before 0.1.0. One thing to watch there: a draft GitHub release may not create its tag until it is published, which can confuse the release bot's search for the previous version.

### Quality

- **Every change in behaviour comes with a test** in the same pull request.
- **Every bug fix starts with a failing end-to-end test** that reproduces the bug the way a user would meet it.
- **No flaky tests.** A test that fails intermittently is a bug to fix at once. It is never retried, skipped or tolerated.
- **Few dependencies.** Each new one is justified in the pull request that adds it. Updates are proposed automatically.
- **Workflows are locked down:** third-party actions are pinned to a full commit hash, and each workflow asks for the least permission it needs.
- **No public Go API.** All code lives under `cmd/womm` and `internal/`, so it can be reshaped freely.
- **Documentation moves with the code.** A change a user can see updates the README or docs in the same pull request.
- **Decisions are written down.** A choice that changes or adds to this plan is recorded as a short dated note under `docs/decisions/`. When 0.1.0 ships, this plan is replaced by the README, the user documentation and those notes.
- **A tidy root:** README, LICENSE, CONTRIBUTING, SECURITY, CODE_OF_CONDUCT, CHANGELOG, the Go module files, `womm.yml`, `cmd/`, `internal/`, `examples/` and `docs/`. No generated files and no binaries are committed.
- **Output is plain:** no colour when the output is not a terminal or when `NO_COLOR` is set, and every error says what went wrong and what to do next.

### Community and security

- **CONTRIBUTING** explains the branch, commit and test rules above and states that contributions are accepted under the MIT licence. There is no sign-off line and no contributor agreement.
- **CODE_OF_CONDUCT** is the Contributor Covenant.
- **The README says what support to expect:** one maintainer, best effort, no promised response time.
- **SECURITY** explains how to report a vulnerability privately, and GitHub's private vulnerability reporting is switched on.
- **GitHub's free security features for public repositories are on:** secret scanning with push protection, dependency alerts and code scanning.
- **Issue templates** for a bug report and a feature request. The wiki, projects and discussions tabs are off until there is a reason to turn one on.
