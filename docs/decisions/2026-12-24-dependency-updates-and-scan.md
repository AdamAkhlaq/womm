# Dependency updates and the vulnerability scan

24 December 2026

These choices add to the [build plan](../plan.md). None of them changes a decision in it.

- **Update titles:** Dependabot uses `build(deps): bump ...` for Go modules and `ci(deps): bump ...` for GitHub Actions.
- **One dependency per pull request:** updates are not grouped. When a group holds a single update, Dependabot's title carries both versions and the group's name, which can be longer than the 72 characters a summary may have, depending on the dependency's name. The repository setting for grouped security updates should stay off for the same reason.
- **Known exception to the title rule:** a Go module with no tagged release has long pseudo-versions, and an update that names two of them produces a title that fails the check. The maintainer shortens that title by hand and the check runs again on the edit. This cannot happen while womm has no such dependency. The title rule stays the same for everyone.
- **Pace:** Dependabot looks once a week, proposes a release only once it is seven days old, and keeps at most two update pull requests open for Go modules and two for GitHub Actions.
- **Scan:** `govulncheck` runs on every pull request, on a daily schedule and on demand, in its own workflow that the `required` job does not depend on. GitHub switches the schedule off after 60 days without activity in the repository, and it then has to be enabled again by hand. The scan covers Linux and macOS separately, because the two builds can contain different code.
- **What fails the scan:** the job fails only when womm's code calls a vulnerable function. A vulnerability in a package that is only imported, or a module that is only required, is printed in the log and the job stays green.
- **Scan version:** `govulncheck` is pinned in the workflow and raised by hand, like the linter. The list of known vulnerabilities is not pinned: every run reads the current one.
