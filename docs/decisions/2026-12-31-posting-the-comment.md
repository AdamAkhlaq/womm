# Posting the pull request comment

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "The pull request comment", and follow the notes on [the client](2026-12-31-github-client.md), [posting a status](2026-12-31-posting-a-status.md) and [the text of the comment](2026-12-31-comment-text.md). One of them is an exception to a sentence of the plan: [a new comment is tried only once more](#trying-again) after a lost answer. No other changes a decision in it. `Client.Comment` puts a finished text into womm's own comment on one pull request, or adds that comment. Since 1 January 2027 `internal/marking` [calls it](2027-01-01-order-of-commenting.md).

## The marker

- **The first line of every comment is `<!-- womm -->`,** exactly that. It is an HTML comment, so a reader does not see it. It holds nothing that comes from outside, and `internal/github` alone writes it.
- **A comment has the marker only if its first line is the marker and nothing else.** A line end of `\r\n` counts too. Blanks around it, other letter case or a quote do not.
- **The whole comment stays under 60,000 bytes,** which are never fewer than characters. A longer or an empty one is refused as a fault in womm before anything is sent. It is not cut here, because that could leave a code block open.

## Which comment is womm's

- **It has the marker and is by the account of the token, compared by its numeric `id`.** A name can change hands. A comment whose `user` is `null`, as for an account that is gone, is never womm's.
- **A marker that anybody else has planted changes nothing.** womm adds its own comment beside it. That matters, because whoever may write to a repository may also change the comments of others there.
- **If several are womm's, the oldest one is updated.** The others stay as they are, and womm deletes nothing.
- **womm reads all pages,** 100 comments at a time and at most 100 pages, with the bounds of the other lists. If there are more and none of them is womm's, it adds none and says so, because there could be one already.
- **An answer that womm cannot be sure of is an error,** and no comment is added: no list, an entry without an `id`, or a comment by the same account without its text.

Three things stay possible. If somebody deletes an earlier comment while womm goes from one page to the next, one comment can slip through in between. womm can then add a second one, and later runs update the older. Two runs of the same developer that find no comment at the same moment can both add one. And 100 comments that are all very long can be more than the 10 MiB that womm takes in one answer. Then womm adds none and says that the answer is too long.

## When it counts as posted

GitHub answers 201 for a new comment and 200 for a changed one, and the answer has an `id`, the account of the token and the text that womm sent. For a change the `id` has to be that of the comment. Line ends of `\r\n` and blanks at the end of the text do not count, because GitHub does not say that it keeps them. Blanks at the start do, because womm would not find the marker after them. Any other answer of 2xx is an `ErrMaybeDone`, and womm does not send it again.

## Trying again

The rules are those of a status, apart from what follows.

- **Before womm sends a new comment again,** after a lost answer, a server error or a rate limit, it waits and looks for its comment. If it finds the text that it sent, that is all. For a status that would not be enough, and womm posts it again. But a second status changes nothing, while a second comment stays on the pull request for good, and the text of a comment shows whether it is the one. The look says so with an error of its own, `errFound`, which only `createComment` takes for success. `write` itself still ends without an error only after an answer that is a proof, so a look can never confirm a status. `TestOnlyPassPostsSuccess` holds that the name `errFound` stands only in one declaration and in `createComment`. The [note on posting a status](2026-12-31-posting-a-status.md) says what it cannot hold. If it finds one with another text, another run of the same developer was faster, and womm updates that one. So one run never knowingly adds two.
- **After a lost answer, womm tries to add the comment only once more.** That the look finds nothing is no proof, because GitHub can be late to list a comment. So one run leaves two comments at most, and later runs update the older. For the same reason every later error is an `ErrMaybeDone`. Where [no connection was made](2026-12-31-posting-a-status.md#without-a-connection), nothing was sent and nothing lost, so womm goes on trying within the minute, and that one more try is still left after it.
- **That is an exception to section 9 of the plan,** which says: "GitHub calls are retried for up to a minute on network errors, server errors and rate limits." A new comment is given up after about a second of server errors or lost connections. The reason is what each mistake costs: a second comment stays for good, while a missing one is only a warning, and the next run repairs it. This was decided in review, and the maintainer was told.
- **After a lost answer to a change,** womm sends it again without looking. To write the same text twice does no harm.
- **If the comment is gone when womm wants to change it** (404 or 410), womm looks again and passes over that one, which GitHub can still list for a while. If there is another one of womm's, it updates that one, and only otherwise does it add a new one. If that other one is gone too, womm ends with an error. If the minute for all that writes is over by then, womm does not look again. It says that GitHub does not find the comment any more and that no time was left to look for another. A 404 can mean that the comment was deleted, that the pull request is gone, or that the token may not write there, and GitHub does not say which. So the error says to run womm again, which helps in the first case, and what to check if it comes back. That is no `*APIError`, because GitHub is not at fault, and no `ErrMaybeDone`: whatever womm wrote into a comment that is gone is gone too. If the time of the caller is over as well, the error says that instead.
- **The search has a minute, and all that follows has another one together,** the looks included. A try to write may begin until that one is over and then take its whole 15 seconds. The first call of `Account` can take a minute before that, and the token one more.
- **No redirect is followed,** as for a status.

## What GitHub's own sources say

They were read on 31 December 2026, in the same places as for the repository.

| What womm relies on | What they say |
|---|---|
| Comments on a pull request are those of an issue | "Every pull request is an issue, but not every issue is a pull request." |
| The order | "Issue comments are ordered by ascending ID." |
| The answers to a new comment | 201 with the schema `issue-comment`, 403, 404, 410 and 422 |
| The answers to a change | Only 200 and 422 |
| The text in an answer | "Response will include `body`" for the media type that womm asks for, but the schema does not require it |
| The account in an answer | `user` is required and can be `null` |
| Which permission it needs | "Pull requests" or "Issues", to read for the list and to write for the other two |
| Many comments in a short time | "Creating content too quickly using this endpoint may result in secondary rate limiting." |
| The length of a comment | Nothing |
| A locked conversation | Nothing |
| A change to a comment that was deleted | Nothing |

**The first real call still has to prove:**

- that a comment that begins with the marker shows nothing of it, and that the text after it is shown as it should be
- that GitHub returns the text as womm sent it, apart from line ends and blanks at its ends
- that the `user` of a new comment has the `id` that `GET /user` gives
- that a comment of nearly 60,000 bytes is taken
- how GitHub answers for a locked conversation, for a change to a comment that was deleted, and for a change by an account that may not make it
- for how long a comment that was deleted stays in the list
- that a comment that was just added is in the list when womm looks for it
- that a token with only the permission for pull requests, and not the one for issues, may do all of this

As long as the answers are not known, the advice after 403 and 422 names a locked conversation among the things to check.

## For the pull request that calls it

- **One call for each pull request** that `PullRequests` finds. If one fails, still try the others.
- **A comment that could not be posted never takes a mark away.** Section 9 of the plan gives no exit code for it. A run whose commit was marked should end with 0 and a warning that names the pull request. Otherwise the exit code is the one that the run has anyway.
- **Nothing is posted** for the exit codes 2, 4 and 130, nor with `--wip`, `--no-mark`, `--only` or `--dry-run`. `Comment` does not know about any of them, so the caller has to hold that.
- **After a bad token, a rate limit or a GitHub that cannot be reached,** when the status was posted, a comment has no better chance. Do not try it.
- **Bound the time.** One pull request can take more than three minutes if GitHub hardly answers: a minute for the account, one for the search, and a minute and 15 seconds for the rest. With several pull requests that adds up, apart from the account.

## The stand-in

With an account from `SetAccount`, `githubtest.Server` takes comments on a pull request that it knows, and changes to any comment, also to those of others. It refuses with 422 an empty text, one of more than 65,536 characters and any other field than `body`. A comment that was deleted gives 404. All of these are guesses.
