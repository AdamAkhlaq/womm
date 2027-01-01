# Finding the open pull requests of a commit

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "The pull request comment", and follow the notes on [the client](2026-12-31-github-client.md), [the repository](2026-12-31-repository-on-github.md) and [the womm status of a commit](2026-12-31-womm-status-of-a-commit.md). `Client.PullRequests` returns the numbers of the open pull requests whose head is a commit. It is for the comment, and since 1 January 2027 `internal/marking` [calls it](2027-01-01-order-of-commenting.md).

## How it finds them

- **It reads the list of all open pull requests of the repository** and keeps those whose head is the commit. GitHub also has a call for the pull requests of one commit, but for a commit on the default branch that lists only the merged one. A commit can be there and still be the head of an open pull request into another branch.
- **Section 14 of the plan** says that the stand-in returns merged as well as open pull requests for a commit. That was written for the other call. The stand-in instead lists open or closed ones, as the request asks, and a test can make it ignore what the request asks for. womm then has to notice the closed one.
- **A pull request from a fork counts.** The plan speaks of each open pull request whose head is the tested commit. What ties it to this repository is the `id` of its base repository. womm does not read which repository the head is in, so a fork that was deleted since makes no difference.
- **Only the number is returned.** The comment needs nothing else, because GitHub finds the comments of a pull request by its number.
- **A pull request that womm cannot judge is an error,** not left out: one without a number, with another state than `open`, without a full hash as its head, or without the `id` of this repository as its base. So is an answer that is no list. One such entry is enough, whatever its head is, and the run then comments on no pull request: the list is not the one that womm asked for, so nothing in it can be trusted. A repository keeps its `id` when it gets another name or owner, so this should never happen. The error asks to report it. If womm itself has no `id` to compare with, that is a fault in womm, and it asks GitHub nothing.
- **Pages are read as for the status:** 100 at a time, another one only while the header `Link` names a next one, and up to 100 pages. All of them together have one minute in which womm tries again.
- **A 404 and a 403 come with advice,** as for the status.

## More than 10,000 open pull requests

womm stops after 100 pages and returns what it found together with `all`, which is then false. That is no error, because the pull requests that were found are the right ones and can get their comment, and a comment is no tick. Whoever calls it has to warn that the repository has more than 10,000 open pull requests, that womm looked only through the newest, and that there can be others without a comment.

## What can still be missed

- **A pull request that is closed while womm reads** moves the later ones up by one place, so one of them can slip from a page that womm has not read to one that it has. Only a repository with more than 100 open pull requests has a second page. The next run finds the pull request.
- **A page that is larger than 10 MiB** is an error, as for every answer. The list holds the description of each pull request.

## What GitHub's own sources say

They were read on 31 December 2026, in the same places as for the repository.

| What womm relies on | What they say |
|---|---|
| Why not the call for one commit | "Lists the merged pull request that introduced the commit to the repository. If the commit is not present in the default branch, it will return merged and open pull requests associated with the commit." |
| Only open ones | `state` is "Either `open`, `closed`, or `all` to filter by state", with `open` as the default |
| The newest first | `sort` is `created` by default, and `direction` is "`desc` when sort is `created` or sort is not specified" |
| Pages | `per_page` and `page` as for the status, with the header `Link` |
| Pages that shift | "adding or removing items can still shift entries onto other pages" |
| The fields | `number`, `state`, `head` and `base` are required in the schema `pull-request-simple`, and `sha` and `repo` in both of the last two |
| A fork that was deleted | Nothing. The schema does not let `head.repo` be null |
| Which permission it needs | "Pull requests" with `"access": "read"`, in the lists for fine-grained tokens and for the tokens of apps |

**The first real call still has to prove:**

- that a pull request whose head was pushed just before is in the list with the new commit
- that a token with only the permissions for statuses and pull requests may make this call
- that a pull request from a fork has the `id` of this repository in `base.repo`

## The stand-in

`githubtest.Server.AddPullRequests` adds pull requests to a repository, each with a number, the commit of its head, the repository of its head and whether it is closed. A repository of the head that is gone is null in the answer, which is an assumption. The list has the newest first, in pages.
