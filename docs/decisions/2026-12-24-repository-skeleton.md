# Repository skeleton

24 December 2026

These choices add to the [build plan](../plan.md). None of them changes a decision in it.

- **Module path:** `github.com/AdamAkhlaq/womm`.
- **Required check:** the one job the ruleset on `main` requires is named `required`. It accepts a skipped title check on a push to `main`, where there is no title, and no other skipped or cancelled job.
- **Title length:** the 72 character limit applies to the summary, not to the type and scope before it.
- **Title details:** a scope is lowercase, and "starts lowercase" means the summary's first character is a lowercase letter, not a digit or a symbol.
- **Layout:** code is laid out as `cmd/womm`, which stays as thin as possible, plus packages under `internal/`. Each package lands with the pull request that first needs it.
- **Command line:** it uses the standard library `flag` package rather than a framework, which keeps dependencies few.
- **End-to-end tests:** they build and run the real `womm` binary from a package under `internal/`, which is `internal/cli/e2e`. They were to have a CI job of their own. They have none: the `test` job runs them with the other packages.
- **Version pins:** the Go version is pinned in `go.mod` and the linter version in `.golangci-lint-version`. CI reads both files.
- **Runner images:** CI names explicit image versions, such as `ubuntu-26.04` and `macos-26-intel`, never the `-latest` labels. They are raised by hand in their own pull request, so a new image cannot break unrelated pull requests. This is the same reason the plan gives for pinning Go and the linter. The macOS jobs run on Intel because the arm64 macOS pool was not giving jobs a runner on 24 December 2026, and maintainers develop on Apple silicon, so local runs cover that architecture. They should move back to an arm64 image when capacity allows.
