# The repository as GitHub names it

31 December 2026

These choices add to section 9 of the [build plan](../plan.md), "Login and repository", and follow the notes on [the repository and the token](2026-12-31-github-repository-and-token.md) and [the client](2026-12-31-github-client.md). None of them changes a decision in the plan. `Client.Repository` asks GitHub which repository a name stands for. Since 1 January 2027 `internal/marking` and `womm doctor` call it.

## Why womm asks

- **A repository can have been renamed or moved to another owner,** while `repo`, `WOMM_REPO` or `origin` still has the old name. GitHub then sends a request on to the new place.
- **A request that writes will follow no redirect.** Go repeats a `POST` that is answered with 301, 302 or 303 as a `GET`. That could succeed, and womm would say that it had marked a commit without having posted anything. So womm finds the present name first, by reading, and uses that one for everything that follows.
- **What womm prints is then true:** "Marked 3f9c2ab on octo/app" has the name of the repository in which the status is.
- **It costs one request for each run that posts,** two after a renaming.

## What it returns

- **The owner and name from `full_name`,** in GitHub's letter case. They follow the rule that `repo` in `womm.yml` follows. Anything else is an answer that womm cannot use, because the name goes into the address of later requests and is printed.
- **The `id`,** which stays the same when the name changes. The lookup of pull requests compares it. It has to be above zero.
- **The source** is the one that the name came from. A caller that wants to tell the user about a new name compares the two without regard to letter case.
- **Nothing else of the answer is kept.** It can hold `temp_clone_token`, which GitHub's description calls sensitive.
- **"Not found" also means "may not be seen",** so the error advises both to check the name and to check what the account of the token may see. A 403 advises to check that the token may read the metadata of the repository, and whether its organisation has to approve the token first.
- **A name that is none** is refused before a request is made. Only a fault in womm can bring that about.

## What GitHub's own sources say

They were read on 31 December 2026: the description of the REST API in `github/rest-api-description`, and `github/docs`.

| What womm relies on | What they say |
|---|---|
| `GET /repos/{owner}/{repo}` answers with `id` and `full_name` | Both are required in the schema `full-repository` |
| It answers 301 for a repository that was renamed | The operation lists 301, "Moved permanently", beside 200, 403 and 404. The page on renaming says that existing information "is automatically redirected to the new name" |
| Which permission it needs | `"title": "Metadata"` with `"access": "read"`, in the lists for fine-grained tokens and for the tokens of apps |
| 404 can mean that the token may not see it | GitHub "uses a `404 Not Found` response instead of a `403 Forbidden` response to avoid confirming the existence of private repositories" |

**The first real call still has to prove:**

- that an old name is answered with a redirect to an address on `https://api.github.com`, which is the only place that womm follows one to
- that a fine-grained token with nothing but the permissions for statuses and pull requests may make this call too
- that the answer has the present name, for a repository that was renamed and for one that was moved to another owner

If someone makes a new repository under the old name, GitHub no longer redirects, as its page on renaming says. womm then finds the new one. Nothing can be posted there unless the token may write to it, and womm prints the name before it posts.

## The stand-in

`githubtest.Server.AddRepository` adds a repository with an id, a name and its old names. It answers a `GET` for the name in any letter case, and sends one for an old name on with 301 to `/repositories/{id}`, unless another repository has that name by now. That address is an assumption, taken from the examples in GitHub's page on pagination, and womm does not depend on its form. Answers that a test sets with `Handle` come first. Requests that write were not answered from this at first. Now the stand-in takes [statuses](2026-12-31-posting-a-status.md) and [comments](2026-12-31-posting-the-comment.md) under the present name, and answers 404 for an old one. That is a guess, because what GitHub does with an old name there is not in the description.
