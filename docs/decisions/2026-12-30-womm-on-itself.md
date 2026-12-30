# womm on its own repository

30 December 2026

These choices add to sections 6 and 18 of the [build plan](../plan.md). They do not change a decision in it. They describe the first `womm.yml` for a real project, this one, and the job in CI that builds womm from a pull request and runs `womm --no-mark --base none`.

## What womm.yml covers

- **The four checks are the four that CI requires of the code:** `go mod tidy -diff`, `go build ./...`, `golangci-lint run` and the tests, with the same flags as in the `test` job. So a commit that passes here should pass there on the same system.
- **One check for all tests.** The `test` job has four steps because a stalled macOS runner leaves nothing but the state of its steps. Here Go already runs packages side by side and names each one, and several `go test` at the same time would only compete.
- **With the race detector,** because a pass that means less than one in CI would mislead. It needs a C compiler. Without it one would need a second set of flags, and could not trust the result as much.
- **`lint` and `test` need `build`.** When the code does not compile, one check says so and the other two do not repeat it.
- **`files` for `tidy`, `build` and `lint`,** because they read Go files, the two module files and, for `lint`, its settings. A run does not use earlier passes yet, so today `files` only has to match something, but the lists are right for when it does. **`test` has none:** one test reads the plan and others read the workflows and `womm.yml`, so a list would be wrong as soon as a test reads one more file.
- **No check has `uses_git`.** Tests that use git make their own repositories. `go build` writes the commit into a program, but no result here depends on that.
- **`versions`** are those of Go, golangci-lint and git, because the tests start git. `jq` is not among them: one test needs it and is skipped without it, and a missing one would stop the run with exit code 4.
- **`setup` is `go mod download`,** so that a failed download is not reported as a failed build. It has no `cache`, because Go keeps modules outside the project and nothing in the clean copy would be worth keeping.
- **`GOENV` is `off` for every command,** because Go reads settings such as `GOFLAGS` from the file that `go env -w` writes below the home folder. With `GOFLAGS=-run=^$` there, a commit with a failing test passed. A `versions` command that prints those settings would only have made such a pass a different one. The price is that a proxy or a private module set in that file does not count either. Someone who can reach modules only that way runs `go mod download` in their working folder first: the modules are then in the cache that the checks use, and `setup` needs no network. That fails when the same file also sets `GOMODCACHE` or `GOPATH`, because the modules then land in another folder than the one that the checks use. A variable in the shell wins over the file, so `GOMODCACHE="$HOME/go/pkg/mod" go mod download` puts them in the right one.
- **A newer Go in `go.mod`** than the one installed is downloaded by the installed one, as outside womm. `GOENV=off` does not change that, and the `GOTOOLCHAIN=local` of the CI job does not reach the checks. Without a network the run stops at `versions` with Go's own message. `GOTOOLCHAIN: local` next to `GOENV` would refuse in place of downloading. It is left out because `CONTRIBUTING.md` relies on the download, and `versions` records the Go that was used.
- **The time limits** are far above what was measured, for slower machines. In the tests, Go's own limit of 7 minutes for a package comes first and names the test that hangs.

## What the other jobs still cover

macOS, the title of the pull request, CodeQL and the scan for known vulnerabilities. The jobs `lint` and `test` stay as they are, though this one repeats their work on Linux: if womm wrongly said that everything passed, they would still fail.

## The job

- **It is called `run womm on itself`,** with the key `self`. The plan reserves the name `womm` for the status that a run posts. `required` needs it, as it needs every job.
- **It tests the commit that GitHub checks out,** like the other jobs. For a pull request that is its merge into `main`, so the hash that womm prints is that one and not the head of the branch.
- **One commit of history is enough.** With `--base none` womm accepts a shallow clone and compares nothing with a base.
- **golangci-lint** is installed by the action that the `lint` job uses, from the same version file.
- **womm is started with `exec`,** so that it takes the place of the shell. GitHub sends its signal at a cancel, or when the time is over, only to the process that it started, and bash does not pass it on. womm would then run until it is killed, and nothing would name the check that hung. Two runs of a draft showed that it works, one cancelled and one with a limit of two minutes: womm stopped its checks in under a second and its summary named the one that never ended.
- **After a failure or a cancel `womm logs` prints everything,** since the run itself shows the last 40 lines of a failed command. When an earlier step failed and womm was never built, that step does nothing, so that the job has one red step and not two. The logs are not uploaded: they are short, and all of them are in the job's log then.
- **The limit is 20 minutes,** as for the `test` job. The job took 86 seconds in its first run, of which womm took 75.
- **Linux only.** On macOS the same run would add about 8 minutes of a runner for each push, going by the `test` job there, whose runners have also stalled. That job already runs womm on macOS through the end-to-end tests. It is worth adding once the stalls are explained.

## What the tests in cigate hold

- **Every job of `ci.yml`:** one table says for each job which steps it has and which keys. The first design held only the job `self`, and the same edits, such as another branch in the checkout, a container or another runner, passed in the others. A step is compared with every setting it has, so none can check out another commit, skip itself, hide a failure or put another program in womm's place. The scripts of `title`, `test` and `required` are not compared, because other tests here run them. The number of steps with tests may change. An unknown job is refused, so that a new one is added to the table and a reviewer sees it.
- **Every action, in every workflow,** has to name the 40 digits of a commit, and the same commit wherever it is used. Dependabot changes a version everywhere at once, so its updates need no edit in the tests. Before, `@main` passed.
- **The keys at the top of `ci.yml`** may be only `name`, `on`, `permissions`, `concurrency`, `defaults` and `jobs`. A list of the allowed ones also refuses `Env` and `Defaults` in capitals. What GitHub does with such a key is not known here, and nobody needs one.
- **`womm.yml`:** the variables, the `versions` commands, the `setup` command and the four checks with their `files` have to be exactly these. `before`, `after`, `copy`, variables from the shell and other checks are refused, and no check may be advisory or have a `dir`. Any other command could write a file into the clean copy, such as a Go file that keeps the tests from running, and womm says nothing about a file that is not tracked. `files` are held because, once passes are used again, a list that is too short would let an old pass stand for changed code.
- **What may change alone:** names of jobs and steps, time limits, `needs`, `uses_git`, and `files` and `cache` of `setup`. Tests make such edits and expect no complaint.
- **What they cannot see:** a womm that is itself wrong and says that all is well, which is one more reason for the other jobs. A full hash of a commit that does harm, if it is used everywhere: a hash only says that the action cannot change later. What the values of `permissions` allow, and what a script of `title` or `test` does besides what the tests look for. What the commit itself holds, such as a test that does nothing, a looser `.golangci.yml` or a test that writes files. And an edit to the tests in `internal/tools/cigate` in the same pull request.

## What a check gets, and where things land

This was looked at on Linux, with a home folder made for it.

- **The working folder** was unchanged after each run, ignored files included.
- **Go's module cache, its build cache and that of golangci-lint** are the developer's own, because `HOME` is passed on. They are shared with work outside womm and are not in the clean copy. So the first run with empty build caches took 3 minutes 27 seconds and the second 1 minute 35 seconds.
- **Tests that start git** need no name, address or global configuration. They bring their own.
- **womm inside womm** does not meet the outer run. The tests give it a home folder of their own, and so other storage and another lock. After a run, womm's storage held only the folder and the project of the outer one. The tests for ports passed too.
- **No test had to be changed,** and no variable of the shell had to be passed on.

## Surprises

None stops this repository from using womm. Those about womm are not changed here.

- **`setup.cache` is accepted and does nothing yet.** A run with it shows setup as passed and does not mention the cache. With `--json`, `setup_cache` holds only `null`. The next pull request for the setup cache changes that.
- **A proxy is not passed on.** `HTTPS_PROXY`, `NO_PROXY` and `SSL_CERT_FILE` do not reach a command, as the plan lists what does. Behind a proxy `go mod download` can fail with an error about the network that does not hint at womm. This was read from the list and not tried. A project can name them in `env.inherit_untracked`. This file does not, because most people need none.
- **`XDG_CACHE_HOME` and `XDG_CONFIG_HOME` are not passed on either.** womm's own files follow the first, but Go in a check uses `~/.cache`. With another folder there, the first run starts with an empty build cache in a second place.
- **`CI` is not passed on,** so three tests are not as strict under womm in CI as they are in the `test` job. Where `jq`, enough open files or, on macOS, a disk that ignores capitals is missing, they skip or go on instead of failing. The `test` job still fails.
- **Settings of Go below the home folder count, and womm does not know.** Here `GOENV` turns them off. Any other Go project that uses womm meets the same, and so may other tools that read settings from the home folder.
- **golangci-lint does not find in the clean copy what it kept for the same code in another folder.** In CI it took 36 seconds although its cache was restored. The copy has the same path in every run for a folder, so on a developer's machine the second run took 2 seconds.
- **When a check changes a tracked file,** womm names the file and not the check that did it, because it cannot tell. Every check that was running at that moment is shown with a cross, also one that did nothing wrong.
- **After a run that ends before its first command,** such as one with an unusable `womm.yml`, `womm logs` shows the logs of the run before, without a word about it.
- **`- run: a | b`** hides a failure of `a`, as the plan says, because `sh` has no `pipefail`. None of the commands here has a pipe.
