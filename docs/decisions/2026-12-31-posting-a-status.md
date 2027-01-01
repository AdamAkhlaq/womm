# Posting a status

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "The tick", and follow the notes on [the client](2026-12-31-github-client.md), [the repository](2026-12-31-repository-on-github.md) and [the womm status of a commit](2026-12-31-womm-status-of-a-commit.md). None of them changes a decision in the plan. `Client.Pass` and `Client.Fail` post a `womm` status on a commit. Since 1 January 2027 `internal/marking` [calls them](2027-01-01-order-of-marking.md).

## One place for a success

- **Only `Pass` posts `success`,** and only `Pass` and `Fail` post a status. Nothing posts `pending` or `error`.
- **`TestOnlyPassPostsSuccess` reads the source of womm and holds that.** No package but `internal/github` may import `net`, one below it that makes connections, or `crypto/tls`. None may import `log/syslog`, or a library from outside that is not on a short list, which today has only the one for YAML. In there, a table names each function that may write to GitHub, send any request, or name a state. What is not in it fails the test, and so does a line that nothing uses any more. A constant or a variable of the table may stand in one declaration only, so `var other = errFound` fails too.
- **What the test cannot hold:** a program that womm starts and that posts something, such as `gh`, a connection made by hand through `syscall`, and a text that was put together on purpose so that it is not seen. It also does not notice that `createComment` hands `errFound` on to a variable of the package. All of these have to be written on purpose. The other half is the review of every pull request that adds a line to the table. A new function that writes must not send a state.
- **`Pass` takes a function `confirm`** and asks it before every try, the first one included. Another run can delete a pass while womm waits to try again. An error from it ends the matter without a status. Without the function, `Pass` refuses.
- **What `confirm` looks at is not decided here.** Section 9 lists what a success requires. Which passes have to exist, and how old they may be, is in the note on [marking a commit](2026-12-31-marking-a-commit.md).

## When a status counts as posted

- **GitHub answers 201, and the answer has the state, the name `womm`, the account of the token and an `id` that is higher than that of the status before.** Nothing else counts, and above all not that womm finds such a status in the list. womm does not read the addresses in the answer.
- **An answer of 2xx that does not say so** is an error that leaves open whether the status is there. womm does not send it again, because it would get the same answer.
- **`ErrMaybeDone`** marks every error after which only GitHub knows. The text then says to look there. After any other error from the two, no status was posted. Once an answer was lost, every later error has the mark too, also a refusal or an error from `confirm`: that womm found no new status is no proof that none arrived, because GitHub can be late to list it.

## Trying again

A read can be repeated at will. For a request that writes:

- **Before every other try, womm waits, reads the latest `womm` status and asks `confirm`.** That holds after a lost answer and after a server error (5xx), when GitHub may have carried the request out, and also after a rate limit, when it has not. Another run can post in each of these waits.
- **womm reads the latest status before the first try too.** Only so can it tell afterwards whether one is new. That costs one request for each run that posts.
- **A status is new if its `id` is higher.** Another `id` alone says little: GitHub can be late to list a status, and then an older one comes first. This rests on ids that grow with time. If they did not, womm would take its own status for an old one, and end with an `ErrMaybeDone`. It would never say that a status is there when it is not.
- **A new one with the state that womm wanted, by the same account,** does not end the matter. It can be womm's own, or one from another run of the same developer, but the list can be late both times, and then GitHub shows a newer one with another state. So womm asks `confirm` and posts again, which changes nothing if it was posted before.
- **Any other new one** stays. womm does not post over what another run has found meanwhile. It says who posted it, and to run womm again. But a list that is late can hide a newer status of a colleague too, and then womm posts over it.
- **The price** is that a commit can get the same status twice after a lost answer, and both count towards GitHub's limit of 1,000. And if GitHub carries out each request but answers with a server error each time, womm ends with an `ErrMaybeDone` although the status is there. That is the safe side. The minute bounds how often womm repeats it.
- **Every other refusal is final.**
- **All of this has one minute,** counted from the first try, and the looks are part of it. The time for the first `confirm` is not. Each try to write may take its whole 15 seconds, even if less than that is left, because breaking it off could lose the answer to a status that is there.
- **If the run is stopped while a request is under way,** that one is finished, and its outcome returned. womm sends nothing after that. The caller has to look at the run's context itself.

## Without a connection

If the connection was never made, GitHub cannot have done anything. That holds for a status and for a comment: womm tries again within the minute, and the error is no `ErrMaybeDone` unless an answer was lost in another try. For `Pass` and `Fail` only that mark changes. They look and ask `confirm` before every other try as before, and return no error only after a proven 201.

- **It counts only when Go says that a dial failed:** a `*net.OpError` with the operation `dial`, as when nobody listens or the name is not known. If a proxy is on the way, that error stands directly inside one with the operation `proxyconnect`.
- **Whatever comes after the dial counts as lost, as before:** a connection that broke, a failure of TLS, and a proxy that does not go on, although Go calls some of these `proxyconnect` too.
- **A dial that takes up the whole time of a try counts as lost too,** because Go then says only that the time was over.
- **Go sends no request a second time by itself here,** because womm keeps no connection for a later request and follows no redirect when it writes. So a failed dial is never the second half of a request that was sent.

## No redirect

A request that writes follows none, and any 3xx is an error. A 304 is no redirect, and the error then does not speak of one. Go sends a `POST` again as a `GET` after 301, 302 and 303, and that can succeed without anything having been posted. GitHub's guide says to repeat the request at the new address. womm asks for the present name of the repository first instead, so a redirect means that it was renamed in between, and the next run finds the new name.

womm does not ask for the repository again right before it posts, to compare the `id`. That would cost a request for each try, and still leave a moment in between. Instead the caller asks `Repository` after the checks, right before `Pass` or `Fail`. For a status to land in the wrong place, the repository would have to be renamed in the seconds after that, another one with the same commit take its name, and the token be allowed to write there.

## The description

- **At most 140 characters.** Neither the description of the API nor the guides name a limit, so this is a careful one. A longer text is cut and ends in three dots. The cut is never within a character.
- **One line,** without control characters and characters that turn the direction of the text. Bytes that are no text become a question mark.

## What GitHub's own sources say

They were read on 31 December 2026, in the same places as for the repository.

| What womm relies on | What they say |
|---|---|
| Who may post | "Users with push access in a repository can create commit statuses for a given SHA." |
| Which permission it needs | "Commit statuses" with `"access": "write"`, in the lists for fine-grained tokens and for the tokens of apps |
| The answer | 201 with the schema `status`. It is the only answer that the operation lists |
| The states | `error`, `failure`, `pending` and `success` |
| Letter case of the name | "This field is case-insensitive." |
| How many | "there is a limit of 1000 statuses per `sha` and `context` within a repository. Attempts to create more than 1000 statuses will result in a validation error." |
| A validation error | 422 with `message`, and `errors` whose entries have a `code` and can have a `message` |
| The length of a description | Nothing: "A short description of the status." |
| A commit that GitHub does not have | Nothing |

The words of a validation error are not given, so womm cannot tell the limit of 1,000 from a commit that was not pushed. It shows what GitHub said, from `message` and from `errors`, and names both. As for every message, nothing of it is shown if it holds a piece of the token.

**The first real call still has to prove:**

- that the answer has the login that `GET /user` gives as its `creator`
- how GitHub answers for a commit that it does not have
- that 140 characters are taken, and how a character outside of ASCII is counted
- that a status that was just posted is the first in the list when womm looks for it
- that the ids of statuses grow with time
- that a token with only the permissions for statuses and pull requests may do all of this

## For the pull request that calls them

- **When a failure could not be posted,** GitHub can still show an earlier tick. Say so. `Client.Status` tells what is there. Only `success` is a tick, and not `pending` or `error`.
- **The description and the account in a `Status`** are as GitHub sent them. Cut them, and make control characters and those that turn the direction of the text visible.
- **Ask `Repository` after the checks,** and not at the start of the run. Tell the user when the name of the repository is another one than the one that they gave, before anything is posted.
- **Name the account and the repository** before posting, as section 9 asks.

## The stand-in

With an account from `SetAccount`, `githubtest.Server` takes a status for a commit that it knows. It refuses with 422 an unknown commit, a state that GitHub does not have, a field that womm should not send, a description of more than 140 characters and the 1,001st status. `Lost` carries a request out and then gives another answer, and `Known` answers as if the test had set nothing. The refusals are guesses, except that GitHub calls the last one a validation error.
