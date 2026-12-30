# womm on its own repository

30 December 2026

These choices add to sections 6 and 18 of the [build plan](../plan.md). They do not change a decision in it. They describe the first `womm.yml` for a real project, this one, and the job in CI that builds womm from a pull request and runs `womm --no-mark --base none`.

## What womm.yml covers

- **The four checks are the four that CI requires of the code:** `go mod tidy -diff`, `go build ./...`, `golangci-lint run` and the tests, with the same flags as in the `test` job. So a commit that passes here should pass there on the same system.
- **One check for all tests.** The `test` job has four steps because a stalled macOS runner leaves nothing but the state of its steps. Here Go already runs packages side by side and names each one, and several `go test` at the same time would only compete.
- **With the race detector,** because a pass that means less than one in CI would mislead. It needs a C compiler. Without it one would need a second set of flags, and could not trust the result as much.
- **`lint` and `test` need `build`.** When the code does not compile, one check says so and the other two do not repeat it.
- **`files` for `tidy`, `build` and `lint`,** because they read Go files, the two module files and, for `lint`, its settings. A run does not use earlier passes yet, so today `files` only has to match something. **`test` has none:** one test reads the plan and others read the workflows and `womm.yml`, so a list would be wrong as soon as a test reads one more file.
- **No check has `uses_git`.** Tests that use git make their own repositories. `go build` writes the commit into a program, but no result here depends on that.
- **`versions`** are those of Go, golangci-lint and git, because the tests start git. `jq` is not among them: one test needs it and is skipped without it, and a missing one would stop the run with exit code 4.
- **`setup` is `go mod download`,** so that a failed download is not reported as a failed build. It has no `cache`, because Go keeps modules outside the project and nothing in the clean copy would be worth keeping.
- **`GOENV` is `off` for every command,** because Go reads settings such as `GOFLAGS` from the file that `go env -w` writes below the home folder. With `GOFLAGS=-run=^$` there, a commit with a failing test passed. A `versions` command that prints those settings would only have made such a pass a different one. The price is that a proxy or a private module set in that file does not count either. Someone who can reach modules only that way runs `go mod download` in their working folder first: the modules are then in the cache that the checks use, and `setup` needs no network.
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
- **After a failure or a cancel `womm logs` prints everything,** since the run itself shows the last 40 lines of a failed command. The logs are not uploaded: they are short, and all of them are in the job's log then.
- **The limit is 20 minutes,** as for the `test` job. The job took 86 seconds in its first run, of which womm took 75.
- **Linux only.** On macOS the same run would add about 8 minutes of a runner for each push, going by the `test` job there, whose runners have also stalled. That job already runs womm on macOS through the end-to-end tests. It is worth adding once the stalls are explained.

## What the tests in cigate hold

- **The job:** its runner and its steps have to be exactly what they are now, with every setting of each. So it cannot check out another commit, run in a container, skip a step, hide a failure or put another program in womm's place. The job may have no other settings than its name, runner, time limit and steps, and the workflow may set no variables for every job. The version of an action has to be the one that the `lint` job uses, so an update that changes both needs no edit in the tests.
- **`womm.yml`:** the variables, the `versions` commands, `setup` and the four checks have to be exactly these. `before`, `after`, `copy`, variables from the shell and other checks are refused, no check may be advisory or have a `dir`, and `test` may have no `files`. Any other command could write a file into the clean copy, such as a Go file that keeps the tests from running, and womm says nothing about a file that is not tracked. A new command is therefore also a change to the test, which a reviewer sees.
- **What they cannot see:** a womm that is itself wrong and says that all is well, which is one more reason for the other two jobs. What the commit itself holds, such as a test that does nothing, a looser `.golangci.yml` or a test that writes files. And an edit to the tests in `internal/tools/cigate` in the same pull request.

## What a check gets, and where things land

This was looked at on Linux, with a home folder made for it.

- **The working folder** was unchanged after each run, ignored files included.
- **Go's module cache, its build cache and that of golangci-lint** are the developer's own, because `HOME` is passed on. They are shared with work outside womm and are not in the clean copy. So the first run with empty build caches took 3 minutes 27 seconds and the second 1 minute 35 seconds.
- **Tests that start git** need no name, address or global configuration. They bring their own.
- **womm inside womm** does not meet the outer run. The tests give it a home folder of their own, and so other storage and another lock. After a run, womm's storage held only the folder and the project of the outer one. The tests for ports passed too.
- **No test had to be changed,** and no variable of the shell had to be passed on.

## Surprises

None stops this repository from using womm. Those about womm are not changed here.

- **`setup.cache` was accepted and did nothing** when this was written. It works now, as the note on [what a run tests](2026-12-29-what-a-run-tests.md#the-setup-cache) says. This file does not use it: `go mod download` writes to Go's module cache in the home folder, and only paths in the clean copy can be saved.
- **A proxy is not passed on.** `HTTPS_PROXY`, `NO_PROXY` and `SSL_CERT_FILE` do not reach a command, as the plan lists what does. Behind a proxy `go mod download` can fail with an error about the network that does not hint at womm. This was read from the list and not tried. A project can name them in `env.inherit_untracked`. This file does not, because most people need none.
- **`XDG_CACHE_HOME` and `XDG_CONFIG_HOME` are not passed on either.** womm's own files follow the first, but Go in a check uses `~/.cache`. With another folder there, the first run starts with an empty build cache in a second place.
- **`CI` is not passed on,** so three tests are not as strict under womm in CI as they are in the `test` job. Where `jq`, enough open files or, on macOS, a disk that ignores capitals is missing, they skip or go on instead of failing. The `test` job still fails.
- **Settings of Go below the home folder count, and womm does not know.** Here `GOENV` turns them off. Any other Go project that uses womm meets the same, and so may other tools that read settings from the home folder.
- **golangci-lint does not find in the clean copy what it kept for the same code in another folder.** In CI it took 36 seconds although its cache was restored. The copy has the same path in every run for a folder, so on a developer's machine the second run took 2 seconds.
- **When a check changes a tracked file,** womm names the file and not the check that did it, because it cannot tell. Every check that was running at that moment is shown with a cross, also one that did nothing wrong.
- **After a run that ends before its first command,** such as one with an unusable `womm.yml`, `womm logs` shows the logs of the run before. It names that run and the time when its log folder last changed, but it cannot say that a later run left no logs, only that this is possible.
- **`- run: a | b`** hides a failure of `a`, as the plan says, because `sh` has no `pipefail`. None of the commands here has a pipe.
