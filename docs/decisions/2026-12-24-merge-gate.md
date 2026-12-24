# The merge gate

24 December 2026

These choices add to the [build plan](../plan.md). None of them changes a decision in it.

- **The gate is tested:** the ruleset on `main` requires only the `required` job, so an edit to `ci.yml` can weaken every check at once without anything turning red. The tests in `internal/tools/cigate` read the workflows and run with the ordinary tests. The package holds only tests, so nothing of it reaches the `womm` binary.
- **What must be in `required`:** it needs every other job in `ci.yml`, runs with `if: always()` (GitHub counts a skipped check as passed), is shown as `required`, and no other job in any workflow is shown under that name. Its only step has no `if` and is given the real event name and the real results.
- **Its script is run, not compared:** the test runs it with `jq` against each job failing, being cancelled and being skipped. Only a skipped title check on a push may pass. A contributor without `jq` has this test skipped, but in CI a missing `jq` fails it.
- **What must hold for every job:** no `continue-on-error`, on the job or on any step, and no shell other than `bash`, which GitHub runs with `pipefail` when it is named.
- **When the workflow runs:** the events are pinned exactly. A title edit must start a run, a path filter would leave the check unreported, and a push run accepts a skipped title check, so it must cover `main` only. The concurrency setting is pinned too, so that a title edited during a run cancels that run and starts one that reads the new title.
- **What the test cannot judge:** a step's own `if`, which has honest uses, a command that hides its own failure, such as one ending in `|| true`, and what happens inside an action or a reusable workflow. Those are left to review.
- **The title is read live:** the title job asks the GitHub API for the pull request's title each time it runs, because the event that started a run keeps the old title when the run is re-run. The job's token has `pull-requests: read`, granted to that job alone, which pull requests from forks and from Dependabot also get. If the title cannot be read, the job fails.
- **Known limit:** "Re-run failed jobs" does not repeat a title job that already passed, so doing that on a run older than the last title edit keeps the old result. Re-run all jobs, or the newest run, instead.
