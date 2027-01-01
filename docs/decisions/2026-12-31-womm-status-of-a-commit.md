# Reading the womm status of a commit

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), and follow the notes on [the client](2026-12-31-github-client.md) and [the repository](2026-12-31-repository-on-github.md). None of them changes a decision in the plan. `Client.Status` asks GitHub for the latest `womm` status of a commit. `Client.Pass` and `Client.Fail` [call it](2026-12-31-posting-a-status.md), and since 1 January 2027 so does `internal/marking`. It is for finding out whether a status arrived when the answer to posting it was lost, and for telling the user what GitHub shows when posting failed.

## How it reads

- **It reads the list of statuses, not the combined status.** The list has who posted each one, and womm needs that to tell its own from another person's.
- **The first one named `womm` counts.** GitHub sends the newest first. Letter case does not count, because it does not count for GitHub either: "WOMM" and "womm" are one status there.
- **It takes 100 at a time, and another page only while the header `Link` names a next one.** womm counts the pages itself and does not use the address in that header, because the token would go there too.
- **It stops after 100 pages, with an error.** To say that there is no status would be a guess by then.
- **A `womm` status without an id or with an unknown state is an error,** and so is an entry without a name that comes before one, or an answer that is no list. womm does not look further down for an older one, which would no longer be what GitHub shows. An empty name is a name.
- **All pages together have one minute** in which womm tries again, as the plan says of a call. When it is over, womm stops with an error.
- **No status is an answer, not an error.**
- **A 404 and a 403 come with advice:** to check that the commit is pushed and what the account of the token may see, or that the token may read commit statuses and whether the organisation has to approve it first.
- **The commit has to be a full hash of 40 digits.** GitHub would take the name of a branch as well, and a branch moves. A SHA-256 hash is refused before anything is sent.
- **The description and the account are returned as GitHub sent them.** Anybody who may write to the repository can post a status, so whoever prints them has to make control characters visible first.

## What GitHub's own sources say

They were read on 31 December 2026, in the same places as for the repository.

| What womm relies on | What they say |
|---|---|
| The order | "Statuses are returned in reverse chronological order. The first status in the list will be the latest one." |
| Letter case of the name | "This field is case-insensitive." |
| Pages | `per_page` is at most 100. "If the endpoint does not support pagination, or if all results fit on a single page, the `link` header will be omitted" |
| The fields | `id`, `state`, `context`, `description` and `creator` are required in the schema `status`. The last two can be null |
| The states | `error`, `failure`, `pending` and `success` |
| Which permission it needs | "Commit statuses" with `"access": "read"`, in the lists for fine-grained tokens and for the tokens of apps |

**The first real call still has to prove:**

- how GitHub answers for a commit that it does not have, which the description leaves out
- that a status shows up in the list as soon as GitHub has confirmed it
- that a name in other letter case comes back in the list as it was posted

## The stand-in

`githubtest.Server.AddCommit` adds a commit and its statuses to a repository. The list comes with the newest first and in pages, 30 to a page unless the request asks for up to 100, with the header `Link` when there is more than one. A commit that was not added is answered with 404, which is a guess.
