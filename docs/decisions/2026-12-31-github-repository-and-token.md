# The GitHub repository and the token

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "Login and repository". None of them changes a decision in it. They describe `internal/github`, which finds the repository that a run belongs to and the token to post to it with. Neither search makes a request to GitHub. Since 1 January 2027 `internal/run` and `womm doctor` find the repository in this way, and the [client](2026-12-31-github-client.md) its token.

## The repository

- **The first place that is set wins:** `repo` in `womm.yml`, then `WOMM_REPO`, then `origin`. An empty text counts as not set. A later place is not looked at, so a `WOMM_REPO` that is wrong does not matter when `repo` is set, and git is not asked when either is set.
- **One rule for owner and name,** the one that `internal/config` has for `repo`, through `config.IsRepo`. The owner has ASCII letters, digits, dashes and underscores and does not start with a dash. The name has those and dots, is not `.` or `..` and does not end in `.git`. That is a little wider than what GitHub allows, so a name that passes may still not exist: `octo/-app` is one that womm lets through without knowing whether GitHub has such names. Only GitHub can say so, and a wrong name gives no more than "not found".
- **womm reads the `womm.yml` of the commit,** so an error that asks for `repo` there also says to commit it.
- **`WOMM_REPO` is not an address.** It takes the owner and name only, as `repo` does. When it holds an address that womm knows, the error gives the text to set.
- **Letter case** is ignored in the host and kept as written in the owner and name. GitHub ignores it there, so anything that compares two repositories has to as well.
- **The result says where it came from,** so that womm can print the repository and its source before it posts.

### Which address of origin

- **The address that git pushes to,** from `git remote get-url --push --all origin`. A status has to land in the repository that the commit is pushed to, and that is not always where `origin` is fetched from: with `remote.origin.pushurl`, a developer may fetch from the original project and push to a fork.
- **Git applies `insteadOf` and `pushInsteadOf` itself,** with the developer's own settings, so an address that they shorten is seen in full.
- **`internal/snapshot` fetches the base from the other address,** the one for fetching. The two can be different repositories. Setting `repo` decides it for the posting.
- **Several push addresses:** git pushes to all of them. womm accepts them when all name the same repository on github.com, and otherwise asks for `repo`. It does not choose one.
- **A push address that is no address,** such as `no_push`, which some developers set to prevent a push, is refused, and the error shows it.
- **An empty `url` or `pushurl`** resets the list of addresses from git 2.46 on, seen with 2.56.1. Before that it is one more address, and womm refuses it. womm follows whichever git runs.
- **`remote.pushDefault` and `branch.<name>.pushRemote`** make a plain `git push` go to another remote than `origin`. womm does not look at them, as the plan names `origin`, and `repo` is the answer there.
- **`remote.origin.vcs`,** which gives the remote to a helper program, is not looked at either.
- **Other remotes** are never looked at, also when there is no `origin`.

### Which addresses are known

| Address | Notes |
|---|---|
| `https://github.com/octo/app` | A user name before the host is accepted. It only chooses the account that git logs in with |
| `git@github.com:octo/app` | The user must be `git` |
| `ssh://git@github.com/octo/app` | The user must be `git`. Port 22 may be written out |
| `git://github.com/octo/app` | No user |

Each may end in `.git`, in `/`, or in `.git/`. Everything else is refused, and the error shows the address and asks for `repo` or `WOMM_REPO`. That includes some addresses that would work: `http://`, `www.github.com`, `ssh.github.com` on port 443, `git@github.com:/octo/app`, and an ssh user that is not `git`, as some organisations have. A list that is too short costs one line in `womm.yml`. One that is too long could post to the wrong place.

**Which characters may stand before the path.** An address with `?` or `#` anywhere is refused before it is taken apart. For git, which leaves this to libcurl, both end the host: `https://evil.example?@github.com/octo/app` leads to `evil.example`, although `github.com` stands where a host usually does. The host has to be exactly `github.com` in any letter case, over ssh with `:22` or without, so no other character can be in it. A user name over https has ASCII letters, digits, `.`, `_` and `-` only. Git reads some others today as womm would, but a short list cannot be surprised by the next difference between two programs that read addresses. The price is that a user name such as `name%40example.com` is refused. A line break at the end of an address is refused too.

An ssh configuration can give the name `github.com` itself to another machine. womm does not read that file and does not notice.

### Passwords in an address

- **An address with a password is refused,** even if everything else about it is right, with advice to take the password out.
- **No message shows one.** Everything before the last `@` is replaced by `***`, unless it is exactly `git`. That includes a user name alone, because GitHub accepts a token there. A text with `?`, `#` or `::`, with two `://`, or with an odd word before `://`, is not shown at all, and neither is an address whose host is followed by `:` and something that is no port. The same holds for a value of `WOMM_REPO` or `repo` that is refused, through `config.ShowAddress`.
- **A password with a line break in it** stands on two lines of what git prints, and the first of them does not show that it is part of a password. When git prints more than one line and any of them has a user other than `git`, no line is shown.
- **What cannot be noticed:** a secret in the path of an address is shown, and so is a token that stands alone where an owner and name belong. A secret whose next line begins with exactly `git@` is shown up to the line break: for `https://TOKEN`, a line break and `git@github.com/octo/app`, the error shows `"https://TOKEN"`. An address that lost its host is shown with what follows the last `@`, so `https://user:abc@def` becomes `"https://***@def"`, also when `@def` was the end of the password.

## The token

- **`WOMM_GITHUB_TOKEN` first,** if it is set and not empty. `gh` is then not started.
- **Otherwise `gh auth token --hostname github.com`.** It is read when it is first asked for, and at most once for each `Login`. An error is kept too, also when the run was stopped, so a caller makes one `Login` for a run.
- **What counts as a token:** 1 to 4,096 visible ASCII characters, without a space. GitHub may change the form of its tokens, so no prefix is asked for. One line end after what `gh` prints is taken off, and nothing is taken off the variable.
- **What a token may do** is not looked at. Which permissions a narrow token needs is settled in milestone 4's proof, as the plan says, and so is the account a token belongs to, which only the API can tell.

### Which account gh answers with

womm honours what `gh` honours, and `gh` asks in this order:

1. `GH_TOKEN`, if set.
2. `GITHUB_TOKEN`, if set.
3. The login that `gh auth login` stored, for the account that is active in `gh`.

So a developer who has `GH_TOKEN` or `GITHUB_TOKEN` in their shell posts as the account of that token, whatever account `gh auth login` stored. `WOMM_GITHUB_TOKEN` comes before all three.

| Variable | What womm does |
|---|---|
| `GH_TOKEN`, `GITHUB_TOKEN` | Passed on to `gh`, as above. The commands of a project still never get them |
| `GH_HOST` | Passed on, without effect: `--hostname github.com` wins, because only github.com is supported |
| `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN` | Passed on, without effect: `gh` does not use them for github.com |
| `GH_CONFIG_DIR`, `XDG_CONFIG_HOME`, `HOME` | Passed on. They say where `gh` keeps its login. A relative path does not work, because `gh` starts in `/` |
| `GH_PROMPT_DISABLED`, `GH_NO_UPDATE_NOTIFIER` | Set to `1`, so that `gh` asks nothing and does not look for a newer version |
| `PWD` | Set to `/`, where `gh` starts. It would otherwise still name the project |
| `PATH` | Says which `gh` runs. An entry that is not a full path is skipped, because it could find a program in the project. It is passed on as it is |

The order and the effect of `--hostname` were seen with gh 2.89.0, with made-up tokens.

### How gh is started

- **In the folder `/`.** Version managers put a small program named `gh` on `PATH` that chooses the real one by files in the working folder. In `/` those are not the project's. A developer who installed `gh` with such a tool for one project only has to set `WOMM_GITHUB_TOKEN` or choose a version for everywhere.
- **A full path into the project on `PATH`** is followed, as for git. The developer put it there, and their own shell would run the same program.
- **Not through `internal/command`,** which writes what a command prints to a file. The token stays in memory.
- **In a session of its own,** so there is no terminal to ask on, and nothing to read on its input.
- **For at most one minute.** The system may ask the developer whether `gh` may read its password store, and that needs a person.
- **When the time is up or the run is stopped,** `gh` and everything in its process group get SIGKILL at once. `gh` has nothing to clear up. womm does not check afterwards that the group is empty, because nothing there writes to a place that a run relies on.
- **When `gh` ends by itself,** what it left behind is left alone, because it can be the system's password service. If that still holds the output open, womm waits 2 seconds and uses what `gh` printed.

### Where the token can go

- **`Token` prints as `github.Token`** with every verb, and as `{}` in JSON. The text sits behind a function, which nothing that looks inside a value calls. Only `Reveal` gives it.
- **No error holds what `gh` printed,** on either output. The errors name the exit status and what to do. `gh auth status` shows the reason.
- **womm puts it in no environment.** The variables that the developer set stay in womm's own environment, and `internal/runenv` keeps them from commands.

## For the pull requests that follow

- **Exit codes:** a `*RepositoryError` is meant to be exit code 2, "bad usage or invalid config", as a missing base is. It can be known before the checks run, since finding the repository needs no network. Any other error of `FindRepository` comes from git and must be treated as such: `git.ErrStopped` and `git.ErrStillRunning` can be in it. An error from `Token` comes after the checks.
- **After an error, look at the run's context** before reporting it. An error of `Token` wraps the reason when the run was stopped.
- **`Token` can block** for about a minute and 2 seconds. Callers that come meanwhile wait, and the context of the first one decides for all.
- **Do not compare two `Repository` values with `==`.** The letter case and the source can differ for the same repository.
- **Print the account and the repository** before posting, with `Repository.Source`.
- **Use `Reveal` only in the header of a request,** to the API address that the plan allows, and never in an error from the HTTP client.
- **A run that does not post** must not ask for the token, and has no need of the repository.
