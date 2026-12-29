# Three test steps in CI

29 December 2026

This choice adds to section 18 of the [build plan](../plan.md) and to [the time limit for each package's tests](2026-12-29-test-time-limit.md). It does not change a decision in either.

- **What happened since:** the job `test (macos-26-intel)` stalled once more, on `main` at `6f830e9`, with the limit of seven minutes in place. Again the step that runs the tests never ended, and GitHub has no log.
- **What is left of such a job** is the state of each of its steps, and nothing else. With all tests in one step, that says only that the tests were running.
- **The choice:** three steps in the same job, one after the other. The next stall names the group that was running. This is only for finding the cause, so once that is known one step may be enough again.
- **First `internal/setupcache`, alone:** from 13:17 on 29 December, four of the nine macOS jobs for a commit that changed this package stalled, and none of 18 others. Those others held the same code, so this may be chance. One of its tests also has about 2,000 files open at once, and another needs about 400 MB of memory. It comes first, so that nothing else has run on the machine yet: a stall there does not come from what another package left behind.
- **Then every other package** except the last two. The step takes the list from `go list` and leaves out the other groups, so a new package is tested without an edit here.
- **Last `internal/snapshot` and `internal/cleancopy`:** they are the slowest and start git most often. The slowest group is last because of the limit of seven minutes. A step that starts in the first eight minutes of the job reaches that limit before the job's own 15. With the slowest group in the middle, the last step began 434 seconds after the job did, which leaves less than a minute on a machine that is not even at its slowest.
- **How to read a stall:** the first step has about an eighth of the test time. If the runner stalls by itself at any moment, most stalls fall in the two later steps. Several in the first one would point at `internal/setupcache`.
- **What this changes by itself:** packages of different groups no longer run at the same moment. If it takes that load to stall the machine, the stalls end here without a name. So an end of the stalls is no proof that a package was innocent.
- **A failure hides nothing:** the later steps run when an earlier one has failed, unless the run is cancelled, and the job fails when any step fails.
- **What the tests in `internal/tools/cigate` hold:** together the steps test each package exactly once, each with `-race`, `-shuffle=on` and `-timeout 7m` and no other flag. A step fails when `go test` or `go list` fails, and when no package is left for it.
- **Not a job for each group:** each would need a macOS runner of its own, and the ruleset on `main` and the `required` job would have to know the new names.
