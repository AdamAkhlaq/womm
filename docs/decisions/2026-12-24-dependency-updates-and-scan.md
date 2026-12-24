# Dependency updates and the vulnerability scan

24 December 2026

These choices add to the [build plan](../plan.md). None of them changes a decision in it.

- **Update titles:** Dependabot uses `build(deps): bump ...` for Go modules and `ci(deps): bump ...` for GitHub Actions.
- **One dependency per pull request:** updates are not grouped. When a group holds a single update, Dependabot's title carries both versions and the group's name, which is longer than the 72 characters a summary may have. A single update can still be too long when a module has no tagged release and its version is a long pseudo-version. The maintainer shortens that title by hand, and the title rule stays the same for everyone.
- **Pace:** Dependabot looks once a week, proposes a release only once it is seven days old, and keeps at most two update pull requests open for Go modules and two for GitHub Actions.
- **Scan:** `govulncheck` runs every day and on every pull request, in its own workflow. It fails when it finds something, so the result is visible, but the `required` job does not depend on it. It scans once for Linux and once for macOS, because the two builds can contain different code.
- **Scan version:** `govulncheck` is pinned in the workflow and raised by hand, like the linter. The list of known vulnerabilities is not pinned: every run reads the current one.
