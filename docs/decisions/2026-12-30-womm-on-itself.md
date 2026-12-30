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
- **The time limits** are far above what was measured, for slower machines. In the tests, Go's own limit of 7 minutes for a package comes first and names the test that hangs.

## What the other jobs still cover

macOS, the title of the pull request, CodeQL and the scan for known vulnerabilities. The jobs `lint` and `test` stay as they are, though this one repeats their work on Linux: if womm wrongly said that everything passed, they would still fail.

## The job

- **It is called `run womm on itself`,** with the key `self`. The plan reserves the name `womm` for the status that a run posts. `required` needs it, as it needs every job.
- **It tests the commit that GitHub checks out,** like the other jobs. For a pull request that is its merge into `main`, so the hash that womm prints is that one and not the head of the branch.
- **One commit of history is enough.** With `--base none` womm accepts a shallow clone and compares nothing with a base.
- **golangci-lint** is installed by the action that the `lint` job uses, from the same version file.
- **After a failure `womm logs` prints everything,** since the run itself shows the last 40 lines of a failed command. The logs are not uploaded: they are short, and all of them are in the job's log then.
- **The limit is 20 minutes,** as for the `test` job. The job took 86 seconds in its first run, of which womm took 75.
- **Linux only.** On macOS the same run would add about 8 minutes of a runner for each push, going by the `test` job there, whose runners have also stalled. That job already runs womm on macOS through the end-to-end tests. It is worth adding once the stalls are explained.

## What the tests in cigate hold

- **The job:** its scripts have to be exactly the three it has now, so there is no early exit, no `|| true`, no other program in place of womm and no line that changes `PATH`. It may have no `if`, no `env` and no `working-directory`, and neither may its steps, except that the logs are only shown after a failure.
- **`womm.yml`:** the four checks have to be there with exactly their commands. None may be advisory or have a `dir`, and `test` may have no `files`. There may be no `env`, and no command may hold what changes the settings of Go, by the same list as for the `test` job. Other checks may be added.
- **What they cannot see:** a womm that is itself wrong and says that all is well, a step with an action that puts another program in the way, and a command, for example of a new check, that writes into a home folder without one of the known words. The first is one more reason for the other two jobs.

## What a check gets, and where things land

This was looked at on Linux, with a home folder made for it.

- **The working folder** was unchanged after each run, ignored files included.
- **Go's module cache, its build cache and that of golangci-lint** are the developer's own, because `HOME` is passed on. They are shared with work outside womm and are not in the clean copy. So the first run with empty build caches took 3 minutes 27 seconds and the second 1 minute 35 seconds.
- **Tests that start git** need no name, address or global configuration. They bring their own.
- **womm inside womm** does not meet the outer run. The tests give it a home folder of their own, and so other storage and another lock. After a run, womm's storage held only the folder and the project of the outer one. The tests for ports passed too.
- **No test had to be changed,** and no variable is passed on.

## Surprises

None stops this repository from using womm. Those about womm are not changed here.

- **`setup.cache` is accepted and does nothing yet.** A run with it shows setup as passed and does not mention the cache. With `--json`, `setup_cache` holds only `null`. The next pull request for the setup cache changes that.
- **A proxy is not passed on.** `HTTPS_PROXY`, `NO_PROXY` and `SSL_CERT_FILE` do not reach a command, as the plan lists what does. Behind a proxy `go mod download` can fail with an error about the network that does not hint at womm. This was read from the list and not tried. A project can name them in `env.inherit_untracked`. This file does not, because most people need none.
- **`XDG_CACHE_HOME` and `XDG_CONFIG_HOME` are not passed on either.** womm's own files follow the first, but Go in a check uses `~/.cache`. With another folder there, the first run starts with an empty build cache in a second place.
- **`CI` is not passed on,** so three tests are not as strict under womm in CI as they are in the `test` job. Where `jq`, enough open files or, on macOS, a disk that ignores capitals is missing, they skip or go on instead of failing. The `test` job still fails.
- **Settings of Go below the home folder count, and womm does not know.** Someone with `GOFLAGS=-short` in the file that `go env -w` writes gets that in every check. A pass could then mean less than it seems. A `versions` command could print those settings, at the price of a longer file.
- **golangci-lint does not find in the clean copy what it kept for the same code in another folder.** In CI it took 36 seconds although its cache was restored. The copy has the same path in every run for a folder, so on a developer's machine the second run took 2 seconds.
- **When a check changes a tracked file,** womm names the file and not the check that did it, because it cannot tell. Every check that was running at that moment is shown with a cross, also one that did nothing wrong.
- **After a run that ends before its first command,** such as one with an unusable `womm.yml`, `womm logs` shows the logs of the run before, without a word about it.
- **`- run: a | b`** hides a failure of `a`, as the plan says, because `sh` has no `pipefail`. None of the commands here has a pipe.
