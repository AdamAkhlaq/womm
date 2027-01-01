# The GitHub client and the account

31 December 2026

These choices add to sections 9 and 14 of the [build plan](../plan.md). None of them changes a decision in it. They describe the part of `internal/github` that sends requests to the GitHub API, and `internal/githubtest`, the stand-in for GitHub in tests. Which repository and which token are used is in the note on [the repository and the token](2026-12-31-github-repository-and-token.md). The client reads the account, [the repository](2026-12-31-repository-on-github.md), [the womm status of a commit](2026-12-31-womm-status-of-a-commit.md), and [its open pull requests](2026-12-31-pull-requests-of-a-commit.md). It writes [a status](2026-12-31-posting-a-status.md) and [a comment](2026-12-31-posting-the-comment.md). Nothing calls it yet.

Everything here was tried against the stand-in. How GitHub answers is taken from its documentation as we know it. The first request to the real GitHub is part of milestone 4's proof.

## The account

- **`GET /user`** gives the name of the account and its numeric `id`. An answer without either is an error. The tokens of a developer answer it: the login of the GitHub CLI, and classic and fine-grained personal tokens.
- **It is asked once per client,** and an error is kept too.
- **A refusal (403)** is an error that says that the token has to be that of a person.
- **Open for the fallback in GitHub Actions (milestone 6):** the token that a workflow gets is not that of a person, and we expect GitHub to refuse it here. womm then says so and assumes no name such as `github-actions[bot]`. How to find the account there needs a proof inside Actions. The template of the plan's fallback gives womm that very token, so milestone 6 has to settle this before the fallback can post. Milestone 4 leaves it out.
- **The name** may hold ASCII letters, digits, dashes and underscores, at most 100. womm prints it, so anything else is an answer that it cannot use.

## Requests

- **The token is read for the first request** and not before. Making a client reads nothing and sends nothing.
- **One request may take 15 seconds,** the answer included.
- **An answer may have 10 MiB.** A page of pull request comments can be large, and there has to be some limit. A longer one is refused, and womm stops reading there.
- **Redirects** are followed up to three times, and only to the same scheme, host and port. The token goes nowhere else. GitHub redirects within its API after a repository was renamed. This holds for reading. A request that writes follows none.
- **A proxy** from the environment (`HTTPS_PROXY`, `NO_PROXY`) is used as Go does by default.
- **Only HTTP/1.1.** With `GODEBUG=http2debug=2` in the environment, Go prints every header of HTTP/2 to standard error, the token among them. It has nothing like that for HTTP/1.1.
- **No connection stays open after its answer.** The checks can run for many minutes between the first request and the next, and a request that writes could then fail on a connection that died meanwhile, without womm knowing whether GitHub carried it out. The price is a new connection, with its TLS handshake, for each request. Whoever adds the tick can measure whether that matters.

### Trying again

The plan has requests "retried for up to a minute on network errors, server errors and rate limits".

- **The minute is counted from the first try,** without the time to get the token. A try does not begin after it, and none may take longer than what is left of it. A request that writes has [its own rules](2026-12-31-posting-a-status.md).
- **If the caller's context has a deadline that comes earlier,** womm stops trying then. When there is no time left for the next wait, it returns at once with the reason, such as that GitHub could not be reached. If the time runs out while a request is under way, the error says what happened to it and that womm had no more time, and also wraps the context's own reason. Only a run that somebody stops is said to be stopped. The deadline should be a plain one: with a cause of its own, Go does not say that a request took too long. If the GitHub CLI has not given the token by then, the error says to look whether it waits for an answer. When something that it left behind holds its output open, womm returns up to 2 seconds after the deadline. This holds for `Account`, `Repository`, `Status` and `PullRequests`, and so for what `Pass`, `Fail` and `Comment` read with the first three before they start. What they do after that keeps its minutes and only ends when the context does: the tries to write, the looks between them, and the search for the comment. Only the error of such a look or search is longer too if the time runs out during its request. A caller without a deadline sees no difference.
- **The waits** are 1, 2, 4, 8 and 16 seconds, or longer if GitHub asks for it.
- **A rate limit** is status 429, or 403 with `Retry-After`, with `X-RateLimit-Remaining: 0`, or with "rate limit" in the message. womm waits for as long as `Retry-After` or `X-RateLimit-Reset` says, and for a minute if neither does. When that is longer than what is left, womm stops at once and says until when GitHub takes no requests. A time that has passed or is more than a day away is not shown: the text then says "for a while". womm does not try again when it is more than a day away.
- **What does not get better by waiting** is not tried again: every other refusal, an answer that womm cannot read, a redirect that womm does not follow or cannot read, a certificate that is not trusted, and a proxy address that cannot be read.

### Errors

- **`*APIError`** has the reason, the HTTP status, GitHub's message and where the token came from. Its text says what to do.
- **It never holds the token, a header of the answer, or the password of a proxy.** The message is shown in quotes, with control characters written out, and cut at 200 characters.
- **A message with a piece of the token is dropped whole.** womm keeps the first 1,000 bytes of GitHub's message, with those from its list of `errors` after it, and nothing of it if they hold any four characters in a row of the token, in capitals or not. A token of fewer than four characters counts as one piece. Whether the message speaks of a rate limit is still read from all of it.
- **The public prefix of a token is no secret:** `github_pat_`, `ghp_`, `gho_`, `ghu_`, `ghs_` and `ghr_`. A piece that lies wholly within the one that the token begins with does not count, so a message that says which kind of token to use is shown. A piece that reaches one character past the prefix counts.
- **What this does not find** is the token in another form, such as Base64.
- **Go's own words for a network error** are shown only for a failed connection and an untrusted certificate, and the latter in quotes, because they can hold text from the certificate. Others can quote a broken answer, or the address of a proxy with its password, so womm uses its own.
- **The host and port of a proxy** can be in the error for a failed connection, because they help to find the fault. One mistake makes a part of the password look like the host: with a `/` in it that is not written as `%2F`, as in `http://SECRET/x@host`, Go takes `SECRET` as the host, and the error names it.
- **A token that GitHub does not accept** is named by its source. womm cannot tell which of `GH_TOKEN`, `GITHUB_TOKEN` and the stored login `gh` answered with, so the message names all three.

## The address for tests

- **`WOMM_TEST_API_URL`** sends the requests to a stand-in, because the end-to-end tests run the real program. An empty value counts as not set.
- **Only a development build accepts it,** by the rule that `requires` in `womm.yml` follows (`config.IsRelease`). A release that finds it set refuses to go on. So the environment cannot point a released womm away from GitHub.
- **Only a literal loopback address with a port** is accepted, `http://127.0.0.1:8080` or `http://[::1]:8080`: any address of `127.0.0.0/8`, and no name, because `localhost` can be made to stand for another machine. womm puts the address together again from the number and the port that it read.
- **No proxy** is used for it, because the token would go through it.
- **The error does not repeat the value.**

## The guard in the tests

`TestMain` of every package that makes a client sets `HTTPS_PROXY` to `http://127.0.0.1:1`, where nobody listens, and unsets `NO_PROXY` and `no_proxy`. It does so before anything asks, because Go reads them once for each process. A request that is meant for the real GitHub by mistake then ends on this machine, unless the proxy setting itself is lost. So far that is only `internal/github`.

**The guard works only through the proxy setting.** A change to `NewClient` that keeps the real address and also sets the proxy to nil, as the override does, would let the tests look for `api.github.com`. So whoever tries single changes to that line still runs them without a network.

**One guard for all packages,** since 1 January 2027: `githubtest.LeadNowhere`, which `TestMain` calls. It takes the place of the proxy where nobody listens.

- **The proxy is a server of the tests** with a certificate that nobody knows. Every request to the real GitHub ends there before it is sent, and womm does not try again after such a fault. Where nobody listens, it goes on for about half a minute.
- **A womm that a test starts inherits it,** and the made-up token.
- **A source test holds who needs it:** each package with tests that makes a client, starts a womm, or uses `internal/cli`, `internal/doctor` or the stand-in. Now these are `internal/github`, `internal/cli`, `internal/cli/e2e`, `internal/doctor` and `internal/marking`. Other packages, such as `internal/run` and `internal/report`, have no client to ask with.
- **`githubtest.AssertNowhere` shows in each of them** that a request ends at that proxy. Without the guard it says so and sends nothing.

## Starting gh

`gh` is started directly. If womm itself was started by a command of another womm run, it could pass on the file that it inherited as descriptor 83. `gh` only reads a token and ends, so this is left as it is.

## For the pull requests that follow

- **Exit codes:** an `*OverrideError` is exit code 2. Make the client before the checks run, so that it is known then. An `*APIError` and an error from the login are 3, or 1 if the run had failed anyway. After any error, look at the run's context first: an error wraps the reason when the run was stopped.
- **Pass the run's own context to the first call of `Account`.** Its answer is kept, so an error from a shorter context would be kept too.
- **Print errors only through `report`,** and never `APIError.Message` by itself: it is GitHub's text as it came, control characters included.
- **Say it when `Override` is not empty,** on standard error and before anything is posted.
- **Print the account and the repository** before posting.
- **A request that writes** may have been carried out although its answer was lost. Whoever adds one says how womm finds that out before it sends it again. A comment has to be [looked for by its marker](2026-12-31-posting-the-comment.md) first.
- **Rate limits and lost connections can take a minute** for each request, and the first request can take another minute for `gh`. [`womm doctor`](2026-12-31-doctor.md) uses a context with a deadline. The error then still says why there was no answer.
