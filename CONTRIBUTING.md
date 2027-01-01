# Contributing to womm

Thank you for wanting to help. womm guards releases, so the bar for changes is high and the rules below apply to everyone, the maintainer included.

womm has one maintainer and is supported on a best effort basis. Before starting on anything large, open an issue so the approach can be agreed first. The [build plan](docs/plan.md) says what the first version covers and what is deliberately left out.

## Branches

- `main` is the only long-lived branch and is always releasable.
- Every change reaches `main` through a pull request. Direct pushes are refused.
- Work branches are short-lived and named `type/short-description`, with the same types as commits: `feat/pass-store`, `fix/ctrl-c-cleanup`, `docs/vercel-recipe`.
- One pull request is one logical change, small enough to review in one sitting. A refactor and a change in behaviour do not share a pull request.

## Pull request titles

Every pull request is squash-merged, so it becomes exactly one commit on `main`. Its title becomes that commit's subject and its description becomes the body, so both matter.

Titles follow [Conventional Commits](https://www.conventionalcommits.org): `type: summary` or `type(scope): summary`.

- The types are `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci` and `chore`.
- The summary is in the imperative, starts lowercase, has no full stop and fits in 72 characters: `feat: reuse passes after a squash merge`.
- A breaking change is marked with `!`, as in `feat!: rename the files setting`, and explained in the description.

A required check validates the title. Commits inside a pull request are not checked, because they are squashed away.

The description says what changed, why, and how it was tested. The pull request template asks for those three things.

## Building and testing

You need the Go version named in `go.mod` (a recent Go downloads it for you) and [golangci-lint](https://golangci-lint.run/docs/welcome/install/) v2.16.0. The linter version is pinned in `.golangci-lint-version`, which CI reads.

```sh
go build ./cmd/womm              # build the womm binary
go test -race -shuffle=on ./...  # run the tests
golangci-lint run                # check formatting and lint
golangci-lint fmt                # fix formatting
go mod tidy -diff                # check that go.mod and go.sum are tidy
```

womm can run these checks too, in a clean copy of your last commit. They are listed in `womm.yml`:

```sh
go build ./cmd/womm              # build the womm binary
./womm --no-mark --base none     # run the checks of the last commit
./womm logs test                 # show everything that a check printed
```

womm reads `womm.yml` and all other files from the commit, so commit a change before you run it. The clean copy and the logs are in a folder named `womm` in your user cache folder, and the checks use the same Go caches as you do. Your working folder stays as it is. Settings made with `go env -w` do not count there, so if you need them to download modules, run `go mod download` first, or `GOMODCACHE="$HOME/go/pkg/mod" go mod download` if you have set `GOMODCACHE` or `GOPATH` that way.

CI runs the same checks on every pull request, with the tests on both macOS and Linux. One test needs `jq` and is skipped locally without it.

A new job in `.github/workflows/ci.yml` must also be added to the `needs` list of the `required` job. A test fails if it is not. That test runs in the `test` job, and an edit that weakens `required` can leave `required` green while `test` is red, so a pull request with a red `test` is never merged, whatever `required` says.

When you change something else in `ci.yml` or `womm.yml`, such as how the test steps are grouped, or add a check, make the same change in the copy of that file in `internal/tools/cigate/testdata`. The copy says what the file must contain, so that no check is weakened without a reviewer seeing it. A failed test names the file to edit. Names of jobs and steps, except those in a matrix, time limits, versions of actions, new jobs, and `needs`, `uses_git` and the `files` and `cache` of `setup` in `womm.yml` need no change there.

A separate workflow scans for known vulnerabilities with [govulncheck](https://go.dev/doc/security/vuln/) on every pull request and once a day. It is not required, so a failure there does not block a merge. If your change brought the finding in, fix it in the same pull request. If not, the maintainer deals with it separately.

## Tests

- Every change in behaviour comes with a test in the same pull request.
- Every bug fix starts with a failing end-to-end test that reproduces the bug the way a user would meet it.
- Flaky tests are not tolerated. A test that fails intermittently is a bug to fix at once. It is never retried or skipped.
- Tests never sleep. A test of signals, timeouts or parallel runs waits on an explicit signal, such as a file appearing or a line being printed, never on elapsed time.

## Code

- All code lives under `cmd/womm` and `internal/`. There is no public Go API.
- Dependencies are kept few. A pull request that adds one says why it is needed.
- Dependabot proposes updates to Go modules and GitHub Actions, so there is no need to open a pull request only to raise a version.
- A change a user can see updates the README or the documentation in the same pull request.
- A choice that changes or adds to the build plan is recorded as a short dated note under `docs/decisions/`.
- Examples must stay generic. Nothing from a private project belongs in this repository.

## Writing

- The name is `womm`, always lowercase, including at the start of a sentence and in headings. Reword a sentence rather than capitalise it.
- Documentation, error messages and output are plain and calm. No hype words and no emoji.
- Every error says what went wrong and what to do next.

## Licence

Contributions are accepted under the [MIT licence](LICENSE). There is no sign-off line and no contributor agreement.

## Conduct

Everyone taking part is expected to follow the [code of conduct](CODE_OF_CONDUCT.md).
