# The GitHub client and the account

31 December 2026

These choices add to sections 9 and 14 of the [build plan](../plan.md). None of them changes a decision in it. They describe the part of `internal/github` that sends requests to the GitHub API, and `internal/githubtest`, the stand-in for GitHub in tests. Which repository and which token are used is in the note on [the repository and the token](2026-12-31-github-repository-and-token.md). So far the client only reads, and it reads one thing, the account. Nothing calls it yet.

Everything here was tried against the stand-in. How GitHub answers is taken from its documentation as we know it. The first request to the real GitHub is part of milestone 4's proof.

## The account

- **`GET /user`** gives the name of the account. The tokens of a developer answer it: the login of the GitHub CLI, and classic and fine-grained personal tokens.
- **It is asked once per client,** and an error is kept too.
- **A refusal (403)** is an error that says that the token has to be that of a person.
- **Open for the fallback in GitHub Actions (milestone 6):** the token that a workflow gets is not that of a person, and we expect GitHub to refuse it here. womm then says so and assumes no name such as `github-actions[bot]`. How to find the account there needs a proof inside Actions.
- **The name** may hold ASCII letters, digits, dashes and underscores, at most 100. womm prints it, so anything else is an answer that it cannot use.

## Requests

- **The token is read for the first request** and not before. Making a client reads nothing and sends nothing.
- **One request may take 15 seconds,** the answer included.
- **An answer may have 10 MiB.** A page of pull request comments can be large, and there has to be some limit. A longer one is refused, and womm stops reading there.
- **Redirects** are followed up to three times, and only to the same scheme, host and port. The token goes nowhere else. GitHub redirects within its API after a repository was renamed. This holds for reading. What a redirect means for a request that writes is decided with the first one that does.
- **A proxy** from the environment (`HTTPS_PROXY`, `NO_PROXY`) is used as Go does by default.

### Trying again

The plan has requests "retried for up to a minute on network errors, server errors and rate limits".

- **The minute is counted from the first try,** without the time to get the token. A try does not begin after it, and none may take longer than what is left of it.
- **The waits** are 1, 2, 4, 8 and 16 seconds, or longer if GitHub asks for it.
- **A rate limit** is status 429, or 403 with `Retry-After`, with `X-RateLimit-Remaining: 0`, or with "rate limit" in the message. womm waits for as long as `Retry-After` or `X-RateLimit-Reset` says, and for a minute if neither does. When that is longer than what is left, womm stops at once and says until when GitHub takes no requests.
- **What does not get better by waiting** is not tried again: every other refusal, an answer that womm cannot read, a certificate that is not trusted, and a proxy address that cannot be read.

### Errors

- **`*APIError`** has the reason, the HTTP status, GitHub's message and where the token came from. Its text says what to do.
- **It never holds the token, a header of the answer, or the address of a proxy.** If GitHub's message repeats the token, `***` stands there. The message is shown in quotes, with control characters written out, and cut at 200 characters.
- **Go's own words for a network error** are shown only for a failed connection and an untrusted certificate. Others can quote a broken answer, or the address of a proxy with its password, so womm uses its own.
- **A token that GitHub does not accept** is named by its source. womm cannot tell which of `GH_TOKEN`, `GITHUB_TOKEN` and the stored login `gh` answered with, so the message names all three.

## The address for tests

- **`WOMM_TEST_API_URL`** sends the requests to a stand-in, because the end-to-end tests run the real program. An empty value counts as not set.
- **Only a development build accepts it,** by the rule that `requires` in `womm.yml` follows (`config.IsRelease`). A release that finds it set refuses to go on. So the environment cannot point a released womm away from GitHub.
- **Only a literal loopback address with a port** is accepted, `http://127.0.0.1:8080` or `http://[::1]:8080`: any address of `127.0.0.0/8`, and no name, because `localhost` can be made to stand for another machine. womm puts the address together again from the number and the port that it read.
- **No proxy** is used for it, because the token would go through it.
- **The error does not repeat the value.**

## Starting gh

`gh` is started directly. If womm itself was started by a command of another womm run, it could pass on the file that it inherited as descriptor 83. `gh` only reads a token and ends, so this is left as it is.

## For the pull requests that follow

- **Exit codes:** an `*OverrideError` is exit code 2, and it is known before the checks run, so make the client then. An `*APIError` and an error from the login are 3, or 1 if the run had failed anyway. After any error, look at the run's context first: an error wraps the reason when the run was stopped.
- **Say it when `Override` is not empty,** on standard error and before anything is posted.
- **Print the account and the repository** before posting.
- **A request that writes** may have been carried out although its answer was lost. Whoever adds one says whether it may be sent again. A comment has to be looked for by its marker first.
- **Rate limits and lost connections can take a minute** for each request, and the first request can take another minute for `gh`.
