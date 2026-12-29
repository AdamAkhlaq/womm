# A time limit for each package's tests in CI

29 December 2026

This choice adds to section 18 of the [build plan](../plan.md). It does not change a decision in it.

- **What happened:** the job `test (macos-26-intel)` stalled five times: at `c6d0564` on 28 December, and at `f9e6975`, `408baf4`, `faf3261` and `0a70c7a` on 29 December. Everything before the tests was quick, and the step that runs them never ended. Each job ended exactly 20 minutes after it began, which is its limit, 15 minutes then, and the five that GitHub allows for cancelling. GitHub has no log of any of them.
- **Why Go may not have said:** `go test` ends a package's tests after 10 minutes and then names the test that was running and prints every goroutine's stack. That is counted from the start of the package. The tests start about half a minute into the job, so for a package that starts more than about four minutes later the job's limit, 15 minutes then, came first.
- **What the signs say:** they point at the runner, without proving it. A job that is cancelled on a working runner writes "The operation was canceled" and keeps its log, as three jobs did that a newer push cancelled during the tests (`18ef614`, `2f3974f` and `099afaf`). The stalled jobs did neither. Go's own limit would also have ended the job in time for a package that starts within 300 seconds of the job's start. `internal/snapshot` did so in 72 of 81 runs, but `internal/setupcache` may have started as late as 374 seconds. A test that uses up the whole machine could silence the runner too.
- **What the limit decides:** a test that hangs is named. If a job stalls again without a log, a test that hangs is the less likely cause.
- **The limit:** CI runs the tests with `-timeout 7m`. It is for each package, not for all of them together.
- **What bounds it from below:** the slowest package. In the 80 macOS runs of 29 December that finished their tests, it took 117 to 334 seconds, and in nearly all of them it was `internal/snapshot`. Four of those runs took more than 300 seconds, so a limit of five minutes would have failed healthy runs. Seven minutes is about a quarter more than the slowest one. A later run that day took 374 seconds, which leaves 46.
- **What bounds it from above:** the job's 20 minutes. A package that starts in about the first 12 minutes of the tests reaches its own limit first. All the tests together took up to 579 seconds in those runs.
- **A package that comes near the limit** is to be made faster. The limit is not raised without a look at why the package became slow, and never so far that the job's limit comes first again.
- **What this does not help with:** a runner that itself stands still, a package that starts in the last minutes of the job, and a job that is only slow. If no package needs seven minutes but all of them together pass the job's 20, the job still ends with nothing named. The macOS job of the pull request that added this limit took 706 seconds. That was close to the 15 minutes the job had then, which is one reason why it has 20 now.
- **Not `-v` or `-json`:** with several packages, `go test -v` holds back what a package prints until that package ends, so it would not name a test that still runs. `-json` does not hold it back, but its log is hard to read and it gives no stacks.
- **Locally** nothing changes. Nothing else ends the tests there, so Go's 10 minutes are right.
- **Later the same day** the tests were split over [several steps](2026-12-29-test-steps.md), each with this limit, because a job stalled again without a log.
