# A time limit for each package's tests in CI

29 December 2026

This choice adds to section 18 of the [build plan](../plan.md). It does not change a decision in it.

- **What happened:** the job `test (macos-26-intel)` stalled four times on 29 December: at `f9e6975`, `408baf4`, `faf3261` and `0a70c7a`. Everything before the tests was quick, the step that runs them never ended, and the job was cancelled at its limit of 15 minutes. GitHub kept no log, so nobody can say whether a test hung or the runner did.
- **Why Go did not say:** `go test` ends a package's tests after 10 minutes and then names the test that was running and prints every goroutine's stack. That is counted from the start of the package. The tests start about half a minute into the job, so for a package that starts more than about four minutes later the job's limit comes first.
- **The limit:** CI runs the tests with `-timeout 7m`. It is for each package, not for all of them together.
- **What bounds it from below:** the slowest package. In the 80 macOS runs of 29 December that finished their tests, it took 117 to 334 seconds, and in nearly all of them it was `internal/snapshot`. Four of those runs took more than 300 seconds, so a limit of five minutes would have failed healthy runs. Seven minutes is about a quarter more than the slowest one.
- **What bounds it from above:** the job's 15 minutes. A package that starts in about the first seven minutes of the tests reaches its own limit first. All the tests together took up to 579 seconds.
- **A package that comes near the limit** is to be made faster. The limit is not raised without a look at why the package became slow, and never so far that the job's limit comes first again.
- **What this does not help with:** a runner that itself stands still, and a package that starts in the last minutes of the job. Both still end without a log.
- **Not `-v` or `-json`:** with several packages, `go test -v` holds back what a package prints until that package ends, so it would not name a test that still runs. `-json` does not hold it back, but its log is hard to read, it gives no stacks, and it is lost with the rest of the log when the job is cancelled.
- **Locally** nothing changes. Nothing else ends the tests there, so Go's 10 minutes are right.
